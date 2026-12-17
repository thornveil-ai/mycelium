# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Adapter Gossip Protocol — share LoRA adapters across the Mycelium mesh.

Each node trains LoRA adapters overnight and announces them to peers.
Interested peers request the weights, evaluate locally, and merge if
they improve performance. Adapters propagate via epidemic gossip.

Privacy: Only adapter weights (2-5MB) are shared, never raw training data.
"""

import hashlib
import json
import logging
import os
import shutil
import threading
import time
from dataclasses import asdict, dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Optional

import requests

logger = logging.getLogger(__name__)


# ---------------------------------------------------------------------------
# Data types
# ---------------------------------------------------------------------------

@dataclass
class AdapterMetadata:
    """Metadata for a shared LoRA adapter."""
    adapter_id: str               # SHA-256 of weights file
    method: str                   # dpo, simpo, grpo, iterative-dpo, aero
    base_model: str               # e.g. "Qwen3.5-122B-A10B-GPTQ-Int4"
    domain: str                   # e.g. "general", "code", "medical", "legal"
    loss: float                   # final training loss
    dataset_size: int             # number of preference pairs used
    created_at: str               # ISO-8601 timestamp
    file_size_bytes: int          # size of the adapter weights
    node_id: str                  # originating node
    lora_r: int = 16              # LoRA rank
    lora_alpha: int = 32          # LoRA alpha
    target_modules: list = field(default_factory=lambda: [
        "q_proj", "k_proj", "v_proj", "o_proj",
        "gate_proj", "up_proj", "down_proj",
    ])
    eval_perplexity: Optional[float] = None  # perplexity on originator's test set
    generation: int = 0           # how many gossip hops from origin


@dataclass
class GossipConfig:
    """Configuration for the gossip protocol."""
    store_dir: str = "~/.mycelium/adapters"
    max_transfers_per_hour: int = 5
    announce_interval_sec: int = 300       # 5 minutes
    min_improvement_pct: float = 2.0       # require 2% perplexity improvement
    max_adapter_age_days: int = 30
    max_store_size_mb: int = 500
    max_generation: int = 10               # stop propagating after 10 hops


# ---------------------------------------------------------------------------
# Adapter Store
# ---------------------------------------------------------------------------

class AdapterStore:
    """Local storage for LoRA adapters with metadata index."""

    def __init__(self, store_dir: str):
        self.store_dir = Path(os.path.expanduser(store_dir))
        self.store_dir.mkdir(parents=True, exist_ok=True)
        self.index_path = self.store_dir / "index.json"
        self._lock = threading.Lock()
        self._index: dict[str, AdapterMetadata] = {}
        self._load_index()

    def _load_index(self):
        if self.index_path.exists():
            with open(self.index_path) as f:
                raw = json.load(f)
            for aid, meta in raw.items():
                self._index[aid] = AdapterMetadata(**meta)

    def _save_index(self):
        raw = {aid: asdict(meta) for aid, meta in self._index.items()}
        with open(self.index_path, "w") as f:
            json.dump(raw, f, indent=2)

    def add(self, metadata: AdapterMetadata, weights_path: str) -> bool:
        """Add an adapter to the store. Returns True if added."""
        with self._lock:
            if metadata.adapter_id in self._index:
                return False
            dest = self.store_dir / metadata.adapter_id
            dest.mkdir(exist_ok=True)
            shutil.copy2(weights_path, dest / "adapter_model.safetensors")
            with open(dest / "metadata.json", "w") as f:
                json.dump(asdict(metadata), f, indent=2)
            self._index[metadata.adapter_id] = metadata
            self._save_index()
            logger.info(f"Stored adapter {metadata.adapter_id[:12]}... "
                        f"({metadata.method}, loss={metadata.loss:.4f})")
            return True

    def remove(self, adapter_id: str) -> bool:
        """Remove an adapter from the store."""
        with self._lock:
            if adapter_id not in self._index:
                return False
            dest = self.store_dir / adapter_id
            if dest.exists():
                shutil.rmtree(dest)
            del self._index[adapter_id]
            self._save_index()
            return True

    def get(self, adapter_id: str) -> Optional[AdapterMetadata]:
        """Get metadata for an adapter."""
        return self._index.get(adapter_id)

    def get_weights_path(self, adapter_id: str) -> Optional[str]:
        """Get the path to an adapter's weights file."""
        p = self.store_dir / adapter_id / "adapter_model.safetensors"
        return str(p) if p.exists() else None

    def list_all(self) -> list[AdapterMetadata]:
        """List all stored adapters."""
        return list(self._index.values())

    def list_by_domain(self, domain: str) -> list[AdapterMetadata]:
        """List adapters for a specific domain."""
        return [m for m in self._index.values() if m.domain == domain]

    def has(self, adapter_id: str) -> bool:
        return adapter_id in self._index

    def total_size_mb(self) -> float:
        return sum(m.file_size_bytes for m in self._index.values()) / (1024 * 1024)

    def prune_old(self, max_age_days: int):
        """Remove adapters older than max_age_days."""
        cutoff = datetime.now(timezone.utc).timestamp() - (max_age_days * 86400)
        to_remove = []
        for aid, meta in self._index.items():
            created = datetime.fromisoformat(meta.created_at).timestamp()
            if created < cutoff:
                to_remove.append(aid)
        for aid in to_remove:
            self.remove(aid)
            logger.info(f"Pruned old adapter {aid[:12]}...")


# ---------------------------------------------------------------------------
# Rate Limiter
# ---------------------------------------------------------------------------

class RateLimiter:
    """Simple sliding-window rate limiter."""

    def __init__(self, max_per_hour: int):
        self.max_per_hour = max_per_hour
        self._timestamps: list[float] = []
        self._lock = threading.Lock()

    def allow(self) -> bool:
        with self._lock:
            now = time.time()
            self._timestamps = [t for t in self._timestamps if now - t < 3600]
            if len(self._timestamps) >= self.max_per_hour:
                return False
            self._timestamps.append(now)
            return True

    def remaining(self) -> int:
        with self._lock:
            now = time.time()
            self._timestamps = [t for t in self._timestamps if now - t < 3600]
            return max(0, self.max_per_hour - len(self._timestamps))


# ---------------------------------------------------------------------------
# Gossip Announcer
# ---------------------------------------------------------------------------

class GossipAnnouncer:
    """Periodically announces local adapters to mesh peers."""

    def __init__(self, store: AdapterStore, peer_urls: list[str],
                 node_id: str, interval: int = 300):
        self.store = store
        self.peer_urls = peer_urls
        self.node_id = node_id
        self.interval = interval
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None

    def start(self):
        self._thread = threading.Thread(target=self._loop, daemon=True)
        self._thread.start()

    def stop(self):
        self._stop.set()
        if self._thread:
            self._thread.join(timeout=5)

    def _loop(self):
        while not self._stop.wait(self.interval):
            self._announce()

    def _announce(self):
        adapters = self.store.list_all()
        if not adapters:
            return
        # Only announce adapters we originated or recently acquired
        announcements = [asdict(a) for a in adapters if a.generation < 5]
        if not announcements:
            return

        for peer_url in self.peer_urls:
            try:
                resp = requests.post(
                    f"{peer_url}/gossip/adapters",
                    json={"node_id": self.node_id, "adapters": announcements},
                    timeout=10,
                )
                if resp.status_code == 200:
                    logger.debug(f"Announced {len(announcements)} adapters to {peer_url}")
            except Exception as e:
                logger.debug(f"Failed to announce to {peer_url}: {e}")


# ---------------------------------------------------------------------------
# Gossip Listener
# ---------------------------------------------------------------------------

class GossipListener:
    """Handles incoming adapter announcements and fetches interesting ones."""

    def __init__(self, store: AdapterStore, config: GossipConfig,
                 rate_limiter: RateLimiter, evaluator: "AdapterEvaluator"):
        self.store = store
        self.config = config
        self.rate_limiter = rate_limiter
        self.evaluator = evaluator

    def handle_announcement(self, node_id: str,
                            adapters: list[dict]) -> dict:
        """Process an incoming adapter announcement. Returns summary."""
        dominated = 0
        requested = 0
        skipped = 0

        for raw in adapters:
            meta = AdapterMetadata(**raw)

            # Skip if we already have it
            if self.store.has(meta.adapter_id):
                dominated += 1
                continue

            # Skip if too old or too many hops
            if meta.generation >= self.config.max_generation:
                skipped += 1
                continue

            # Skip if wrong base model
            # (In production, check compatibility more carefully)
            if not self._is_compatible(meta):
                skipped += 1
                continue

            # Skip if store is full
            if self.store.total_size_mb() >= self.config.max_store_size_mb:
                skipped += 1
                continue

            # Check rate limit
            if not self.rate_limiter.allow():
                logger.warning("Rate limit reached, skipping adapter fetch")
                skipped += 1
                continue

            # Fetch the adapter weights
            if self._fetch_and_evaluate(node_id, meta):
                requested += 1
            else:
                skipped += 1

        return {"dominated": dominated, "requested": requested, "skipped": skipped}

    def _is_compatible(self, meta: AdapterMetadata) -> bool:
        """Check if an adapter is compatible with our local model."""
        # For now, just check base model name matches
        # In production: check LoRA rank, target modules, etc.
        local_adapters = self.store.list_all()
        if not local_adapters:
            return True  # Accept anything if we have nothing
        return any(a.base_model == meta.base_model for a in local_adapters)

    def _fetch_and_evaluate(self, peer_node_id: str,
                            meta: AdapterMetadata) -> bool:
        """Fetch adapter weights from peer, evaluate, store if good."""
        # Find the peer URL (simplified — in production, use peer registry)
        peer_url = self._resolve_peer(peer_node_id)
        if not peer_url:
            return False

        try:
            resp = requests.get(
                f"{peer_url}/gossip/adapters/{meta.adapter_id}/weights",
                timeout=60,
                stream=True,
            )
            if resp.status_code != 200:
                return False

            # Save to temp file
            tmp_path = f"/tmp/adapter_{meta.adapter_id[:12]}.safetensors"
            with open(tmp_path, "wb") as f:
                for chunk in resp.iter_content(chunk_size=65536):
                    f.write(chunk)

            # Verify hash
            sha = hashlib.sha256()
            with open(tmp_path, "rb") as f:
                for chunk in iter(lambda: f.read(65536), b""):
                    sha.update(chunk)
            if sha.hexdigest() != meta.adapter_id:
                logger.warning(f"Hash mismatch for adapter from {peer_node_id}")
                os.unlink(tmp_path)
                return False

            # Evaluate
            if self.evaluator.should_merge(meta, tmp_path):
                # Increment generation before storing
                meta.generation += 1
                self.store.add(meta, tmp_path)
                os.unlink(tmp_path)
                logger.info(f"Accepted adapter {meta.adapter_id[:12]}... "
                            f"from {peer_node_id} (gen {meta.generation})")
                return True
            else:
                os.unlink(tmp_path)
                logger.info(f"Rejected adapter {meta.adapter_id[:12]}... "
                            f"(did not improve local performance)")
                return False

        except Exception as e:
            logger.error(f"Failed to fetch adapter from {peer_node_id}: {e}")
            return False

    def _resolve_peer(self, node_id: str) -> Optional[str]:
        """Resolve a node_id to a URL. Override in production."""
        # Placeholder — in production, query the PeerRegistry
        return None


# ---------------------------------------------------------------------------
# Adapter Evaluator
# ---------------------------------------------------------------------------

class AdapterEvaluator:
    """Evaluates received adapters on a local test set before merging."""

    def __init__(self, test_set_path: str, min_improvement_pct: float = 2.0):
        self.test_set_path = test_set_path
        self.min_improvement_pct = min_improvement_pct
        self._baseline_perplexity: Optional[float] = None

    def set_baseline(self, perplexity: float):
        """Set the current model's baseline perplexity."""
        self._baseline_perplexity = perplexity

    def should_merge(self, meta: AdapterMetadata, weights_path: str) -> bool:
        """Evaluate if merging this adapter would improve the local model.

        In production, this would:
        1. Load the adapter weights
        2. Merge temporarily with the current model
        3. Evaluate perplexity on the local test set
        4. Accept if improvement > min_improvement_pct

        For the prototype, we use the reported loss as a heuristic.
        """
        if self._baseline_perplexity is None:
            # No baseline — accept if the adapter's loss is reasonable
            return meta.loss < 1.0

        # Heuristic: lower loss likely means better adapter
        # Real implementation would do actual evaluation
        estimated_improvement = (self._baseline_perplexity - meta.loss) / self._baseline_perplexity * 100
        return estimated_improvement >= self.min_improvement_pct


# ---------------------------------------------------------------------------
# Gossip Protocol (top-level coordinator)
# ---------------------------------------------------------------------------

class AdapterGossipProtocol:
    """Top-level coordinator for the adapter gossip protocol."""

    def __init__(self, node_id: str, config: GossipConfig = None):
        self.node_id = node_id
        self.config = config or GossipConfig()
        self.store = AdapterStore(self.config.store_dir)
        self.rate_limiter = RateLimiter(self.config.max_transfers_per_hour)
        self.evaluator = AdapterEvaluator(
            test_set_path="~/.mycelium/test_set",
            min_improvement_pct=self.config.min_improvement_pct,
        )
        self.announcer = GossipAnnouncer(
            store=self.store,
            peer_urls=[],  # populated from peer registry
            node_id=self.node_id,
            interval=self.config.announce_interval_sec,
        )
        self.listener = GossipListener(
            store=self.store,
            config=self.config,
            rate_limiter=self.rate_limiter,
            evaluator=self.evaluator,
        )

    def start(self, peer_urls: list[str]):
        """Start the gossip protocol with known peers."""
        self.announcer.peer_urls = peer_urls
        self.announcer.start()
        self.store.prune_old(self.config.max_adapter_age_days)
        logger.info(f"Adapter gossip started with {len(peer_urls)} peers, "
                     f"{len(self.store.list_all())} local adapters")

    def stop(self):
        self.announcer.stop()

    def register_local_adapter(self, method: str, domain: str,
                                loss: float, dataset_size: int,
                                weights_path: str,
                                base_model: str = "Qwen3.5-122B-A10B-GPTQ-Int4"):
        """Register a locally-trained adapter for gossip sharing."""
        # Compute hash
        sha = hashlib.sha256()
        with open(weights_path, "rb") as f:
            for chunk in iter(lambda: f.read(65536), b""):
                sha.update(chunk)

        meta = AdapterMetadata(
            adapter_id=sha.hexdigest(),
            method=method,
            base_model=base_model,
            domain=domain,
            loss=loss,
            dataset_size=dataset_size,
            created_at=datetime.now(timezone.utc).isoformat(),
            file_size_bytes=os.path.getsize(weights_path),
            node_id=self.node_id,
            generation=0,  # we originated it
        )
        self.store.add(meta, weights_path)
        logger.info(f"Registered local adapter: {method}/{domain}, "
                     f"loss={loss:.4f}, {dataset_size} pairs")
