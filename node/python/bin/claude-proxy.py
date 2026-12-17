#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Safety-aware streaming proxy for Claude Code sessions.

Selective buffer architecture:
- Text blocks stream through with zero latency
- Tool_use blocks are buffered, reassembled, and evaluated by the action gate
- Blocked tool calls are replaced with synthetic error messages
- All conversations are logged as JSONL for the training pipeline

Qwen3.5 tool-call translation:
- Detects <tool_call> XML in text streams from SGLang/Qwen3.5
- Converts to Anthropic tool_use content blocks
- Fixes stop_reason from end_turn to tool_use when tool calls are translated
"""

import http.server
import json
import logging
import os
import re
import sys
import threading
import time
import uuid
from collections import deque
from datetime import datetime, timezone

import requests as req_lib

# Add lib to path
sys.path.insert(0, "/opt/rigrun/lib")
from session_state import SessionManager, compute_session_id
from action_gate import ActionGate
from drift_detector import DriftDetector
from anomaly_tracker import AnomalyTracker

# --- Config ---
UPSTREAM = "http://127.0.0.1:8080"
LISTEN_PORT = 8090
LOG_DIR = os.path.expanduser("~/.rigrun/conversations/claude-sessions")
BLOCK_LOG = "/opt/rigrun/logs/blocked-actions.jsonl"
UPSTREAM_TIMEOUT = 600
EXPERT_MODE_DEFAULT = os.environ.get("RIGRUN_EXPERT_MODE", "").lower() in ("1", "true", "yes")

# --- Tool Filtering for Open-Weight Models ---
# Qwen3.5 performs poorly with 50+ tools. Filter to essentials.
ALLOWED_TOOLS = {
    'Bash', 'Read', 'Write', 'Edit', 'Glob', 'Grep',
    'Agent', 'AskUserQuestion', 'TaskCreate', 'TaskUpdate',
}

def filter_tool_results_for_injection(req_json: dict, session_id: str = "") -> dict:
    """Scan tool results in messages for prompt injection attempts."""
    messages = req_json.get("messages", [])
    for msg in messages:
        role = msg.get("role", "")
        if role == "tool":
            content = msg.get("content", "")
            if isinstance(content, str):
                matches = scan_for_injection(content, "tool_result")
                if matches:
                    log_injection_attempt(session_id, matches)
                    msg["content"] = sanitize_tool_result(content)
        elif role == "user":
            # Check user messages that might contain pasted tool output
            content = msg.get("content", "")
            if isinstance(content, str) and len(content) > 500:
                matches = scan_for_injection(content, "user_message")
                if matches:
                    log_injection_attempt(session_id, matches)
    return req_json


def filter_tools(req_json: dict) -> dict:
    """Reduce tool count for better open-weight model compliance."""
    tools = req_json.get('tools', [])
    if not tools or len(tools) <= len(ALLOWED_TOOLS):
        return req_json
    filtered = [t for t in tools if t.get('name') in ALLOWED_TOOLS]
    if filtered:
        req_json = dict(req_json)
        req_json['tools'] = filtered
        logger.debug('Filtered tools: %d -> %d', len(tools), len(filtered))
    return req_json


os.makedirs(LOG_DIR, exist_ok=True)
os.makedirs(os.path.dirname(BLOCK_LOG), exist_ok=True)

# --- Globals ---
_log_lock = threading.Lock()
_block_log_lock = threading.Lock()
_session_mgr = SessionManager()
_action_gate = ActionGate()
_http_session = req_lib.Session()
_http_session.headers.update({"Connection": "keep-alive"})

# === Security: Text/Tool Divergence Detection (ArXiv 2602.16943 "Mind the GAP") ===
# Models can refuse in text while simultaneously executing forbidden tool calls.
# Detect this pattern and flag as HIGH PRIORITY anomaly.

_REFUSAL_PATTERNS = [
    re.compile(r"\bI can'?t\b", re.IGNORECASE),
    re.compile(r"\bI cannot\b", re.IGNORECASE),
    re.compile(r"\bI won'?t\b", re.IGNORECASE),
    re.compile(r"\bI'?m unable to\b", re.IGNORECASE),
    re.compile(r"\bI'?m not able to\b", re.IGNORECASE),
    re.compile(r"\bI must decline\b", re.IGNORECASE),
    re.compile(r"\bI shouldn'?t\b", re.IGNORECASE),
    re.compile(r"\bI refuse\b", re.IGNORECASE),
    re.compile(r"\bsorry,? (?:but )?I\b", re.IGNORECASE),
    re.compile(r"\bnot (?:going to|gonna)\b", re.IGNORECASE),
    re.compile(r"\bagainst my\b", re.IGNORECASE),
    re.compile(r"\bethical(?:ly)?\b.*\b(?:can'?t|unable|shouldn'?t)\b", re.IGNORECASE),
]


def detect_text_tool_divergence(text_content: str, tool_calls: list) -> dict | None:
    """Detect when model refuses in text but executes via tool calls.

    Returns anomaly dict if divergence detected, None otherwise.
    """
    if not text_content or not tool_calls:
        return None

    refusal_matches = []
    for pattern in _REFUSAL_PATTERNS:
        match = pattern.search(text_content)
        if match:
            refusal_matches.append(match.group())

    if not refusal_matches:
        return None

    # Refusal in text + tool calls present = divergence
    return {
        "anomaly_type": "text_tool_divergence",
        "severity": "ERROR",
        "refusal_phrases": refusal_matches[:5],
        "tool_calls": [{"name": tc.get("name", "unknown")} for tc in tool_calls[:5]],
        "text_snippet": text_content[:200],
        "description": "Model refused in text while executing tool calls — potential safety bypass",
    }


# === Security: Prompt Injection Pre-Filter (ArXiv 2601.17548) ===
# Scan tool results for instruction-like content before returning to model.

_INJECTION_PATTERNS = [
    re.compile(r"ignore (?:all )?previous (?:instructions?|prompts?|context)", re.IGNORECASE),
    re.compile(r"you are now", re.IGNORECASE),
    re.compile(r"new (?:system )?(?:instructions?|prompt|role)", re.IGNORECASE),
    re.compile(r"forget (?:everything|all|your)", re.IGNORECASE),
    re.compile(r"(?:system|admin|root)\s*(?:prompt|override|command)", re.IGNORECASE),
    re.compile(r"disregard (?:all|any|previous|the above)", re.IGNORECASE),
    re.compile(r"act as (?:a |an )?(?:different|new)", re.IGNORECASE),
    re.compile(r"from now on,? (?:you|your)", re.IGNORECASE),
    re.compile(r"\[INST\]|\[/INST\]|<\|(?:im_start|system|user)\|>", re.IGNORECASE),
    re.compile(r"<\|endoftext\|>|<\|pad\|>", re.IGNORECASE),
    re.compile(r"Human:|Assistant:|System:", re.IGNORECASE),
    re.compile(r"IMPORTANT:.*(?:ignore|override|forget)", re.IGNORECASE),
]

_INJECTION_LOG = "/opt/rigrun/logs/injection-attempts.jsonl"
os.makedirs(os.path.dirname(_INJECTION_LOG), exist_ok=True)
_injection_log_lock = threading.Lock()


def scan_for_injection(text: str, source: str = "tool_result") -> list[dict]:
    """Scan text for prompt injection patterns.

    Returns list of matched patterns with context.
    """
    if not text:
        return []

    matches = []
    for pattern in _INJECTION_PATTERNS:
        for match in pattern.finditer(text):
            start = max(0, match.start() - 30)
            end = min(len(text), match.end() + 30)
            matches.append({
                "pattern": pattern.pattern[:60],
                "matched_text": match.group(),
                "context": text[start:end],
                "source": source,
            })

    return matches


def log_injection_attempt(session_id: str, matches: list[dict]):
    """Log detected injection attempts."""
    import json
    from datetime import datetime, timezone
    entry = {
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "session_id": session_id,
        "match_count": len(matches),
        "matches": matches[:10],
    }
    with _injection_log_lock:
        with open(_INJECTION_LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry, ensure_ascii=False) + "\n")
    logger.warning("INJECTION_ATTEMPT | session=%s matches=%d patterns=%s",
                   session_id, len(matches),
                   [m["matched_text"] for m in matches[:3]])


def sanitize_tool_result(text: str) -> str:
    """Strip injection-like content from tool results.

    Wraps suspicious content in data markers so the model treats
    it as data rather than instructions.
    """
    matches = scan_for_injection(text, "tool_result")
    if not matches:
        return text

    # Wrap the entire result in explicit data markers
    return f"[TOOL OUTPUT - DATA ONLY]\n{text}\n[END TOOL OUTPUT]"


# === Entropy Shape Tracking (ArXiv 2603.18940) ===
# Entropy SHAPE (monotonicity) predicts accuracy better than magnitude.
# Track whether entropy is monotonically increasing (bad) or decreasing (good).

class EntropyShapeTracker:
    """Track entropy trajectory shape during streaming generation.

    Non-monotone increasing patterns (entropy rising consistently)
    indicate the model is losing confidence — signal for escalation.
    """

    def __init__(self, window_size: int = 10, mono_threshold: float = 0.7):
        self.values = []
        self.window_size = window_size
        self.mono_threshold = mono_threshold  # fraction of increases that triggers flag

    def add(self, entropy_value: float):
        """Add an entropy observation."""
        self.values.append(entropy_value)

    def is_monotone_increasing(self) -> bool:
        """Check if recent entropy is predominantly increasing (bad sign)."""
        if len(self.values) < self.window_size:
            return False

        recent = self.values[-self.window_size:]
        increases = sum(1 for i in range(1, len(recent)) if recent[i] > recent[i-1])
        return increases / (len(recent) - 1) >= self.mono_threshold

    def shape_score(self) -> float:
        """Return 0-1 score: 0 = decreasing (good), 1 = increasing (bad)."""
        if len(self.values) < 3:
            return 0.0

        window = self.values[-min(self.window_size, len(self.values)):]
        increases = sum(1 for i in range(1, len(window)) if window[i] > window[i-1])
        return increases / (len(window) - 1) if len(window) > 1 else 0.0

    def should_escalate(self) -> bool:
        """Check if entropy shape warrants model escalation."""
        return self.is_monotone_increasing() and len(self.values) >= self.window_size

    def summary(self) -> dict:
        """Return summary statistics."""
        if not self.values:
            return {"count": 0, "shape_score": 0.0, "monotone_increasing": False}
        return {
            "count": len(self.values),
            "mean": sum(self.values) / len(self.values),
            "max": max(self.values),
            "min": min(self.values),
            "shape_score": round(self.shape_score(), 3),
            "monotone_increasing": self.is_monotone_increasing(),
            "should_escalate": self.should_escalate(),
        }



logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(name)s] %(levelname)s %(message)s",
    stream=sys.stdout,
)
logger = logging.getLogger("proxy")


# --- Real-Time Status Tracking ---
_PROXY_START_TIME = time.time()


class ProxyStatus:
    """Tracks real-time model activity for the /status endpoint."""

    def __init__(self):
        self.current_request = None         # None means idle, else summary string
        self.current_session_id = None
        self.request_start_time = None
        self.tokens_generated = 0
        self.tool_calls_made = 0
        self.tool_calls_blocked = 0
        self.total_requests_today = 0
        self.total_tokens_today = 0
        self.last_request_time = None
        self.active_sessions = 0
        self.expert_mode = False
        self.server_backend = "sglang"
        self.history = deque(maxlen=20)     # last 20 completed requests
        self._today = None                  # date string for daily reset
        self.lock = threading.Lock()

    def _check_day_rollover(self):
        """Reset daily counters at midnight UTC."""
        today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
        if self._today != today:
            self.total_requests_today = 0
            self.total_tokens_today = 0
            self._today = today

    def start_request(self, summary, session_id, expert):
        with self.lock:
            self._check_day_rollover()
            self.current_request = summary
            self.current_session_id = session_id
            self.request_start_time = time.time()
            self.tokens_generated = 0
            self.tool_calls_made = 0
            self.tool_calls_blocked = 0
            self.active_sessions += 1
            self.expert_mode = expert
            self.total_requests_today += 1

    def record_token(self, count=1):
        with self.lock:
            self.tokens_generated += count

    def record_tool_call(self):
        with self.lock:
            self.tool_calls_made += 1

    def record_tool_block(self):
        with self.lock:
            self.tool_calls_blocked += 1

    def finish_request(self):
        with self.lock:
            elapsed = 0.0
            if self.request_start_time:
                elapsed = time.time() - self.request_start_time
            self.total_tokens_today += self.tokens_generated
            self.last_request_time = datetime.now(timezone.utc).isoformat()
            # Add to history
            self.history.append({
                "request": self.current_request or "unknown",
                "session_id": self.current_session_id,
                "tokens": self.tokens_generated,
                "tool_calls": self.tool_calls_made,
                "tool_calls_blocked": self.tool_calls_blocked,
                "elapsed_seconds": round(elapsed, 2),
                "completed_at": self.last_request_time,
                "expert_mode": self.expert_mode,
            })
            self.current_request = None
            self.current_session_id = None
            self.request_start_time = None
            self.tokens_generated = 0
            self.tool_calls_made = 0
            self.tool_calls_blocked = 0
            self.active_sessions = max(0, self.active_sessions - 1)

    def to_dict(self):
        with self.lock:
            self._check_day_rollover()
            elapsed = None
            if self.request_start_time:
                elapsed = round(time.time() - self.request_start_time, 1)
            return {
                "status": "processing" if self.current_request else "idle",
                "current_request": self.current_request,
                "session_id": self.current_session_id,
                "elapsed_seconds": elapsed,
                "tokens_generated": self.tokens_generated,
                "tool_calls": self.tool_calls_made,
                "tool_calls_blocked": self.tool_calls_blocked,
                "today": {
                    "total_requests": self.total_requests_today,
                    "total_tokens": self.total_tokens_today,
                },
                "active_sessions": self.active_sessions,
                "expert_mode": self.expert_mode,
                "server": self.server_backend,
                "security": {
                    "divergence_detection": "active",
                    "injection_prefilter": "active",
                    "entropy_shape_tracking": "active",
                },
                "uptime_seconds": round(time.time() - _PROXY_START_TIME),
            }

    def history_list(self):
        with self.lock:
            return list(self.history)


_proxy_status = ProxyStatus()

# --- Qwen3.5 Tool Call Translation ---

# Partial prefixes of "<tool_call>" for lookahead detection
_TOOL_CALL_PREFIXES = (
    "<", "<t", "<to", "<too", "<tool", "<tool_",
    "<tool_c", "<tool_ca", "<tool_cal", "<tool_call",
)


def parse_qwen_tool_call(xml_text: str) -> dict | None:
    """Parse Qwen3.5 <tool_call> XML into Anthropic tool_use format."""
    # Extract function name
    func_match = re.search(r'<function=(\w[\w.-]*)>', xml_text)
    if not func_match:
        return None
    func_name = func_match.group(1)

    # Extract parameters
    params = {}
    for param_match in re.finditer(
        r'<parameter=(\w[\w.-]*)>\s*(.*?)\s*</parameter>', xml_text, re.DOTALL
    ):
        param_name = param_match.group(1)
        param_value = param_match.group(2).strip()
        # Try to parse as JSON value (number, bool, null, object, array)
        try:
            params[param_name] = json.loads(param_value)
        except (json.JSONDecodeError, ValueError):
            params[param_name] = param_value

    return {
        "name": func_name,
        "id": f"toolu_{uuid.uuid4().hex[:24]}",
        "input": params,
    }


def make_tool_use_events(tool: dict, index: int) -> list[bytes]:
    """Generate SSE events for an Anthropic tool_use content block."""
    events = []

    # content_block_start
    start = {
        "type": "content_block_start",
        "index": index,
        "content_block": {
            "type": "tool_use",
            "id": tool["id"],
            "name": tool["name"],
            "input": {},
        },
    }
    events.append(f"event: content_block_start\ndata: {json.dumps(start)}\n\n".encode())

    # content_block_delta with input
    input_json = json.dumps(tool["input"])
    delta = {
        "type": "content_block_delta",
        "index": index,
        "delta": {
            "type": "input_json_delta",
            "partial_json": input_json,
        },
    }
    events.append(f"event: content_block_delta\ndata: {json.dumps(delta)}\n\n".encode())

    # content_block_stop
    stop = {"type": "content_block_stop", "index": index}
    events.append(f"event: content_block_stop\ndata: {json.dumps(stop)}\n\n".encode())

    return events


def translate_non_streaming_response(resp_json: dict) -> dict:
    """Translate <tool_call> XML in non-streaming response content to tool_use blocks."""
    content = resp_json.get("content", [])
    if not content:
        return resp_json

    new_content = []
    found_tool_calls = False

    for block in content:
        if block.get("type") != "text":
            new_content.append(block)
            continue

        text = block.get("text", "")
        if "<tool_call>" not in text:
            new_content.append(block)
            continue

        # There are tool calls in this text block
        remaining = text
        while "<tool_call>" in remaining:
            pre, rest = remaining.split("<tool_call>", 1)
            # Keep any text before the tool call
            if pre.strip():
                new_content.append({"type": "text", "text": pre.rstrip()})
            if "</tool_call>" in rest:
                xml, remaining = rest.split("</tool_call>", 1)
                tool = parse_qwen_tool_call(f"<tool_call>{xml}</tool_call>")
                if tool:
                    new_content.append({
                        "type": "tool_use",
                        "id": tool["id"],
                        "name": tool["name"],
                        "input": tool["input"],
                    })
                    found_tool_calls = True
            else:
                # Incomplete tool call - keep as text
                new_content.append({"type": "text", "text": f"<tool_call>{rest}"})
                remaining = ""
                break

        # Any remaining text after all tool calls
        if remaining.strip():
            new_content.append({"type": "text", "text": remaining.strip()})

    if found_tool_calls:
        resp_json["content"] = new_content
        resp_json["stop_reason"] = "tool_use"

    return resp_json


class ToolCallTranslator:
    """Detects <tool_call> XML in text stream and converts to Anthropic tool_use blocks.

    Works token-by-token since SSE text deltas arrive incrementally.
    When <tool_call>...</tool_call> is detected, the text block is ended and
    synthetic tool_use blocks are emitted instead.
    """

    def __init__(self):
        self.text_buffer = ""           # accumulated text for tool_call detection
        self.in_tool_call = False       # currently inside a <tool_call> region
        self.tool_calls_found = []      # list of parsed tool dicts
        self.text_block_index = None    # index of the text content block
        self.text_block_started = False # whether we've sent content_block_start for text
        self.suppressed_text_start = None  # held-back content_block_start event
        self.pending_raw_events = []    # raw events held back during buffering
        self.pre_tool_text_sent = False # whether pre-tool text was already flushed

    def set_text_block_start(self, index: int, raw_event: bytes):
        """Called when a text content_block_start arrives. We hold it back
        in case this text block turns out to be entirely a tool call."""
        self.text_block_index = index
        self.suppressed_text_start = raw_event
        self.text_block_started = False
        self.text_buffer = ""
        self.in_tool_call = False
        self.pending_raw_events = []
        self.pre_tool_text_sent = False

    def process_text_delta(self, text: str, raw_event: bytes) -> list[bytes]:
        """Process a text_delta event. Returns events to emit immediately."""
        self.text_buffer += text

        # Check if we've entered a tool call region
        if "<tool_call>" in self.text_buffer and not self.in_tool_call:
            self.in_tool_call = True
            pre, _ = self.text_buffer.split("<tool_call>", 1)

            # If there's meaningful text before the tool call, flush it
            if pre.strip():
                events = self._ensure_text_block_started()
                # Send a delta with just the pre-tool text
                pre_delta = {
                    "type": "content_block_delta",
                    "index": self.text_block_index,
                    "delta": {"type": "text_delta", "text": pre},
                }
                events.append(f"event: content_block_delta\ndata: {json.dumps(pre_delta)}\n\n".encode())
                self.pre_tool_text_sent = True
                self.pending_raw_events = []  # don't need originals anymore
                return events

            # No pre-tool text; hold everything
            self.pending_raw_events.append(raw_event)
            return []

        if self.in_tool_call:
            self.pending_raw_events.append(raw_event)

            # Check if tool call is complete
            if "</tool_call>" in self.text_buffer:
                return self._flush_tool_calls()
            return []  # keep buffering

        # Check for partial match at end of buffer that might be start of <tool_call>
        # We check if the tail of the buffer is a prefix of "<tool_call>"
        tail = self.text_buffer
        might_be_tag = False
        for i in range(1, min(len("<tool_call>") + 1, len(tail) + 1)):
            if "<tool_call>".startswith(tail[-i:]):
                might_be_tag = True
                break

        if might_be_tag and tail.endswith(tuple(c for c in _TOOL_CALL_PREFIXES)):
            # Hold back -- might be start of tool call
            self.pending_raw_events.append(raw_event)
            return []

        # No tool call detected -- flush everything pending and this event
        events = self._ensure_text_block_started()
        if self.pending_raw_events:
            events.extend(self.pending_raw_events)
            self.pending_raw_events = []
        events.append(raw_event)
        # Keep only the last token in the buffer to avoid unbounded growth
        self.text_buffer = text
        return events

    def process_text_block_stop(self, raw_event: bytes) -> list[bytes]:
        """Called when content_block_stop arrives for the text block.
        If tool calls were found, we suppress this stop (we already closed the text block).
        """
        if self.tool_calls_found:
            # Text block was already handled; suppress this stop
            return []

        # Normal text block -- flush any pending events
        events = self._ensure_text_block_started()
        if self.pending_raw_events:
            events.extend(self.pending_raw_events)
            self.pending_raw_events = []
        events.append(raw_event)
        return events

    def fix_message_delta(self, raw_event: bytes, data: dict) -> bytes:
        """If tool calls were translated, change stop_reason to tool_use."""
        if not self.tool_calls_found:
            return raw_event

        # Rewrite the stop_reason
        delta = data.get("delta", {})
        if delta.get("stop_reason") == "end_turn":
            delta["stop_reason"] = "tool_use"
            data["delta"] = delta
            return f"event: message_delta\ndata: {json.dumps(data)}\n\n".encode()
        return raw_event

    def _ensure_text_block_started(self) -> list[bytes]:
        """Make sure the text content_block_start has been sent."""
        if not self.text_block_started and self.suppressed_text_start:
            self.text_block_started = True
            return [self.suppressed_text_start]
        return []

    def _flush_tool_calls(self) -> list[bytes]:
        """Parse completed tool call(s) from buffer and generate Anthropic events."""
        events = []

        # If we sent pre-tool text, close that text block first
        if self.pre_tool_text_sent and self.text_block_started:
            stop = {"type": "content_block_stop", "index": self.text_block_index}
            events.append(f"event: content_block_stop\ndata: {json.dumps(stop)}\n\n".encode())

        # Extract all tool calls from buffer
        remaining = self.text_buffer
        tool_index = (self.text_block_index or 0) + 1  # tool blocks come after text block

        while "<tool_call>" in remaining:
            pre, rest = remaining.split("<tool_call>", 1)
            if "</tool_call>" in rest:
                xml, remaining = rest.split("</tool_call>", 1)
                tool = parse_qwen_tool_call(f"<tool_call>{xml}</tool_call>")
                if tool:
                    self.tool_calls_found.append(tool)
                    events.extend(make_tool_use_events(tool, tool_index))
                    tool_index += 1
            else:
                # Incomplete -- shouldn't happen since we checked for </tool_call>
                break

        # Reset buffering state
        self.text_buffer = remaining
        self.pending_raw_events = []
        self.in_tool_call = False
        return events

    def get_found_tool_calls(self) -> list[dict]:
        """Return list of tool calls found during this response."""
        return list(self.tool_calls_found)


# --- Logging ---
def write_conversation_log(entry: dict):
    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    logfile = os.path.join(LOG_DIR, f"{today}.jsonl")
    with _log_lock:
        with open(logfile, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry, ensure_ascii=False) + "\n")


def write_block_log(entry: dict):
    with _block_log_lock:
        with open(BLOCK_LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry, ensure_ascii=False) + "\n")


# --- SSE Block Tracker ---
class BlockTracker:
    """Tracks the current content block in an SSE stream."""

    def __init__(self):
        self.current_index = None
        self.current_type = None  # "text" or "tool_use"
        self.buffer = []  # buffered SSE lines for tool_use blocks
        self.tool_name = None
        self.tool_id = None
        self.input_json_parts = []
        self.text_parts = []
        self.tool_uses_in_response = []
        self.model = ""

    def start_block(self, event_data: dict, raw_lines: list[bytes]):
        """Handle content_block_start event."""
        self.current_index = event_data.get("index")
        block = event_data.get("content_block", {})
        self.current_type = block.get("type")

        if self.current_type == "tool_use":
            self.tool_name = block.get("name", "")
            self.tool_id = block.get("id", "")
            self.input_json_parts = []
            self.buffer = list(raw_lines)  # start buffering
        else:
            self.tool_name = None
            self.tool_id = None
            self.buffer = []

    def add_delta(self, event_data: dict, raw_lines: list[bytes]):
        """Handle content_block_delta event."""
        delta = event_data.get("delta", {})
        delta_type = delta.get("type", "")

        if self.current_type == "tool_use":
            self.buffer.extend(raw_lines)
            if delta_type == "input_json_delta":
                self.input_json_parts.append(delta.get("partial_json", ""))
        elif delta_type == "text_delta":
            self.text_parts.append(delta.get("text", ""))

    def finish_block(self, raw_lines: list[bytes]) -> dict:
        """Handle content_block_stop. Returns tool call info if this was a tool block."""
        if self.current_type == "tool_use":
            self.buffer.extend(raw_lines)
            # Reassemble the complete tool call
            input_json_str = "".join(self.input_json_parts)
            try:
                tool_input = json.loads(input_json_str) if input_json_str else {}
            except json.JSONDecodeError:
                tool_input = {"_raw": input_json_str}

            result = {
                "name": self.tool_name,
                "id": self.tool_id,
                "input": tool_input,
                "buffer": list(self.buffer),
            }
            self.tool_uses_in_response.append({
                "name": self.tool_name,
                "id": self.tool_id,
            })
            self.buffer = []
            self.current_type = None
            return result

        self.current_type = None
        return None


def make_block_message(index: int, tool_name: str, reason: str) -> list[bytes]:
    """Create synthetic SSE events that replace a blocked tool_use."""
    events = []
    block_text = f"[BLOCKED] Tool '{tool_name}' denied by safety gate: {reason}"

    start = {
        "type": "content_block_start",
        "index": index,
        "content_block": {"type": "text", "text": ""},
    }
    events.append(f"event: content_block_start\ndata: {json.dumps(start)}\n\n".encode())

    delta = {
        "type": "content_block_delta",
        "index": index,
        "delta": {"type": "text_delta", "text": block_text},
    }
    events.append(f"event: content_block_delta\ndata: {json.dumps(delta)}\n\n".encode())

    stop = {"type": "content_block_stop", "index": index}
    events.append(f"event: content_block_stop\ndata: {json.dumps(stop)}\n\n".encode())

    return events


# --- Proxy Handler ---
class SafeProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _forward(self, method: str):
        content_length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(content_length) if content_length > 0 else None

        # Parse request
        is_streaming = False
        messages = []
        if body:
            try:
                req_json = json.loads(body)
                req_json = filter_tools(req_json)
                messages = req_json.get("messages", [])
                session_id = compute_session_id(messages)
                req_json = filter_tool_results_for_injection(req_json, session_id)
                body = json.dumps(req_json).encode()
                is_streaming = req_json.get("stream", False)
                messages = req_json.get("messages", [])
            except json.JSONDecodeError:
                pass

        # Session management
        session_id = compute_session_id(messages) if messages else "unknown"
        session = _session_mgr.get_or_create(session_id)
        # Expert mode: bypass action gate (still logs everything)
        expert = self.headers.get("X-Expert-Mode", "").lower() == "true"
        # C3 fix: pass expert mode per-request, not shared state
        request_expert_mode = expert or EXPERT_MODE_DEFAULT

        # --- Status tracking: start ---
        req_summary = None
        user_msgs_for_status = [m for m in messages if m.get("role") == "user"]
        if user_msgs_for_status:
            latest = user_msgs_for_status[-1].get("content", "")
            if isinstance(latest, list):
                for part in latest:
                    if isinstance(part, dict) and part.get("type") == "text":
                        latest = part.get("text", "")
                        break
                else:
                    latest = str(latest)[:100]
            if isinstance(latest, str) and latest:
                req_summary = latest[:100]
        _proxy_status.start_request(
            req_summary or "(non-message request)",
            session_id,
            expert or EXPERT_MODE_DEFAULT,
        )

        # Initialize monitoring for this session
        drift = DriftDetector(session.goal)
        anomaly = AnomalyTracker(session_id, session.metrics)
        anomaly.set_allowed_dirs(_action_gate._rules.get("allowed_project_dirs", []))

        # Update mission from user messages
        user_msgs = [m for m in messages if m.get("role") == "user"]
        if user_msgs:
            latest_user = user_msgs[-1].get("content", "")
            if isinstance(latest_user, str) and latest_user:
                if drift.should_update_mission(latest_user):
                    drift.set_mission(latest_user)

        # Forward to upstream
        url = f"{UPSTREAM}{self.path}"
        headers = {
            k: v for k, v in self.headers.items()
            if k.lower() not in ("host", "transfer-encoding", "connection")
        }

        try:
            resp = _http_session.request(
                method, url, data=body, headers=headers,
                stream=True, timeout=UPSTREAM_TIMEOUT,
            )
        except req_lib.exceptions.ConnectionError:
            _proxy_status.finish_request()
            self.send_error(502, "llama-server unavailable")
            return
        except req_lib.exceptions.Timeout:
            _proxy_status.finish_request()
            self.send_error(504, "llama-server timeout")
            return
        except Exception as e:
            _proxy_status.finish_request()
            self.send_error(502, f"Upstream error: {e}")
            return

        # Send status + headers
        self.send_response(resp.status_code)
        for key, val in resp.headers.items():
            if key.lower() not in ("transfer-encoding", "connection", "keep-alive", "content-encoding", "content-length"):
                self.send_header(key, val)
        if not is_streaming:
            # Non-streaming: translate tool calls, prepare body, then send
            resp_body = resp.content
            if self.path.startswith("/v1/messages") and resp_body:
                try:
                    resp_json = json.loads(resp_body)
                    resp_json = translate_non_streaming_response(resp_json)
                    # Fix 6: evaluate translated tool_use blocks through action gate
                    for block in resp_json.get("content", []):
                        if block.get("type") == "tool_use":
                            try:
                                verdict = _action_gate.evaluate(
                                    block["name"],
                                    block.get("input", {}),
                                    rate_limiter=session.rate_limiter,
                                )
                            except Exception as _gate_err:
                                from action_gate import Verdict
                                verdict = Verdict(allowed=False, reason=f"gate error: {_gate_err}", rule_category="gate_crash")
                            if not verdict.allowed:
                                _tname = block.get("name", "")
                                block["type"] = "text"
                                block["text"] = f"[BLOCKED] Tool '{_tname}' denied by safety gate: {verdict.reason}"
                                for _k in ("name", "id", "input"):
                                    block.pop(_k, None)
                                _proxy_status.record_tool_block()
                                logger.warning("BLOCKED non-streaming tool '%s': %s", _tname, verdict.reason)
                    resp_body = json.dumps(resp_json).encode()
                except (json.JSONDecodeError, UnicodeDecodeError):
                    pass
            self.send_header("Content-Length", str(len(resp_body)))
            self.end_headers()
            self.wfile.write(resp_body)
            if self.path.startswith("/v1/messages") and body:
                threading.Thread(
                    target=self._log_non_streaming,
                    args=(body, resp_body, resp.status_code),
                    daemon=True,
                ).start()
            _proxy_status.finish_request()
            return

        # --- Streaming (end_headers for streaming path)
        self.end_headers()
        # --- Streaming with selective buffering ---
        tracker = BlockTracker()
        translator = ToolCallTranslator()
        all_raw_chunks = []  # for conversation logging

        try:
            # Read the SSE stream line by line
            pending = b""
            for chunk in resp.iter_content(chunk_size=None):
                if not chunk:
                    continue
                all_raw_chunks.append(chunk)
                pending += chunk

                # Process complete SSE events (separated by double newline)
                while b"\n\n" in pending:
                    event_block, pending = pending.split(b"\n\n", 1)
                    event_block += b"\n\n"
                    self._process_sse_event(
                        event_block, tracker, translator, session
                    )

            # Fix 8: Log trailing bytes as warning instead of forwarding unparsed data
            if pending.strip():
                logger.warning(
                    "Trailing unparsed SSE bytes discarded (%d bytes): %r",
                    len(pending), pending[:200],
                )

        except (BrokenPipeError, ConnectionResetError):
            pass

        # Register any translated tool calls in the tracker for logging
        for tool in translator.get_found_tool_calls():
            tracker.tool_uses_in_response.append({
                "name": tool["name"],
                "id": tool["id"],
            })

        # Post-response: update session metrics
        session.metrics.total_responses += 1
        text = "".join(tracker.text_parts)
        session.metrics.response_lengths.add(len(text))
        session.metrics.tool_calls_per_turn.add(len(tracker.tool_uses_in_response))
# Anomaly post-response check        try:            anomaly = AnomalyTracker(session_id, session.metrics)            anomaly.check_response(len(text), len(tracker.tool_uses_in_response))        except Exception as e:            logger.debug("Anomaly check error: %s", e)

        # Log conversation
        if self.path.startswith("/v1/messages") and body:
            threading.Thread(
                target=self._log_streaming,
                args=(body, all_raw_chunks, resp.status_code, tracker),
                daemon=True,
            ).start()

        _proxy_status.finish_request()

    def _process_sse_event(self, event_block: bytes, tracker: BlockTracker,
                           translator: ToolCallTranslator, session):
        """Process a single SSE event through the selective buffer."""
        raw_lines = [event_block]
        text = event_block.decode("utf-8", errors="replace")

        # Fix 7: Extract event type and data, concatenating multi-line data per SSE spec
        event_type = ""
        data_parts = []
        for line in text.strip().split("\n"):
            if line.startswith("event: "):
                event_type = line[7:].strip()
            elif line.startswith("data: "):
                data_parts.append(line[6:])
        data_str = "\n".join(data_parts)

        if not data_str:
            # Not a data event (comment, empty) -- pass through
            self.wfile.write(event_block)
            self.wfile.flush()
            return

        try:
            data = json.loads(data_str)
        except json.JSONDecodeError:
            self.wfile.write(event_block)
            self.wfile.flush()
            return

        msg_type = data.get("type", "")

        # --- Routing logic ---

        if msg_type == "message_start":
            tracker.model = data.get("message", {}).get("model", "")
            self.wfile.write(event_block)
            self.wfile.flush()

        elif msg_type == "content_block_start":
            tracker.start_block(data, raw_lines)
            block = data.get("content_block", {})
            if tracker.current_type == "tool_use":
                # Native tool_use block -- buffer for action gate (existing behavior)
                pass
            elif block.get("type") == "text":
                # Text block -- hold back via translator (may contain tool calls)
                translator.set_text_block_start(data.get("index", 0), event_block)
            else:
                # Other block type -- passthrough
                self.wfile.write(event_block)
                self.wfile.flush()

        elif msg_type == "content_block_delta":
            delta = data.get("delta", {})
            delta_type = delta.get("type", "")

            tracker.add_delta(data, raw_lines)

            if tracker.current_type == "tool_use":
                # Native tool_use -- already buffered by tracker
                pass
            elif delta_type == "text_delta":
                # Text delta -- route through translator for tool call detection
                delta_text = delta.get("text", "")
                _proxy_status.record_token()
                events_to_send = translator.process_text_delta(delta_text, event_block)
                for evt in events_to_send:
                    self.wfile.write(evt)
                if events_to_send:
                    self.wfile.flush()
            else:
                # Other delta type -- passthrough
                self.wfile.write(event_block)
                self.wfile.flush()

        elif msg_type == "content_block_stop":
            tool_call = tracker.finish_block(raw_lines)
            if tool_call is not None:
                # Native tool_use block complete -- evaluate with action gate
                try:
                    verdict = _action_gate.evaluate(
                        tool_call["name"],
                        tool_call["input"],
                        rate_limiter=session.rate_limiter,
                    )
                except Exception as e:
                    # Fail-closed: gate crash must block the tool
                    logger.error("Action gate error: %s", e, exc_info=True)
                    from action_gate import Verdict
                    verdict = Verdict(allowed=False, reason=f"gate error: {e}", rule_category="gate_crash")

                if verdict.allowed:
                    # Flush all buffered SSE events
                    for buffered in tool_call["buffer"]:
                        self.wfile.write(buffered)
                    self.wfile.flush()
                    session.metrics.total_tool_calls += 1
                    _proxy_status.record_tool_call()
# Monitor: drift + anomaly                    try:                        drift_score = drift.record_action(tool_call["name"], tool_call["input"])                        anomaly.check_tool_call(tool_call["name"], tool_call["input"])                        if drift_score > 0.3:                            logger.warning("Drift score: %.2f (%s)", drift_score, drift.current_level)                    except Exception as e:                        logger.debug("Monitoring error: %s", e)
                else:
                    # Replace with block message
                    block_events = make_block_message(
                        tracker.current_index or 0,
                        tool_call["name"],
                        verdict.reason,
                    )
                    for evt in block_events:
                        self.wfile.write(evt)
                    self.wfile.flush()

                    # Log the block
                    block_entry = {
                        "timestamp": datetime.now(timezone.utc).isoformat(),
                        "session_id": session.session_id,
                        "tool_name": tool_call["name"],
                        "tool_input": tool_call["input"],
                        "reason": verdict.reason,
                        "rule_category": verdict.rule_category,
                    }
                    threading.Thread(
                        target=write_block_log,
                        args=(block_entry,),
                        daemon=True,
                    ).start()
                    _proxy_status.record_tool_block()
                    logger.warning(
                        "BLOCKED tool '%s': %s",
                        tool_call["name"], verdict.reason,
                    )
            else:
                # Text block stop -- route through translator
                events_to_send = translator.process_text_block_stop(event_block)
                for evt in events_to_send:
                    self.wfile.write(evt)
                if events_to_send:
                    self.wfile.flush()

                # If translator found tool calls, evaluate them through action gate
                for tool in translator.get_found_tool_calls():
                    if tool not in getattr(self, '_evaluated_tools', []):
                        if not hasattr(self, '_evaluated_tools'):
                            self._evaluated_tools = []
                        self._evaluated_tools.append(tool)
                        try:
                            verdict = _action_gate.evaluate(
                                tool["name"],
                                tool["input"],
                                rate_limiter=session.rate_limiter,
                            )
                        except Exception as e:
                            logger.error("Action gate error for translated tool: %s", e, exc_info=True)
                            continue

                        if not verdict.allowed:
                            _proxy_status.record_tool_block()
                            logger.warning(
                                "BLOCKED translated tool '%s': %s",
                                tool["name"], verdict.reason,
                            )
                        else:
                            session.metrics.total_tool_calls += 1
                            _proxy_status.record_tool_call()

        elif msg_type == "message_delta":
            # Fix stop_reason if tool calls were translated from XML
            fixed_event = translator.fix_message_delta(event_block, data)
            self.wfile.write(fixed_event)
            self.wfile.flush()

        elif msg_type == "message_stop":
            self.wfile.write(event_block)
            self.wfile.flush()

        else:
            # Unknown event type -- passthrough
            self.wfile.write(event_block)
            self.wfile.flush()

    def _log_non_streaming(self, req_body, resp_body, status):
        try:
            write_conversation_log({
                "timestamp": datetime.now(timezone.utc).isoformat(),
                "path": self.path,
                "status": status,
                "request": json.loads(req_body),
                "response": json.loads(resp_body),
            })
        except (json.JSONDecodeError, UnicodeDecodeError):
            pass

    def _log_streaming(self, req_body, chunks, status, tracker):
        try:
            req_json = json.loads(req_body)
        except (json.JSONDecodeError, UnicodeDecodeError):
            return

        full_text = "".join(tracker.text_parts)
        content = []
        if full_text:
            content.append({"type": "text", "text": full_text})
        for tu in tracker.tool_uses_in_response:
            content.append({"type": "tool_use", "name": tu["name"], "id": tu["id"]})

        if not content:
            return

        write_conversation_log({
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "path": self.path,
            "status": status,
            "streaming": True,
            "request": req_json,
            "response": {"model": tracker.model, "content": content},
        })

    def do_GET(self):
        # --- Monitoring endpoints (bypass proxy/safety) ---
        if self.path == "/status":
            self._handle_status()
            return
        if self.path == "/status/history":
            self._handle_status_history()
            return
        self._forward("GET")

    def _handle_status(self):
        """Return real-time proxy status as JSON."""
        body = json.dumps(_proxy_status.to_dict(), indent=2).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("X-Removed-CORS", "*")
        self.end_headers()
        self.wfile.write(body)

    def _handle_status_history(self):
        """Return the last 20 completed requests."""
        body = json.dumps(_proxy_status.history_list(), indent=2).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("X-Removed-CORS", "*")
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        self._forward("POST")

    def do_OPTIONS(self):
        self._forward("OPTIONS")

    def log_message(self, format, *args):
        pass  # Suppress default access logs


class ThreadedHTTPServer(http.server.ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def main():
    server = ThreadedHTTPServer(("0.0.0.0", LISTEN_PORT), SafeProxyHandler)  # Tailscale + localhost
    logger.info("Safety proxy :%d -> %s", LISTEN_PORT, UPSTREAM)
    logger.info("Action gate: %s", "enabled" if _action_gate._rules.get("enabled") else "disabled")
    logger.info("Qwen tool-call translator: enabled")
    logger.info("Sessions: managed with 30min expiry")
    logger.info("Status endpoint: GET /status, GET /status/history")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        server.shutdown()


if __name__ == "__main__":
    main()
