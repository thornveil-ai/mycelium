#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Day 27 — bringup helper for the resilience demo
#
# Spawns 6 expert workers + the coordinator on the local box, waits
# until everything is ready to serve chat, then exits.  Workers and
# coordinator are left running as detached processes so the recording
# script (resilience-demo-failure-inject.sh) can SIGKILL workers without
# the launcher tearing the rest down (unlike scripts/launch-moe-demo.sh,
# which kills all siblings when one dies — necessary for production
# safety, fatal for failure-injection demos).
#
# Usage:
#   MODEL_PATH=/models/vllm-gemma4 ./scripts/resilience-demo-bringup.sh
#
# Environment:
#   MODEL_PATH        Path to a Gemma-4 MoE checkpoint (required)
#   LOG_DIR           Where to write per-worker logs (default
#                     /tmp/mycelium-resilience-demo)
#   NUM_WORKERS       Default 6
#   BASE_PORT         Default 7001 (worker N -> port BASE_PORT + N - 1)
#   COORD_PORT        Default 8094
#   VRAM_FRACTION     Per-worker VRAM cap (default 0.16, fits 6 on 96GB)
#   PYTHON_BIN        Default python3
#
# Pre-conditions:
#   * GPU has enough free VRAM (production vllm-gemma4 must be stopped)
#   * Repo is at /home/exx/mycelium-plasma OR run from a clone with
#     node/python/{lib,bin} present

set -u
set -o pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

MODEL_PATH="${MODEL_PATH:?MODEL_PATH must point at a Gemma-4 MoE checkpoint dir}"
LOG_DIR="${LOG_DIR:-/tmp/mycelium-resilience-demo}"
NUM_WORKERS="${NUM_WORKERS:-6}"
BASE_PORT="${BASE_PORT:-7001}"
COORD_PORT="${COORD_PORT:-8094}"
VRAM_FRACTION="${VRAM_FRACTION:-0.16}"
PYTHON_BIN="${PYTHON_BIN:-python3}"

WORKER_PY="$REPO_ROOT/node/python/bin/expert_worker.py"
COORD_PY="$REPO_ROOT/node/python/bin/coordinator_serve.py"

[[ -f "$WORKER_PY" ]] || { echo "ERROR: cannot find $WORKER_PY" >&2; exit 2; }
[[ -f "$COORD_PY"  ]] || { echo "ERROR: cannot find $COORD_PY"  >&2; exit 2; }

mkdir -p "$LOG_DIR"

# Refuse to run if any expert_worker or coordinator_serve is already up
# — would scramble the demo and leak processes into a confused state.
if pgrep -f "expert_worker.py" >/dev/null; then
    echo "ERROR: expert_worker.py is already running. Tear down first:" >&2
    echo "       scripts/resilience-demo-teardown.sh" >&2
    exit 3
fi
if pgrep -f "coordinator_serve.py" >/dev/null; then
    echo "ERROR: coordinator_serve.py is already running. Tear down first:" >&2
    echo "       scripts/resilience-demo-teardown.sh" >&2
    exit 3
fi

# Read layer count from checkpoint config so layer slicing matches reality.
NUM_LAYERS=$($PYTHON_BIN -c "
import json,sys
cfg=json.load(open('$MODEL_PATH/config.json'))
n=(cfg.get('text_config') or {}).get('num_hidden_layers') or cfg.get('num_hidden_layers')
print(int(n))
" 2>/dev/null) || { echo "ERROR: cannot read num_hidden_layers from $MODEL_PATH/config.json" >&2; exit 4; }

LAYERS_PER_WORKER=$(( NUM_LAYERS / NUM_WORKERS ))
LAYERS_REMAINDER=$(( NUM_LAYERS % NUM_WORKERS ))

echo "[day27-bringup] checkpoint has $NUM_LAYERS MoE layers -> $LAYERS_PER_WORKER per worker (+$LAYERS_REMAINDER on worker-$NUM_WORKERS)"
echo "[day27-bringup] log dir: $LOG_DIR"

# ---------------------------------------------------------------------
# Spawn workers
# ---------------------------------------------------------------------

declare -a WORKER_URLS
for (( i=1; i<=NUM_WORKERS; i++ )); do
    start=$(( (i-1) * LAYERS_PER_WORKER ))
    if (( i == NUM_WORKERS )); then
        end=$NUM_LAYERS
    else
        end=$(( i * LAYERS_PER_WORKER ))
    fi
    port=$(( BASE_PORT + i - 1 ))
    log="$LOG_DIR/worker-$i.log"

    echo "[day27-bringup] spawning worker-$i (layers $start:$end, port $port) -> $log"
    nohup $PYTHON_BIN "$WORKER_PY" \
        --model-path "$MODEL_PATH" \
        --node-id "worker-$i" \
        --port "$port" \
        --shard-layers "$start:$end" \
        --device cuda:0 \
        --vram-fraction "$VRAM_FRACTION" \
        --bind 127.0.0.1 \
        --fast \
        > "$log" 2>&1 &
    disown
    WORKER_URLS+=("http://127.0.0.1:$port")
done

# ---------------------------------------------------------------------
# Wait for workers ready
# ---------------------------------------------------------------------

echo "[day27-bringup] waiting up to 240s for workers to become ready (FP8 -> bf16 dequant takes ~85s)"
deadline=$(( $(date +%s) + 240 ))
declare -a READY
for (( i=0; i<NUM_WORKERS; i++ )); do READY[$i]=0; done

while (( $(date +%s) < deadline )); do
    ready_count=0
    for (( i=0; i<NUM_WORKERS; i++ )); do
        if (( READY[$i] == 1 )); then
            ready_count=$(( ready_count + 1 ))
            continue
        fi
        port=$(( BASE_PORT + i ))
        if curl -fsS --max-time 1 "http://127.0.0.1:$port/expert/health" >/dev/null 2>&1; then
            READY[$i]=1
            ready_count=$(( ready_count + 1 ))
            echo "[day27-bringup]   worker-$((i+1)) ready on :$port  ($ready_count/$NUM_WORKERS)"
        fi
    done
    (( ready_count == NUM_WORKERS )) && break
    sleep 2
done

ready_count=0
for r in "${READY[@]}"; do (( r == 1 )) && ready_count=$(( ready_count + 1 )); done
if (( ready_count != NUM_WORKERS )); then
    echo "[day27-bringup] ERROR: only $ready_count/$NUM_WORKERS workers became ready in time" >&2
    echo "[day27-bringup] check $LOG_DIR for per-worker logs" >&2
    exit 5
fi

echo "[day27-bringup] all workers ready"
nvidia-smi --query-gpu=memory.used,memory.free --format=csv,nounits | head -2 || true

# ---------------------------------------------------------------------
# Spawn coordinator
# ---------------------------------------------------------------------

COORD_LOG="$LOG_DIR/coordinator.log"
echo "[day27-bringup] spawning coordinator on port $COORD_PORT -> $COORD_LOG"
WORKER_ARGS=()
for u in "${WORKER_URLS[@]}"; do
    WORKER_ARGS+=( --worker "$u" )
done

nohup $PYTHON_BIN "$COORD_PY" \
    --model-path "$MODEL_PATH" \
    --port "$COORD_PORT" \
    --host 127.0.0.1 \
    --dtype bfloat16 \
    --device cuda:0 \
    --log-level info \
    "${WORKER_ARGS[@]}" \
    > "$COORD_LOG" 2>&1 &
disown

echo "[day27-bringup] waiting up to 90s for coordinator to become ready"
deadline=$(( $(date +%s) + 90 ))
while (( $(date +%s) < deadline )); do
    if curl -fsS --max-time 2 "http://127.0.0.1:$COORD_PORT/healthz" >/dev/null 2>&1; then
        echo "[day27-bringup] coordinator ready on http://127.0.0.1:$COORD_PORT"
        echo ""
        echo "[day27-bringup] === mesh is up ==="
        curl -s "http://127.0.0.1:$COORD_PORT/healthz"
        echo ""
        echo ""
        echo "[day27-bringup] next: record the resilience demo"
        echo "[day27-bringup]   asciinema rec docs/resilience-demo-day27.cast \\"
        echo "[day27-bringup]       --command 'scripts/resilience-demo-failure-inject.sh'"
        echo ""
        echo "[day27-bringup] when done:"
        echo "[day27-bringup]   scripts/resilience-demo-teardown.sh"
        exit 0
    fi
    sleep 2
done

echo "[day27-bringup] ERROR: coordinator did not become ready in time" >&2
tail -20 "$COORD_LOG" >&2 || true
exit 6
