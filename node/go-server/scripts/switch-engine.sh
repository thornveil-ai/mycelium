#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# switch-engine.sh — Toggle between llama.cpp and SGLang engines.
#
# Both engines need ~80GB VRAM for the 122B model, so they cannot coexist.
# llama.cpp: multi-model (GGUF), embed/rerank/classify/vision all loaded
# SGLang: single-model (GPTQ-Int4), MTP speculative decoding for 2.75x speedup
#
# Usage:
#   ./switch-engine.sh sglang   # Switch to SGLang (MTP mode)
#   ./switch-engine.sh llamacpp # Switch to llama.cpp (multi-model mode)
#   ./switch-engine.sh status   # Show current engine

set -euo pipefail

LLAMACPP_SERVICES="llama-server llama-embed llama-rerank llama-classify llama-vision"
SGLANG_SERVICE="sglang-server"

log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*"; }

get_active_engine() {
    if systemctl is-active --quiet llama-server 2>/dev/null; then
        echo "llamacpp"
    elif systemctl is-active --quiet sglang-server 2>/dev/null; then
        echo "sglang"
    else
        echo "none"
    fi
}

wait_for_gpu_free() {
    log "Waiting for GPU to release VRAM..."
    for i in $(seq 1 30); do
        VRAM=$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits 2>/dev/null | head -1)
        if [ "${VRAM:-99999}" -lt 5000 ]; then
            log "GPU VRAM freed: ${VRAM} MiB"
            return 0
        fi
        sleep 2
    done
    VRAM=$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits 2>/dev/null | head -1)
    log "WARNING: GPU still using ${VRAM} MiB after 60s"
    return 1
}

switch_to_sglang() {
    local current
    current=$(get_active_engine)
    if [ "$current" = "sglang" ]; then
        log "SGLang is already active."
        return 0
    fi

    log "Switching to SGLang (MTP mode)..."

    # Stop llama.cpp services
    for svc in $LLAMACPP_SERVICES; do
        if systemctl is-active --quiet "$svc" 2>/dev/null; then
            sudo systemctl stop "$svc"
            log "  Stopped $svc"
        fi
    done

    wait_for_gpu_free || true

    # Start SGLang
    sudo systemctl start "$SGLANG_SERVICE"
    log "Started sglang-server"

    # Wait for model to load
    log "Waiting for SGLang to load model (may take 2-5 min)..."
    for i in $(seq 1 120); do
        sleep 5
        if curl -sf http://localhost:8090/health 2>/dev/null | grep -q "ok"; then
            log "SGLang ready after $((i*5))s"
            return 0
        fi
    done
    log "WARNING: SGLang did not become healthy in 600s"
    return 1
}

switch_to_llamacpp() {
    local current
    current=$(get_active_engine)
    if [ "$current" = "llamacpp" ]; then
        log "llama.cpp is already active."
        return 0
    fi

    log "Switching to llama.cpp (multi-model mode)..."

    # Stop SGLang
    if systemctl is-active --quiet "$SGLANG_SERVICE" 2>/dev/null; then
        sudo systemctl stop "$SGLANG_SERVICE"
        log "  Stopped sglang-server"
    fi

    wait_for_gpu_free || true

    # Start llama.cpp services
    for svc in $LLAMACPP_SERVICES; do
        sudo systemctl start "$svc"
        log "  Started $svc"
    done

    # Wait for main model to load
    log "Waiting for llama-server to load model..."
    for i in $(seq 1 120); do
        sleep 5
        if curl -sf http://localhost:8080/health 2>/dev/null | grep -q "ok"; then
            log "llama-server ready after $((i*5))s"
            return 0
        fi
    done
    log "WARNING: llama-server did not become healthy in 600s"
    return 1
}

show_status() {
    local engine
    engine=$(get_active_engine)
    VRAM=$(nvidia-smi --query-gpu=memory.used,memory.total --format=csv,noheader 2>/dev/null | head -1)
    echo "Active engine: $engine"
    echo "GPU VRAM: $VRAM"
    echo ""
    echo "llama.cpp services:"
    for svc in $LLAMACPP_SERVICES; do
        printf "  %-20s %s\n" "$svc" "$(systemctl is-active "$svc" 2>/dev/null || echo 'unknown')"
    done
    echo "SGLang:"
    printf "  %-20s %s\n" "$SGLANG_SERVICE" "$(systemctl is-active "$SGLANG_SERVICE" 2>/dev/null || echo 'unknown')"
}

case "${1:-status}" in
    sglang)     switch_to_sglang ;;
    llamacpp)   switch_to_llamacpp ;;
    status)     show_status ;;
    *)
        echo "Usage: $0 {sglang|llamacpp|status}"
        exit 1
        ;;
esac
