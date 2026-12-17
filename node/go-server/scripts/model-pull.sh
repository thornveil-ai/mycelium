#!/bin/bash
# model-pull.sh — Pull default model after Docker Compose deployment
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

set -euo pipefail

OLLAMA_HOST="${OLLAMA_HOST:-http://localhost:11434}"
MODEL="${1:-qwen3:4b}"

echo "=== RigRun Model Pull ==="
echo "Ollama host: $OLLAMA_HOST"
echo "Model: $MODEL"
echo ""

# Wait for Ollama to be ready
echo "Waiting for Ollama..."
for i in $(seq 1 30); do
    if curl -sf "$OLLAMA_HOST/api/tags" > /dev/null 2>&1; then
        echo "Ollama is ready."
        break
    fi
    if [ "$i" -eq 30 ]; then
        echo "ERROR: Ollama not responding after 30 seconds."
        exit 1
    fi
    sleep 1
done

# Check if model already exists
if curl -sf "$OLLAMA_HOST/api/tags" | grep -q "\"$MODEL\""; then
    echo "Model $MODEL already pulled. Skipping."
    exit 0
fi

# Pull the model
echo "Pulling model ${MODEL}..."
ollama pull "$MODEL"
echo "Model ${MODEL} pulled successfully."
