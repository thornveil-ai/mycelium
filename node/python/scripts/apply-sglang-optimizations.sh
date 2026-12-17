#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# apply-sglang-optimizations.sh
# Safely applies the optimized SGLang service configuration.
# Backs up current service, applies new config, restarts, and rolls back on failure.

set -euo pipefail

LIVE_SERVICE="/etc/systemd/system/sglang-server.service"
OPTIMIZED="/opt/rigrun/config/sglang-server-optimized.service"
BACKUP_DIR="/opt/rigrun/config/backups"
HEALTH_URL="http://localhost:8080/health"
MAX_WAIT=300    # seconds to wait for health check
POLL_INTERVAL=5 # seconds between health polls

log() { echo "[$(date +%H:%M:%S)] $*"; }

# --- Pre-flight checks ---
if [[ ! -f "$OPTIMIZED" ]]; then
    log "ERROR: Optimized service file not found: $OPTIMIZED"
    exit 1
fi

if [[ $EUID -ne 0 ]]; then
    log "ERROR: This script must be run as root (sudo)."
    exit 1
fi

# --- Backup ---
mkdir -p "$BACKUP_DIR"
TIMESTAMP=$(date +%Y%m%d_%H%M%S)
BACKUP_FILE="$BACKUP_DIR/sglang-server.service.$TIMESTAMP"
cp "$LIVE_SERVICE" "$BACKUP_FILE"
log "Backed up current service to $BACKUP_FILE"

# --- Apply ---
cp "$OPTIMIZED" "$LIVE_SERVICE"
log "Copied optimized service to $LIVE_SERVICE"

systemctl daemon-reload
log "Systemd daemon reloaded"

systemctl restart sglang-server
log "sglang-server restarting..."

# --- Health check with timeout ---
ELAPSED=0
while (( ELAPSED < MAX_WAIT )); do
    sleep "$POLL_INTERVAL"
    ELAPSED=$(( ELAPSED + POLL_INTERVAL ))

    if curl -sf "$HEALTH_URL" > /dev/null 2>&1; then
        log "Health check passed after ${ELAPSED}s"
        log "Optimization applied successfully."
        exit 0
    fi

    log "Waiting for health... (${ELAPSED}/${MAX_WAIT}s)"
done

# --- Rollback on failure ---
log "ERROR: Health check failed after ${MAX_WAIT}s. Rolling back..."
cp "$BACKUP_FILE" "$LIVE_SERVICE"
systemctl daemon-reload
systemctl restart sglang-server
log "Rolled back to previous service file: $BACKUP_FILE"

# Wait for rollback health
ELAPSED=0
while (( ELAPSED < MAX_WAIT )); do
    sleep "$POLL_INTERVAL"
    ELAPSED=$(( ELAPSED + POLL_INTERVAL ))
    if curl -sf "$HEALTH_URL" > /dev/null 2>&1; then
        log "Rollback health check passed after ${ELAPSED}s"
        exit 1
    fi
done

log "CRITICAL: Rollback also failed. Manual intervention required."
log "Backup at: $BACKUP_FILE"
exit 2
