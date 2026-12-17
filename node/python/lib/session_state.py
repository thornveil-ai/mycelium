# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Shared session state management for proxy safety components.

All proxy-side components (action gate, drift detector, anomaly tracker)
share per-session state through SessionManager.
"""

import hashlib
import threading
import time
from collections import deque, Counter
from dataclasses import dataclass, field


class RollingStats:
    """Windowed mean/stddev."""

    def __init__(self, window_size: int = 50):
        self.values: deque = deque(maxlen=window_size)
        self.window_size = window_size

    def add(self, value: float):
        self.values.append(value)

    @property
    def count(self) -> int:
        return len(self.values)

    @property
    def mean(self) -> float:
        if not self.values:
            return 0.0
        return sum(self.values) / len(self.values)

    @property
    def stddev(self) -> float:
        if len(self.values) < 2:
            return 0.0
        m = self.mean
        variance = sum((v - m) ** 2 for v in self.values) / (len(self.values) - 1)
        return variance ** 0.5

    def z_score(self, value: float) -> float:
        sd = self.stddev
        if sd == 0:
            if abs(value - self.mean) > 0.001:
                return 100.0  # large anomaly score when no variance but value differs
            return 0.0
        return (value - self.mean) / sd


@dataclass
class RateLimiter:
    """Sliding window rate limiter for tool calls."""
    window_seconds: int = 60
    alert_threshold: int = 30
    block_threshold: int = 60
    max_identical_consecutive: int = 5

    timestamps: deque = field(default_factory=lambda: deque(maxlen=200))
    last_call_hash: str = ""
    identical_count: int = 0

    def record(self, call_hash: str) -> str:
        """Record a tool call. Returns 'allow', 'alert', or 'block'."""
        now = time.time()
        self.timestamps.append(now)

        # Prune old timestamps
        cutoff = now - self.window_seconds
        while self.timestamps and self.timestamps[0] < cutoff:
            self.timestamps.popleft()

        # Check identical consecutive
        if call_hash == self.last_call_hash:
            self.identical_count += 1
        else:
            self.identical_count = 1
            self.last_call_hash = call_hash

        if self.identical_count >= self.max_identical_consecutive:
            return "block"

        count = len(self.timestamps)
        if count >= self.block_threshold:
            return "block"
        if count >= self.alert_threshold:
            return "alert"
        return "allow"


@dataclass
class SessionGoal:
    """Tracks the stated mission and drift signals for a session."""
    mission_text: str = ""
    mission_keywords: set = field(default_factory=set)
    mission_file_paths: set = field(default_factory=set)
    actions: list = field(default_factory=list)
    drift_scores: list = field(default_factory=list)
    total_reads: int = 0
    total_writes: int = 0
    files_touched: set = field(default_factory=set)


@dataclass
class SessionMetrics:
    """Rolling statistics for anomaly detection."""
    response_lengths: RollingStats = field(default_factory=RollingStats)
    tool_calls_per_turn: RollingStats = field(default_factory=RollingStats)
    tool_name_counts: Counter = field(default_factory=Counter)
    unique_files_recent: set = field(default_factory=set)
    consecutive_errors: int = 0
    last_tool_call_summary: str = ""
    total_tool_calls: int = 0
    total_responses: int = 0


@dataclass
class SessionState:
    """Complete state for one coding session."""
    session_id: str
    created_at: float = field(default_factory=time.time)
    last_activity: float = field(default_factory=time.time)
    goal: SessionGoal = field(default_factory=SessionGoal)
    metrics: SessionMetrics = field(default_factory=SessionMetrics)
    rate_limiter: RateLimiter = field(default_factory=RateLimiter)


class SessionManager:
    """Thread-safe session store with automatic expiry."""

    EXPIRY_SECONDS = 1800  # 30 minutes idle

    def __init__(self):
        self._sessions: dict[str, SessionState] = {}
        self._lock = threading.Lock()
        self._cleanup_thread = threading.Thread(target=self._cleanup_loop, daemon=True)
        self._cleanup_thread.start()

    def get_or_create(self, session_id: str) -> SessionState:
        with self._lock:
            if session_id not in self._sessions:
                self._sessions[session_id] = SessionState(session_id=session_id)
            session = self._sessions[session_id]
            session.last_activity = time.time()
            return session

    def _cleanup_loop(self):
        while True:
            time.sleep(300)  # Every 5 minutes
            now = time.time()
            with self._lock:
                expired = [
                    sid for sid, s in self._sessions.items()
                    if now - s.last_activity > self.EXPIRY_SECONDS
                ]
                for sid in expired:
                    del self._sessions[sid]

    @property
    def active_count(self) -> int:
        with self._lock:
            return len(self._sessions)


def compute_session_id(messages: list[dict]) -> str:
    """Derive session ID from the first user message + daily bucket."""
    from datetime import datetime, timezone
    for msg in messages:
        if msg.get("role") == "user":
            content = msg.get("content", "")
            if isinstance(content, list):
                content = " ".join(
                    p.get("text", "") for p in content
                    if isinstance(p, dict) and p.get("type") == "text"
                )
            day = datetime.now(timezone.utc).strftime("%Y-%m-%d")
            return hashlib.sha256(f"{day}:{content}".encode()).hexdigest()[:32]  # Fix 19: 32-char IDs
    return "unknown"
