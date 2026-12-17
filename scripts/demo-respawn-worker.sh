#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Respawn a single expert worker by number for the live demo.
#
# Used by the dashboard's "respawn" button (POST /demo/respawn/{n} on
# the coordinator) to re-launch a worker that was killed mid-demo. The
# coordinator's MeshRouter will see the worker's /expert/inventory the
# next time the health-poller cycle runs (~10 s) and resume routing
# expert calls to it.
#
# Defaults match resilience-demo-bringup.sh. Override via env if needed:
#   MYCELIUM_RESPAWN_WORKER_PY  path to expert_worker.py
#   MYCELIUM_RESPAWN_MODEL      model checkpoint dir
#   MYCELIUM_RESPAWN_PYTHON     python interpreter (default rigrun-vllm)
#   MYCELIUM_RESPAWN_LOG_DIR    per-worker log dir
#   MYCELIUM_RESPAWN_BASE_PORT  port for worker-1 (others are +N-1)
#   MYCELIUM_RESPAWN_NUM_WORKERS  total worker count
#   MYCELIUM_RESPAWN_NUM_LAYERS   layers in the model (auto-detected if
#                                 unset and config.json is present)
#   MYCELIUM_RESPAWN_VRAM        per-process VRAM fraction
#
# Usage:  ./scripts/demo-respawn-worker.sh 3

set -u
set -o pipefail

N="${1:?worker number required (1-6)}"
WORKER_PY="${MYCELIUM_RESPAWN_WORKER_PY:-/home/exx/mycelium-day27/node/python/bin/expert_worker.py}"
MODEL_PATH="${MYCELIUM_RESPAWN_MODEL:-/opt/models/vllm-gemma4}"
PYTHON_BIN="${MYCELIUM_RESPAWN_PYTHON:-/opt/rigrun-vllm/bin/python3}"
LOG_DIR="${MYCELIUM_RESPAWN_LOG_DIR:-/tmp/mycelium-socpac-day27}"
BASE_PORT="${MYCELIUM_RESPAWN_BASE_PORT:-7001}"
NUM_WORKERS="${MYCELIUM_RESPAWN_NUM_WORKERS:-6}"
VRAM_FRACTION="${MYCELIUM_RESPAWN_VRAM:-0.16}"

if [[ -z "${MYCELIUM_RESPAWN_NUM_LAYERS:-}" ]]; then
    NUM_LAYERS=$($PYTHON_BIN -c "
import json,sys
cfg=json.load(open('$MODEL_PATH/config.json'))
n=(cfg.get('text_config') or {}).get('num_hidden_layers') or cfg.get('num_hidden_layers')
print(int(n))
" 2>/dev/null) || { echo "ERROR: cannot read num_hidden_layers" >&2; exit 2; }
else
    NUM_LAYERS="$MYCELIUM_RESPAWN_NUM_LAYERS"
fi

if (( N < 1 || N > NUM_WORKERS )); then
    echo "ERROR: worker number $N out of range (1-$NUM_WORKERS)" >&2
    exit 3
fi

LAYERS_PER_WORKER=$(( NUM_LAYERS / NUM_WORKERS ))
i=$(( N - 1 ))
start=$(( i * LAYERS_PER_WORKER ))
if (( N == NUM_WORKERS )); then
    end=$NUM_LAYERS
else
    end=$(( (i + 1) * LAYERS_PER_WORKER ))
fi
port=$(( BASE_PORT + i ))
log="$LOG_DIR/worker-$N.log"
mkdir -p "$LOG_DIR"

# Kill any zombie worker of that node-id (idempotent, ignores missing).
pkill -9 -f "expert_worker.*--node-id worker-$N" 2>/dev/null || true
sleep 1

nohup "$PYTHON_BIN" "$WORKER_PY" \
    --model-path "$MODEL_PATH" \
    --node-id "worker-$N" \
    --port "$port" \
    --shard-layers "$start:$end" \
    --device cuda:0 \
    --vram-fraction "$VRAM_FRACTION" \
    --bind 127.0.0.1 \
    --fast \
    > "$log" 2>&1 &
disown
NEW_PID=$!
echo "respawned worker-$N (layers $start:$end, port $port, pid=$NEW_PID, log=$log)"
exit 0
