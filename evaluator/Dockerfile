# Mycelium evaluator shim — ZERO-GPU, ZERO-MODEL demo of the operator UI + dashboard.
#
# This image is NOT the production coordinator. It serves a brand-coherent
# replica of the operator chat + ops dashboard with synthetic-but-interactive
# worker state, so evaluators can experience the UX in 5 minutes on any laptop.
#
# For the real distributed-inference stack (GPU + Gemma-4-26B FP8), see
# docs/INSTALL.md and the production launch scripts.
#
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

FROM python:3.12-slim

ENV PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

RUN pip install --no-cache-dir \
        "fastapi>=0.115" \
        "uvicorn[standard]>=0.32" \
        "httpx>=0.27"

WORKDIR /opt/mycelium-evaluator

COPY shim_serve.py /opt/mycelium-evaluator/shim_serve.py

EXPOSE 8094

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD python -c "import urllib.request; urllib.request.urlopen('http://localhost:8094/healthz', timeout=2)" || exit 1

CMD ["uvicorn", "shim_serve:app", "--host", "0.0.0.0", "--port", "8094", "--log-level", "info"]
