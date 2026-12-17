# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Fast expert worker server: FastAPI + uvicorn + binary batch protocol.

Drop-in replacement for the stdlib BaseHTTPRequestHandler-based
expert_server.py. Same endpoints (/expert/health, /expert/inventory,
/expert/stats, /expert/compute) plus a new high-throughput batched
endpoint:

    POST /expert/compute_batch
    Content-Type: application/octet-stream

    Binary wire format. The coordinator groups all (token, expert)
    dispatches that target THIS worker for a given layer into one
    call, eliminating the JSON / base64 / per-call HTTP overhead that
    dominates loopback latency.

Layout:
    Request body:
        u32  layer_id
        u32  hidden_dim
        u32  num_expert_calls
        for each expert call:
            u32  expert_id
            u32  token_count
            f16[token_count * hidden_dim]  hidden_states

    Response body (status 200):
        u32  num_expert_calls (echo)
        for each expert call:
            u32  expert_id (echo, same order as request)
            u32  token_count (echo)
            f16[token_count * hidden_dim]  expert_output

    Response body (status 5xx): UTF-8 error message.

Why not JSON: per-call JSON parse + base64 encode/decode adds ~5-10 ms
on top of the actual matmul. With per-worker batching we already cut
HTTP call count ~10x; binary cuts the remaining per-call cost by
another ~3x. Combined with FastAPI's async I/O, total per-call latency
drops from ~50-75 ms to ~5-15 ms on loopback.

Why not gRPC / shared memory: gRPC adds proto codegen + dependency
weight; shared memory only helps loopback. HTTP+binary keeps the demo
deployable to real Toughbook LANs without protocol changes.
"""
from __future__ import annotations

import asyncio
import io
import struct
import threading
import time
from contextlib import asynccontextmanager
from typing import Optional

import torch
import uvicorn
from fastapi import FastAPI, Request, Response
from fastapi.responses import JSONResponse, PlainTextResponse


# Re-use the ExpertStore from the legacy server.
from expert_server import ExpertStore  # noqa: E402


# --------------------------------------------------------------------
# Per-process global pinned by worker_main on startup.
# --------------------------------------------------------------------

_STORE: Optional[ExpertStore] = None
_NODE_ID: str = "unknown"
_TORCH_DTYPE_BY_NAME = {
    "float16": torch.float16,
    "bfloat16": torch.bfloat16,
    "float32": torch.float32,
}


def configure(store: ExpertStore, node_id: str):
    """Bind the running worker's ExpertStore + node_id to this module."""
    global _STORE, _NODE_ID
    _STORE = store
    _NODE_ID = node_id


# --------------------------------------------------------------------
# FastAPI app
# --------------------------------------------------------------------

app = FastAPI(default_response_class=JSONResponse)


@app.get("/expert/health")
async def health():
    if _STORE is None:
        return JSONResponse({"status": "unconfigured"}, status_code=503)
    return {
        "status": "ok",
        "node_id": _NODE_ID,
        "experts_hosted": len(_STORE.experts),
    }


@app.get("/expert/inventory")
async def inventory():
    if _STORE is None:
        return JSONResponse({"status": "unconfigured"}, status_code=503)
    return {
        "node_id": _NODE_ID,
        "experts": _STORE.get_inventory(),
        "expert_count": len(_STORE.experts),
        "load": round(_STORE.load, 3),
    }


@app.get("/expert/stats")
async def stats():
    if _STORE is None:
        return JSONResponse({"status": "unconfigured"}, status_code=503)
    s = _STORE
    top = sorted(s.activation_counts.items(), key=lambda x: x[1], reverse=True)[:10]
    return {
        "node_id": _NODE_ID,
        "total_requests": s.total_requests,
        "total_compute_ms": round(s.total_compute_ms, 1),
        "avg_compute_ms": round(s.total_compute_ms / max(1, s.total_requests), 3),
        "experts_hosted": len(s.experts),
        "top_experts": [
            {"layer": k[0], "expert": k[1], "activations": v} for k, v in top
        ],
    }


@app.post("/expert/compute")
async def compute_legacy(req: Request):
    """Legacy JSON+base64 endpoint, kept for backward compat with the
    Day 24-26 coordinator + smoke tests."""
    if _STORE is None:
        return JSONResponse({"error": "unconfigured"}, status_code=503)
    import base64
    import json
    body = await req.body()
    try:
        payload = json.loads(body)
    except Exception as e:
        return PlainTextResponse(f"bad json: {e}", status_code=400)
    layer_id = int(payload["layer_id"])
    expert_id = int(payload["expert_id"])
    dtype_name = payload.get("dtype", "float16")
    dtype = _TORCH_DTYPE_BY_NAME.get(dtype_name, torch.float16)

    # Two wire formats supported by the legacy endpoint:
    #   "hidden_state"  -> single token, shape [hidden]
    #   "hidden_states" -> batch, shape [N, hidden] with batch_size key
    if "hidden_states" in payload:
        batch_size = int(payload["batch_size"])
        h_bytes = base64.b64decode(payload["hidden_states"])
        h = torch.frombuffer(bytearray(h_bytes), dtype=dtype).reshape(batch_size, -1)
        batched = True
    else:
        h_bytes = base64.b64decode(payload["hidden_state"])
        h = torch.frombuffer(bytearray(h_bytes), dtype=dtype).unsqueeze(0)
        batched = False

    out = await asyncio.get_running_loop().run_in_executor(
        None, _compute_one, layer_id, expert_id, h, dtype
    )
    if out is None:
        return PlainTextResponse(
            f"Expert ({layer_id}, {expert_id}) not hosted here", status_code=404
        )

    if not batched:
        out = out.squeeze(0)
    out_bytes = out.to(dtype).contiguous().cpu().numpy().tobytes()
    resp = {
        "expert_output": base64.b64encode(out_bytes).decode(),
        "compute_ms": 0.0,
        "layer_id": layer_id,
        "expert_id": expert_id,
    }
    if batched:
        resp["batch_size"] = batch_size
    return resp


@app.post("/expert/compute_batch")
async def compute_batch(req: Request):
    """Binary batched endpoint (the fast path).

    The coordinator groups all expert dispatches for a given layer that
    target this worker into one call. We decode the binary header,
    dispatch each expert call sequentially (or in parallel via threads
    if it ever becomes a hot path), and emit a binary response with
    the concatenated outputs.
    """
    if _STORE is None:
        return PlainTextResponse("unconfigured", status_code=503)

    body = await req.body()
    if len(body) < 12:
        return PlainTextResponse("body too short", status_code=400)

    try:
        layer_id, hidden_dim, num_calls = struct.unpack_from("<III", body, 0)
        offset = 12
        # Decode each expert call into a CPU tensor.
        calls = []  # list of (expert_id, token_count, cpu_tensor)
        for _ in range(num_calls):
            if offset + 8 > len(body):
                return PlainTextResponse("truncated header", status_code=400)
            expert_id, token_count = struct.unpack_from("<II", body, offset)
            offset += 8
            n_bytes = token_count * hidden_dim * 2  # float16
            if offset + n_bytes > len(body):
                return PlainTextResponse(
                    f"truncated payload at expert {expert_id}", status_code=400
                )
            t = torch.frombuffer(
                bytearray(body[offset : offset + n_bytes]), dtype=torch.float16
            ).reshape(token_count, hidden_dim)
            calls.append((expert_id, token_count, t))
            offset += n_bytes

        # Run on a worker thread so the asyncio loop stays responsive
        # (matmul + CUDA sync are blocking operations).
        outs = await asyncio.get_running_loop().run_in_executor(
            None, _run_batch, layer_id, calls
        )
    except Exception as e:
        return PlainTextResponse(f"compute error: {e}", status_code=500)

    # Encode response.
    buf = io.BytesIO()
    buf.write(struct.pack("<I", len(outs)))
    for (expert_id, token_count, out_tensor) in outs:
        buf.write(struct.pack("<II", expert_id, token_count))
        out_bytes = out_tensor.to(torch.float16).contiguous().cpu().numpy().tobytes()
        buf.write(out_bytes)
    return Response(content=buf.getvalue(), media_type="application/octet-stream")


# --------------------------------------------------------------------
# Compute helpers (run on thread pool to avoid blocking asyncio loop)
# --------------------------------------------------------------------

def _compute_one(layer_id, expert_id, hidden_cpu, dtype):
    """Run one expert on its hidden states.

    hidden_cpu is a CPU tensor in the wire dtype. We move it to GPU and
    let the expert's forward pass cast to the weight dtype as needed.
    """
    if _STORE is None:
        return None
    # Move to GPU directly in wire dtype; expert forward casts as needed.
    if _STORE.use_gpu and torch.cuda.is_available():
        hidden = hidden_cpu.cuda(non_blocking=True)
    else:
        hidden = hidden_cpu
    return _STORE.compute(layer_id, expert_id, hidden)


def _run_batch(layer_id, calls):
    """Run a list of (expert_id, token_count, cpu_tensor) sequentially.

    Sequential is fine: each call is a single matmul and we are running
    on the same GPU. CUDA streams the work; parallelizing across Python
    threads would just add Python overhead.
    """
    out_list = []
    for (expert_id, token_count, h_cpu) in calls:
        out = _compute_one(layer_id, expert_id, h_cpu, torch.float16)
        if out is None:
            # Substitute zero for missing expert: same shape as the
            # input batch. The coordinator interprets a non-error
            # response with zero-filled output as a graceful skip.
            out = torch.zeros(token_count, h_cpu.shape[1],
                              dtype=torch.float16,
                              device=h_cpu.device)
        out_list.append((expert_id, token_count, out))
    return out_list


# --------------------------------------------------------------------
# Standalone runner
# --------------------------------------------------------------------

def run_server(store: ExpertStore, node_id: str, host: str, port: int,
               log_level: str = "warning",
               tls_cert: Optional[str] = None,
               tls_key: Optional[str] = None,
               tls_ca: Optional[str] = None):
    """Run the FastAPI server. Blocks until interrupted.

    When tls_cert + tls_key are set, the server listens over TLS. When
    tls_ca is also set, mTLS is enforced -- clients (the coordinator)
    must present a cert signed by the same CA. Without tls_ca, TLS is
    server-auth-only (CDNs/curl can connect; not what we want for the
    mesh, so the worker entrypoint enforces all-or-none).
    """
    import ssl
    configure(store, node_id)
    cfg_kwargs = dict(
        app=app,
        host=host,
        port=port,
        log_level=log_level,
        loop="uvloop" if _has_uvloop() else "asyncio",
        http="httptools",
        workers=1,
        access_log=False,
    )
    if tls_cert and tls_key:
        cfg_kwargs["ssl_certfile"] = tls_cert
        cfg_kwargs["ssl_keyfile"] = tls_key
        if tls_ca:
            cfg_kwargs["ssl_ca_certs"] = tls_ca
            cfg_kwargs["ssl_cert_reqs"] = ssl.CERT_REQUIRED  # mTLS
    config = uvicorn.Config(**cfg_kwargs)
    server = uvicorn.Server(config)
    server.run()


def _has_uvloop() -> bool:
    try:
        import uvloop  # noqa: F401
        return True
    except ImportError:
        return False
