#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Lore-style git knowledge enrichment (ArXiv Lore paper).

Hooks into the git commit workflow to add structured decision records
as git trailers. Captures WHY decisions were made, not just what changed.

Trailer format:
    Decision-Record: {"type": "...", "rationale": "...", "alternatives": [...], ...}

Usage:
    # Add to a commit message interactively
    python3 lore_git_enrichment.py add --type "architecture" \
        --rationale "Chose MoE over dense for VRAM efficiency" \
        --alternatives "dense 70B, quantized 405B"

    # Install as git prepare-commit-msg hook
    python3 lore_git_enrichment.py install-hook [--repo /path/to/repo]

    # Reconstruct decision history from git log
    python3 lore_git_enrichment.py history [--repo /path/to/repo] [--type architecture]

    # Extract decisions to structured report
    python3 lore_git_enrichment.py report [--repo /path/to/repo] [--output decisions.json]

    # Enrich a commit message from conversation context
    python3 lore_git_enrichment.py enrich --message "refactor proxy" \
        --context "Moved to async because sync was blocking under load"
"""

import argparse
import json
import logging
import os
import re
import subprocess
import sys
from dataclasses import dataclass, field, asdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Optional

logging.basicConfig(
    level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s"
)
logger = logging.getLogger("lore_git")

TRAILER_KEY = "Decision-Record"
DECISION_TYPES = [
    "architecture",     # Structural design choices
    "optimization",     # Performance tuning decisions
    "security",         # Security-related decisions
    "dependency",       # Library/tool selection
    "configuration",    # Config parameter choices
    "algorithm",        # Algorithm selection
    "tradeoff",         # Explicit tradeoff documentation
    "deprecation",      # Removing or replacing features
    "integration",      # How components connect
    "policy",           # Process/policy decisions
]


@dataclass
class DecisionRecord:
    """Structured decision record attached to a git commit."""
    type: str                              # Decision category
    rationale: str                         # WHY this decision was made
    alternatives: list[str] = field(default_factory=list)
    constraints: list[str] = field(default_factory=list)
    impact: str = ""                       # Expected impact
    confidence: str = "high"               # high, medium, low
    references: list[str] = field(default_factory=list)
    timestamp: str = ""                    # ISO timestamp
    context_summary: str = ""              # Summary of conversation context

    def __post_init__(self):
        if not self.timestamp:
            self.timestamp = datetime.now(timezone.utc).isoformat()
        if self.type not in DECISION_TYPES:
            logger.warning("Non-standard decision type: %s", self.type)

    def to_trailer(self) -> str:
        """Serialize to git trailer format."""
        data = {k: v for k, v in asdict(self).items() if v}
        return f"{TRAILER_KEY}: {json.dumps(data, separators=(',', ':'))}"

    @classmethod
    def from_trailer(cls, trailer_value: str) -> "DecisionRecord":
        """Deserialize from git trailer value."""
        data = json.loads(trailer_value)
        return cls(
            **{k: v for k, v in data.items() if k in cls.__dataclass_fields__}
        )


def run_git(args: list[str], repo: Optional[str] = None) -> str:
    """Run a git command and return stdout."""
    cmd = ["git"]
    if repo:
        cmd.extend(["-C", repo])
    cmd.extend(args)
    result = subprocess.run(cmd, capture_output=True, text=True)
    if result.returncode != 0:
        raise RuntimeError(
            f"git {' '.join(args)} failed: {result.stderr.strip()}"
        )
    return result.stdout.strip()


def extract_decisions_from_log(
    repo: Optional[str] = None,
    decision_type: Optional[str] = None,
    limit: int = 500,
) -> list[dict]:
    """Extract all decision records from git log."""
    log_output = run_git(
        [
            "log",
            f"--max-count={limit}",
            "--format=%H%n%ai%n%s%n%b%n---END---",
        ],
        repo=repo,
    )

    decisions = []
    entries = log_output.split("---END---")

    for entry in entries:
        entry = entry.strip()
        if not entry:
            continue

        lines = entry.split("\n")
        if len(lines) < 3:
            continue

        commit_hash = lines[0]
        commit_date = lines[1]
        subject = lines[2]
        body = "\n".join(lines[3:])

        # Find Decision-Record trailers
        trailer_pattern = re.compile(
            rf"^{re.escape(TRAILER_KEY)}:\s*(.+)$", re.MULTILINE
        )
        for match in trailer_pattern.finditer(body):
            try:
                record = DecisionRecord.from_trailer(match.group(1))
                if decision_type and record.type != decision_type:
                    continue
                decisions.append({
                    "commit": commit_hash[:12],
                    "date": commit_date,
                    "subject": subject,
                    "decision": asdict(record),
                })
            except (json.JSONDecodeError, TypeError) as e:
                logger.debug(
                    "Failed to parse trailer in %s: %s", commit_hash[:8], e
                )

    return decisions


def format_decision_history(decisions: list[dict]) -> str:
    """Format decisions as a readable timeline."""
    if not decisions:
        return "No decision records found in git history."

    lines = []
    lines.append("=" * 72)
    lines.append("PROJECT DECISION HISTORY (Lore-style)")
    lines.append(f"Total decisions recorded: {len(decisions)}")
    lines.append("=" * 72)

    # Group by type
    by_type: dict[str, list] = {}
    for d in decisions:
        dtype = d["decision"].get("type", "unknown")
        by_type.setdefault(dtype, []).append(d)

    for dtype, type_decisions in sorted(by_type.items()):
        lines.append(f"\n--- {dtype.upper()} ({len(type_decisions)}) ---")
        for d in type_decisions:
            dec = d["decision"]
            lines.append(f"\n  [{d['date'][:10]}] {d['subject']}")
            lines.append(f"  Commit: {d['commit']}")
            lines.append(f"  Rationale: {dec.get('rationale', 'N/A')}")
            if dec.get("alternatives"):
                lines.append(
                    f"  Alternatives considered: "
                    f"{', '.join(dec['alternatives'])}"
                )
            if dec.get("constraints"):
                lines.append(
                    f"  Constraints: {', '.join(dec['constraints'])}"
                )
            if dec.get("impact"):
                lines.append(f"  Impact: {dec['impact']}")
            if dec.get("references"):
                lines.append(
                    f"  References: {', '.join(dec['references'])}"
                )

    lines.append("\n" + "=" * 72)
    return "\n".join(lines)


def enrich_commit_message(
    message: str,
    decision: DecisionRecord,
) -> str:
    """Add a decision record trailer to a commit message."""
    # Ensure blank line before trailers (git convention)
    if not message.endswith("\n\n"):
        if not message.endswith("\n"):
            message += "\n"
        message += "\n"
    message += decision.to_trailer() + "\n"
    return message


def generate_hook_script() -> str:
    """Generate a prepare-commit-msg hook script."""
    return '''#!/bin/bash
# Lore-style git enrichment hook
# Auto-prompts for decision records on significant commits.
#
# Install: python3 lore_git_enrichment.py install-hook
# Skip:    SKIP_LORE=1 git commit ...

if [ -n "$SKIP_LORE" ]; then
    exit 0
fi

COMMIT_MSG_FILE="$1"
COMMIT_SOURCE="$2"

# Only trigger on manual commits (not merges, amends, etc.)
if [ -n "$COMMIT_SOURCE" ]; then
    exit 0
fi

# Check if message already has a Decision-Record
if grep -q "^Decision-Record:" "$COMMIT_MSG_FILE" 2>/dev/null; then
    exit 0
fi

# Check for significant changes (more than trivial)
CHANGED_FILES=$(git diff --cached --name-only | wc -l)
LINES_CHANGED=$(git diff --cached --stat | tail -1 | grep -oP '\\d+ insertion|\\d+ deletion' | grep -oP '\\d+' | paste -sd+ | bc 2>/dev/null || echo 0)

# Only prompt for non-trivial changes (5+ files or 50+ lines)
if [ "$CHANGED_FILES" -lt 5 ] && [ "${LINES_CHANGED:-0}" -lt 50 ]; then
    exit 0
fi

echo ""
echo "=== Lore: This looks like a significant change ==="
echo "Consider adding a decision record:"
echo "  python3 /opt/rigrun/scripts/lore_git_enrichment.py add --help"
echo ""
'''


def install_hook(repo: Optional[str] = None):
    """Install the prepare-commit-msg hook."""
    if repo:
        hooks_dir = os.path.join(repo, ".git", "hooks")
    else:
        git_dir = run_git(["rev-parse", "--git-dir"], repo=repo)
        hooks_dir = os.path.join(git_dir, "hooks")

    os.makedirs(hooks_dir, exist_ok=True)
    hook_path = os.path.join(hooks_dir, "prepare-commit-msg")

    # Don't overwrite existing hook
    if os.path.exists(hook_path):
        logger.warning("Hook already exists at %s", hook_path)
        logger.info("Appending Lore hook to existing hook")
        with open(hook_path, "a") as f:
            f.write("\n# --- Lore enrichment (appended) ---\n")
            f.write(generate_hook_script())
    else:
        with open(hook_path, "w") as f:
            f.write(generate_hook_script())

    os.chmod(hook_path, 0o755)
    logger.info("Hook installed at %s", hook_path)


def main():
    parser = argparse.ArgumentParser(
        description="Lore-style git knowledge enrichment"
    )
    sub = parser.add_subparsers(dest="command", required=True)

    # --- add ---
    add_p = sub.add_parser("add", help="Create a decision record")
    add_p.add_argument(
        "--type", required=True, choices=DECISION_TYPES,
        help="Decision category",
    )
    add_p.add_argument(
        "--rationale", required=True,
        help="Why this decision was made",
    )
    add_p.add_argument(
        "--alternatives", default="",
        help="Comma-separated alternatives considered",
    )
    add_p.add_argument(
        "--constraints", default="",
        help="Comma-separated constraints",
    )
    add_p.add_argument("--impact", default="", help="Expected impact")
    add_p.add_argument(
        "--confidence", default="high",
        choices=["high", "medium", "low"],
    )
    add_p.add_argument(
        "--references", default="",
        help="Comma-separated references (papers, URLs)",
    )

    # --- enrich ---
    enrich_p = sub.add_parser(
        "enrich", help="Enrich a commit message with context"
    )
    enrich_p.add_argument(
        "--message", required=True, help="Commit message to enrich"
    )
    enrich_p.add_argument(
        "--context", required=True, help="Conversation context"
    )
    enrich_p.add_argument(
        "--type", default="tradeoff", choices=DECISION_TYPES
    )

    # --- history ---
    hist_p = sub.add_parser(
        "history", help="Show decision history from git log"
    )
    hist_p.add_argument("--repo", default=None, help="Repository path")
    hist_p.add_argument(
        "--type", default=None, choices=DECISION_TYPES,
        help="Filter by decision type",
    )
    hist_p.add_argument("--limit", type=int, default=500)

    # --- report ---
    report_p = sub.add_parser("report", help="Export decisions to JSON")
    report_p.add_argument("--repo", default=None, help="Repository path")
    report_p.add_argument("--output", default=None, help="Output file")

    # --- install-hook ---
    hook_p = sub.add_parser(
        "install-hook", help="Install git prepare-commit-msg hook"
    )
    hook_p.add_argument("--repo", default=None, help="Repository path")

    args = parser.parse_args()

    if args.command == "add":
        record = DecisionRecord(
            type=args.type,
            rationale=args.rationale,
            alternatives=[
                a.strip() for a in args.alternatives.split(",") if a.strip()
            ],
            constraints=[
                c.strip() for c in args.constraints.split(",") if c.strip()
            ],
            impact=args.impact,
            confidence=args.confidence,
            references=[
                r.strip() for r in args.references.split(",") if r.strip()
            ],
        )
        print(record.to_trailer())

    elif args.command == "enrich":
        record = DecisionRecord(
            type=args.type,
            rationale=args.context,
            context_summary=args.context[:200],
        )
        enriched = enrich_commit_message(args.message, record)
        print(enriched)

    elif args.command == "history":
        decisions = extract_decisions_from_log(
            repo=args.repo,
            decision_type=args.type,
            limit=args.limit,
        )
        print(format_decision_history(decisions))

    elif args.command == "report":
        decisions = extract_decisions_from_log(repo=args.repo)
        output = json.dumps(decisions, indent=2)
        if args.output:
            with open(args.output, "w") as f:
                f.write(output)
            print(f"Report saved to {args.output}")
        else:
            print(output)

    elif args.command == "install-hook":
        install_hook(repo=args.repo)


if __name__ == "__main__":
    main()
