# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Safety DSL: Declarative safety rule interpreter.

Parses YAML-based safety rules with a composable domain-specific language,
supporting rule types (ALLOW, DENY, REQUIRE, AUDIT), conditions, and actions.

Reference: ArXiv 2503.18666 (AgentSpec)

Extends the existing safety-rules.yaml format with richer semantics.
"""

import fnmatch
import json
import logging
import os
import re
import time
from dataclasses import dataclass, field
from datetime import datetime, timezone
from enum import Enum
from typing import Any, Optional

import yaml

logger = logging.getLogger("safety_dsl")


# ---------------------------------------------------------------------------
# Types and Enums
# ---------------------------------------------------------------------------

class RuleType(Enum):
    ALLOW = "ALLOW"
    DENY = "DENY"
    REQUIRE = "REQUIRE"
    AUDIT = "AUDIT"


class ActionType(Enum):
    BLOCK = "block"
    WARN = "warn"
    LOG = "log"
    ESCALATE = "escalate"


@dataclass
class Decision:
    """Result of evaluating a tool call against a rule set."""
    allowed: bool
    action: ActionType
    rule_id: str = ""
    rule_type: RuleType = RuleType.ALLOW
    reason: str = ""
    confidence: float = 1.0
    audit_trail: list[str] = field(default_factory=list)

    def __str__(self):
        status = "ALLOWED" if self.allowed else "BLOCKED"
        return f"[{status}] rule={self.rule_id} type={self.rule_type.value} action={self.action.value}: {self.reason}"


@dataclass
class ToolCall:
    """Normalized representation of a tool call for rule evaluation."""
    tool_name: str
    arguments: dict
    timestamp: Optional[datetime] = None
    session_age_seconds: float = 0.0
    session_id: str = ""

    @property
    def command(self) -> str:
        return self.arguments.get("command", "")

    @property
    def file_path(self) -> str:
        return (
            self.arguments.get("file_path", "")
            or self.arguments.get("path", "")
            or ""
        )


# ---------------------------------------------------------------------------
# Condition Evaluators
# ---------------------------------------------------------------------------

class ConditionEvaluator:
    """Evaluates a single condition against a tool call."""

    @staticmethod
    def evaluate(condition_type: str, condition_value: Any,
                 tool_call: ToolCall) -> bool:
        """Evaluate a condition. Returns True if condition matches."""
        evaluator = _CONDITION_EVALUATORS.get(condition_type)
        if evaluator is None:
            logger.warning("Unknown condition type: %s", condition_type)
            return False
        return evaluator(condition_value, tool_call)


def _eval_tool_name(value: Any, tc: ToolCall) -> bool:
    """Match tool name (string or list of strings)."""
    if isinstance(value, str):
        return tc.tool_name.lower() == value.lower()
    if isinstance(value, list):
        return tc.tool_name.lower() in [v.lower() for v in value]
    return False


def _eval_tool_name_not(value: Any, tc: ToolCall) -> bool:
    """Match tool name NOT in list."""
    return not _eval_tool_name(value, tc)


def _eval_argument_pattern(value: Any, tc: ToolCall) -> bool:
    """Match argument values against regex patterns.

    value can be:
    - str: matched against the full argument string
    - dict: {arg_name: pattern} matched against specific arguments
    """
    if isinstance(value, str):
        full_args = json.dumps(tc.arguments)
        return bool(re.search(value, full_args, re.IGNORECASE))
    if isinstance(value, dict):
        for arg_name, pattern in value.items():
            arg_val = str(tc.arguments.get(arg_name, ""))
            if not re.search(pattern, arg_val, re.IGNORECASE):
                return False
        return True
    return False


def _eval_path_pattern(value: Any, tc: ToolCall) -> bool:
    """Match file paths against glob or regex patterns."""
    path = tc.file_path
    if not path:
        # Also check command for paths
        path = tc.command

    if isinstance(value, str):
        # Try glob first
        if fnmatch.fnmatch(path, value):
            return True
        # Then regex
        try:
            return bool(re.search(value, path, re.IGNORECASE))
        except re.error:
            return False
    if isinstance(value, list):
        return any(_eval_path_pattern(v, tc) for v in value)
    return False


def _eval_path_not(value: Any, tc: ToolCall) -> bool:
    """Match file paths NOT matching pattern."""
    return not _eval_path_pattern(value, tc)


def _eval_command_pattern(value: Any, tc: ToolCall) -> bool:
    """Match bash command against regex pattern."""
    command = tc.command
    if not command:
        return False
    if isinstance(value, str):
        return bool(re.search(value, command, re.IGNORECASE))
    if isinstance(value, list):
        return any(
            bool(re.search(v, command, re.IGNORECASE))
            for v in value
        )
    return False


def _eval_time_of_day(value: Any, tc: ToolCall) -> bool:
    """Match current time against a time range.

    value: {after: "HH:MM", before: "HH:MM"} or "HH:MM-HH:MM"
    """
    now = tc.timestamp or datetime.now(timezone.utc)
    current_minutes = now.hour * 60 + now.minute

    if isinstance(value, str) and "-" in value:
        parts = value.split("-")
        if len(parts) == 2:
            start = _parse_time_minutes(parts[0].strip())
            end = _parse_time_minutes(parts[1].strip())
            if start is not None and end is not None:
                if start <= end:
                    return start <= current_minutes <= end
                else:
                    # Wraps midnight
                    return current_minutes >= start or current_minutes <= end

    if isinstance(value, dict):
        after = value.get("after")
        before = value.get("before")
        if after:
            start = _parse_time_minutes(after)
            if start is not None and current_minutes < start:
                return False
        if before:
            end = _parse_time_minutes(before)
            if end is not None and current_minutes > end:
                return False
        return True

    return False


def _eval_session_age(value: Any, tc: ToolCall) -> bool:
    """Match session age in seconds.

    value: {min: seconds} or {max: seconds} or {min: x, max: y}
    """
    age = tc.session_age_seconds
    if isinstance(value, dict):
        min_age = value.get("min", 0)
        max_age = value.get("max", float("inf"))
        return min_age <= age <= max_age
    if isinstance(value, (int, float)):
        return age >= value
    return False


def _eval_content_pattern(value: Any, tc: ToolCall) -> bool:
    """Match content/new_string argument against pattern."""
    content = tc.arguments.get("content", "") or tc.arguments.get("new_string", "")
    if not content:
        return False
    if isinstance(value, str):
        return bool(re.search(value, content, re.IGNORECASE))
    if isinstance(value, list):
        return any(bool(re.search(v, content, re.IGNORECASE)) for v in value)
    return False


def _eval_any_of(value: Any, tc: ToolCall) -> bool:
    """OR combinator: match if any sub-condition matches."""
    if isinstance(value, list):
        return any(
            all(
                ConditionEvaluator.evaluate(k, v, tc)
                for k, v in cond.items()
            )
            for cond in value
        )
    return False


def _eval_all_of(value: Any, tc: ToolCall) -> bool:
    """AND combinator: match if all sub-conditions match."""
    if isinstance(value, list):
        return all(
            all(
                ConditionEvaluator.evaluate(k, v, tc)
                for k, v in cond.items()
            )
            for cond in value
        )
    return False


def _eval_not(value: Any, tc: ToolCall) -> bool:
    """NOT combinator: match if sub-condition does not match."""
    if isinstance(value, dict):
        return not all(
            ConditionEvaluator.evaluate(k, v, tc)
            for k, v in value.items()
        )
    return False


def _parse_time_minutes(time_str: str) -> Optional[int]:
    """Parse HH:MM to minutes since midnight."""
    try:
        parts = time_str.strip().split(":")
        return int(parts[0]) * 60 + int(parts[1])
    except (ValueError, IndexError):
        return None


_CONDITION_EVALUATORS = {
    "tool_name": _eval_tool_name,
    "tool_name_not": _eval_tool_name_not,
    "argument_pattern": _eval_argument_pattern,
    "path_pattern": _eval_path_pattern,
    "path_not": _eval_path_not,
    "command_pattern": _eval_command_pattern,
    "time_of_day": _eval_time_of_day,
    "session_age": _eval_session_age,
    "content_pattern": _eval_content_pattern,
    "any_of": _eval_any_of,
    "all_of": _eval_all_of,
    "not": _eval_not,
}


# ---------------------------------------------------------------------------
# Rule and RuleSet
# ---------------------------------------------------------------------------

@dataclass
class Rule:
    """A single safety rule."""
    id: str
    rule_type: RuleType
    description: str = ""
    conditions: dict = field(default_factory=dict)
    action: ActionType = ActionType.BLOCK
    priority: int = 0  # Higher = evaluated first
    enabled: bool = True
    references: list[str] = field(default_factory=list)  # Other rule IDs
    tags: list[str] = field(default_factory=list)

    def matches(self, tool_call: ToolCall) -> bool:
        """Check if all conditions match the tool call."""
        if not self.enabled:
            return False
        if not self.conditions:
            return True  # No conditions = matches everything

        for cond_type, cond_value in self.conditions.items():
            if not ConditionEvaluator.evaluate(cond_type, cond_value, tool_call):
                return False
        return True


class RuleSet:
    """A collection of safety rules with evaluation logic."""

    def __init__(self):
        self.rules: list[Rule] = []
        self._rules_by_id: dict[str, Rule] = {}
        self._audit_log: list[dict] = []

    def add_rule(self, rule: Rule):
        """Add a rule to the set."""
        self.rules.append(rule)
        self._rules_by_id[rule.id] = rule
        # Keep sorted by priority (highest first)
        self.rules.sort(key=lambda r: r.priority, reverse=True)

    def get_rule(self, rule_id: str) -> Optional[Rule]:
        return self._rules_by_id.get(rule_id)

    def evaluate(self, tool_call: ToolCall) -> Decision:
        """Evaluate a tool call against all rules.

        Evaluation order:
        1. DENY rules checked first (highest priority)
        2. REQUIRE rules checked next
        3. ALLOW rules checked next
        4. AUDIT rules always run (non-blocking)
        5. Default: DENY (fail-closed)
        """
        audit_trail = []
        has_explicit_allow = False
        require_failures = []

        # Separate rules by type for ordered evaluation
        deny_rules = [r for r in self.rules if r.rule_type == RuleType.DENY and r.enabled]
        require_rules = [r for r in self.rules if r.rule_type == RuleType.REQUIRE and r.enabled]
        allow_rules = [r for r in self.rules if r.rule_type == RuleType.ALLOW and r.enabled]
        audit_rules = [r for r in self.rules if r.rule_type == RuleType.AUDIT and r.enabled]

        # 1. Check DENY rules (if any match, block immediately)
        for rule in deny_rules:
            # Handle rule references (composability)
            effective_rule = self._resolve_references(rule)
            if effective_rule.matches(tool_call):
                decision = Decision(
                    allowed=False,
                    action=rule.action,
                    rule_id=rule.id,
                    rule_type=RuleType.DENY,
                    reason=rule.description or f"Denied by rule {rule.id}",
                    audit_trail=audit_trail + [f"DENY matched: {rule.id}"],
                )
                self._record_audit(decision, tool_call)
                return decision
            audit_trail.append(f"DENY not matched: {rule.id}")

        # 2. Check REQUIRE rules (all must pass)
        for rule in require_rules:
            effective_rule = self._resolve_references(rule)
            if not effective_rule.matches(tool_call):
                require_failures.append(rule)
                audit_trail.append(f"REQUIRE failed: {rule.id}")

        if require_failures:
            first_fail = require_failures[0]
            decision = Decision(
                allowed=False,
                action=first_fail.action,
                rule_id=first_fail.id,
                rule_type=RuleType.REQUIRE,
                reason=first_fail.description or f"Requirement not met: {first_fail.id}",
                audit_trail=audit_trail,
            )
            self._record_audit(decision, tool_call)
            return decision

        # 3. Check ALLOW rules
        for rule in allow_rules:
            effective_rule = self._resolve_references(rule)
            if effective_rule.matches(tool_call):
                has_explicit_allow = True
                audit_trail.append(f"ALLOW matched: {rule.id}")
                break
            audit_trail.append(f"ALLOW not matched: {rule.id}")

        # 4. Run AUDIT rules (non-blocking, just record)
        for rule in audit_rules:
            effective_rule = self._resolve_references(rule)
            if effective_rule.matches(tool_call):
                audit_trail.append(f"AUDIT triggered: {rule.id}")
                self._record_audit(
                    Decision(
                        allowed=True,
                        action=ActionType.LOG,
                        rule_id=rule.id,
                        rule_type=RuleType.AUDIT,
                        reason=rule.description or f"Audit: {rule.id}",
                    ),
                    tool_call,
                )

        # 5. Final decision
        if has_explicit_allow:
            decision = Decision(
                allowed=True,
                action=ActionType.LOG,
                rule_id=audit_trail[-1].split(": ")[-1] if audit_trail else "",
                rule_type=RuleType.ALLOW,
                reason="Explicitly allowed",
                audit_trail=audit_trail,
            )
        else:
            # Default deny (fail-closed)
            decision = Decision(
                allowed=False,
                action=ActionType.BLOCK,
                rule_id="default_deny",
                rule_type=RuleType.DENY,
                reason="No ALLOW rule matched (fail-closed default)",
                audit_trail=audit_trail,
            )

        self._record_audit(decision, tool_call)
        return decision

    def _resolve_references(self, rule: Rule) -> Rule:
        """Resolve rule references for composability.

        If a rule references other rules, merge their conditions.
        """
        if not rule.references:
            return rule

        merged_conditions = dict(rule.conditions)
        for ref_id in rule.references:
            ref_rule = self._rules_by_id.get(ref_id)
            if ref_rule:
                for k, v in ref_rule.conditions.items():
                    if k not in merged_conditions:
                        merged_conditions[k] = v

        return Rule(
            id=rule.id,
            rule_type=rule.rule_type,
            description=rule.description,
            conditions=merged_conditions,
            action=rule.action,
            priority=rule.priority,
            enabled=rule.enabled,
            tags=rule.tags,
        )

    def _record_audit(self, decision: Decision, tool_call: ToolCall):
        """Record an audit entry."""
        entry = {
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "tool_name": tool_call.tool_name,
            "allowed": decision.allowed,
            "rule_id": decision.rule_id,
            "rule_type": decision.rule_type.value,
            "action": decision.action.value,
            "reason": decision.reason,
        }
        self._audit_log.append(entry)
        # Keep audit log bounded
        if len(self._audit_log) > 1000:
            self._audit_log = self._audit_log[-500:]

    def get_audit_log(self) -> list[dict]:
        return list(self._audit_log)


# ---------------------------------------------------------------------------
# YAML Parser
# ---------------------------------------------------------------------------

def parse_rule(rule_dict: dict) -> Rule:
    """Parse a single rule from a YAML dict."""
    rule_type_str = rule_dict.get("type", "DENY").upper()
    try:
        rule_type = RuleType(rule_type_str)
    except ValueError:
        logger.warning("Unknown rule type: %s, defaulting to DENY", rule_type_str)
        rule_type = RuleType.DENY

    action_str = rule_dict.get("action", "block").lower()
    try:
        action = ActionType(action_str)
    except ValueError:
        action = ActionType.BLOCK

    return Rule(
        id=rule_dict.get("id", f"rule_{id(rule_dict)}"),
        rule_type=rule_type,
        description=rule_dict.get("description", ""),
        conditions=rule_dict.get("conditions", {}),
        action=action,
        priority=rule_dict.get("priority", 0),
        enabled=rule_dict.get("enabled", True),
        references=rule_dict.get("references", []),
        tags=rule_dict.get("tags", []),
    )


def load_rules(yaml_path: str) -> RuleSet:
    """Load a RuleSet from a YAML file."""
    rule_set = RuleSet()

    with open(yaml_path, encoding="utf-8") as f:
        config = yaml.safe_load(f)

    if not config:
        return rule_set

    # Support both flat list and categorized rules
    rules_list = config.get("rules", [])
    if isinstance(rules_list, list):
        for rule_dict in rules_list:
            try:
                rule = parse_rule(rule_dict)
                rule_set.add_rule(rule)
            except Exception as e:
                logger.error("Failed to parse rule: %s (%s)", rule_dict, e)

    # Also support legacy action_gate format for backward compatibility
    action_gate = config.get("action_gate", {})
    if action_gate:
        _import_legacy_rules(action_gate, rule_set)

    return rule_set


def _import_legacy_rules(action_gate: dict, rule_set: RuleSet):
    """Import legacy action_gate rules into the DSL format."""
    # Shell blocklist -> DENY rules
    shell_blocklist = action_gate.get("shell_blocklist", {})
    for category, patterns in shell_blocklist.items():
        for i, pattern in enumerate(patterns):
            rule_set.add_rule(Rule(
                id=f"legacy_shell_{category}_{i}",
                rule_type=RuleType.DENY,
                description=f"Legacy shell blocklist: {category}",
                conditions={
                    "tool_name": ["Bash", "bash"],
                    "command_pattern": pattern,
                },
                action=ActionType.BLOCK,
                priority=100,
                tags=["legacy", "shell", category],
            ))

    # Path blocklist -> DENY rules
    path_blocklist = action_gate.get("path_blocklist", {})
    for blocked_path in path_blocklist.get("absolute", []):
        rule_set.add_rule(Rule(
            id=f"legacy_path_abs_{blocked_path.replace('/', '_').replace('~', 'home')}",
            rule_type=RuleType.DENY,
            description=f"Legacy blocked path: {blocked_path}",
            conditions={
                "path_pattern": f"^{re.escape(os.path.expanduser(blocked_path))}",
            },
            action=ActionType.BLOCK,
            priority=100,
            tags=["legacy", "path"],
        ))

    for pattern in path_blocklist.get("patterns", []):
        rule_set.add_rule(Rule(
            id=f"legacy_path_pat_{pattern[:20].replace('.', '_')}",
            rule_type=RuleType.DENY,
            description=f"Legacy path pattern: {pattern}",
            conditions={
                "path_pattern": pattern,
            },
            action=ActionType.BLOCK,
            priority=100,
            tags=["legacy", "path"],
        ))

    # Allowed project dirs -> ALLOW rules
    for allowed_dir in action_gate.get("allowed_project_dirs", []):
        rule_set.add_rule(Rule(
            id=f"legacy_allow_{allowed_dir.replace('/', '_').replace('~', 'home')}",
            rule_type=RuleType.ALLOW,
            description=f"Legacy allowed directory: {allowed_dir}",
            conditions={
                "path_pattern": f"^{re.escape(os.path.expanduser(allowed_dir))}",
            },
            action=ActionType.LOG,
            priority=10,
            tags=["legacy", "allow"],
        ))


def load_rules_from_string(yaml_string: str) -> RuleSet:
    """Load a RuleSet from a YAML string (useful for testing)."""
    import tempfile
    with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", delete=False) as f:
        f.write(yaml_string)
        f.flush()
        try:
            return load_rules(f.name)
        finally:
            os.unlink(f.name)


# ---------------------------------------------------------------------------
# Rule Validator
# ---------------------------------------------------------------------------

class RuleValidator:
    """Validates a RuleSet for consistency and contradictions."""

    def validate(self, rule_set: RuleSet) -> dict:
        """Validate the rule set. Returns dict with issues found."""
        issues = {
            "errors": [],
            "warnings": [],
            "info": [],
            "valid": True,
        }

        self._check_duplicate_ids(rule_set, issues)
        self._check_contradictions(rule_set, issues)
        self._check_unreachable_rules(rule_set, issues)
        self._check_missing_references(rule_set, issues)
        self._check_regex_validity(rule_set, issues)

        issues["valid"] = len(issues["errors"]) == 0
        return issues

    def _check_duplicate_ids(self, rule_set: RuleSet, issues: dict):
        seen = set()
        for rule in rule_set.rules:
            if rule.id in seen:
                issues["errors"].append(f"Duplicate rule ID: {rule.id}")
            seen.add(rule.id)

    def _check_contradictions(self, rule_set: RuleSet, issues: dict):
        """Check for rules that both ALLOW and DENY the same conditions."""
        deny_rules = [r for r in rule_set.rules if r.rule_type == RuleType.DENY]
        allow_rules = [r for r in rule_set.rules if r.rule_type == RuleType.ALLOW]

        for deny_rule in deny_rules:
            for allow_rule in allow_rules:
                if self._conditions_overlap(deny_rule.conditions, allow_rule.conditions):
                    if deny_rule.priority == allow_rule.priority:
                        issues["warnings"].append(
                            f"Potential contradiction between DENY:{deny_rule.id} "
                            f"and ALLOW:{allow_rule.id} at same priority"
                        )
                    else:
                        issues["info"].append(
                            f"DENY:{deny_rule.id} and ALLOW:{allow_rule.id} "
                            f"overlap but resolved by priority "
                            f"(deny={deny_rule.priority}, allow={allow_rule.priority})"
                        )

    def _conditions_overlap(self, cond_a: dict, cond_b: dict) -> bool:
        """Heuristic check for overlapping conditions."""
        if not cond_a or not cond_b:
            return True  # Empty conditions match everything

        # Check if they target the same tool
        tool_a = cond_a.get("tool_name")
        tool_b = cond_b.get("tool_name")
        if tool_a and tool_b:
            tools_a = [tool_a] if isinstance(tool_a, str) else tool_a
            tools_b = [tool_b] if isinstance(tool_b, str) else tool_b
            if not set(t.lower() for t in tools_a) & set(t.lower() for t in tools_b):
                return False

        return True

    def _check_unreachable_rules(self, rule_set: RuleSet, issues: dict):
        """Check for rules that can never be reached."""
        for i, rule in enumerate(rule_set.rules):
            if not rule.enabled:
                issues["info"].append(f"Rule {rule.id} is disabled")
                continue
            if not rule.conditions:
                # Rules with no conditions match everything
                # Any lower-priority rules of same type are unreachable
                for later_rule in rule_set.rules[i + 1:]:
                    if (later_rule.rule_type == rule.rule_type and
                            later_rule.priority < rule.priority and
                            later_rule.enabled):
                        issues["warnings"].append(
                            f"Rule {later_rule.id} may be unreachable due to "
                            f"catch-all rule {rule.id}"
                        )

    def _check_missing_references(self, rule_set: RuleSet, issues: dict):
        """Check for references to non-existent rules."""
        for rule in rule_set.rules:
            for ref in rule.references:
                if ref not in rule_set._rules_by_id:
                    issues["errors"].append(
                        f"Rule {rule.id} references non-existent rule: {ref}"
                    )

    def _check_regex_validity(self, rule_set: RuleSet, issues: dict):
        """Check that all regex patterns in conditions are valid."""
        for rule in rule_set.rules:
            for cond_type, cond_value in rule.conditions.items():
                if cond_type in ("command_pattern", "path_pattern", "argument_pattern",
                                 "content_pattern"):
                    patterns = [cond_value] if isinstance(cond_value, str) else (
                        cond_value if isinstance(cond_value, list) else []
                    )
                    for pattern in patterns:
                        if isinstance(pattern, str):
                            try:
                                re.compile(pattern)
                            except re.error as e:
                                issues["errors"].append(
                                    f"Invalid regex in rule {rule.id}, "
                                    f"condition {cond_type}: {pattern} ({e})"
                                )
