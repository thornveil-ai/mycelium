# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Gemma-4 coordinator: real-text inference with experts dispatched to mesh.

This is the Day 26-27 deliverable that takes the resilience demo from "the
distributed dispatch protocol works" to "the operator types and gets
real Gemma-4 text out of the distributed mesh."

Architecture:

    +------------------------------------------+
    | Coordinator process (this module)        |
    | - HF Gemma-4 model in bf16               |
    | - Attention, dense MLP, layernorms,      |
    |   embed, lm_head, router weights LOCAL   |
    | - Expert weights NOT loaded -- the       |
    |   layer.experts module is replaced       |
    |   with MeshExperts which calls out to    |
    |   the mesh per-token, per-expert         |
    +------------------------------------------+
              |                |                |
              v                v                v
       +-----------+    +-----------+    +-----------+
       | worker-1  |    | worker-2  |    | worker-N  |
       | layers    |    | layers    |    | layers    |
       | 0..4      |    | 5..9      |    | ...       |
       | 128 exps  |    | 128 exps  |    | 128 exps  |
       | per layer |    | per layer |    | per layer |
       +-----------+    +-----------+    +-----------+

The coordinator owns ~4-7 GB of bf16 weights (small enough for a single
8 GB Toughbook). The experts (~22 GB FP8 / ~44 GB bf16) live distributed
across the mesh.

Graceful degradation: if all workers fail, MeshExperts returns zeros.
Gemma-4's architecture combines (dense_mlp_output + experts_output), so
zero experts means the operator still gets dense-MLP-only Gemma output.
The model stays coherent, just at reduced quality. SOF teams in mesh
blackout get useful AI either way.

Core mechanism: per-token top-K expert dispatch across an authenticated
mesh, with substitute-on-failure. The MeshExperts.forward IS the
dispatch path; the workers are the experts; the failure handling is
the substitute return on per-call failure.
"""
from __future__ import annotations

import base64
import io
import struct
import threading
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from dataclasses import dataclass
from typing import Dict, List, Optional

import requests
import torch
import torch.nn as nn
import torch.nn.functional as F


# ============================================================================
# MESH EXPERT ROUTING
# ============================================================================

@dataclass(frozen=True)
class WorkerEndpoint:
    """One mesh worker. We hit it directly via /expert/compute."""
    node_id: str
    base_url: str  # e.g., http://127.0.0.1:7001


class MeshRouter:
    """Maps (layer_id, expert_id) -> WorkerEndpoint by polling each worker's
    /expert/inventory at startup. Thread-safe for concurrent dispatches.

    mTLS: when ca_cert + client_cert + client_key are set, the
    underlying requests.Session uses them on ALL outbound calls. The
    coordinator presents its client cert to each worker; the worker
    (running with --tls-ca) validates against the same CA. Worker URLs
    should use https:// when TLS is enabled (mesh_config's
    worker_urls() does this automatically based on tls.enabled).
    """

    def __init__(self, worker_urls: List[str], timeout: float = 5.0,
                 ca_cert: Optional[str] = None,
                 client_cert: Optional[str] = None,
                 client_key: Optional[str] = None):
        self.timeout = timeout
        # (layer_id, expert_id) -> WorkerEndpoint
        self._table: Dict[tuple, WorkerEndpoint] = {}
        # Live per-worker stats for the dashboard. Keyed by base_url so a
        # tile can render even if the worker is unreachable. Updated
        # under self._stats_lock from any dispatch thread.
        self._stats: Dict[str, dict] = {}
        self._stats_lock = threading.Lock()
        # Reusable HTTP session per process. Keep-alive cuts ~5 ms per call.
        self._sess = requests.Session()
        a = requests.adapters.HTTPAdapter(pool_connections=64, pool_maxsize=64)
        self._sess.mount("http://", a)
        self._sess.mount("https://", a)
        # mTLS: client cert + CA bundle for server verification.
        if client_cert and client_key:
            self._sess.cert = (client_cert, client_key)
        if ca_cert:
            self._sess.verify = ca_cert

        for url in worker_urls:
            url = url.rstrip("/")
            r = self._sess.get(url + "/expert/inventory", timeout=timeout)
            r.raise_for_status()
            inv = r.json()
            node_id = inv.get("node_id", "unknown")
            ep = WorkerEndpoint(node_id=node_id, base_url=url)
            self._stats[url] = {
                "node_id": node_id,
                "base_url": url,
                "slots": 0,
                "dispatches": 0,         # cumulative successful expert calls
                "failures": 0,           # cumulative failed expert calls
                "tokens_dispatched": 0,  # cumulative tokens this worker handled
                "last_dispatch_ts": 0.0, # epoch seconds of most recent success
                "last_event_ts": 0.0,    # epoch seconds of most recent success or failure
            }
            for e in inv.get("experts", []):
                # Tolerate both wire formats: dict {layer_id, expert_id}
                # (current Day 24 fix) and list [L, E] (legacy).
                if isinstance(e, dict):
                    L, E = int(e["layer_id"]), int(e["expert_id"])
                else:
                    L, E = int(e[0]), int(e[1])
                self._table[(L, E)] = ep
                self._stats[url]["slots"] += 1

    def record_dispatch(self, base_url: str, tokens: int) -> None:
        """Called from dispatch threads on every successful expert call."""
        now = time.time()
        with self._stats_lock:
            s = self._stats.get(base_url)
            if s is not None:
                s["dispatches"] += 1
                s["tokens_dispatched"] += tokens
                s["last_dispatch_ts"] = now
                s["last_event_ts"] = now

    def record_failure(self, base_url: str, tokens: int) -> None:
        """Called from dispatch threads on every failed expert call."""
        now = time.time()
        with self._stats_lock:
            s = self._stats.get(base_url)
            if s is not None:
                s["failures"] += tokens
                s["last_event_ts"] = now

    def stats_snapshot(self) -> List[dict]:
        """Thread-safe copy of per-worker stats for the dashboard."""
        with self._stats_lock:
            return [dict(s) for s in self._stats.values()]

    def locate(self, layer_id: int, expert_id: int) -> Optional[WorkerEndpoint]:
        return self._table.get((layer_id, expert_id))

    def __len__(self) -> int:
        return len(self._table)

    def session(self) -> requests.Session:
        return self._sess


# A small worker pool for parallel expert dispatches per layer. The
# core mechanism is per-token top-K dispatch in PARALLEL; sequential
# dispatch would defeat the architecture.
_DISPATCH_POOL: Optional[ThreadPoolExecutor] = None


def _dispatch_pool() -> ThreadPoolExecutor:
    global _DISPATCH_POOL
    if _DISPATCH_POOL is None:
        # 64 concurrent dispatches is plenty: 6 workers x 8 in-flight = 48.
        _DISPATCH_POOL = ThreadPoolExecutor(max_workers=64,
                                            thread_name_prefix="mesh-dispatch")
    return _DISPATCH_POOL


class MeshExperts(nn.Module):
    """Drop-in replacement for transformers.Gemma4TextExperts.

    Same forward signature: (hidden_states, top_k_index, top_k_weights).
    Instead of running expert MLPs locally, dispatches each (token, expert)
    pair to the mesh worker that hosts that expert. Combines outputs
    weighted by top_k_weights and returns the same-shape tensor the
    decoder layer expects.

    Failure mode: if a worker is unreachable or returns an error for one
    expert call, that expert contributes ZERO to the combined output.
    Because Gemma-4 sums experts with the dense MLP's path, the operator
    still gets a coherent (but degraded) token. This is the mechanism's
    "substitute-on-failure" property surfaced at the model boundary.
    """

    def __init__(
        self,
        layer_id: int,
        router: MeshRouter,
        num_experts: int,
        hidden_dim: int,
        intermediate_dim: int,
        dtype: torch.dtype = torch.bfloat16,
        request_timeout_s: float = 30.0,
        batch_mode: str = "by_worker",
    ):
        """batch_mode:
            "by_expert" -- one HTTP call per (layer, unique-expert-hit).
                JSON+base64 over /expert/compute. Day 26.5 default.
            "by_worker" -- one binary call per (layer, worker) bundling
                all of that worker's expert calls for this layer. Uses
                /expert/compute_batch. Day 26.7 default; ~5-10x fewer
                calls at prefill, ~25% fewer at decode, plus binary
                wire format eliminates JSON+base64 overhead.
        """
        super().__init__()
        self.layer_id = layer_id
        self.router = router
        self.num_experts = num_experts
        self.hidden_dim = hidden_dim
        self.intermediate_dim = intermediate_dim
        self.dtype = dtype
        self.request_timeout_s = request_timeout_s
        self.batch_mode = batch_mode
        # Counters for dashboards / debug.
        self._calls = 0
        self._failures = 0
        self._substitutions = 0

    def forward(
        self,
        hidden_states: torch.Tensor,    # [num_tokens, hidden_dim]
        top_k_index: torch.Tensor,      # [num_tokens, top_k]
        top_k_weights: torch.Tensor,    # [num_tokens, top_k]
    ) -> torch.Tensor:
        if self.batch_mode == "by_worker":
            return self._forward_by_worker(hidden_states, top_k_index, top_k_weights)
        return self._forward_by_expert(hidden_states, top_k_index, top_k_weights)

    def _forward_by_expert(
        self,
        hidden_states: torch.Tensor,
        top_k_index: torch.Tensor,
        top_k_weights: torch.Tensor,
    ) -> torch.Tensor:
        """Batch-by-expert dispatch (Day 26.5 path).

        For each unique expert that fires somewhere in this layer, gather
        all (token_idx, top_k_pos) pairs that picked it, and send ONE
        batched HTTP call with the corresponding hidden states stacked.
        """
        device = hidden_states.device
        out = torch.zeros_like(hidden_states)
        if hidden_states.numel() == 0:
            return out

        N, top_k = top_k_index.shape
        idx_cpu = top_k_index.cpu().numpy()

        # Move hidden_states to CPU once and convert to fp16 wire format.
        hidden_fp16 = hidden_states.to(torch.bfloat16).cpu().to(torch.float16).contiguous()

        # Group (token_idx, top_k_pos) by expert_id.
        # expert_jobs[eid] = list of (token_idx, top_k_pos)
        expert_jobs: Dict[int, list] = {}
        for token_i in range(N):
            for k in range(top_k):
                eid = int(idx_cpu[token_i, k])
                if eid >= self.num_experts:
                    continue
                expert_jobs.setdefault(eid, []).append((token_i, k))

        # Submit one batched call per unique expert.
        pool = _dispatch_pool()
        futures = {}  # eid -> Future
        token_indices_per_expert: Dict[int, list] = {}
        for eid, pairs in expert_jobs.items():
            ep = self.router.locate(self.layer_id, eid)
            if ep is None:
                # No worker hosts this expert. Substitute zero for every
                # (token, top_k_pos) that picked it.
                self._substitutions += len(pairs)
                continue
            token_idxs = [p[0] for p in pairs]
            token_indices_per_expert[eid] = pairs
            # Stack the hidden states for the firing tokens into [B, hidden].
            batch = hidden_fp16[token_idxs].contiguous()
            payload = batch.numpy().tobytes()
            futures[eid] = pool.submit(
                _post_expert_compute_batched,
                self.router.session(),
                ep, self.layer_id, eid,
                payload, len(token_idxs),
                self.request_timeout_s,
            )

        # Collect results and combine.
        for eid, fut in futures.items():
            pairs = token_indices_per_expert[eid]
            B = len(pairs)
            try:
                resp_bytes = fut.result()
                t = torch.frombuffer(bytearray(resp_bytes), dtype=torch.float16)
                expected = B * self.hidden_dim
                if t.numel() != expected:
                    raise ValueError(f"expert returned {t.numel()} elements, "
                                     f"expected {expected} (batch={B})")
                t = t.reshape(B, self.hidden_dim).to(self.dtype).to(device)
                self._calls += B
            except Exception:
                # Substitute zero for every (token, top_k_pos) that picked
                # this expert. Graceful degradation: the dense MLP path and
                # other top-K experts on the same token still contribute.
                self._failures += B
                self._substitutions += B
                continue

            # Combine: out[token_i] += top_k_weights[token_i, k] * t[i]
            for i, (token_i, k) in enumerate(pairs):
                w = top_k_weights[token_i, k].to(self.dtype)
                out[token_i] += w * t[i]
        return out

    def _forward_by_worker(
        self,
        hidden_states: torch.Tensor,
        top_k_index: torch.Tensor,
        top_k_weights: torch.Tensor,
    ) -> torch.Tensor:
        """Batch-by-worker dispatch (Day 26.7 path, the fast path).

        Group all expert dispatches by the WORKER hosting each expert,
        then send ONE binary call per (layer, worker) bundling every
        expert that worker handles for this layer. Uses /expert/compute_batch
        (binary) on workers running the FastAPI server.

        Per-layer call count:
          old (per-token-expert):     N tokens * top_k = 320 at prefill, 8 at decode
          by_expert (Day 26.5):       ~50-80 at prefill, 8 at decode
          by_worker (this):           at most num_workers = 6 at both prefill + decode
        """
        from collections import OrderedDict

        device = hidden_states.device
        out = torch.zeros_like(hidden_states)
        if hidden_states.numel() == 0:
            return out

        N, top_k = top_k_index.shape
        idx_cpu = top_k_index.cpu().numpy()
        hidden_fp16 = (
            hidden_states.to(torch.bfloat16).cpu().to(torch.float16).contiguous()
        )

        # host -> {expert_id: [(token_i, k), ...]} preserving insertion order
        worker_jobs: Dict[str, "OrderedDict"] = {}
        worker_endpoints: Dict[str, WorkerEndpoint] = {}

        for token_i in range(N):
            for k in range(top_k):
                eid = int(idx_cpu[token_i, k])
                if eid >= self.num_experts:
                    continue
                ep = self.router.locate(self.layer_id, eid)
                if ep is None:
                    self._substitutions += 1
                    continue
                host = ep.base_url
                if host not in worker_jobs:
                    worker_jobs[host] = OrderedDict()
                    worker_endpoints[host] = ep
                worker_jobs[host].setdefault(eid, []).append((token_i, k))

        if not worker_jobs:
            return out

        pool = _dispatch_pool()
        futures = {}
        host_order: Dict[str, list] = {}

        for host, expert_map in worker_jobs.items():
            ep = worker_endpoints[host]
            buf = io.BytesIO()
            buf.write(struct.pack("<III", self.layer_id, self.hidden_dim,
                                  len(expert_map)))
            order = []
            for eid, pairs in expert_map.items():
                token_idxs = [p[0] for p in pairs]
                buf.write(struct.pack("<II", eid, len(pairs)))
                batch = hidden_fp16[token_idxs].contiguous()
                buf.write(batch.numpy().tobytes())
                order.append((eid, pairs))
            host_order[host] = order
            futures[host] = pool.submit(
                _post_compute_batch_binary,
                self.router.session(), ep, buf.getvalue(),
                self.request_timeout_s,
            )

        for host, fut in futures.items():
            order = host_order[host]
            try:
                resp_bytes = fut.result()
                offset = 0
                num_returned, = struct.unpack_from("<I", resp_bytes, offset)
                offset += 4
                if num_returned != len(order):
                    raise ValueError(f"worker returned {num_returned} expert "
                                     f"entries, expected {len(order)}")
                worker_tokens = 0
                for (orig_eid, pairs) in order:
                    eid_resp, tcount_resp = struct.unpack_from("<II", resp_bytes, offset)
                    offset += 8
                    if eid_resp != orig_eid or tcount_resp != len(pairs):
                        raise ValueError("expert/token-count mismatch in batch reply")
                    n_bytes = tcount_resp * self.hidden_dim * 2
                    if offset + n_bytes > len(resp_bytes):
                        raise ValueError(f"truncated response for expert {orig_eid}")
                    t = torch.frombuffer(
                        bytearray(resp_bytes[offset : offset + n_bytes]),
                        dtype=torch.float16,
                    ).reshape(tcount_resp, self.hidden_dim).to(self.dtype).to(device)
                    offset += n_bytes
                    self._calls += tcount_resp
                    worker_tokens += tcount_resp
                    for i, (token_i, k) in enumerate(pairs):
                        w = top_k_weights[token_i, k].to(self.dtype)
                        out[token_i] += w * t[i]
                self.router.record_dispatch(host, worker_tokens)
            except Exception:
                # Whole-worker failure: substitute zero for every (token, k)
                # that targeted this worker. Substitute-on-failure preserved.
                failed_tokens = 0
                for (orig_eid, pairs) in order:
                    self._failures += len(pairs)
                    self._substitutions += len(pairs)
                    failed_tokens += len(pairs)
                self.router.record_failure(host, failed_tokens)
        return out


def _post_compute_batch_binary(
    sess: requests.Session,
    ep: WorkerEndpoint,
    body: bytes,
    timeout_s: float,
) -> bytes:
    """POST /expert/compute_batch with a binary body. Returns raw response bytes."""
    r = sess.post(
        ep.base_url + "/expert/compute_batch",
        data=body,
        headers={"Content-Type": "application/octet-stream"},
        timeout=timeout_s,
    )
    r.raise_for_status()
    return r.content


def _post_expert_compute(
    sess: requests.Session,
    ep: WorkerEndpoint,
    layer_id: int,
    expert_id: int,
    hidden_state_bytes: bytes,
    timeout_s: float,
) -> bytes:
    """Single /expert/compute RPC (one token, one expert). Returns
    raw output bytes (float16, [hidden_dim])."""
    body = {
        "layer_id": layer_id,
        "expert_id": expert_id,
        "hidden_state": base64.b64encode(hidden_state_bytes).decode("ascii"),
        "dtype": "float16",
    }
    r = sess.post(ep.base_url + "/expert/compute", json=body, timeout=timeout_s)
    r.raise_for_status()
    payload = r.json()
    out_b64 = payload.get("expert_output") or payload.get("output", "")
    return base64.b64decode(out_b64)


def _post_expert_compute_batched(
    sess: requests.Session,
    ep: WorkerEndpoint,
    layer_id: int,
    expert_id: int,
    hidden_states_bytes: bytes,
    batch_size: int,
    timeout_s: float,
) -> bytes:
    """Batched /expert/compute RPC (N tokens through one expert in one
    call). Returns raw output bytes (float16, [N * hidden_dim]).

    Worker auto-detects the batched format via the presence of
    "hidden_states" + "batch_size" keys (vs the legacy "hidden_state").
    """
    body = {
        "layer_id": layer_id,
        "expert_id": expert_id,
        "hidden_states": base64.b64encode(hidden_states_bytes).decode("ascii"),
        "batch_size": batch_size,
        "dtype": "float16",
    }
    r = sess.post(ep.base_url + "/expert/compute", json=body, timeout=timeout_s)
    r.raise_for_status()
    payload = r.json()
    out_b64 = payload.get("expert_output") or payload.get("output", "")
    return base64.b64decode(out_b64)


# ============================================================================
# COORDINATOR LOAD HELPER
# ============================================================================

def install_mesh_experts(model, mesh_router: MeshRouter, dtype=torch.bfloat16):
    """Walk every Gemma-4 decoder layer; replace .experts with MeshExperts.

    Call this AFTER from_pretrained so the no-op shim's placeholder params
    get garbage-collected when the layer.experts attribute is reassigned.
    """
    # Find the language model regardless of multimodal vs text-only top-level.
    if hasattr(model, "model") and hasattr(model.model, "language_model"):
        text_model = model.model.language_model
    elif hasattr(model, "model"):
        text_model = model.model
    else:
        text_model = model

    cfg = text_model.config
    num_experts = cfg.num_experts
    hidden_dim = cfg.hidden_size
    intermediate_dim = cfg.moe_intermediate_size

    swapped = 0
    skipped = 0
    for layer_idx, layer in enumerate(text_model.layers):
        if not getattr(layer, "enable_moe_block", False):
            skipped += 1
            continue
        layer.experts = MeshExperts(
            layer_id=layer_idx,
            router=mesh_router,
            num_experts=num_experts,
            hidden_dim=hidden_dim,
            intermediate_dim=intermediate_dim,
            dtype=dtype,
        )
        swapped += 1
    return swapped, skipped


# ============================================================================
# CLI smoke
# ============================================================================

def _patch_no_op_experts():
    """Globally replace Gemma4TextExperts BEFORE model load so the
    coordinator process never allocates the 44 GB of expert weights."""
    from transformers.models.gemma4 import modeling_gemma4 as _g4

    class _NoOpExperts(nn.Module):
        def __init__(self, config):
            super().__init__()
            self.num_experts = config.num_experts
            self.hidden_dim = config.hidden_size
            self.intermediate_dim = config.moe_intermediate_size
            # 1-element placeholders so HF's _init_weights doesn't crash.
            self.gate_up_proj = nn.Parameter(torch.empty(1))
            self.down_proj = nn.Parameter(torch.empty(1))

        def forward(self, hidden_states, top_k_index, top_k_weights):
            return torch.zeros_like(hidden_states)

    _g4.Gemma4TextExperts = _NoOpExperts
    _orig = _g4.Gemma4PreTrainedModel._init_weights

    def _init(self, module):
        if isinstance(module, _NoOpExperts):
            return
        return _orig(self, module)

    _g4.Gemma4PreTrainedModel._init_weights = _init
