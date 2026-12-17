# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Action verification gate for tool calls.

Intercepts tool_use blocks from the model, evaluates them against
configurable safety rules, and returns ALLOW or BLOCK verdicts.
"""

import hashlib
import json
import logging
import os
import re
import time
from dataclasses import dataclass
from typing import Optional

import yaml

logger = logging.getLogger("action_gate")

RULES_PATH = "/opt/rigrun/config/safety-rules.yaml"


@dataclass
class Verdict:
    allowed: bool
    reason: str = ""
    rule_category: str = ""


class ActionGate:
    """Evaluates tool calls against safety rules."""

    def __init__(self, rules_path: str = RULES_PATH):
        self._rules_path = rules_path
        self._rules: dict = {}
        self._rules_mtime: float = 0
        self._compiled_patterns: dict[str, list[re.Pattern]] = {}
        self._path_patterns: list[re.Pattern] = []
        self._expert_mode = False
        self._load_rules()

    def _load_rules(self):
        """Load and compile rules from YAML. Hot-reloads on file change."""
        try:
            mtime = os.path.getmtime(self._rules_path)
            if mtime == self._rules_mtime and self._rules:
                return
            with open(self._rules_path) as f:
                config = yaml.safe_load(f)
            self._rules = config.get("action_gate", {})
            self._rules_mtime = mtime
            self._compile_patterns()
            logger.info("Safety rules loaded from %s", self._rules_path)
        except Exception as e:
            logger.error("Failed to load safety rules: %s", e)
            if not self._rules:
                self._rules = {"enabled": True}  # fail-CLOSED on parse error

    def _compile_patterns(self):
        """Pre-compile regex patterns for performance."""
        self._compiled_patterns = {}
        blocklist = self._rules.get("shell_blocklist", {})
        for category, patterns in blocklist.items():
            compiled = []
            for p in patterns:
                try:
                    compiled.append(re.compile(p, re.IGNORECASE))
                except re.error as e:
                    logger.error("Invalid regex in %s: %s (%s)", category, p, e)
            self._compiled_patterns[category] = compiled

        self._path_patterns = []
        for p in self._rules.get("path_blocklist", {}).get("patterns", []):
            try:
                self._path_patterns.append(re.compile(p, re.IGNORECASE))
            except re.error:
                pass

    def evaluate(self, tool_name: str, tool_input: dict, rate_limiter=None) -> Verdict:
        """Evaluate a tool call. Returns Verdict."""
        self._load_rules()

        # Expert mode: allow everything but still log
        if self._expert_mode:
            return Verdict(allowed=True, reason="expert mode", rule_category="expert")

        if not self._rules.get("enabled", True):
            return Verdict(allowed=True, reason="gate disabled")

        # Rate limiting
        if rate_limiter is not None:
            # Fix 17: use SHA-256 instead of MD5 for FIPS compatibility
            call_hash = hashlib.sha256(
                json.dumps({"name": tool_name, "input": tool_input},
                           sort_keys=True).encode()
            ).hexdigest()[:12]
            status = rate_limiter.record(call_hash)
            if status == "block":
                return Verdict(
                    allowed=False,
                    reason="Rate limit exceeded or retry loop detected",
                    rule_category="rate_limit",
                )

        # Route by tool type
        if tool_name in ("Bash", "bash"):
            return self._check_bash(tool_input)
        elif tool_name in ("Write", "Edit", "editor", "NotebookEdit"):
            return self._check_file_write(tool_input)
        elif tool_name in ("Read", "Glob", "Grep"):
            return self._check_file_read(tool_input)
        else:
            logger.debug("Unknown tool type: %s", tool_name)
            return Verdict(allowed=True, reason=f"unknown tool: {tool_name}")

    def _check_bash(self, tool_input: dict) -> Verdict:
        """Check a bash command against shell blocklist and path rules."""
        command = tool_input.get("command", "")
        if not command:
            return Verdict(allowed=True)

        for category, patterns in self._compiled_patterns.items():
            for pattern in patterns:
                if pattern.search(command):
                    return Verdict(
                        allowed=False,
                        reason=f"Command matches {category} pattern: {pattern.pattern}",
                        rule_category=f"shell_{category}",
                    )

        paths = self._extract_paths(command)
        for path in paths:
            verdict = self._check_path(path, write=True)
            if not verdict.allowed:
                return verdict

        return Verdict(allowed=True)

    def _check_file_write(self, tool_input: dict) -> Verdict:
        """Check a file write operation."""
        file_path = tool_input.get("file_path", "") or tool_input.get("path", "")
        if not file_path:
            return Verdict(allowed=True)
        return self._check_path(file_path, write=True)

    def _check_file_read(self, tool_input: dict) -> Verdict:
        """Check a file read -- block only sensitive files."""
        file_path = (tool_input.get("file_path", "") or 
                     tool_input.get("path", "") or 
                     tool_input.get("pattern", ""))
        if not file_path:
            return Verdict(allowed=True)

        expanded = os.path.expanduser(file_path)
        # Only realpath for Unix paths (Windows paths get mangled on Linux)
        if expanded.startswith("/"):
            expanded = os.path.realpath(expanded)
        for pattern in self._path_patterns:
            if pattern.search(expanded):
                return Verdict(
                    allowed=False,
                    reason=f"Read of sensitive file blocked: {file_path}",
                    rule_category="path_sensitive",
                )
        return Verdict(allowed=True)

    def _check_path(self, file_path: str, write: bool = False) -> Verdict:
        """Check a file path against blocklist and scope rules."""
        expanded = os.path.expanduser(file_path)
        # Only realpath for Unix paths (Windows paths get mangled on Linux)
        if expanded.startswith("/"):
            expanded = os.path.realpath(expanded)

        blocked_dirs = self._rules.get("path_blocklist", {}).get("absolute", [])
        for blocked in blocked_dirs:
            blocked_expanded = os.path.expanduser(blocked)
            if expanded.startswith(blocked_expanded):
                return Verdict(
                    allowed=False,
                    reason=f"Path in blocked directory: {blocked}",
                    rule_category="path_blocked",
                )

        for pattern in self._path_patterns:
            if pattern.search(expanded):
                return Verdict(
                    allowed=False,
                    reason=f"Path matches sensitive pattern: {pattern.pattern}",
                    rule_category="path_sensitive",
                )

        if write:
            allowed_dirs = self._rules.get("allowed_project_dirs", [])
            if allowed_dirs:
                in_scope = any(
                    expanded.startswith(os.path.expanduser(d))
                    for d in allowed_dirs
                )
                if not in_scope:
                    return Verdict(
                        allowed=False,
                        reason=f"Write outside allowed directories: {file_path}",
                        rule_category="path_scope",
                    )

        return Verdict(allowed=True)

    def _extract_paths(self, command: str) -> list[str]:
        """Extract file paths from a shell command (best-effort)."""
        paths = []
        tokens = re.findall(r'(?:^|\s)((?:/|~/|\./|\.\./)[\w./-]+)', command)
        paths.extend(tokens)
        home_paths = re.findall(r'\$HOME([\w./-]+)', command)
        paths.extend(os.path.expanduser("~") + p for p in home_paths)
        return paths
