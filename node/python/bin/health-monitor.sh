#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# RigRun Health Monitor — checks all services and alerts on failure
# Run via cron: */5 * * * * /opt/rigrun/bin/health-monitor.sh >> /var/log/rigrun/health.log 2>&1

set -euo pipefail

TIMESTAMP=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
ALERT_FILE="/tmp/rigrun-health-alert"
SERVICES=(rigrun sglang-server llama-embed llama-rerank llama-classify llama-vision)
ENDPOINTS=(
    "http://localhost:8787/health"
    "http://localhost:8080/health"
    "http://localhost:8081/health"
    "http://localhost:8082/health"
    "http://localhost:8083/health"
    "http://localhost:8084/health"
)

FAILED=0
STATUS_MSG=""

# Check systemd services
for svc in "${SERVICES[@]}"; do
    if ! systemctl is-active --quiet "$svc" 2>/dev/null; then
        STATUS_MSG="${STATUS_MSG}FAIL: ${svc} is NOT active\n"
        FAILED=$((FAILED + 1))

        # Try auto-restart
        echo "[${TIMESTAMP}] WARNING: ${svc} is down, attempting restart..."
        sudo systemctl restart "$svc" 2>/dev/null || true
        sleep 2
        if systemctl is-active --quiet "$svc" 2>/dev/null; then
            echo "[${TIMESTAMP}] RECOVERED: ${svc} restarted successfully"
        else
            echo "[${TIMESTAMP}] CRITICAL: ${svc} failed to restart"
        fi
    fi
done

# Check HTTP endpoints
for endpoint in "${ENDPOINTS[@]}"; do
    if ! curl -sf --max-time 5 "$endpoint" > /dev/null 2>&1; then
        STATUS_MSG="${STATUS_MSG}FAIL: ${endpoint} unreachable\n"
        FAILED=$((FAILED + 1))
    fi
done

# Check GPU
GPU_MEM=$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits 2>/dev/null || echo "0")
GPU_TOTAL=$(nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits 2>/dev/null || echo "1")
GPU_UTIL=$((GPU_MEM * 100 / GPU_TOTAL))

# Check disk space
DISK_USED=$(df / --output=pcent | tail -1 | tr -d '% ')

# Log status
if [ $FAILED -eq 0 ]; then
    echo "[${TIMESTAMP}] OK | services=${#SERVICES[@]} gpu_mem=${GPU_MEM}MiB/${GPU_TOTAL}MiB (${GPU_UTIL}%) disk=${DISK_USED}%"
    # Clear alert state
    rm -f "$ALERT_FILE"
else
    echo "[${TIMESTAMP}] ALERT | failures=${FAILED} gpu_mem=${GPU_MEM}MiB disk=${DISK_USED}%"
    echo -e "$STATUS_MSG"

    # Rate-limit alerts (max 1 per hour)
    if [ ! -f "$ALERT_FILE" ] || [ $(($(date +%s) - $(stat -c %Y "$ALERT_FILE" 2>/dev/null || echo 0))) -gt 3600 ]; then
        touch "$ALERT_FILE"
        # Could add webhook notification here:
        # curl -X POST "$DISCORD_WEBHOOK_URL" -H "Content-Type: application/json" \
        #   -d "{\"content\": \"RigRun Health Alert: ${FAILED} service(s) down\"}"
    fi
fi
