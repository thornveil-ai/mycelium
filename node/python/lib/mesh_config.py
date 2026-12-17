# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Mycelium mesh config schema.

A single YAML file per device, ~/.mycelium/mesh.yaml, defines what role
the device plays (coordinator, worker, or both), where the model
weights live, and which other devices it knows about. Operators set
this up once via the Mycelium-Setup wizard (or by accepting an invite
from a teammate); the rest is automatic.

Schema:

    role: coordinator | worker | both
    model_path: /path/to/gemma-4-26B-A4B
    coordinator:
      port: 8094
      bind: 0.0.0.0
      served_names: [gemma-4-26b-mesh, mycelium-mesh]
    worker:
      base_port: 7001
      shards:
        - {layer_start: 0, layer_end: 5}
      vram_fraction: 0.166
      device: cuda:0
    peers:
      - {node_id: node-toughbook-1, base_url: http://10.0.0.11:7001}
      - {node_id: node-toughbook-2, base_url: http://10.0.0.12:7001}
      ...
    fallback:
      enabled: true
      mode: dense_only      # use Gemma 4's dense-MLP path with experts -> 0
      # later: mode: local_small_model
      # local_model_path: /path/to/gemma-3-nano-3B

Defaults are filled in for missing keys so a minimal config works:

    role: both
    model_path: /opt/models/gemma-4-26B-A4B
"""
from __future__ import annotations

import os
from dataclasses import dataclass, field
from pathlib import Path
from typing import List, Optional

try:
    import yaml
except ImportError:
    yaml = None


DEFAULT_CONFIG_PATH = Path.home() / ".mycelium" / "mesh.yaml"


@dataclass
class CoordinatorConfig:
    port: int = 8094
    bind: str = "0.0.0.0"
    served_names: List[str] = field(default_factory=lambda: [
        "gemma-4-26b-mesh", "mycelium-mesh"
    ])
    log_level: str = "warning"


@dataclass
class WorkerShard:
    layer_start: int
    layer_end: int


@dataclass
class WorkerConfig:
    base_port: int = 7001
    shards: List[WorkerShard] = field(default_factory=list)
    vram_fraction: Optional[float] = None  # auto = 1/num_workers - safety
    device: str = "cuda:0"
    log_level: str = "warning"


@dataclass
class PeerEntry:
    node_id: str
    base_url: str


@dataclass
class FallbackConfig:
    enabled: bool = True
    mode: str = "dense_only"
    local_model_path: Optional[str] = None


@dataclass
class DiscoveryConfig:
    """mDNS / Zeroconf auto-discovery for the AI mesh.

    When enabled (the default), workers advertise themselves as
    _mycelium-mesh._tcp.local. and the coordinator browses the same
    service type, building MeshRouter from discovered services. Any
    static `peers:` from mesh.yaml are MERGED with discovered ones.

    Set enabled: false on locked-down LANs that block UDP 5353.
    """
    enabled: bool = True
    refresh_interval_s: float = 30.0


@dataclass
class TLSConfig:
    """mTLS for the worker channel.

    When enabled, both sides present certs signed by the same mesh CA
    and verify the peer against that CA. Generate certs via
    scripts/mycelium-mesh-tls-setup.sh; default paths assume that
    helper's output layout in ~/.mycelium/tls/.

    Default OFF -- loopback works without TLS, and operators bringing
    Mycelium up for the first time get a working mesh before they
    have to think about cert distribution.
    """
    enabled: bool = False
    ca_cert: Optional[str] = None
    server_cert: Optional[str] = None
    server_key: Optional[str] = None
    client_cert: Optional[str] = None
    client_key: Optional[str] = None


@dataclass
class MeshConfig:
    role: str = "both"  # coordinator | worker | both
    model_path: str = "/opt/models/gemma-4-26B-A4B"
    node_id: str = ""
    coordinator: CoordinatorConfig = field(default_factory=CoordinatorConfig)
    worker: WorkerConfig = field(default_factory=WorkerConfig)
    peers: List[PeerEntry] = field(default_factory=list)
    fallback: FallbackConfig = field(default_factory=FallbackConfig)
    tls: TLSConfig = field(default_factory=TLSConfig)
    discovery: DiscoveryConfig = field(default_factory=DiscoveryConfig)

    @property
    def is_coordinator(self) -> bool:
        return self.role in ("coordinator", "both")

    @property
    def is_worker(self) -> bool:
        return self.role in ("worker", "both")

    def coordinator_url(self) -> str:
        host = self.coordinator.bind if self.coordinator.bind != "0.0.0.0" else "127.0.0.1"
        return f"http://{host}:{self.coordinator.port}"

    def worker_scheme(self) -> str:
        """https when mTLS is enabled, http otherwise."""
        return "https" if self.tls.enabled else "http"

    def worker_urls(self) -> List[str]:
        """All worker URLs the coordinator should dispatch to.

        Combines local worker shards (if role includes worker) with peers.
        Scheme is https when tls.enabled, http otherwise.
        """
        scheme = self.worker_scheme()
        urls: List[str] = []
        if self.is_worker:
            for i in range(len(self.worker.shards)):
                urls.append(f"{scheme}://127.0.0.1:{self.worker.base_port + i}")
        for p in self.peers:
            urls.append(p.base_url)
        return urls


def load_config(path: Optional[Path] = None) -> MeshConfig:
    """Load mesh.yaml from path (default ~/.mycelium/mesh.yaml).

    Missing file returns sane defaults. Missing keys fill defaults
    so a minimal one-line config (`role: both`) is usable.
    """
    if yaml is None:
        raise RuntimeError("PyYAML required: pip install pyyaml")
    cfg_path = path or DEFAULT_CONFIG_PATH
    if not cfg_path.exists():
        return MeshConfig()
    with open(cfg_path, "r", encoding="utf-8") as f:
        raw = yaml.safe_load(f) or {}
    return _from_dict(raw)


def _from_dict(d: dict) -> MeshConfig:
    cfg = MeshConfig()
    if "role" in d:
        cfg.role = str(d["role"])
    if "model_path" in d:
        cfg.model_path = str(d["model_path"])
    if "node_id" in d:
        cfg.node_id = str(d["node_id"])

    if "coordinator" in d and isinstance(d["coordinator"], dict):
        c = d["coordinator"]
        if "port" in c:          cfg.coordinator.port = int(c["port"])
        if "bind" in c:          cfg.coordinator.bind = str(c["bind"])
        if "served_names" in c:  cfg.coordinator.served_names = list(c["served_names"])
        if "log_level" in c:     cfg.coordinator.log_level = str(c["log_level"])

    if "worker" in d and isinstance(d["worker"], dict):
        w = d["worker"]
        if "base_port" in w:     cfg.worker.base_port = int(w["base_port"])
        if "vram_fraction" in w: cfg.worker.vram_fraction = float(w["vram_fraction"])
        if "device" in w:        cfg.worker.device = str(w["device"])
        if "log_level" in w:     cfg.worker.log_level = str(w["log_level"])
        if "shards" in w and isinstance(w["shards"], list):
            cfg.worker.shards = [
                WorkerShard(int(s["layer_start"]), int(s["layer_end"]))
                for s in w["shards"]
            ]

    if "peers" in d and isinstance(d["peers"], list):
        cfg.peers = [
            PeerEntry(node_id=str(p["node_id"]), base_url=str(p["base_url"]))
            for p in d["peers"]
        ]

    if "fallback" in d and isinstance(d["fallback"], dict):
        f = d["fallback"]
        if "enabled" in f:           cfg.fallback.enabled = bool(f["enabled"])
        if "mode" in f:              cfg.fallback.mode = str(f["mode"])
        if "local_model_path" in f:  cfg.fallback.local_model_path = str(f["local_model_path"])

    if "tls" in d and isinstance(d["tls"], dict):
        t = d["tls"]
        if "enabled" in t:      cfg.tls.enabled = bool(t["enabled"])
        if "ca_cert" in t:      cfg.tls.ca_cert = str(t["ca_cert"])
        if "server_cert" in t:  cfg.tls.server_cert = str(t["server_cert"])
        if "server_key" in t:   cfg.tls.server_key = str(t["server_key"])
        if "client_cert" in t:  cfg.tls.client_cert = str(t["client_cert"])
        if "client_key" in t:   cfg.tls.client_key = str(t["client_key"])

    if "discovery" in d and isinstance(d["discovery"], dict):
        dc = d["discovery"]
        if "enabled" in dc:             cfg.discovery.enabled = bool(dc["enabled"])
        if "refresh_interval_s" in dc:  cfg.discovery.refresh_interval_s = float(dc["refresh_interval_s"])

    return cfg


def autoconfigure_local_demo(num_workers: int, num_layers: int,
                              model_path: str) -> MeshConfig:
    """Build a single-node demo config: this device runs both coordinator
    and `num_workers` worker subprocesses, each owning a contiguous
    range of layers. Used by `mycelium-ai start` when no mesh.yaml exists.
    """
    base, extra = divmod(num_layers, num_workers)
    cursor = 0
    shards = []
    for i in range(num_workers):
        span = base + (1 if i < extra else 0)
        shards.append(WorkerShard(cursor, cursor + span))
        cursor += span
    if cursor != num_layers:
        raise ValueError(f"shard math: {cursor} != {num_layers}")

    return MeshConfig(
        role="both",
        model_path=model_path,
        worker=WorkerConfig(
            base_port=7001,
            shards=shards,
            vram_fraction=max(0.1, (1.0 / num_workers) - 0.005),
            device="cuda:0",
        ),
    )
