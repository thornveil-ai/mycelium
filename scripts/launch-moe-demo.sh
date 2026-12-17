#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Launch six Mycelium expert workers on a single GPU, simulating the
# six-Toughbook deployment for the Mycelium v1.0 resilience demo.
#
# Each worker process owns a contiguous range of MoE layers, loads ONLY
# its own expert weights, and serves /expert/compute over HTTP. A per-
# process VRAM cap (torch.cuda.set_per_process_memory_fraction) keeps
# six workers honest co-residents on a single 96 GB GPU.
#
# Layout (Gemma-4-26B-A4B has 28 MoE layers; if config.json reports a
# different count, layer ranges adjust automatically):
#
#   worker-1: layers 0-4      :7001  16 GB cap
#   worker-2: layers 5-9      :7002  16 GB cap
#   worker-3: layers 10-14    :7003  16 GB cap
#   worker-4: layers 15-19    :7004  16 GB cap
#   worker-5: layers 20-23    :7005  16 GB cap
#   worker-6: layers 24-27    :7006  12 GB cap
#
# Usage:
#   MODEL_PATH=/models/gemma-4-26B-A4B-it ./scripts/launch-moe-demo.sh
#   MODEL_PATH=... NUM_WORKERS=4 ./scripts/launch-moe-demo.sh   (override)
#   MODEL_PATH=... DRY_RUN=1 ./scripts/launch-moe-demo.sh       (dump cmds, do not spawn)
#
# Trap on Ctrl-C kills every worker cleanly and waits up to 10 sec for
# graceful shutdown before SIGKILL.

set -u
set -o pipefail

# ---------------------------------------------------------------------
# Configuration
# ---------------------------------------------------------------------

MODEL_PATH="${MODEL_PATH:?MODEL_PATH must point at a Gemma-4 MoE checkpoint dir}"
NUM_WORKERS="${NUM_WORKERS:-6}"
BASE_PORT="${BASE_PORT:-7001}"
LOG_DIR="${LOG_DIR:-/tmp/mycelium-moe-demo}"
PYTHON_BIN="${PYTHON_BIN:-python3}"
NODE_PREFIX="${NODE_PREFIX:-node-toughbook}"
DEVICE="${DEVICE:-cuda:0}"
DRY_RUN="${DRY_RUN:-0}"
MIN_GPU_FREE_GB="${MIN_GPU_FREE_GB:-80}"

# Locate worker entrypoint relative to this script (works whether the
# script is run from the repo root or symlinked elsewhere).
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORKER_PY="$REPO_ROOT/node/python/bin/expert_worker.py"

if [[ ! -f "$WORKER_PY" ]]; then
    echo "ERROR: cannot locate expert_worker.py at $WORKER_PY" >&2
    exit 2
fi

# ---------------------------------------------------------------------
# Pre-flight checks
# ---------------------------------------------------------------------

echo "[launch-moe] === pre-flight ==="
echo "[launch-moe] MODEL_PATH=$MODEL_PATH"
echo "[launch-moe] NUM_WORKERS=$NUM_WORKERS  BASE_PORT=$BASE_PORT  DEVICE=$DEVICE"

if [[ ! -d "$MODEL_PATH" ]]; then
    echo "[launch-moe] ERROR: MODEL_PATH is not a directory" >&2
    exit 2
fi
if [[ ! -f "$MODEL_PATH/config.json" ]]; then
    echo "[launch-moe] ERROR: $MODEL_PATH/config.json missing -- not a HF checkpoint" >&2
    exit 2
fi

# Read num_hidden_layers from the checkpoint config so layer ranges
# are correct for whatever Gemma-4 SKU the user actually downloaded.
NUM_LAYERS=$(
    "$PYTHON_BIN" - <<PY
import json, sys
with open("$MODEL_PATH/config.json") as f:
    cfg = json.load(f)
n = cfg.get("num_hidden_layers")
if n is None:
    n = cfg.get("text_config", {}).get("num_hidden_layers")
if n is None:
    sys.exit("config.json has no num_hidden_layers")
print(n)
PY
) || {
    echo "[launch-moe] ERROR: could not read num_hidden_layers from config.json" >&2
    exit 2
}
echo "[launch-moe] checkpoint reports num_hidden_layers=$NUM_LAYERS"

# GPU capacity check (skipped for CPU testing).
if [[ "$DEVICE" == cuda* ]]; then
    if ! command -v nvidia-smi >/dev/null 2>&1; then
        echo "[launch-moe] ERROR: nvidia-smi not on PATH; cannot validate GPU capacity" >&2
        exit 2
    fi
    GPU_FREE_MIB=$(nvidia-smi --query-gpu=memory.free --format=csv,noheader,nounits | head -1)
    GPU_FREE_GB=$((GPU_FREE_MIB / 1024))
    echo "[launch-moe] GPU free: ${GPU_FREE_GB} GB (require >= ${MIN_GPU_FREE_GB} GB)"
    if (( GPU_FREE_GB < MIN_GPU_FREE_GB )); then
        echo "[launch-moe] ERROR: insufficient GPU memory free; idle other workloads first" >&2
        exit 3
    fi
fi

# Per-process VRAM fraction = 1 / NUM_WORKERS, with 2% headroom for the
# kernel allocator's own bookkeeping. Six workers -> 0.16 each, leaving
# ~4% (≈4 GB on a 96 GB GPU) for fragmentation slack.
VRAM_FRACTION=$(awk -v n="$NUM_WORKERS" 'BEGIN { printf "%.4f", (1.0 / n) - 0.005 }')
echo "[launch-moe] per-process VRAM fraction: $VRAM_FRACTION"

mkdir -p "$LOG_DIR"
echo "[launch-moe] worker logs in $LOG_DIR/"

# ---------------------------------------------------------------------
# Layer-range computation
# ---------------------------------------------------------------------

# Distribute NUM_LAYERS across NUM_WORKERS as evenly as possible. Earlier
# workers get the extra layer when the division is not exact (so worker-1
# might host 5 layers when worker-6 hosts 4).
declare -a SHARD_START SHARD_END
base=$(( NUM_LAYERS / NUM_WORKERS ))
extra=$(( NUM_LAYERS % NUM_WORKERS ))
cursor=0
for (( i=0; i<NUM_WORKERS; i++ )); do
    span=$base
    if (( i < extra )); then
        span=$(( span + 1 ))
    fi
    SHARD_START[$i]=$cursor
    SHARD_END[$i]=$(( cursor + span ))
    cursor=$(( cursor + span ))
done

if (( cursor != NUM_LAYERS )); then
    echo "[launch-moe] BUG: shard cursor $cursor != NUM_LAYERS $NUM_LAYERS" >&2
    exit 4
fi

echo "[launch-moe] === shard layout ==="
for (( i=0; i<NUM_WORKERS; i++ )); do
    printf "[launch-moe]   worker-%d  layers [%d,%d)  port %d\n" \
        $((i+1)) "${SHARD_START[$i]}" "${SHARD_END[$i]}" $((BASE_PORT + i))
done

# ---------------------------------------------------------------------
# Spawn workers
# ---------------------------------------------------------------------

declare -a WORKER_PIDS=()

cleanup() {
    local sig="$1"
    echo ""
    echo "[launch-moe] received $sig; stopping ${#WORKER_PIDS[@]} workers..."
    for pid in "${WORKER_PIDS[@]}"; do
        if kill -0 "$pid" 2>/dev/null; then
            kill -TERM "$pid" 2>/dev/null || true
        fi
    done
    # Up to 10 seconds for graceful shutdown.
    for _ in 1 2 3 4 5 6 7 8 9 10; do
        local alive=0
        for pid in "${WORKER_PIDS[@]}"; do
            kill -0 "$pid" 2>/dev/null && alive=$((alive+1))
        done
        (( alive == 0 )) && break
        sleep 1
    done
    # Hard kill anything still up.
    for pid in "${WORKER_PIDS[@]}"; do
        if kill -0 "$pid" 2>/dev/null; then
            echo "[launch-moe]   worker pid $pid did not exit; SIGKILL"
            kill -KILL "$pid" 2>/dev/null || true
        fi
    done
    echo "[launch-moe] all workers stopped."
    exit 0
}

trap 'cleanup INT' INT
trap 'cleanup TERM' TERM

echo "[launch-moe] === spawning ==="
for (( i=0; i<NUM_WORKERS; i++ )); do
    rank=$((i+1))
    port=$((BASE_PORT + i))
    node_id="${NODE_PREFIX}-${rank}"
    log_file="$LOG_DIR/worker-${rank}.log"
    cmd=(
        "$PYTHON_BIN" -u "$WORKER_PY"
        --model-path "$MODEL_PATH"
        --node-id "$node_id"
        --port "$port"
        --device "$DEVICE"
        --vram-fraction "$VRAM_FRACTION"
        --shard-layers "${SHARD_START[$i]}:${SHARD_END[$i]}"
    )
    # FAST=1 (default) selects the FastAPI/uvicorn server with binary batch
    # endpoint. FAST=0 falls back to the legacy stdlib HTTP server.
    if [[ "${FAST:-1}" == "1" ]]; then
        cmd+=(--fast)
    fi

    if [[ "$DRY_RUN" == "1" ]]; then
        printf "[launch-moe] DRY_RUN  %s > %s 2>&1 &\n" "${cmd[*]}" "$log_file"
        continue
    fi

    echo "[launch-moe]   spawning $node_id on :$port (log: $log_file)"
    "${cmd[@]}" > "$log_file" 2>&1 &
    WORKER_PIDS+=($!)
done

if [[ "$DRY_RUN" == "1" ]]; then
    echo "[launch-moe] DRY_RUN complete; nothing spawned."
    exit 0
fi

# ---------------------------------------------------------------------
# Wait for readiness
# ---------------------------------------------------------------------

echo "[launch-moe] === waiting for readiness ==="
deadline=$(( $(date +%s) + 600 ))   # 10 minutes -- big checkpoint loads are slow
ready_count=0
declare -a READY=()
for (( i=0; i<NUM_WORKERS; i++ )); do
    READY[$i]=0
done

while (( ready_count < NUM_WORKERS )); do
    if (( $(date +%s) > deadline )); then
        echo "[launch-moe] ERROR: timed out waiting for workers" >&2
        echo "[launch-moe] last-seen logs:" >&2
        for (( i=0; i<NUM_WORKERS; i++ )); do
            tail -n 5 "$LOG_DIR/worker-$((i+1)).log" >&2 || true
        done
        cleanup TIMEOUT
    fi
    for (( i=0; i<NUM_WORKERS; i++ )); do
        (( READY[$i] == 1 )) && continue
        port=$((BASE_PORT + i))
        if curl -fsS --max-time 1 "http://127.0.0.1:$port/expert/health" >/dev/null 2>&1; then
            READY[$i]=1
            ready_count=$((ready_count + 1))
            rank=$((i+1))
            echo "[launch-moe]   worker-$rank ready on :$port  ($ready_count/$NUM_WORKERS)"
        else
            # If the worker exited, surface its log immediately rather than
            # silently waiting on a dead PID.
            pid=${WORKER_PIDS[$i]}
            if ! kill -0 "$pid" 2>/dev/null; then
                rank=$((i+1))
                echo "[launch-moe] ERROR: worker-$rank (pid $pid) exited before ready" >&2
                tail -n 30 "$LOG_DIR/worker-$rank.log" >&2 || true
                cleanup CRASH
            fi
        fi
    done
    sleep 2
done

echo "[launch-moe] === all $NUM_WORKERS workers ready ==="

if [[ "$DEVICE" == cuda* ]]; then
    nvidia-smi --query-gpu=memory.used,memory.free,memory.total \
        --format=csv,nounits | head -2
fi

echo ""
echo "[launch-moe] mesh is up. Endpoints:"
for (( i=0; i<NUM_WORKERS; i++ )); do
    rank=$((i+1))
    port=$((BASE_PORT + i))
    echo "[launch-moe]   ${NODE_PREFIX}-${rank}  http://127.0.0.1:$port"
done
echo ""
echo "[launch-moe] next: run smoke test"
echo "[launch-moe]   $REPO_ROOT/scripts/smoke-moe-mesh.py --num-workers $NUM_WORKERS --base-port $BASE_PORT"
echo ""
echo "[launch-moe] press Ctrl-C to stop the mesh"

# Wait on all worker PIDs. If any worker dies, take down the rest.
while true; do
    for pid in "${WORKER_PIDS[@]}"; do
        if ! kill -0 "$pid" 2>/dev/null; then
            echo "[launch-moe] WARN: worker pid $pid died; tearing down mesh" >&2
            cleanup CRASH
        fi
    done
    sleep 5
done
