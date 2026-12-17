#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Launch the coordinator with MYCELIUM_DEMO=1 + 0.0.0.0 bind for the
# tailnet-accessible dashboard. Designed for tmux invocation so it
# survives ssh disconnects.

set -u
cd "$(dirname "$0")/.."
exec env MYCELIUM_DEMO=1 \
    /opt/rigrun-vllm/bin/python3 \
    node/python/bin/coordinator_serve.py \
    --model-path /opt/models/vllm-gemma4 \
    --port 8094 \
    --host 0.0.0.0 \
    --dtype bfloat16 \
    --device cuda:0 \
    --log-level info \
    --worker http://127.0.0.1:7001 \
    --worker http://127.0.0.1:7002 \
    --worker http://127.0.0.1:7003 \
    --worker http://127.0.0.1:7004 \
    --worker http://127.0.0.1:7005 \
    --worker http://127.0.0.1:7006 \
    --fallback-model /opt/models/vllm-granite41-fp8 \
    --fallback-label "Granite-4.1" \
    --fallback-param-size "8B" \
    --mesh-label "Gemma-4-26B" \
    --mesh-param-size "26B" \
    --mesh-min-workers 4
