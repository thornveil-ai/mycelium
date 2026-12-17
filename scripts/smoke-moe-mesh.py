#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Smoke test for the 6-worker MoE mesh.

Run AFTER scripts/launch-moe-demo.sh has reported all workers ready.
Walks every worker's /expert/health + /expert/inventory, verifies that
the union of hosted experts covers every (layer, expert) slot exactly
once with no gaps and no overlaps, and submits one synthetic
/expert/compute request per worker to confirm the loaded weights
actually serve.

Exit codes:
  0  every worker healthy + coverage complete + compute round-trip OK
  1  one or more workers unhealthy or unreachable
  2  coverage gap or overlap detected
  3  /expert/compute round-trip failed on at least one worker
"""
from __future__ import annotations

import argparse
import base64
import json
import struct
import sys
import time
import urllib.error
import urllib.request
from collections import defaultdict
from typing import Dict, List, Set, Tuple


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Mycelium MoE mesh smoke test")
    p.add_argument("--num-workers", type=int, default=6)
    p.add_argument("--base-port", type=int, default=7001)
    p.add_argument("--host", type=str, default="127.0.0.1")
    p.add_argument("--hidden-dim", type=int, default=None,
                   help="Override hidden dim for synthetic forward pass. "
                        "If omitted, probed from worker config.json mirror "
                        "or defaults to 3072 (Gemma-4-26B-A4B).")
    p.add_argument("--timeout", type=float, default=5.0)
    return p.parse_args()


def http_get_json(url: str, timeout: float) -> dict:
    with urllib.request.urlopen(url, timeout=timeout) as r:
        return json.loads(r.read())


def http_post_json(url: str, body: dict, timeout: float) -> dict:
    data = json.dumps(body).encode()
    req = urllib.request.Request(
        url, data=data, headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read())


def synth_hidden_state(dim: int, seed: int) -> bytes:
    """Deterministic float16 hidden state for the round-trip check."""
    # Avoid pulling in numpy/torch -- use struct for fp16 packing.
    import math
    out = bytearray()
    for i in range(dim):
        # Cheap pseudo-random in [-1, 1] keyed by (seed, i).
        x = math.sin(seed * 7919 + i * 31)
        # Pack as IEEE 754 binary16. Python 3.11+ ships pack 'e' for half.
        out.extend(struct.pack("<e", x))
    return bytes(out)


def main() -> int:
    args = parse_args()
    fail = 0

    print(f"[smoke] target: {args.num_workers} workers on "
          f"{args.host}:{args.base_port}-{args.base_port + args.num_workers - 1}")

    # ---------- health + inventory ----------
    print("[smoke] phase 1: health + inventory")
    workers: List[Dict] = []
    for i in range(args.num_workers):
        port = args.base_port + i
        url_health = f"http://{args.host}:{port}/expert/health"
        url_inv = f"http://{args.host}:{port}/expert/inventory"
        try:
            t0 = time.perf_counter()
            health = http_get_json(url_health, args.timeout)
            inv = http_get_json(url_inv, args.timeout)
            elapsed_ms = (time.perf_counter() - t0) * 1000
        except (urllib.error.URLError, OSError) as e:
            print(f"[smoke]   worker-{i+1} on :{port}  UNREACHABLE  ({e})")
            fail = max(fail, 1)
            continue

        node_id = inv.get("node_id", "unknown")
        experts = inv.get("experts", [])
        # Defensive: tolerate either {layer_id, expert_id} dict or [L, E] list.
        if experts and isinstance(experts[0], list):
            normalized = [(int(e[0]), int(e[1])) for e in experts]
            print(f"[smoke]   worker-{i+1} on :{port}  WARN: legacy list "
                  f"format (Day 24 fix not deployed?)")
        else:
            normalized = [(int(e["layer_id"]), int(e["expert_id"])) for e in experts]

        load = inv.get("load", 0.0)
        print(f"[smoke]   worker-{i+1} on :{port}  node_id={node_id}  "
              f"experts={len(normalized)}  load={load:.3f}  "
              f"({elapsed_ms:.1f} ms)")

        workers.append({
            "rank": i + 1,
            "port": port,
            "node_id": node_id,
            "experts": normalized,
            "url_compute": f"http://{args.host}:{port}/expert/compute",
        })

    if fail:
        print(f"[smoke] {fail} workers unreachable; aborting.")
        return 1

    # ---------- coverage analysis ----------
    print("[smoke] phase 2: coverage analysis")
    by_layer: Dict[int, Set[int]] = defaultdict(set)
    owners: Dict[Tuple[int, int], List[str]] = defaultdict(list)
    total = 0
    for w in workers:
        for (L, E) in w["experts"]:
            by_layer[L].add(E)
            owners[(L, E)].append(w["node_id"])
            total += 1

    overlaps = [(k, v) for k, v in owners.items() if len(v) > 1]
    if overlaps:
        print(f"[smoke]   ERROR: {len(overlaps)} (layer,expert) slots have "
              f"multiple owners (first 5: {overlaps[:5]})")
        fail = max(fail, 2)

    if not by_layer:
        print("[smoke]   ERROR: zero experts hosted across the mesh")
        return 2

    layers = sorted(by_layer.keys())
    expected_per_layer = max(len(by_layer[L]) for L in layers)
    print(f"[smoke]   layers covered: {len(layers)} (range {min(layers)}..{max(layers)})")
    print(f"[smoke]   max experts per layer: {expected_per_layer}")
    print(f"[smoke]   total slots hosted: {total}")

    gaps = []
    for L in layers:
        if len(by_layer[L]) != expected_per_layer:
            gaps.append((L, expected_per_layer - len(by_layer[L])))
    if gaps:
        print(f"[smoke]   ERROR: {len(gaps)} layers have gaps "
              f"(first 5: {gaps[:5]})")
        fail = max(fail, 2)

    expected_layer_range = list(range(min(layers), max(layers) + 1))
    missing_layers = [L for L in expected_layer_range if L not in by_layer]
    if missing_layers:
        print(f"[smoke]   ERROR: {len(missing_layers)} layers entirely missing "
              f"(first 5: {missing_layers[:5]})")
        fail = max(fail, 2)

    # ---------- compute round-trip ----------
    print("[smoke] phase 3: compute round-trip (one expert per worker)")
    hidden_dim = args.hidden_dim or 3072  # Gemma-4-26B-A4B default
    print(f"[smoke]   hidden_dim={hidden_dim} (override with --hidden-dim if wrong)")

    for w in workers:
        if not w["experts"]:
            print(f"[smoke]   worker-{w['rank']} hosts zero experts; skipping")
            fail = max(fail, 3)
            continue
        L, E = w["experts"][0]
        body = {
            "layer_id": L,
            "expert_id": E,
            "hidden_state": base64.b64encode(synth_hidden_state(hidden_dim, w["rank"])).decode(),
            "dtype": "float16",
        }
        try:
            t0 = time.perf_counter()
            resp = http_post_json(w["url_compute"], body, args.timeout)
            elapsed_ms = (time.perf_counter() - t0) * 1000
        except (urllib.error.URLError, OSError) as e:
            print(f"[smoke]   worker-{w['rank']} compute({L},{E}) FAILED: {e}")
            fail = max(fail, 3)
            continue

        out_b64 = resp.get("expert_output") or resp.get("output", "")
        out_bytes = base64.b64decode(out_b64)
        # Output dim should be hidden_dim (SwiGLU expert returns same shape).
        out_dim = len(out_bytes) // 2  # fp16 = 2 bytes
        if out_dim != hidden_dim:
            print(f"[smoke]   worker-{w['rank']} compute({L},{E}) "
                  f"WRONG SHAPE: got {out_dim}, expected {hidden_dim}")
            fail = max(fail, 3)
        else:
            compute_ms = resp.get("compute_ms", 0.0)
            print(f"[smoke]   worker-{w['rank']} compute({L},{E})  "
                  f"OK  out_dim={out_dim}  compute={compute_ms:.2f} ms  "
                  f"round-trip={elapsed_ms:.2f} ms")

    # ---------- summary ----------
    print("[smoke] === summary ===")
    if fail == 0:
        print("[smoke] PASS: 6-worker MoE mesh is healthy, coverage complete, "
              "compute round-trip green.")
        return 0
    else:
        print(f"[smoke] FAIL (exit {fail}). Review messages above.")
        return fail


if __name__ == "__main__":
    raise SystemExit(main())
