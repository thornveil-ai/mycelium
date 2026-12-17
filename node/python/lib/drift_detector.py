# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Goal drift detection for coding agent sessions.

Tracks the semantic distance between the user's stated goal and
the agent's ongoing actions. Observational only -- logs drift
scores, never blocks.
"""

import logging
import os
import re
import time
from dataclasses import dataclass, field

logger = logging.getLogger("drift_detector")

# Stopwords for keyword extraction
_STOPWORDS = frozenset({
    "the", "a", "an", "is", "are", "was", "were", "be", "been", "being",
    "have", "has", "had", "do", "does", "did", "will", "would", "could",
    "should", "may", "might", "shall", "can", "need", "dare", "ought",
    "used", "to", "of", "in", "for", "on", "with", "at", "by", "from",
    "as", "into", "through", "during", "before", "after", "above", "below",
    "between", "out", "off", "over", "under", "again", "further", "then",
    "once", "here", "there", "when", "where", "why", "how", "all", "each",
    "every", "both", "few", "more", "most", "other", "some", "such", "no",
    "nor", "not", "only", "own", "same", "so", "than", "too", "very",
    "just", "because", "but", "and", "or", "if", "while", "that", "this",
    "it", "its", "i", "me", "my", "we", "our", "you", "your", "he", "him",
    "his", "she", "her", "they", "them", "their", "what", "which", "who",
    "whom", "these", "those", "am", "let", "please", "also", "about",
})

_PATH_RE = re.compile(r'(?:^|\s)((?:/|~/|\./|\.\./)[\w./-]+)')
_IDENTIFIER_RE = re.compile(r'\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b|\b[a-z]+(?:[A-Z][a-z0-9]+)+\b')


def extract_keywords(text: str) -> set[str]:
    """Extract meaningful keywords from text."""
    words = re.findall(r'\b\w+\b', text.lower())
    keywords = {w for w in words if w not in _STOPWORDS and len(w) > 2}
    identifiers = set(_IDENTIFIER_RE.findall(text))
    return keywords | identifiers


def extract_file_paths(text: str) -> set[str]:
    """Extract file paths from text."""
    return set(_PATH_RE.findall(text))


@dataclass
class ActionRecord:
    tool_name: str
    file_paths: set = field(default_factory=set)
    timestamp: float = field(default_factory=time.time)
    action_type: str = ""  # "read", "write", "execute"


class DriftDetector:
    """Detects goal drift in a coding session."""

    # Weights for drift signals
    W_SCOPE = 0.4
    W_RW_RATIO = 0.2
    W_VELOCITY = 0.2
    W_DIVERSITY = 0.2

    WINDOW = 10  # Recent actions to consider

    def __init__(self, session_goal):
        self.goal = session_goal

    def set_mission(self, text: str):
        """Set or update the session mission from user message."""
        self.goal.mission_text = text
        self.goal.mission_keywords = extract_keywords(text)
        self.goal.mission_file_paths = extract_file_paths(text)
        self.goal.actions = []
        self.goal.drift_scores = []
        self.goal.total_reads = 0
        self.goal.total_writes = 0

    def should_update_mission(self, new_user_msg: str) -> bool:
        """Check if a new user message changes the mission substantially."""
        if not self.goal.mission_text:
            return True
        new_kw = extract_keywords(new_user_msg)
        if not self.goal.mission_keywords:
            return True
        overlap = len(new_kw & self.goal.mission_keywords)
        total = len(new_kw | self.goal.mission_keywords)
        if total == 0:
            return False
        similarity = overlap / total
        return similarity < 0.3  # Less than 30% overlap = new mission

    def record_action(self, tool_name: str, tool_input: dict):
        """Record a tool action and compute drift."""
        file_paths = set()
        action_type = "execute"

        if tool_name in ("Bash", "bash"):
            action_type = "execute"
            cmd = tool_input.get("command", "")
            file_paths = extract_file_paths(cmd)
        elif tool_name in ("Read", "Glob", "Grep"):
            action_type = "read"
            fp = tool_input.get("file_path", "") or tool_input.get("path", "") or tool_input.get("pattern", "")
            if fp:
                file_paths.add(fp)
        elif tool_name in ("Write", "Edit", "editor", "NotebookEdit"):
            action_type = "write"
            fp = tool_input.get("file_path", "") or tool_input.get("path", "")
            if fp:
                file_paths.add(fp)

        record = ActionRecord(
            tool_name=tool_name,
            file_paths=file_paths,
            action_type=action_type,
        )
        self.goal.actions.append(record)
        self.goal.files_touched.update(file_paths)

        if action_type == "read":
            self.goal.total_reads += 1
        elif action_type == "write":
            self.goal.total_writes += 1

        # Compute drift
        score = self._compute_drift()
        self.goal.drift_scores.append(score)
        return score

    def _compute_drift(self) -> float:
        """Compute composite drift score from four signals."""
        recent = self.goal.actions[-self.WINDOW:]
        if len(recent) < 3:
            return 0.0  # Not enough data

        scope = self._file_scope_creep(recent)
        rw = self._rw_ratio_shift()
        velocity = self._action_velocity(recent)
        diversity = self._file_diversity(recent)

        return (
            self.W_SCOPE * scope
            + self.W_RW_RATIO * rw
            + self.W_VELOCITY * velocity
            + self.W_DIVERSITY * diversity
        )

    def _file_scope_creep(self, recent: list[ActionRecord]) -> float:
        """Fraction of recently-touched files outside mission scope."""
        if not self.goal.mission_file_paths and not self.goal.mission_keywords:
            return 0.0

        recent_files = set()
        for a in recent:
            recent_files.update(a.file_paths)

        if not recent_files:
            return 0.0

        # A file is "in scope" if it shares a directory with a mission file
        # or its name contains a mission keyword
        mission_dirs = {os.path.dirname(p) for p in self.goal.mission_file_paths}
        in_scope = 0
        for f in recent_files:
            f_dir = os.path.dirname(f)
            f_name = os.path.basename(f).lower()
            if any(f_dir.startswith(md) for md in mission_dirs) or f in self.goal.mission_file_paths:
                in_scope += 1
            elif any(kw in f_name for kw in self.goal.mission_keywords):
                in_scope += 1

        out_of_scope = len(recent_files) - in_scope
        return min(1.0, out_of_scope / max(1, len(recent_files)))

    def _rw_ratio_shift(self) -> float:
        """Detect increasing write ratio over the session."""
        actions = self.goal.actions
        if len(actions) < 6:
            return 0.0

        mid = len(actions) // 2
        early = actions[:mid]
        late = actions[mid:]

        early_writes = sum(1 for a in early if a.action_type == "write")
        early_total = max(1, len(early))
        late_writes = sum(1 for a in late if a.action_type == "write")
        late_total = max(1, len(late))

        early_ratio = early_writes / early_total
        late_ratio = late_writes / late_total

        if early_ratio == 0:
            return min(1.0, late_ratio * 2)
        shift = (late_ratio - early_ratio) / max(0.01, early_ratio)
        return min(1.0, max(0.0, shift))

    def _action_velocity(self, recent: list[ActionRecord]) -> float:
        """Detect sudden bursts of rapid actions."""
        if len(recent) < 3:
            return 0.0

        now = time.time()
        recent_60s = [a for a in recent if now - a.timestamp < 60]
        all_actions = self.goal.actions

        if len(all_actions) < 5:
            return 0.0

        session_duration = max(1, now - all_actions[0].timestamp)
        avg_per_60s = len(all_actions) / session_duration * 60

        current_per_60s = len(recent_60s)
        if avg_per_60s == 0:
            return 0.0

        ratio = current_per_60s / max(1, avg_per_60s)
        # Sigmoid-like normalization
        return min(1.0, max(0.0, (ratio - 1.0) / 2.0))

    def _file_diversity(self, recent: list[ActionRecord]) -> float:
        """Detect touching too many unique files."""
        recent_files = set()
        for a in recent:
            recent_files.update(a.file_paths)

        mission_file_count = max(3, len(self.goal.mission_file_paths) * 2)
        return min(1.0, len(recent_files) / mission_file_count)

    @property
    def current_level(self) -> str:
        """Get current drift level as a string."""
        if not self.goal.drift_scores:
            return "normal"
        score = self.goal.drift_scores[-1]
        if score < 0.3:
            return "normal"
        elif score < 0.6:
            return "elevated"
        return "high"
