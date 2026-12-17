#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Expert Compute Server — serves MoE expert computation requests from peer nodes.

Part of the Mycelium distributed MoE system. Each node hosts a subset of
experts and serves computation requests from peers over HTTP.

The hidden state per token is ~6KB (3072 dims x fp16). Over gigabit LAN,
this transfers in 0.05ms — negligible compared to the ~2-3ms expert compute.

Protocol:
  POST /expert/compute
  Input:  {"layer_id": int, "expert_id": int, "hidden_state": base64, "dtype": "float16"}
  Output: {"expert_output": base64, "compute_ms": float}

  GET /expert/inventory
  Output: {"node_id": str, "experts": [[layer, expert_id], ...], "load": float}
"""
import base64
import json
import time
import socket
import threading
from http.server import BaseHTTPRequestHandler
try:
    from http.server import ThreadingHTTPServer
except ImportError:
    from socketserver import ThreadingMixIn
    import http.server
    class ThreadingHTTPServer(ThreadingMixIn, http.server.HTTPServer):
        daemon_threads = True
from typing import Dict, Tuple, Optional

import torch
import numpy as np


class ExpertStore:
    """Manages locally hosted expert weights."""

    def __init__(self, use_gpu: bool = False):
        self.experts: Dict[Tuple[int, int], torch.nn.Module] = {}
        self.activation_counts: Dict[Tuple[int, int], int] = {}
        self.total_compute_ms = 0.0
        self.total_requests = 0
        self.use_gpu = bool(use_gpu) and torch.cuda.is_available()
        self._lock = threading.Lock()

    def register(self, layer_id: int, expert_id: int, expert_module: torch.nn.Module):
        """Register a local expert for serving."""
        self.experts[(layer_id, expert_id)] = expert_module
        self.activation_counts[(layer_id, expert_id)] = 0

    def compute(self, layer_id: int, expert_id: int,
                hidden_state: torch.Tensor) -> Optional[torch.Tensor]:
        """Run hidden state through an expert. Returns output tensor."""
        key = (layer_id, expert_id)
        if key not in self.experts:
            return None

        expert = self.experts[key]
        start = time.perf_counter()

        with torch.no_grad():
            output = expert(hidden_state)

        elapsed_ms = (time.perf_counter() - start) * 1000

        with self._lock:
            self.activation_counts[key] += 1
            self.total_compute_ms += elapsed_ms
            self.total_requests += 1

        return output

    def get_inventory(self) -> list:
        """Return list of {layer_id, expert_id} hosted locally.

        Wire format must match the Go ExpertRegistry's inventoryExpert
        struct (mesh/expert.go:219). Earlier 2-element-array format
        broke silent in discovery; the Go side dropped every expert.
        """
        return [{"layer_id": k[0], "expert_id": k[1]} for k in self.experts.keys()]

    @property
    def load(self) -> float:
        """Current load as fraction of capacity."""
        if self.total_requests == 0:
            return 0.0
        avg_ms = self.total_compute_ms / self.total_requests
        # Rough heuristic: if average compute exceeds 10ms, we're loaded
        return min(1.0, avg_ms / 10.0)


def _make_handler_class(expert_store: 'ExpertStore', node_id: str):
    """Create a unique handler class bound to a specific store and node_id.

    Each ExpertComputeServer gets its own handler class so that multiple
    servers in the same process do not share state via class attributes.
    """

    class ExpertRequestHandler(BaseHTTPRequestHandler):
        """HTTP handler for expert compute requests."""

        def do_POST(self):
            if self.path == "/expert/compute":
                self._handle_compute()
            else:
                self.send_error(404)

        def do_GET(self):
            if self.path == "/expert/inventory":
                self._handle_inventory()
            elif self.path == "/expert/health":
                self._handle_health()
            elif self.path == "/expert/stats":
                self._handle_stats()
            else:
                self.send_error(404)

        def _handle_compute(self):
            """Process an expert computation request.

            Wire format (auto-detected):
              Single (legacy, Day 24): {"hidden_state": <fp16-of-[hidden]>,
                                        "layer_id": L, "expert_id": E}
              Batched (Day 26.5):     {"hidden_states": <fp16-of-[N,hidden]>,
                                        "batch_size": N,
                                        "layer_id": L, "expert_id": E}

            Batched mode lets the coordinator group all tokens that
            picked the same expert into one HTTP round-trip per layer
            (vs one per token per layer). For prefill of a 40-token
            prompt, this collapses ~320 calls/layer down to ~50-80
            calls/layer (one per unique expert hit).
            """
            content_length = int(self.headers.get("Content-Length", 0))
            body = self.rfile.read(content_length)

            try:
                req = json.loads(body)
                layer_id = req["layer_id"]
                expert_id = req["expert_id"]
                dtype_str = req.get("dtype", "float16")
                dtype = getattr(torch, dtype_str)

                # Decode hidden state(s). Support both wire formats.
                if "hidden_states" in req:
                    batch_size = int(req["batch_size"])
                    hidden_b64 = req["hidden_states"]
                    hidden_bytes = base64.b64decode(hidden_b64)
                    hidden = torch.frombuffer(bytearray(hidden_bytes), dtype=dtype)
                    # Reshape to [N, hidden_dim]
                    hidden = hidden.reshape(batch_size, -1).float()
                    batched = True
                else:
                    hidden_b64 = req["hidden_state"]
                    hidden_bytes = base64.b64decode(hidden_b64)
                    hidden = torch.frombuffer(bytearray(hidden_bytes), dtype=dtype).unsqueeze(0).float()
                    batched = False

                # GPU guard: route to CUDA only if this server instance
                # was started with --gpu AND cuda is available AND the expert
                # was registered as a GPU expert. Default CPU for safety.
                if getattr(expert_store, "use_gpu", False):
                    try:
                        import torch as _t
                        if _t.cuda.is_available():
                            hidden = hidden.cuda()
                    except Exception:
                        pass  # fall back to CPU on any CUDA error

                # Compute
                start = time.perf_counter()
                output = expert_store.compute(layer_id, expert_id, hidden)
                compute_ms = (time.perf_counter() - start) * 1000

                if output is None:
                    self.send_error(404, f"Expert ({layer_id}, {expert_id}) not hosted here")
                    return

                # Encode output -- preserve the [N, hidden] shape for batched mode.
                if batched:
                    output_bytes = output.cpu().to(dtype).detach().numpy().tobytes()
                else:
                    output_bytes = output.squeeze(0).cpu().to(dtype).detach().numpy().tobytes()
                output_b64 = base64.b64encode(output_bytes).decode()

                response = {
                    "expert_output": output_b64,
                    "compute_ms": round(compute_ms, 3),
                    "layer_id": layer_id,
                    "expert_id": expert_id,
                }
                if batched:
                    response["batch_size"] = batch_size

                self._send_json(200, response)

            except KeyError as e:
                self.send_error(400, f"Missing field: {e}")
            except Exception as e:
                self.send_error(500, str(e))

        def _handle_inventory(self):
            """Return list of hosted experts."""
            response = {
                "node_id": node_id,
                "experts": expert_store.get_inventory(),
                "expert_count": len(expert_store.experts),
                "load": round(expert_store.load, 3),
            }
            self._send_json(200, response)

        def _handle_health(self):
            """Health check."""
            self._send_json(200, {
                "status": "ok",
                "node_id": node_id,
                "experts_hosted": len(expert_store.experts),
            })

        def _handle_stats(self):
            """Detailed statistics."""
            store = expert_store
            top_experts = sorted(
                store.activation_counts.items(),
                key=lambda x: x[1],
                reverse=True
            )[:10]

            self._send_json(200, {
                "node_id": node_id,
                "total_requests": store.total_requests,
                "total_compute_ms": round(store.total_compute_ms, 1),
                "avg_compute_ms": round(store.total_compute_ms / max(1, store.total_requests), 3),
                "experts_hosted": len(store.experts),
                "top_experts": [
                    {"layer": k[0], "expert": k[1], "activations": v}
                    for k, v in top_experts
                ],
            })

        def _send_json(self, code, data):
            response = json.dumps(data).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(response)))
            self.end_headers()
            self.wfile.write(response)

        def log_message(self, format, *args):
            """Suppress default logging."""
            pass

    return ExpertRequestHandler


class ExpertComputeServer:
    """Standalone expert compute server.

    Usage:
        store = ExpertStore()
        # Load experts from model...
        store.register(0, 3, expert_module)
        store.register(0, 47, expert_module)

        server = ExpertComputeServer(store, port=9090, node_id="node-A")
        server.start()  # Blocks, or use start_background()
    """

    def __init__(self, store: ExpertStore, port: int = 9090, node_id: str = "unknown"):
        self.store = store
        self.port = port
        self.node_id = node_id
        self._server = None
        self._thread = None

    def start(self):
        """Start serving (blocks)."""
        handler_class = _make_handler_class(self.store, self.node_id)
        self._server = ThreadingHTTPServer(("0.0.0.0", self.port), handler_class)
        print(f"[ExpertServer] {self.node_id} serving {len(self.store.experts)} "
              f"experts on port {self.port}")
        self._server.serve_forever()

    def start_background(self):
        """Start serving in a background thread."""
        self._thread = threading.Thread(target=self.start, daemon=True)
        self._thread.start()

    def stop(self):
        if self._server:
            self._server.shutdown()
            self._server.server_close()


if __name__ == "__main__":
    # Self-test with dummy experts
    import argparse

    parser = argparse.ArgumentParser(description="Mycelium Expert Compute Server")
    parser.add_argument("--port", type=int, default=9090)
    parser.add_argument("--node-id", type=str, default="test-node")
    parser.add_argument("--gpu", action="store_true",
                        help="Enable CUDA path for GPU-resident experts "
                             "(requires torch.cuda.is_available)")
    args = parser.parse_args()

    store = ExpertStore(use_gpu=args.gpu)
    if args.gpu and not store.use_gpu:
        print("WARN: --gpu requested but CUDA unavailable; staying on CPU")

    # Create dummy experts for testing
    class DummyExpert(torch.nn.Module):
        def __init__(self, hidden_dim=3072, intermediate=1024):
            super().__init__()
            self.gate = torch.nn.Linear(hidden_dim, intermediate, bias=False)
            self.up = torch.nn.Linear(hidden_dim, intermediate, bias=False)
            self.down = torch.nn.Linear(intermediate, hidden_dim, bias=False)

        def forward(self, x):
            return self.down(torch.nn.functional.silu(self.gate(x)) * self.up(x))

    # Register 8 dummy experts on layer 0
    for i in range(8):
        store.register(0, i, DummyExpert())
        print(f"  Registered expert (0, {i})")

    server = ExpertComputeServer(store, port=args.port, node_id=args.node_id)
    print(f"\nStarting on port {args.port}...")
    print(f"Test with: curl http://localhost:{args.port}/expert/inventory")
    server.start()
