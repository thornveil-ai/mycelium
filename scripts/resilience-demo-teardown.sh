#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Day 27 — teardown helper for the resilience demo
#
# Kills every expert_worker.py and coordinator_serve.py process the
# bringup script left behind. Verifies the GPU is reclaimed so the
# operator can immediately bring vllm-gemma4 (production) back up.
#
# Safe to run multiple times. Skips any pgrep that finds no match.

set -u

echo "[day27-teardown] killing coordinator_serve.py"
pkill -9 -f "coordinator_serve.py" || true
sleep 1

echo "[day27-teardown] killing expert_worker.py"
pkill -9 -f "expert_worker.py" || true
sleep 2

# Verify nothing is left.
LEFT=$(pgrep -af "coordinator_serve.py|expert_worker.py" || true)
if [[ -n "$LEFT" ]]; then
    echo "[day27-teardown] WARN: residual processes still running:" >&2
    echo "$LEFT" >&2
    sleep 3
    pkill -9 -f "expert_worker.py" || true
    pkill -9 -f "coordinator_serve.py" || true
fi

# GPU reclaim check.
if command -v nvidia-smi >/dev/null 2>&1; then
    echo ""
    echo "[day27-teardown] GPU state after teardown:"
    nvidia-smi --query-gpu=memory.used,memory.free --format=csv,nounits | head -2
fi

echo ""
echo "[day27-teardown] done. Production may now be restarted:"
echo "[day27-teardown]   sudo systemctl start vllm-gemma4"
exit 0
