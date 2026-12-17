# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""HMAC-chained append-only audit log for chat completions.

Each chat completion produces one JSON line in ~/.mycelium/audit/chat.jsonl
that records: request id, timestamp, model name + mesh mode, prompt
hash, response hash, token counts, worker count at dispatch, expert
substitutions during generation, and an HMAC over (previous record's
HMAC || this record's canonical JSON).

Tamper-evidence: rewriting any past record (even by one byte) breaks
the chain at that point. /audit/verify walks the file and reports the
line number of the first broken link, or OK if the chain is intact.

This is the lightweight in-coordinator audit. Operators who need full
compliance-grade signing (Ed25519 receipts, Rekor / RFC 3161 anchoring,
multi-process safe writes, structured query) should run Signet in
front of the coordinator -- same pattern, same wire format, more
guarantees. See https://github.com/jeranaias/signet (Apache-2.0).
"""
from __future__ import annotations

import hashlib
import hmac
import json
import os
import secrets
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Optional


DEFAULT_DIR = Path.home() / ".mycelium" / "audit"
DEFAULT_LOG = DEFAULT_DIR / "chat.jsonl"
DEFAULT_KEY = DEFAULT_DIR / "key"


def _ensure_key(key_path: Path = DEFAULT_KEY) -> bytes:
    """Read the mesh audit key, generating it on first run.

    Stored mode 0600 so other local users can't read it. The key is
    per-mesh: distribute via the same invite-token flow as the TLS CA.
    Without the key, an attacker can replay records but cannot forge a
    valid HMAC against the chain.
    """
    key_path.parent.mkdir(parents=True, exist_ok=True)
    if key_path.exists():
        return key_path.read_bytes()
    key = secrets.token_bytes(32)
    key_path.write_bytes(key)
    try:
        os.chmod(key_path, 0o600)
    except OSError:
        pass
    return key


def _sha256_hex(s: str) -> str:
    return hashlib.sha256(s.encode("utf-8")).hexdigest()


def _canonical(record: dict) -> str:
    """Canonical JSON: sorted keys, no whitespace. Required for HMAC
    determinism across writers."""
    return json.dumps(record, sort_keys=True, separators=(",", ":"))


@dataclass
class AuditRecord:
    id: str                              # request id (chatcmpl-...)
    ts: float                            # unix epoch seconds
    model: str                           # served model name
    mode: str                            # mesh|degraded|local
    prompt_hash: str                     # sha256 of canonical prompt text
    completion_hash: str                 # sha256 of completion text
    prompt_tokens: int
    completion_tokens: int
    mesh_workers_at_dispatch: int        # worker count when request started
    substitutions: int                   # expert substitutions during gen
    prev_hmac: str = ""                  # HMAC of previous record
    hmac: str = ""                       # HMAC of this record


class AuditChain:
    """Append-only HMAC-chained audit log. Thread-safe via a single
    file lock; in-process only. Multi-process writers should use
    Signet's multi-process safe writer instead.

    Public API:
        chain.record(...)         -> append a record, return it
        chain.tail(n=20)          -> last n records as dicts
        chain.count()             -> total records
        chain.verify()            -> (ok, broken_line_number)
    """

    def __init__(
        self,
        log_path: Path = DEFAULT_LOG,
        key_path: Path = DEFAULT_KEY,
    ):
        self.log_path = log_path
        self.key_path = key_path
        self.log_path.parent.mkdir(parents=True, exist_ok=True)
        self._key = _ensure_key(self.key_path)
        self._lock = threading.Lock()
        # Cache last_hmac so we don't re-read the file on every record.
        self._last_hmac = self._scan_last_hmac()

    def _scan_last_hmac(self) -> str:
        if not self.log_path.exists():
            return ""
        # Read the file from the end, keeping only the last valid line.
        # For a chat-rate-limited endpoint, the file stays small enough
        # that a full read is fine; switching to an indexed log is
        # Signet's territory.
        last = ""
        with open(self.log_path, "r", encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if line:
                    last = line
        if not last:
            return ""
        try:
            return json.loads(last).get("hmac", "")
        except Exception:
            return ""

    def _hmac_for(self, record_without_hmac: dict) -> str:
        msg = (record_without_hmac["prev_hmac"] + _canonical(
            {k: v for k, v in record_without_hmac.items() if k != "hmac"}
        )).encode("utf-8")
        return hmac.new(self._key, msg, hashlib.sha256).hexdigest()

    def record(
        self,
        request_id: str,
        model: str,
        mode: str,
        prompt: str,
        completion: str,
        prompt_tokens: int,
        completion_tokens: int,
        mesh_workers_at_dispatch: int,
        substitutions: int,
    ) -> AuditRecord:
        rec = AuditRecord(
            id=request_id,
            ts=time.time(),
            model=model,
            mode=mode,
            prompt_hash=_sha256_hex(prompt),
            completion_hash=_sha256_hex(completion),
            prompt_tokens=prompt_tokens,
            completion_tokens=completion_tokens,
            mesh_workers_at_dispatch=mesh_workers_at_dispatch,
            substitutions=substitutions,
        )
        with self._lock:
            rec.prev_hmac = self._last_hmac
            d = rec.__dict__.copy()
            d["hmac"] = ""
            rec.hmac = self._hmac_for(d)
            d["hmac"] = rec.hmac
            with open(self.log_path, "a", encoding="utf-8") as f:
                f.write(_canonical(d) + "\n")
            self._last_hmac = rec.hmac
        return rec

    def tail(self, n: int = 20) -> list:
        if not self.log_path.exists():
            return []
        with open(self.log_path, "r", encoding="utf-8") as f:
            lines = f.readlines()
        recs = []
        for line in lines[-n:]:
            line = line.strip()
            if not line:
                continue
            try:
                recs.append(json.loads(line))
            except Exception:
                continue
        return recs

    def count(self) -> int:
        if not self.log_path.exists():
            return 0
        with open(self.log_path, "r", encoding="utf-8") as f:
            return sum(1 for ln in f if ln.strip())

    def verify(self) -> tuple:
        """Walk the chain, recompute each HMAC, return (ok, broken_line).

        broken_line is 1-based. Returns (True, 0) on a clean chain or
        empty file. Returns (False, n) when the n-th record's HMAC
        does not match its content + prev_hmac, or when prev_hmac
        does not match the previous record's hmac.
        """
        if not self.log_path.exists():
            return True, 0
        prev_hmac = ""
        line_no = 0
        with open(self.log_path, "r", encoding="utf-8") as f:
            for raw in f:
                line_no += 1
                raw = raw.strip()
                if not raw:
                    continue
                try:
                    rec = json.loads(raw)
                except Exception:
                    return False, line_no
                if rec.get("prev_hmac", "") != prev_hmac:
                    return False, line_no
                rec_no_hmac = {k: v for k, v in rec.items() if k != "hmac"}
                expected = self._hmac_for(rec_no_hmac)
                if expected != rec.get("hmac"):
                    return False, line_no
                prev_hmac = rec["hmac"]
        return True, 0
