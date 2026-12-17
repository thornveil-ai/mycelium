#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

set -euo pipefail

echo '=== Switching SGLang to NVFP4 ==='

# Check download complete
SHARD_COUNT=$(ls /models/Qwen3.5-122B-A10B-NVFP4/*.safetensors 2>/dev/null | wc -l)
if [ "$SHARD_COUNT" -lt 2 ]; then
    echo "ERROR: Only $SHARD_COUNT model shards found. Download may not be complete."
    echo "Check: tail -f /var/log/rigrun/nvfp4-download.log"
    exit 1
fi
echo "Found $SHARD_COUNT model shards — download looks complete"

# Backup current service
BACKUP_TS=$(date +%Y%m%d_%H%M%S)
sudo cp /etc/systemd/system/sglang-server.service /opt/rigrun/config/backups/sglang-server.service.pre-nvfp4-$BACKUP_TS

# Deploy NVFP4 service
sudo cp /opt/rigrun/config/sglang-server-nvfp4.service /etc/systemd/system/sglang-server.service
sudo systemctl daemon-reload

echo 'Restarting SGLang with NVFP4...'
sudo systemctl restart sglang-server

# Wait for health (NVFP4 may take longer to load)
TIMEOUT=600
WAITED=0
while ! curl -sf http://localhost:8080/health > /dev/null 2>&1; do
    if [ $WAITED -ge $TIMEOUT ]; then
        echo "TIMEOUT after ${TIMEOUT}s. Rolling back..."
        sudo cp /opt/rigrun/config/backups/sglang-server.service.pre-nvfp4-$BACKUP_TS /etc/systemd/system/sglang-server.service
        sudo systemctl daemon-reload
        sudo systemctl restart sglang-server
        echo 'Rolled back. Waiting for original config...'
        for i in $(seq 1 60); do
            curl -sf http://localhost:8080/health > /dev/null 2>&1 && break
            sleep 5
        done
        echo 'Rollback complete.'
        exit 1
    fi
    sleep 5
    WAITED=$((WAITED + 5))
    echo "  Waiting for health... (${WAITED}/${TIMEOUT}s)"
done

echo ''
echo "=== NVFP4 is LIVE (healthy after ~${WAITED}s) ==="
echo ''

# Quick generation test
RESPONSE=$(curl -sf http://localhost:8080/v1/chat/completions -H 'Content-Type: application/json' -d '{model:default,messages:[{role:user,content:What is 2+2? One word.}],max_tokens:5}' | python3 -c 'import json,sys; print(json.load(sys.stdin)[choices][0][message][content])')
echo "Generation test: $RESPONSE"

# Full health check
bash /opt/rigrun/scripts/check_health.sh
