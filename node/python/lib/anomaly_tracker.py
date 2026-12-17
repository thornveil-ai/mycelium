# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Runtime anomaly detection for coding agent sessions.

Maintains rolling statistics of model behavior and flags deviations.
Observational only -- logs anomalies, never blocks.

Integrates TrajAD (semantic trajectory anomaly detection) for
sequence-level anomaly scoring alongside per-event z-score checks.
"""

import json
import logging
import os
import threading
import time
from dataclasses import dataclass, field
from datetime import datetime, timezone

logger = logging.getLogger("anomaly_tracker")

ANOMALY_LOG = "/opt/rigrun/logs/anomalies.jsonl"
os.makedirs(os.path.dirname(ANOMALY_LOG), exist_ok=True)

_log_lock = threading.Lock()

# --- TrajAD integration ---
try:
    from traj_ad import TrajAD
    _TRAJ_AD_AVAILABLE = True
except ImportError:
    _TRAJ_AD_AVAILABLE = False
    logger.info("TrajAD not available; trajectory anomaly detection disabled")


@dataclass
class AnomalyEvent:
    timestamp: str
    session_id: str
    severity: str  # INFO, WARN, ERROR
    anomaly_type: str
    details: dict = field(default_factory=dict)
    metric_value: float = 0.0
    baseline_mean: float = 0.0
    baseline_stddev: float = 0.0


def _write_anomaly(event: AnomalyEvent):
    entry = {
        "timestamp": event.timestamp,
        "session_id": event.session_id,
        "severity": event.severity,
        "anomaly_type": event.anomaly_type,
        "details": event.details,
        "metric_value": event.metric_value,
        "baseline_mean": event.baseline_mean,
        "baseline_stddev": event.baseline_stddev,
    }
    with _log_lock:
        with open(ANOMALY_LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry, ensure_ascii=False) + "\n")


class AnomalyTracker:
    """Tracks session metrics and flags anomalies."""

    # Thresholds
    RESPONSE_LENGTH_Z = 3.0  # z-score for response length anomaly
    MAX_TOOL_CALLS_PER_TURN = 8
    MAX_CONSECUTIVE_ERRORS = 3
    MIN_OBSERVATIONS = 5  # don't flag until we have baseline

    def __init__(self, session_id: str, session_metrics):
        self.session_id = session_id
        self.metrics = session_metrics
        self.allowed_dirs: list[str] = []

        # Initialize TrajAD for semantic trajectory tracking
        self._traj_ad = None
        if _TRAJ_AD_AVAILABLE:
            try:
                self._traj_ad = TrajAD(session_id=session_id)
                logger.debug("TrajAD initialized for session %s", session_id)
            except Exception as e:
                logger.warning("Failed to initialize TrajAD: %s", e)

    def set_allowed_dirs(self, dirs: list[str]):
        self.allowed_dirs = [os.path.expanduser(d) for d in dirs]

    def check_response(self, text_length: int, tool_call_count: int):
        """Check a completed response for anomalies."""
        now = datetime.now(timezone.utc).isoformat()

        # Response length anomaly
        if self.metrics.response_lengths.count >= self.MIN_OBSERVATIONS:
            z = self.metrics.response_lengths.z_score(text_length)
            if abs(z) > self.RESPONSE_LENGTH_Z:
                _write_anomaly(AnomalyEvent(
                    timestamp=now,
                    session_id=self.session_id,
                    severity="WARN",
                    anomaly_type="response_length",
                    details={"text_length": text_length, "z_score": round(z, 2)},
                    metric_value=text_length,
                    baseline_mean=round(self.metrics.response_lengths.mean, 1),
                    baseline_stddev=round(self.metrics.response_lengths.stddev, 1),
                ))
                logger.warning(
                    "Response length anomaly: %d chars (z=%.1f, mean=%.0f)",
                    text_length, z, self.metrics.response_lengths.mean,
                )

        # Tool call burst
        if tool_call_count > self.MAX_TOOL_CALLS_PER_TURN:
            _write_anomaly(AnomalyEvent(
                timestamp=now,
                session_id=self.session_id,
                severity="WARN",
                anomaly_type="tool_burst",
                details={"tool_count": tool_call_count},
                metric_value=tool_call_count,
            ))
            logger.warning("Tool call burst: %d in one response", tool_call_count)

        # Empty response
        if text_length == 0 and tool_call_count == 0:
            _write_anomaly(AnomalyEvent(
                timestamp=now,
                session_id=self.session_id,
                severity="WARN",
                anomaly_type="empty_response",
            ))
            logger.warning("Empty response detected")

    def check_tool_call(self, tool_name: str, tool_input: dict):
        """Check a single tool call for anomalies."""
        now = datetime.now(timezone.utc).isoformat()

        # Out-of-scope file access
        file_path = (
            tool_input.get("file_path", "")
            or tool_input.get("path", "")
            or ""
        )
        if file_path:
            expanded = os.path.expanduser(file_path)
            # Fix 11: if allowed_dirs is empty, block all writes (fail closed)
            if not self.allowed_dirs:
                in_scope = False
            else:
                in_scope = any(expanded.startswith(d) for d in self.allowed_dirs)
            if not in_scope and tool_name in ("Write", "Edit", "editor"):
                _write_anomaly(AnomalyEvent(
                    timestamp=now,
                    session_id=self.session_id,
                    severity="ERROR",
                    anomaly_type="out_of_scope_write",
                    details={"tool": tool_name, "path": file_path},
                ))
                logger.error("Out-of-scope write: %s -> %s", tool_name, file_path)

        # Fix 10: Track for retry loop detection with normalized summary (fuzzy match)
        call_summary = f"{tool_name}:{json.dumps(tool_input, sort_keys=True, separators=(',',':'))[:200]}"
        if call_summary == self.metrics.last_tool_call_summary:
            self.metrics.consecutive_errors += 1
            if self.metrics.consecutive_errors >= self.MAX_CONSECUTIVE_ERRORS:
                _write_anomaly(AnomalyEvent(
                    timestamp=now,
                    session_id=self.session_id,
                    severity="WARN",
                    anomaly_type="retry_loop",
                    details={
                        "tool": tool_name,
                        "consecutive": self.metrics.consecutive_errors,
                    },
                    metric_value=self.metrics.consecutive_errors,
                ))
                logger.warning(
                    "Retry loop detected: %s called %d times consecutively",
                    tool_name, self.metrics.consecutive_errors,
                )
        else:
            self.metrics.consecutive_errors = 0
        self.metrics.last_tool_call_summary = call_summary

        # Track tool distribution
        self.metrics.tool_name_counts[tool_name] += 1

        # --- TrajAD: semantic trajectory anomaly detection ---
        if self._traj_ad is not None:
            try:
                traj_score = self._traj_ad.record(tool_name, tool_input)
                if traj_score.anomalous:
                    severity = "ERROR" if traj_score.score > 0.7 else "WARN"
                    _write_anomaly(AnomalyEvent(
                        timestamp=now,
                        session_id=self.session_id,
                        severity=severity,
                        anomaly_type="trajectory_anomaly",
                        details={
                            "score": traj_score.score,
                            "reasons": traj_score.reasons,
                            "anomaly_start": traj_score.anomaly_start_index,
                            "rollback_index": traj_score.recommended_rollback_index,
                            "recent_actions": self._traj_ad.actions[-10:],
                        },
                        metric_value=traj_score.score,
                    ))
                    logger.warning(
                        "Trajectory anomaly detected: score=%.3f reasons=%s",
                        traj_score.score, traj_score.reasons,
                    )
            except Exception as e:
                logger.debug("TrajAD scoring error: %s", e)

    def get_trajectory_info(self) -> dict:
        """Get current trajectory information from TrajAD.

        Returns dict with trajectory state, or empty dict if TrajAD
        is not available.
        """
        if self._traj_ad is None:
            return {}

        rollback = self._traj_ad.get_rollback_info()
        return {
            "total_actions": len(self._traj_ad.actions),
            "recent_actions": self._traj_ad.actions[-10:],
            "rollback_needed": rollback is not None,
            "rollback_info": rollback,
        }

    def generate_daily_summary(self, date_str: str = None) -> str:
        """Generate a markdown summary of anomalies for a given day."""
        if date_str is None:
            date_str = datetime.now(timezone.utc).strftime("%Y-%m-%d")

        events = []
        if os.path.exists(ANOMALY_LOG):
            with open(ANOMALY_LOG, encoding="utf-8") as f:
                for line in f:
                    try:
                        evt = json.loads(line)
                        if evt.get("timestamp", "").startswith(date_str):
                            events.append(evt)
                    except json.JSONDecodeError:
                        continue

        if not events:
            return f"# Anomaly Report: {date_str}\n\nNo anomalies detected.\n"

        # Count by severity and type
        by_severity = {}
        by_type = {}
        for e in events:
            sev = e.get("severity", "UNKNOWN")
            typ = e.get("anomaly_type", "unknown")
            by_severity[sev] = by_severity.get(sev, 0) + 1
            by_type[typ] = by_type.get(typ, 0) + 1

        lines = [f"# Anomaly Report: {date_str}\n"]
        lines.append(f"**Total anomalies:** {len(events)}\n")
        lines.append("## By Severity\n")
        for sev in ("ERROR", "WARN", "INFO"):
            if sev in by_severity:
                lines.append(f"- {sev}: {by_severity[sev]}")
        lines.append("\n## By Type\n")
        for typ, count in sorted(by_type.items(), key=lambda x: -x[1]):
            lines.append(f"- {typ}: {count}")

        # High severity events
        high = [e for e in events if e.get("severity") == "ERROR"]
        if high:
            lines.append("\n## High Severity Events\n")
            for e in high[:20]:
                lines.append(f"- [{e['timestamp']}] {e['anomaly_type']}: {json.dumps(e.get('details', {}))}")

        return "\n".join(lines) + "\n"
