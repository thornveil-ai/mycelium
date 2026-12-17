#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# overnight-scheduler.sh — RigRun GPU Overnight Scheduler
# Runs background GPU tasks when the system is idle (no active user queries).
# Cron: 0 1 * * * /opt/rigrun/bin/overnight-scheduler.sh
#
# Priority queue:
#   1. Magpie synthetic data generation (~100 examples/night, appends to dataset)
#   2. Evaluation sweep (test prompts against current model)
#   3. Skywork Reward batch scoring (score unscored conversations)
#
# Safety: All tasks use the RUNNING inference server (no mode switch needed).
# Yields if slot utilization > 0 (user is actively chatting).

set -euo pipefail

LOG_DIR="/var/log/rigrun"
LOG_FILE="${LOG_DIR}/overnight-$(date +%Y%m%d).log"
LOCK_FILE="/tmp/rigrun-overnight.lock"
DATA_DIR="${HOME}/.rigrun/training"
VENV="/opt/rigrun-venv/bin/activate"
API_URL="http://localhost:8080"
REWARD_URL="http://localhost:8085"

mkdir -p "$LOG_DIR" "$DATA_DIR"

log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"; }

# Prevent concurrent runs
if [ -f "$LOCK_FILE" ]; then
    PID=$(cat "$LOCK_FILE" 2>/dev/null || echo "")
    if [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
        log "Another overnight run is active (PID $PID). Exiting."
        exit 0
    fi
    log "Stale lock file found. Removing."
    rm -f "$LOCK_FILE"
fi
echo $$ > "$LOCK_FILE"
trap 'rm -f "$LOCK_FILE"' EXIT

# Check if inference server is healthy
check_server() {
    curl -sf --max-time 5 "${API_URL}/health" > /dev/null 2>&1
}

# Check if GPU is idle
# SGLang doesn't have /slots endpoint like llama.cpp.
# Use proxy /status endpoint if available, otherwise just check health.
is_idle() {
    # Try proxy status endpoint first (tracks active requests)
    local status
    status=$(curl -sf --max-time 5 "http://localhost:8090/status" 2>/dev/null || echo "")
    if [ -n "$status" ]; then
        local active
        active=$(echo "$status" | python3 -c "
import sys, json
try:
    d = json.load(sys.stdin)
    # Proxy tracks active_sessions
    print(d.get('active_sessions', 0))
except:
    print(0)
" 2>/dev/null || echo "0")
        [ "${active:-0}" -eq 0 ]
        return $?
    fi

    # Fallback: if server is healthy, assume idle at 1 AM
    check_server
}

# Wait for idle, with timeout
wait_for_idle() {
    local max_wait=${1:-300}
    local waited=0
    while ! is_idle; do
        if [ "$waited" -ge "$max_wait" ]; then
            log "Timed out waiting for idle after ${max_wait}s"
            return 1
        fi
        sleep 10
        waited=$((waited + 10))
    done
    return 0
}

# ─── Task 1: Magpie Synthetic Data Generation ───
run_magpie() {
    log "=== Task 1: Magpie synthetic data generation ==="

    if ! check_server; then
        log "SKIP: inference server not available"
        return 1
    fi

    local current_count
    current_count=$(wc -l < "$DATA_DIR/magpie_sft.jsonl" 2>/dev/null || echo "0")
    log "Current dataset size: ${current_count} examples"

    local target=$((current_count + 100))
    log "Generating up to ${target} total examples..."

    source "$VENV"
    timeout 7200 python /opt/rigrun/training/magpie_generate.py \
        --api-url "${API_URL}/v1/chat/completions" \
        --num-examples "$target" \
        --output "$DATA_DIR/magpie_sft.jsonl" \
        2>&1 | tee -a "$LOG_FILE" || true

    local new_count
    new_count=$(wc -l < "$DATA_DIR/magpie_sft.jsonl" 2>/dev/null || echo "0")
    log "Dataset now: ${new_count} examples (+$((new_count - current_count)))"
}

# ─── Task 2: Evaluation Sweep ───
run_eval() {
    log "=== Task 2: Evaluation sweep ==="

    if ! check_server; then
        log "SKIP: inference server not available"
        return 1
    fi

    local prompts_file=""
    for candidate in "/opt/rigrun/data/test-prompts.json" \
                     "/opt/rigrun/training/data/test-prompts.json"; do
        if [ -f "$candidate" ]; then
            prompts_file="$candidate"
            break
        fi
    done

    if [ -z "$prompts_file" ]; then
        log "SKIP: no test-prompts.json found"
        return 1
    fi

    local eval_dir="$DATA_DIR/evals"
    local eval_file="$eval_dir/eval-$(date +%Y%m%d).jsonl"
    mkdir -p "$eval_dir"

    log "Running eval with prompts from $prompts_file"

    source "$VENV"
    python3 /opt/rigrun/bin/overnight-eval.py \
        --prompts "$prompts_file" \
        --output "$eval_file" \
        --api-url "${API_URL}/v1/chat/completions" \
        --reward-url "$REWARD_URL" \
        2>&1 | tee -a "$LOG_FILE" || true

    log "Eval results saved to $eval_file"
}

# ─── Task 3: Batch Reward Scoring ───
run_reward_scoring() {
    log "=== Task 3: Batch reward scoring ==="

    if ! curl -sf --max-time 5 "${REWARD_URL}/health" > /dev/null 2>&1; then
        log "SKIP: reward service not available"
        return 1
    fi

    log "Scoring recent conversations..."

    source "$VENV"
    python3 /opt/rigrun/bin/overnight-reward-score.py \
        --reward-url "$REWARD_URL" \
        --output "$DATA_DIR/reward_scores.jsonl" \
        2>&1 | tee -a "$LOG_FILE" || true

    log "Reward scoring complete"
}

# ─── Main Execution ───
log "============================================"
log "OVERNIGHT SCHEDULER STARTED"
log "============================================"

if ! check_server; then
    log "ABORT: llama-server not healthy. Exiting."
    exit 1
fi

if ! wait_for_idle 600; then
    log "ABORT: server not idle after 10 min. Exiting."
    exit 1
fi

log "Server is idle. Starting overnight tasks..."

# Task 1: Magpie (largest task, ~2 hours)
if wait_for_idle 60; then
    run_magpie || log "Magpie generation had errors (non-fatal)"
fi

# Task 2: Eval sweep
if wait_for_idle 60; then
    run_eval || log "Eval sweep had errors (non-fatal)"
fi

# Task 3: Reward scoring
if wait_for_idle 60; then
    run_reward_scoring || log "Reward scoring had errors (non-fatal)"
fi

log "============================================"
log "OVERNIGHT SCHEDULER COMPLETE"
log "============================================"
