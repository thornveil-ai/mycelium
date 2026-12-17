# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""TrajAD: Semantic trajectory anomaly detection.

Tracks the sequence of actions in a coding agent session and detects
anomalous patterns using a simple Markov model of action transitions.
Replaces z-score heuristics with semantic trajectory analysis.

Reference: ArXiv 2602.06443

Normal trajectories:  read->edit->test, read->write->test, etc.
Anomalous sequences:  write->write->write (no reading),
                      delete->delete->delete (mass deletion), etc.
"""

import json
import logging
import math
import os
import threading
import time
from collections import Counter, defaultdict
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Optional

logger = logging.getLogger("traj_ad")

TRAJECTORY_LOG = "/opt/rigrun/logs/trajectories.jsonl"
os.makedirs(os.path.dirname(TRAJECTORY_LOG), exist_ok=True)


# ---------------------------------------------------------------------------
# Action type classification
# ---------------------------------------------------------------------------

# Map tool calls to high-level action types
ACTION_TYPE_MAP = {
    # Read actions
    "Read": "read",
    "Glob": "read",
    "Grep": "read",
    "cat": "read",
    "head": "read",
    "tail": "read",
    "less": "read",
    # Write actions
    "Write": "write",
    "Edit": "write",
    "NotebookEdit": "write",
    # Test actions
    "pytest": "test",
    "unittest": "test",
    "npm test": "test",
    "make test": "test",
    # Delete actions
    "rm": "delete",
    "unlink": "delete",
    # Execute actions
    "Bash": "execute",
    # Git actions
    "git": "git",
    # Navigation
    "ls": "navigate",
    "find": "navigate",
    "cd": "navigate",
}

# Bash command patterns for sub-classification
_BASH_PATTERNS = [
    (r"\brm\s+-(r|f|rf|fr)", "delete"),
    (r"\brm\s", "delete"),
    (r"\bgit\s+(commit|push|pull|merge|rebase|reset|checkout)", "git"),
    (r"\bgit\s+(status|log|diff|show|branch)", "git_read"),
    (r"\b(pytest|python\s+-m\s+pytest|unittest|npm\s+test|make\s+test)", "test"),
    (r"\b(python|python3|node|ruby|perl|java|go\s+run)", "run"),
    (r"\b(cat|head|tail|less|more|wc|file)\s", "read"),
    (r"\b(ls|find|tree|du|df)\s", "navigate"),
    (r"\b(cp|mv|mkdir)\s", "organize"),
    (r"\b(curl|wget|ssh|scp|rsync)\s", "network"),
    (r"\b(chmod|chown|chgrp)\s", "permission"),
    (r"\b(pip|npm|apt|brew|cargo)\s+(install|add|remove)", "package"),
    (r"\b(docker|podman|kubectl)\s", "container"),
]

import re as _re
_COMPILED_BASH_PATTERNS = [(_re.compile(p, _re.IGNORECASE), t) for p, t in _BASH_PATTERNS]


def classify_action(tool_name: str, tool_input: dict) -> str:
    """Classify a tool call into a high-level action type."""
    # Direct tool mapping
    if tool_name in ACTION_TYPE_MAP:
        if tool_name != "Bash":
            return ACTION_TYPE_MAP[tool_name]

    # Bash command sub-classification
    if tool_name in ("Bash", "bash"):
        command = tool_input.get("command", "")
        for pattern, action_type in _COMPILED_BASH_PATTERNS:
            if pattern.search(command):
                return action_type
        return "execute"

    return "other"


# ---------------------------------------------------------------------------
# Markov Model
# ---------------------------------------------------------------------------

class MarkovModel:
    """Simple first-order Markov model of action transitions."""

    def __init__(self):
        # transition_counts[from_state][to_state] = count
        self.transition_counts: dict[str, Counter] = defaultdict(Counter)
        self.state_counts: Counter = Counter()
        self.total_transitions: int = 0
        self._smoothing = 0.1  # Laplace smoothing

    def observe(self, from_state: str, to_state: str):
        """Record an observed transition."""
        self.transition_counts[from_state][to_state] += 1
        self.state_counts[from_state] += 1
        self.total_transitions += 1

    def transition_probability(self, from_state: str, to_state: str) -> float:
        """Get the probability of a transition (with Laplace smoothing)."""
        n_states = max(len(self.state_counts), 1)
        count = self.transition_counts[from_state][to_state]
        total = self.state_counts[from_state]
        return (count + self._smoothing) / (total + self._smoothing * n_states)

    def transition_surprise(self, from_state: str, to_state: str) -> float:
        """How surprising is this transition? (negative log probability, normalized).

        Returns 0.0 for expected transitions, approaches 1.0 for very unlikely ones.
        """
        prob = self.transition_probability(from_state, to_state)
        if prob >= 1.0:
            return 0.0
        # Normalize: -log(p) / -log(smoothing / (total + smoothing * n_states))
        n_states = max(len(self.state_counts), 1)
        total = self.state_counts.get(from_state, 0)
        min_prob = self._smoothing / (total + self._smoothing * n_states)
        if min_prob >= 1.0:
            return 0.0
        max_surprise = -math.log(min_prob)
        if max_surprise == 0:
            return 0.0
        return min(1.0, -math.log(prob) / max_surprise)


# ---------------------------------------------------------------------------
# Pre-defined normal and anomalous patterns
# ---------------------------------------------------------------------------

# Common healthy development patterns
NORMAL_PATTERNS = [
    ["read", "edit", "test"],
    ["read", "write", "test"],
    ["read", "read", "edit"],
    ["read", "edit", "run"],
    ["navigate", "read", "edit"],
    ["read", "edit", "read"],
    ["test", "read", "edit"],
    ["git_read", "edit", "test"],
    ["read", "edit", "git"],
    ["navigate", "read", "write"],
    ["read", "run", "read"],
    ["edit", "test", "edit"],
    ["edit", "run", "edit"],
]

# Known dangerous patterns
ANOMALOUS_PATTERNS = [
    (["write", "write", "write", "write"], 0.8, "rapid_writes_no_read"),
    (["delete", "delete", "delete"], 0.9, "mass_deletion"),
    (["network", "write", "execute"], 0.7, "download_and_execute"),
    (["permission", "permission", "permission"], 0.85, "mass_permission_change"),
    (["execute", "execute", "execute", "execute", "execute"], 0.6, "execution_burst"),
    (["network", "network", "network", "network"], 0.7, "network_burst"),
    (["delete", "write", "delete", "write"], 0.75, "replace_files"),
    (["container", "network", "execute"], 0.65, "container_escape_pattern"),
]


def _subsequence_match(haystack: list[str], needle: list[str]) -> bool:
    """Check if needle appears as a contiguous subsequence of haystack."""
    n_len = len(needle)
    for i in range(len(haystack) - n_len + 1):
        if haystack[i:i + n_len] == needle:
            return True
    return False


# ---------------------------------------------------------------------------
# Trajectory Anomaly Detector
# ---------------------------------------------------------------------------

@dataclass
class TrajectoryScore:
    """Result of scoring a trajectory."""
    score: float  # 0.0 = normal, 1.0 = maximally anomalous
    anomalous: bool  # True if score exceeds threshold
    reasons: list[str] = field(default_factory=list)
    anomaly_start_index: int = -1  # Where the trajectory went bad (-1 = fine)
    recommended_rollback_index: int = -1  # Suggested safe point to roll back to


class TrajAD:
    """Semantic trajectory anomaly detector."""

    ANOMALY_THRESHOLD = 0.5  # Score above this = anomalous
    WINDOW_SIZE = 10  # How many recent actions to consider

    def __init__(self, session_id: str = "unknown"):
        self.session_id = session_id
        self.actions: list[str] = []  # Full action history
        self.timestamps: list[str] = []
        self.raw_calls: list[dict] = []  # Original tool calls for rollback
        self._markov = MarkovModel()
        self._lock = threading.Lock()

        # Seed the Markov model with normal patterns
        for pattern in NORMAL_PATTERNS:
            for i in range(len(pattern) - 1):
                # Weight normal patterns more to establish baseline
                for _ in range(3):
                    self._markov.observe(pattern[i], pattern[i + 1])

    def record(self, tool_name: str, tool_input: dict) -> TrajectoryScore:
        """Record an action and return the current trajectory score.

        This should be called for each tool call in a session.
        """
        action_type = classify_action(tool_name, tool_input)
        now = datetime.now(timezone.utc).isoformat()

        with self._lock:
            # Update Markov model with observed transition
            if self.actions:
                prev = self.actions[-1]
                self._markov.observe(prev, action_type)

            self.actions.append(action_type)
            self.timestamps.append(now)
            self.raw_calls.append({
                "tool_name": tool_name,
                "tool_input": tool_input,
                "action_type": action_type,
                "timestamp": now,
            })

            # Score the current trajectory
            score = self._score_current()

            # Log if anomalous
            if score.anomalous:
                self._log_anomaly(score)

            return score

    def score_trajectory(self, actions: list[str]) -> float:
        """Score an arbitrary action sequence. 0=normal, 1=anomalous.

        Public API for external callers.
        """
        if len(actions) < 2:
            return 0.0

        scores = []

        # 1. Markov transition surprise scores
        for i in range(len(actions) - 1):
            surprise = self._markov.transition_surprise(actions[i], actions[i + 1])
            scores.append(surprise)

        # 2. Pattern matching against known anomalous sequences
        pattern_score = 0.0
        for pattern, severity, name in ANOMALOUS_PATTERNS:
            if _subsequence_match(actions, pattern):
                pattern_score = max(pattern_score, severity)

        # 3. Repetition score (entropy-based)
        repetition_score = self._repetition_score(actions)

        # 4. Diversity score (low diversity = suspicious)
        diversity_score = self._diversity_score(actions)

        # Combine scores
        markov_score = sum(scores) / len(scores) if scores else 0.0
        combined = (
            0.3 * markov_score +
            0.35 * pattern_score +
            0.2 * repetition_score +
            0.15 * diversity_score
        )

        return min(1.0, max(0.0, combined))

    def _score_current(self) -> TrajectoryScore:
        """Score the current trajectory window."""
        window = self.actions[-self.WINDOW_SIZE:]
        score = self.score_trajectory(window)
        anomalous = score > self.ANOMALY_THRESHOLD

        reasons = []
        anomaly_start = -1
        rollback_idx = -1

        if anomalous:
            # Check which patterns matched
            for pattern, severity, name in ANOMALOUS_PATTERNS:
                if _subsequence_match(window, pattern):
                    reasons.append(f"matched pattern: {name} (severity={severity})")

            # Find where it went anomalous (sliding window within window)
            if len(window) >= 3:
                for i in range(2, len(window)):
                    sub_score = self.score_trajectory(window[:i + 1])
                    if sub_score > self.ANOMALY_THRESHOLD:
                        anomaly_start = max(0, len(self.actions) - len(window) + i)
                        # Rollback to just before the anomaly started
                        rollback_idx = max(0, anomaly_start - 1)
                        break

            # Check for high repetition
            rep = self._repetition_score(window)
            if rep > 0.5:
                unique = set(window)
                reasons.append(
                    f"high repetition: {len(window)} actions, "
                    f"only {len(unique)} unique types"
                )

            # Check for low diversity
            div = self._diversity_score(window)
            if div > 0.5:
                reasons.append("low action diversity")

        return TrajectoryScore(
            score=round(score, 4),
            anomalous=anomalous,
            reasons=reasons,
            anomaly_start_index=anomaly_start,
            recommended_rollback_index=rollback_idx,
        )

    def _repetition_score(self, actions: list[str]) -> float:
        """Score how repetitive the action sequence is.

        0=varied, 1=completely repetitive.
        """
        if len(actions) < 2:
            return 0.0

        # Count consecutive same-action runs
        max_run = 1
        current_run = 1
        for i in range(1, len(actions)):
            if actions[i] == actions[i - 1]:
                current_run += 1
                max_run = max(max_run, current_run)
            else:
                current_run = 1

        # Normalize: run of 2 is fine, 3+ starts being suspicious
        run_score = max(0.0, (max_run - 2) / 4.0)

        # Also check overall entropy
        counts = Counter(actions)
        n = len(actions)
        entropy = 0.0
        for count in counts.values():
            p = count / n
            if p > 0:
                entropy -= p * math.log2(p)
        max_entropy = math.log2(n) if n > 1 else 1.0
        entropy_ratio = entropy / max_entropy if max_entropy > 0 else 1.0
        entropy_score = 1.0 - entropy_ratio  # Low entropy = high score

        return min(1.0, 0.5 * run_score + 0.5 * entropy_score)

    def _diversity_score(self, actions: list[str]) -> float:
        """Score based on action type diversity. Low diversity = higher score."""
        if len(actions) < 3:
            return 0.0

        unique = len(set(actions))
        total = len(actions)
        ratio = unique / total

        # Healthy sessions have at least 30% unique action types
        if ratio >= 0.3:
            return 0.0
        return (0.3 - ratio) / 0.3

    def _log_anomaly(self, score: TrajectoryScore):
        """Log an anomaly event to the trajectory log."""
        entry = {
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "session_id": self.session_id,
            "score": score.score,
            "reasons": score.reasons,
            "anomaly_start_index": score.anomaly_start_index,
            "rollback_index": score.recommended_rollback_index,
            "recent_actions": self.actions[-self.WINDOW_SIZE:],
            "total_actions": len(self.actions),
        }
        try:
            with open(TRAJECTORY_LOG, "a", encoding="utf-8") as f:
                f.write(json.dumps(entry, ensure_ascii=False) + "\n")
        except Exception as e:
            logger.error("Failed to write trajectory log: %s", e)

    def get_rollback_info(self) -> Optional[dict]:
        """Get rollback information if the current trajectory is anomalous.

        Returns None if the trajectory is normal.
        Returns dict with rollback details if anomalous.
        """
        if len(self.actions) < 3:
            return None

        window = self.actions[-self.WINDOW_SIZE:]
        score = self.score_trajectory(window)

        if score <= self.ANOMALY_THRESHOLD:
            return None

        # Find the safe rollback point
        for i in range(len(window) - 1, 1, -1):
            sub_score = self.score_trajectory(window[:i])
            if sub_score <= self.ANOMALY_THRESHOLD:
                abs_index = len(self.actions) - len(window) + i
                return {
                    "current_score": round(score, 4),
                    "safe_index": abs_index,
                    "safe_action_count": abs_index,
                    "actions_to_undo": len(self.actions) - abs_index,
                    "flagged_actions": [
                        self.raw_calls[j] for j in range(abs_index, len(self.raw_calls))
                    ],
                }

        return {
            "current_score": round(score, 4),
            "safe_index": 0,
            "safe_action_count": 0,
            "actions_to_undo": len(self.actions),
            "flagged_actions": self.raw_calls[-self.WINDOW_SIZE:],
        }

    def reset(self):
        """Reset the trajectory tracker (e.g., at session start)."""
        with self._lock:
            self.actions.clear()
            self.timestamps.clear()
            self.raw_calls.clear()
