#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Expert Client — prefetches expert computations from peer nodes.

Implements predictive expert prefetching: predicts which experts will be
needed 1 layer ahead and async-sends hidden states to remote nodes during
the attention computation window (~5-10ms of free time).

This is the core innovation: expert prediction + async prefetch over TCP
hides network latency entirely over gigabit LAN, making distributed MoE
feasible on consumer hardware without InfiniBand.
"""
import base64
import json
import time
import threading
from concurrent.futures import ThreadPoolExecutor, Future
from typing import Dict, List, Optional, Tuple
from dataclasses import dataclass, field

import requests
import torch
import numpy as np


@dataclass
class PeerNode:
    node_id: str
    address: str  # ip:port
    experts: List[Tuple[int, int]] = field(default_factory=list)
    latency_ms: float = 999.0
    load: float = 0.0
    last_seen: float = 0.0
    reputation: float = 0.5


class ExpertRegistry:
    """Tracks which experts live on which nodes."""

    def __init__(self):
        self.peers: Dict[str, PeerNode] = {}
        self.expert_to_node: Dict[Tuple[int, int], str] = {}
        self._lock = threading.Lock()

    def register_peer(self, peer: PeerNode):
        with self._lock:
            self.peers[peer.node_id] = peer
            for layer, expert in peer.experts:
                self.expert_to_node[(layer, expert)] = peer.node_id

    def locate(self, layer_id: int, expert_id: int) -> Optional[PeerNode]:
        with self._lock:
            node_id = self.expert_to_node.get((layer_id, expert_id))
            if node_id:
                return self.peers.get(node_id)
        return None

    def is_remote(self, layer_id: int, expert_id: int) -> bool:
        return (layer_id, expert_id) in self.expert_to_node

    def discover_peers(self, peer_addresses: List[str]):
        """Query peer nodes for their expert inventory."""
        for addr in peer_addresses:
            try:
                resp = requests.get(f"http://{addr}/expert/inventory", timeout=2)
                if resp.status_code == 200:
                    data = resp.json()
                    # Measure latency
                    start = time.perf_counter()
                    requests.get(f"http://{addr}/expert/health", timeout=2)
                    latency = (time.perf_counter() - start) * 1000

                    peer = PeerNode(
                        node_id=data["node_id"],
                        address=addr,
                        experts=[(e[0], e[1]) for e in data["experts"]],
                        latency_ms=latency,
                        load=data.get("load", 0),
                        last_seen=time.time(),
                    )
                    self.register_peer(peer)
                    print(f"[ExpertClient] Discovered {peer.node_id} at {addr}: "
                          f"{len(peer.experts)} experts, {latency:.1f}ms latency")
            except Exception as e:
                print(f"[ExpertClient] Failed to discover {addr}: {e}")


class ExpertPrefetcher:
    """Async expert prefetching — the core distributed MoE innovation.

    Predicts expert activations 1 layer ahead and prefetches hidden states
    to remote nodes DURING the attention computation window, hiding network
    latency entirely.
    """

    def __init__(self, registry: ExpertRegistry, max_workers: int = 8):
        self.registry = registry
        self.pool = ThreadPoolExecutor(max_workers=max_workers)
        self.pending: Dict[Tuple[int, int], Future] = {}
        self.stats = {
            "prefetch_hits": 0,
            "prefetch_misses": 0,
            "sync_fetches": 0,
            "total_remote_ms": 0.0,
        }
        self._lock = threading.Lock()

    def prefetch(self, layer_id: int, expert_ids: List[int],
                 hidden_state: torch.Tensor):
        """Start async prefetch for predicted experts on the NEXT layer.

        Call this BEFORE attention computation. The prefetch runs in
        background threads while attention computes (~5-10ms window).
        """
        for expert_id in expert_ids:
            peer = self.registry.locate(layer_id, expert_id)
            if peer is None:
                continue  # Local expert, no prefetch needed

            key = (layer_id, expert_id)
            future = self.pool.submit(
                self._remote_compute, peer, layer_id, expert_id, hidden_state
            )
            self.pending[key] = future

    def get_result(self, layer_id: int, expert_id: int,
                   hidden_state: torch.Tensor) -> Optional[torch.Tensor]:
        """Get expert computation result.

        If prefetch completed during attention, returns immediately (hit).
        If prefetch is still running, waits for it (partial hit).
        If no prefetch exists, does synchronous fetch (miss).
        """
        key = (layer_id, expert_id)

        if key in self.pending:
            future = self.pending.pop(key)
            if future.done():
                with self._lock:
                    self.stats["prefetch_hits"] += 1
                return future.result()
            else:
                # Prefetch started but not done — wait
                with self._lock:
                    self.stats["prefetch_hits"] += 1  # Still counts as hit
                return future.result(timeout=30)

        # No prefetch — synchronous fetch (misprediction)
        peer = self.registry.locate(layer_id, expert_id)
        if peer is None:
            return None  # Not a remote expert

        with self._lock:
            self.stats["sync_fetches"] += 1
            self.stats["prefetch_misses"] += 1

        return self._remote_compute(peer, layer_id, expert_id, hidden_state)

    def _remote_compute(self, peer: PeerNode, layer_id: int, expert_id: int,
                        hidden_state: torch.Tensor) -> torch.Tensor:
        """Send hidden state to peer, get expert output back."""
        start = time.perf_counter()

        # Encode hidden state (6KB for 3072-dim fp16)
        hidden_bytes = hidden_state.cpu().to(torch.float16).numpy().tobytes()
        hidden_b64 = base64.b64encode(hidden_bytes).decode()

        payload = {
            "layer_id": layer_id,
            "expert_id": expert_id,
            "hidden_state": hidden_b64,
            "dtype": "float16",
        }

        try:
            resp = requests.post(
                f"http://{peer.address}/expert/compute",
                json=payload,
                timeout=5,
            )
            if resp.status_code != 200:
                print(f"[ExpertClient] Remote compute failed: {resp.status_code}")
                return None

            data = resp.json()
            output_bytes = base64.b64decode(data["expert_output"])
            output = torch.frombuffer(bytearray(output_bytes), dtype=torch.float16)

            if torch.cuda.is_available():
                output = output.cuda()

            elapsed_ms = (time.perf_counter() - start) * 1000
            with self._lock:
                self.stats["total_remote_ms"] += elapsed_ms

            # Update peer reputation based on latency
            peer.latency_ms = elapsed_ms
            peer.last_seen = time.time()

            return output

        except Exception as e:
            print(f"[ExpertClient] Remote compute error: {e}")
            return None

    def get_stats(self) -> dict:
        with self._lock:
            total = self.stats["prefetch_hits"] + self.stats["prefetch_misses"]
            hit_rate = self.stats["prefetch_hits"] / max(1, total)
            avg_ms = self.stats["total_remote_ms"] / max(1, total)
            return {
                **self.stats,
                "hit_rate": round(hit_rate, 3),
                "avg_remote_ms": round(avg_ms, 2),
            }
