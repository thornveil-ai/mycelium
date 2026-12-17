#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Mycelium expert worker: serves a real Gemma-4 expert shard over HTTP.

One process = one worker = one slice of the model's experts. The worker
reads its shard spec from the command line, constrains its VRAM usage
so it can co-exist with five sibling workers on a single 96 GB GPU,
loads only the expert weights it owns, registers them with an
ExpertStore, and serves /expert/compute over the same HTTP protocol the
Go coordinator already speaks.

Shard spec accepts two forms:
  --shard-layers L_START:L_END      -- worker hosts every expert in
                                       layers [L_START, L_END).
  --shard-experts L:E,L:E,L:E,...   -- worker hosts the explicit list.

Multi-process coordination (six workers on one RTX 6000):
  Each worker calls torch.cuda.set_per_process_memory_fraction(...)
  with --vram-fraction so the kernel allocator never grows past its
  budget. Workers do NOT use CUDA MPS (which would require an MPS
  daemon); the per-process fraction cap is sufficient for us because
  expert weights are static (we know the full footprint at load time).

Failure semantics:
  Worker exits non-zero with a human-readable error if (a) the model
  path is missing, (b) any requested expert is out of range, (c) the
  configured VRAM fraction cannot hold the loaded experts. The Go
  coordinator's failure tolerance covers a worker that goes away
  mid-stream; we want the worker to fail FAST at startup, not LIMP.
"""
from __future__ import annotations

import argparse
import os
import sys
import time
from pathlib import Path
from typing import List

# Make the lib package importable when this script is run directly.
_HERE = Path(__file__).resolve().parent
_LIB = _HERE.parent / "lib"
if str(_LIB) not in sys.path:
    sys.path.insert(0, str(_LIB))

import torch  # noqa: E402

from expert_server import ExpertStore, ExpertComputeServer  # noqa: E402
from gemma4_expert_loader import (  # noqa: E402
    ExpertCoord,
    Gemma4ExpertLoader,
)


def parse_args(argv: List[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Mycelium Gemma-4 expert worker")

    p.add_argument("--model-path", required=True,
                   help="Path to a Gemma-4 MoE checkpoint directory (with config.json + safetensors).")
    p.add_argument("--node-id", required=True,
                   help="Stable identifier for this worker (e.g. node-toughbook-3).")
    p.add_argument("--port", type=int, required=True,
                   help="HTTP port to bind for /expert/compute.")

    shard = p.add_mutually_exclusive_group(required=True)
    shard.add_argument("--shard-layers", type=str,
                       help='Layer-range form, e.g. "0:5" hosts every expert in layers 0..4.')
    shard.add_argument("--shard-experts", type=str,
                       help='Explicit-list form, e.g. "0:0,0:1,5:17".')

    p.add_argument("--device", type=str, default="cuda:0",
                   help='Torch device for expert weights (e.g. "cuda:0" or "cpu").')
    p.add_argument("--vram-fraction", type=float, default=None,
                   help='Per-process VRAM cap as a fraction of total GPU memory '
                        '(e.g. 0.166 for 1/6 of an RTX 6000). Only applied when '
                        'device starts with "cuda".')
    p.add_argument("--dtype", type=str, default=None,
                   choices=["float16", "bfloat16", "float32"],
                   help="Override expert weight dtype on load (default: keep checkpoint dtype).")
    p.add_argument("--bind", type=str, default="0.0.0.0",
                   help="Bind address for the HTTP server (default 0.0.0.0).")
    p.add_argument("--fast", action="store_true",
                   help="Use the FastAPI/uvicorn server (expert_server_fast). "
                        "Required for the binary /expert/compute_batch path "
                        "the per-worker-batched coordinator uses.")
    p.add_argument("--tls-cert", type=str, default=None,
                   help="Server TLS cert (PEM). Enables HTTPS on the worker.")
    p.add_argument("--tls-key", type=str, default=None,
                   help="Server TLS key (PEM). Required with --tls-cert.")
    p.add_argument("--tls-ca", type=str, default=None,
                   help="CA cert to verify client certs against. With "
                        "--tls-cert + --tls-key, enables mTLS (clients "
                        "must present a CA-signed cert).")
    p.add_argument("--advertise", action="store_true",
                   help="Advertise this worker on the local network via "
                        "mDNS / Zeroconf so the coordinator auto-discovers it.")

    return p.parse_args(argv)


def expand_shard_layers(spec: str, num_layers: int, num_experts_per_layer: int) -> List[ExpertCoord]:
    if ":" not in spec:
        raise ValueError(f'--shard-layers must look like "L_START:L_END", got: {spec!r}')
    start_s, end_s = spec.split(":", 1)
    start, end = int(start_s), int(end_s)
    if start < 0 or end > num_layers or start >= end:
        raise ValueError(
            f"--shard-layers {spec} out of range; checkpoint has {num_layers} layers"
        )
    coords: List[ExpertCoord] = []
    for L in range(start, end):
        for E in range(num_experts_per_layer):
            coords.append(ExpertCoord(layer_id=L, expert_id=E))
    return coords


def expand_shard_experts(spec: str) -> List[ExpertCoord]:
    coords: List[ExpertCoord] = []
    for tok in spec.split(","):
        tok = tok.strip()
        if not tok:
            continue
        if ":" not in tok:
            raise ValueError(f'--shard-experts entries must be "L:E", got: {tok!r}')
        L_s, E_s = tok.split(":", 1)
        coords.append(ExpertCoord(layer_id=int(L_s), expert_id=int(E_s)))
    if not coords:
        raise ValueError("--shard-experts produced an empty list")
    return coords


def cap_vram(device: str, fraction: float | None):
    """Apply per-process VRAM cap. Required for stable 6-worker co-residency."""
    if not device.startswith("cuda"):
        return
    if fraction is None:
        return
    if not (0.0 < fraction <= 1.0):
        raise ValueError(f"--vram-fraction must be in (0, 1], got {fraction}")
    if not torch.cuda.is_available():
        raise RuntimeError("--vram-fraction was set but torch.cuda.is_available() is False")
    # Parse "cuda:N" into device index.
    idx = 0
    if ":" in device:
        idx = int(device.split(":", 1)[1])
    torch.cuda.set_per_process_memory_fraction(fraction, device=idx)


def main(argv: List[str] | None = None) -> int:
    args = parse_args(argv)

    if not Path(args.model_path).is_dir():
        print(f"ERROR: --model-path is not a directory: {args.model_path}", file=sys.stderr)
        return 2

    cap_vram(args.device, args.vram_fraction)

    print(f"[worker {args.node_id}] loading checkpoint metadata from {args.model_path}")
    loader = Gemma4ExpertLoader(args.model_path)
    topo = loader.topology()
    print(f"[worker {args.node_id}] checkpoint: layers={topo.num_layers} "
          f"experts/layer={topo.num_experts_per_layer} "
          f"hidden={topo.hidden_dim} intermediate={topo.intermediate_dim} "
          f"dtype={topo.expert_dtype} fused_gate_up={topo.fused_gate_up}")

    if args.shard_layers:
        coords = expand_shard_layers(args.shard_layers, topo.num_layers, topo.num_experts_per_layer)
    else:
        coords = expand_shard_experts(args.shard_experts)
        for c in coords:
            if c.layer_id < 0 or c.layer_id >= topo.num_layers:
                print(f"ERROR: layer_id {c.layer_id} out of range [0, {topo.num_layers})",
                      file=sys.stderr)
                return 2
            if c.expert_id < 0 or c.expert_id >= topo.num_experts_per_layer:
                print(f"ERROR: expert_id {c.expert_id} out of range "
                      f"[0, {topo.num_experts_per_layer})", file=sys.stderr)
                return 2

    print(f"[worker {args.node_id}] loading {len(coords)} experts to {args.device} ...")
    t0 = time.perf_counter()

    def progress(done: int, total: int):
        if done == total or done % max(1, total // 20) == 0:
            print(f"[worker {args.node_id}] loaded {done}/{total} experts "
                  f"({100*done/total:.1f}%)", flush=True)

    experts = loader.load_experts(coords, device=args.device, progress=progress)

    if args.dtype is not None:
        target_dtype = getattr(torch, args.dtype)
        for k, mod in experts.items():
            mod.to(target_dtype)

    elapsed = time.perf_counter() - t0
    if args.device.startswith("cuda"):
        torch.cuda.synchronize()
        used_gb = torch.cuda.memory_allocated() / (1024**3)
        reserved_gb = torch.cuda.memory_reserved() / (1024**3)
        print(f"[worker {args.node_id}] load complete in {elapsed:.1f}s "
              f"(VRAM allocated={used_gb:.2f} GB, reserved={reserved_gb:.2f} GB)")
    else:
        print(f"[worker {args.node_id}] load complete in {elapsed:.1f}s (CPU)")

    use_gpu = args.device.startswith("cuda")
    store = ExpertStore(use_gpu=use_gpu)
    for (L, E), mod in experts.items():
        store.register(L, E, mod)

    if args.fast:
        from expert_server_fast import run_server as run_fast
        scheme = "https" if (args.tls_cert and args.tls_key) else "http"
        tls_label = ""
        if args.tls_cert and args.tls_key:
            tls_label = " + mTLS" if args.tls_ca else " + TLS"
        print(f"[worker {args.node_id}] FAST server (FastAPI/uvicorn + binary batch{tls_label}) "
              f"on {scheme}://{args.bind}:{args.port}")
        print(f"[worker {args.node_id}] endpoints: /expert/health /expert/inventory "
              f"/expert/compute (legacy) /expert/compute_batch (binary)")

        # Optional mDNS advertise. Use shard-derived layer range + count.
        # Loopback-only deployment (single-host demo) advertises fine
        # because zeroconf binds to 127.0.0.1 in addition to LAN ifaces.
        advertiser = None
        if args.advertise:
            try:
                from mesh_discovery import advertise_worker
                # Pull the shard range out of args.shard_layers if set;
                # otherwise infer from the registered experts.
                if args.shard_layers and ":" in args.shard_layers:
                    ls, le = args.shard_layers.split(":", 1)
                    layer_start = int(ls)
                    layer_end = int(le)
                else:
                    eids = list(experts.keys())
                    layer_start = min(L for (L, _) in eids) if eids else 0
                    layer_end = (max(L for (L, _) in eids) + 1) if eids else 0
                advertiser = advertise_worker(
                    node_id=args.node_id,
                    port=args.port,
                    layer_start=layer_start,
                    layer_end=layer_end,
                    n_experts=len(experts),
                    tls=bool(args.tls_cert and args.tls_key),
                )
                print(f"[worker {args.node_id}] mDNS: advertising "
                      f"_mycelium-mesh._tcp.local. port {args.port} "
                      f"layers {layer_start}-{layer_end}")
            except Exception as e:
                print(f"[worker {args.node_id}] WARN: mDNS advertise failed: {e}")

        try:
            run_fast(store, args.node_id, args.bind, args.port,
                     tls_cert=args.tls_cert,
                     tls_key=args.tls_key,
                     tls_ca=args.tls_ca)
        except KeyboardInterrupt:
            print(f"[worker {args.node_id}] shutting down")
        finally:
            if advertiser is not None:
                advertiser.stop()
        return 0

    server = ExpertComputeServer(store, port=args.port, node_id=args.node_id)
    print(f"[worker {args.node_id}] serving on http://{args.bind}:{args.port}/expert/compute")
    print(f"[worker {args.node_id}] inventory: GET http://{args.bind}:{args.port}/expert/inventory")
    try:
        server.start()
    except KeyboardInterrupt:
        print(f"[worker {args.node_id}] shutting down")
        server.stop()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
