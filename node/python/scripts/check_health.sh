#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Health check for all active RigRun services.

SERVICES=(
    "sglang-server:8080"
    "llama-embed:8081"
    "llama-rerank:8082"
    "llama-classify:8083"
    "llama-vision:8084"
    "llama-reward:8085"
    "rigrun:8787"
    "claude-proxy:8090"
)

ALL_OK=true
for svc in "${SERVICES[@]}"; do
    name="${svc%%:*}"
    port="${svc##*:}"
    if curl -sf "http://localhost:$port/health" > /dev/null 2>&1; then
        printf "  %-16s :%-5s OK\n" "$name" "$port"
    else
        printf "  %-16s :%-5s DOWN\n" "$name" "$port"
        ALL_OK=false
    fi
done

if $ALL_OK; then
    echo "All services healthy."
else
    echo "WARNING: Some services are down!"
    exit 1
fi
