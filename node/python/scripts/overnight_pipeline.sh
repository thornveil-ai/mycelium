#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

set -euo pipefail

# === Overnight Training Pipeline ===
# Scores conversations, generates preference pairs, trains DPO,
# and restarts services with the new adapter.

SCRIPTS_DIR="/opt/rigrun/scripts"
TRAINING_DIR="$HOME/.rigrun/training"
LOG_DIR="$TRAINING_DIR/logs"
CHECKPOINT_DIR="$TRAINING_DIR/checkpoints"
VENV_PYTHON="/opt/rigrun-venv/bin/python3"

mkdir -p "$LOG_DIR"
LOGFILE="$LOG_DIR/pipeline-$(date +%Y%m%d-%H%M%S).log"

exec > >(tee -a "$LOGFILE") 2>&1

echo "========================================"
echo "OVERNIGHT PIPELINE START: $(date)"
echo "========================================"

# Trap to ensure services restart on any failure
SERVICES_STOPPED=false
cleanup() {
    if $SERVICES_STOPPED; then
        echo ""
        echo "[CLEANUP] Restarting services after failure..."
        sudo systemctl start sglang-server
        sudo systemctl start llama-embed
        sudo systemctl start llama-rerank
        sudo systemctl start llama-classify
        sudo systemctl start llama-vision
        sudo systemctl start rigrun
        sudo systemctl start claude-proxy 2>/dev/null || true
        sleep 10
        echo "[CLEANUP] Services restarted."
        bash "$SCRIPTS_DIR/check_health.sh" || true
    fi
}
trap cleanup EXIT

# === Phase A: Scoring (inference still running) ===

echo ""
echo "[1/7] Scoring conversations with reward model (CPU)..."
$VENV_PYTHON "$SCRIPTS_DIR/score_conversations.py"

echo ""
echo "[2/7] Generating Best-of-N completions..."
$VENV_PYTHON "$SCRIPTS_DIR/best_of_n.py"

echo ""
echo "[3/8] Running meta-improver (Hyperagents + symbolic mutation)..."
$VENV_PYTHON "$SCRIPTS_DIR/meta_improver.py" || true

# Merge adversarial pairs into training data if generated
ADVERSARIAL_FILE="$HOME/.rigrun/training/adversarial-pairs.jsonl"
if [ -f "$ADVERSARIAL_FILE" ]; then
    ADVERSARIAL_COUNT=$(wc -l < "$ADVERSARIAL_FILE")
    if [ "$ADVERSARIAL_COUNT" -gt 0 ]; then
        echo "  Merging $ADVERSARIAL_COUNT adversarial pairs into training data"
        mkdir -p "$HOME/.rigrun/training/pairs"
        cat "$ADVERSARIAL_FILE" >> "$HOME/.rigrun/training/pairs/pairs-adversarial.jsonl"
    fi
fi

echo ""
echo "[4/8] Building DPO dataset..."
PAIR_COUNT=$($VENV_PYTHON "$SCRIPTS_DIR/build_dpo_dataset.py" 2>&1 | grep -oP '\d+(?= total preference pairs)' || echo "0")

echo "Dataset has $PAIR_COUNT preference pairs."

if [ "$PAIR_COUNT" -lt 10 ]; then
    echo ""
    echo "Not enough data to train (need >= 10 pairs, have $PAIR_COUNT)."
    echo "Accumulate more conversation data and re-run."
    echo "========================================"
    echo "PIPELINE END (skipped training): $(date)"
    echo "========================================"
    exit 0
fi

# === Phase B: Training (services stopped) ===

echo ""
echo "[5/8] Stopping inference services for training..."
sudo systemctl stop claude-proxy 2>/dev/null || true
sudo systemctl stop rigrun
sudo systemctl stop sglang-server
sudo systemctl stop llama-embed
sudo systemctl stop llama-rerank
sudo systemctl stop llama-classify
sudo systemctl stop llama-vision
SERVICES_STOPPED=true

sleep 5
echo "GPU memory after stopping services:"
nvidia-smi --query-gpu=memory.used,memory.free,memory.total --format=csv

echo ""
echo ""
echo "[6/8] Running training..."
# Cycle through training methods: DPO -> SimPO -> GRPO -> Iterative DPO-VP
# Use day-of-week to rotate (4 methods)
DOW=$(date +%u)  # 1=Monday ... 7=Sunday
case $((DOW % 4)) in
    1) TRAIN_METHOD="dpo"            ; TRAIN_SCRIPT="train_dpo.py" ;;
    2) TRAIN_METHOD="simpo"          ; TRAIN_SCRIPT="train_simpo.py" ;;
    3) TRAIN_METHOD="grpo"           ; TRAIN_SCRIPT="train_grpo.py" ;;
    0) TRAIN_METHOD="iterative-dpo"  ; TRAIN_SCRIPT="train_iterative_dpo.py" ;;
esac
echo "Training method: $TRAIN_METHOD (day $DOW)"
$VENV_PYTHON "$SCRIPTS_DIR/$TRAIN_SCRIPT"

# Find the latest adapter (from any training method)
LATEST_ADAPTER=$(ls -td "$CHECKPOINT_DIR"/{dpo,simpo,grpo,iterative-dpo}-*/final-adapter "$CHECKPOINT_DIR"/iterative-dpo-*/round-*/final-adapter 2>/dev/null | head -1)
if [ -n "$LATEST_ADAPTER" ] && [ -d "$LATEST_ADAPTER" ]; then
    echo ""
    echo "[7/8] New adapter found: $LATEST_ADAPTER"

    # SGLang supports LoRA via --lora-paths with safetensors format
    if [ -f "$LATEST_ADAPTER/adapter_model.safetensors" ]; then
        echo "Updating sglang-server.service with LoRA adapter..."
        CURRENT_EXEC=$(grep 'ExecStart=' /etc/systemd/system/sglang-server.service)
        if echo "$CURRENT_EXEC" | grep -q -- '--lora-paths'; then
            sudo sed -i "s|--lora-paths [^ ]*|--lora-paths trained=$LATEST_ADAPTER|" /etc/systemd/system/sglang-server.service
        else
            sudo sed -i "s|--attention-backend triton|--attention-backend triton --lora-paths trained=$LATEST_ADAPTER|" /etc/systemd/system/sglang-server.service
        fi
        sudo systemctl daemon-reload
        echo "sglang-server.service updated with LoRA adapter."
    else
        echo "No safetensors adapter found. Skipping LoRA loading."
    fi
else
    echo ""
    echo "[6/7] No adapter produced. Starting services without changes."
fi

echo ""
echo "[8/8] Restarting inference services..."
sudo systemctl start sglang-server
sudo systemctl start llama-embed
sudo systemctl start llama-rerank
sudo systemctl start llama-classify
sudo systemctl start llama-vision

# Wait for sglang-server to load the model
echo "Waiting for sglang-server to load model..."
for i in $(seq 1 60); do
    if curl -sf http://localhost:8080/health > /dev/null 2>&1; then
        echo "sglang-server ready after ~$((i*5))s"
        break
    fi
    sleep 5
done

# Fix 16: Fail fast if model never became healthy
if ! curl -sf http://localhost:8080/health > /dev/null 2>&1; then
    echo "FATAL: Model failed to load after 5 minutes"
    exit 1
fi

sudo systemctl start rigrun
sudo systemctl start claude-proxy 2>/dev/null || true
SERVICES_STOPPED=false

sleep 5
echo ""
echo "Post-restart health check:"
bash "$SCRIPTS_DIR/check_health.sh"

echo ""
echo "========================================"
echo ""
echo "[REPORT] Generating anomaly report..."
$VENV_PYTHON "$SCRIPTS_DIR/generate_anomaly_report.py" || true
# Rotate logs older than 30 days
find /opt/rigrun/logs/ -name "*.jsonl" -mtime +30 -delete 2>/dev/null || true
find "$TRAINING_DIR"/logs/ -name "*.log" -mtime +30 -delete 2>/dev/null || true
echo "PIPELINE END: $(date)"
if [ -n "$LATEST_ADAPTER" ] && [ -d "$LATEST_ADAPTER" ]; then
    echo "NEW ADAPTER LOADED: $LATEST_ADAPTER"
fi
echo "========================================"
