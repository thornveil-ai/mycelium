#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# mycelium-mesh-setup: one-shot interactive setup for the AI mesh.
#
# Run by:
#   - The mycelium-setup wizard's "Set up tactical AI" step
#   - Or standalone, by an operator who already has the binaries:
#       sudo /opt/mycelium/scripts/mycelium-mesh-setup.sh
#
# What it does (no operator typing beyond y/n/path prompts):
#   1. Detects available NVIDIA GPU(s) + total VRAM
#   2. Probes for a Gemma-4 MoE checkpoint at known paths
#   3. Computes a sensible shard layout (1 worker per ~16 GB GPU slice)
#   4. Writes ~/.mycelium/mesh.yaml with role=both + the shards
#   5. (If asked) drops a small fallback model path into the config
#   6. (If sudo) enables the systemd service so the mesh auto-starts
#      at boot
#
# Re-runnable: existing mesh.yaml is backed up to mesh.yaml.bak before
# overwrite. If the user passes --keep-config, only the systemd step
# runs (useful when an operator hand-edits the YAML).

set -u
set -o pipefail

YES=0
KEEP_CONFIG=0
NONINTERACTIVE=0
SUGGESTED_MODEL=""
FALLBACK_MODEL=""

while [[ $# -gt 0 ]]; do
    case "$1" in
        -y|--yes) YES=1 ;;
        --keep-config) KEEP_CONFIG=1 ;;
        --noninteractive) NONINTERACTIVE=1; YES=1 ;;
        --model) SUGGESTED_MODEL="$2"; shift ;;
        --fallback-model) FALLBACK_MODEL="$2"; shift ;;
        -h|--help)
            sed -n '1,30p' "$0"
            exit 0 ;;
        *) echo "unknown arg: $1" >&2; exit 2 ;;
    esac
    shift
done

prompt() {
    local q="$1" default="${2:-}"
    if [[ "$NONINTERACTIVE" == "1" ]]; then
        echo "$default"
        return
    fi
    if [[ -n "$default" ]]; then
        read -p "$q [$default]: " ans
        echo "${ans:-$default}"
    else
        read -p "$q: " ans
        echo "$ans"
    fi
}

confirm() {
    local q="$1"
    if [[ "$YES" == "1" ]]; then return 0; fi
    read -p "$q [Y/n]: " ans
    case "${ans:-Y}" in
        [Yy]*) return 0 ;;
        *) return 1 ;;
    esac
}

# ---------------------------------------------------------------------
# Step 1: hardware detection
# ---------------------------------------------------------------------
echo "[setup] === detecting hardware ==="
if ! command -v nvidia-smi >/dev/null 2>&1; then
    echo "[setup] nvidia-smi not found. Mycelium AI requires an NVIDIA GPU."
    echo "[setup] CPU-only inference is not supported in this build."
    exit 3
fi

GPU_LINE="$(nvidia-smi --query-gpu=name,memory.total \
    --format=csv,noheader,nounits | head -1)"
GPU_NAME="${GPU_LINE%,*}"
GPU_MEM_MIB="${GPU_LINE##*, }"
GPU_MEM_MIB="${GPU_MEM_MIB// /}"
GPU_MEM_GB=$(( GPU_MEM_MIB / 1024 ))
echo "[setup] GPU:  $GPU_NAME ($GPU_MEM_GB GB total)"

# Per-process worker budget: aim for ~16 GB; min 4 GB; leave 8 GB headroom.
WORKER_BUDGET_GB=16
USABLE_GB=$(( GPU_MEM_GB - 8 ))
if (( USABLE_GB < 4 )); then
    echo "[setup] only ${USABLE_GB} GB usable; need at least 4 GB for one worker"
    exit 3
fi
NUM_WORKERS=$(( USABLE_GB / WORKER_BUDGET_GB ))
if (( NUM_WORKERS < 1 )); then NUM_WORKERS=1; fi
if (( NUM_WORKERS > 8 )); then NUM_WORKERS=8; fi   # cap; more = diminishing returns
echo "[setup] suggested workers on this device: $NUM_WORKERS"

# ---------------------------------------------------------------------
# Step 2: model path
# ---------------------------------------------------------------------
echo ""
echo "[setup] === Gemma-4 model checkpoint ==="
DEFAULT_MODEL_PATHS=(
    "/opt/models/vllm-gemma4"
    "/opt/models/gemma-4-26B-A4B"
    "/opt/models/gemma-4-26B-A4B-it"
    "$HOME/.mycelium/models/gemma-4-26B-A4B"
)
MODEL_PATH=""
if [[ -n "$SUGGESTED_MODEL" ]]; then
    MODEL_PATH="$SUGGESTED_MODEL"
else
    for p in "${DEFAULT_MODEL_PATHS[@]}"; do
        if [[ -f "$p/config.json" ]]; then
            MODEL_PATH="$p"
            break
        fi
    done
fi
if [[ -z "$MODEL_PATH" || ! -f "$MODEL_PATH/config.json" ]]; then
    echo "[setup] No Gemma-4 checkpoint auto-detected."
    echo "[setup] Searched: ${DEFAULT_MODEL_PATHS[*]}"
    if [[ "$NONINTERACTIVE" == "1" ]]; then
        echo "[setup] ERROR: no model and --noninteractive; pass --model PATH" >&2
        exit 4
    fi
    MODEL_PATH=$(prompt "Path to Gemma-4 checkpoint dir")
    if [[ ! -f "$MODEL_PATH/config.json" ]]; then
        echo "[setup] ERROR: $MODEL_PATH/config.json missing" >&2
        exit 4
    fi
fi
echo "[setup] using model: $MODEL_PATH"

# Read num_hidden_layers so the shard math works for any Gemma-4 variant.
PYTHON_BIN="${PYTHON_BIN:-/opt/rigrun-vllm/bin/python3}"
if ! command -v "$PYTHON_BIN" >/dev/null 2>&1; then
    PYTHON_BIN="python3"
fi
NUM_LAYERS=$("$PYTHON_BIN" - <<PY
import json
with open("$MODEL_PATH/config.json") as f: cfg = json.load(f)
n = cfg.get("num_hidden_layers") or cfg.get("text_config", {}).get("num_hidden_layers")
print(n if n else 30)
PY
)
echo "[setup] model has $NUM_LAYERS layers; will spread across $NUM_WORKERS workers"

# ---------------------------------------------------------------------
# Step 3: optional fallback model (small LLM for solo operator)
# ---------------------------------------------------------------------
if [[ -z "$FALLBACK_MODEL" ]]; then
    if confirm "Add a fallback model for solo-operator mode (no teammates)?"; then
        FALLBACK_MODEL=$(prompt "Path to fallback model (e.g. Gemma-3-1B-it)" "")
        if [[ -n "$FALLBACK_MODEL" && ! -f "$FALLBACK_MODEL/config.json" ]]; then
            echo "[setup] WARN: $FALLBACK_MODEL/config.json not found; skipping fallback"
            FALLBACK_MODEL=""
        fi
    fi
fi

# ---------------------------------------------------------------------
# Step 4: write mesh.yaml
# ---------------------------------------------------------------------
CONFIG_DIR="${HOME}/.mycelium"
CONFIG_PATH="${CONFIG_DIR}/mesh.yaml"
mkdir -p "$CONFIG_DIR"

if [[ -f "$CONFIG_PATH" && "$KEEP_CONFIG" != "1" ]]; then
    cp "$CONFIG_PATH" "${CONFIG_PATH}.bak"
    echo "[setup] backed up existing config to ${CONFIG_PATH}.bak"
fi

if [[ "$KEEP_CONFIG" != "1" ]]; then
    # Compute shards: spread NUM_LAYERS evenly across NUM_WORKERS.
    BASE=$(( NUM_LAYERS / NUM_WORKERS ))
    EXTRA=$(( NUM_LAYERS % NUM_WORKERS ))
    SHARDS_YAML=""
    cursor=0
    for (( i=0; i<NUM_WORKERS; i++ )); do
        span=$BASE
        if (( i < EXTRA )); then span=$(( span + 1 )); fi
        end=$(( cursor + span ))
        SHARDS_YAML+=$'\n'"    - {layer_start: $cursor, layer_end: $end}"
        cursor=$end
    done

    VRAM_FRACTION=$(awk -v n="$NUM_WORKERS" 'BEGIN{printf "%.4f", (1.0/n)-0.005}')

    NODE_ID="$(hostname -s)-mycelium"

    FALLBACK_BLOCK=$'\nfallback:\n  enabled: true\n  mode: dense_only'
    if [[ -n "$FALLBACK_MODEL" ]]; then
        FALLBACK_BLOCK=$'\nfallback:\n  enabled: true\n  mode: local_small_model\n  local_model_path: '"$FALLBACK_MODEL"
    fi

    cat > "$CONFIG_PATH" <<EOF
# Generated by mycelium-mesh-setup. Edit by hand or re-run setup.
role: both
model_path: ${MODEL_PATH}
node_id: ${NODE_ID}
coordinator:
  port: 8094
  bind: 0.0.0.0
  served_names: [gemma-4-26b-mesh, mycelium-mesh]
  log_level: warning
worker:
  base_port: 7001
  device: cuda:0
  vram_fraction: ${VRAM_FRACTION}
  log_level: warning
  shards:${SHARDS_YAML}
peers: []${FALLBACK_BLOCK}
EOF
    echo "[setup] wrote $CONFIG_PATH"
fi

# ---------------------------------------------------------------------
# Step 5: enable systemd service (if running as root)
# ---------------------------------------------------------------------
if [[ $EUID -eq 0 ]]; then
    UNIT_SRC="$(dirname "$0")/systemd/mycelium-mesh-coordinator.service"
    UNIT_DST="/etc/systemd/system/mycelium-mesh-coordinator.service"
    if [[ -f "$UNIT_SRC" ]]; then
        cp "$UNIT_SRC" "$UNIT_DST"
        chmod 644 "$UNIT_DST"
        systemctl daemon-reload
        if confirm "Enable mycelium-mesh-coordinator to auto-start at boot?"; then
            systemctl enable mycelium-mesh-coordinator.service
            echo "[setup] enabled. To start now: sudo systemctl start mycelium-mesh-coordinator"
        fi
    fi
else
    echo ""
    echo "[setup] (skipping systemd install -- not running as root)"
    echo "[setup]  to install the auto-start service later, run:"
    echo "[setup]    sudo $0 --keep-config"
fi

# ---------------------------------------------------------------------
# Done
# ---------------------------------------------------------------------
echo ""
echo "[setup] === done ==="
echo "[setup]"
echo "[setup] Start the mesh now (interactive):"
echo "[setup]   mycelium-ai start"
echo "[setup]"
echo "[setup] Open the chat UI in a browser:"
echo "[setup]   http://localhost:8094/"
echo "[setup]"
echo "[setup] Status from CLI (for scripting / tray):"
echo "[setup]   mycelium-ai status"
