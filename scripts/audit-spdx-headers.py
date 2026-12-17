#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Audit (and optionally fix) SPDX-License-Identifier + Copyright
headers across all source files in the Mycelium repository.

This is the IP-perimeter check we run before pushing to any
government-hosted git surface (web.git.mil, repo1.dso.mil). Every
file the customer can read should bear the proprietary marking so
"hosted on .mil" can never be misread as "government-purpose-rights."

Usage:
    python3 scripts/audit-spdx-headers.py            # report only
    python3 scripts/audit-spdx-headers.py --fix      # add missing headers
    python3 scripts/audit-spdx-headers.py --json     # machine-readable

Exit codes:
    0 = all source files have headers (or --fix succeeded)
    1 = files missing headers (review the report)
    2 = invocation error
"""
from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Iterable

# ----------------------------------------------------------------------
# Configuration: which files do we care about?
# ----------------------------------------------------------------------

# Source extensions where we expect a SPDX + Copyright header.
SOURCE_EXTS = {
    ".go", ".py", ".sh", ".ps1",
    ".ts", ".tsx", ".js", ".jsx", ".mjs",
    ".html",         # operator UI / dashboards / wallet card
    ".rs",           # any future Rust components
}

# Directories to skip entirely (vendored, generated, evidence, etc.).
SKIP_DIRS = {
    ".git",
    "node_modules",
    "vendor",
    "dist",
    "dist-electron",
    "build",
    ".next",
    "__pycache__",
    "shots",                       # playwright screenshots
    "docs/resilience-demo-day27-evidence",  # raw evidence captures
    "docs/socpac-day27-evidence",       # legacy evidence (may not exist)
    ".github/workflows",            # CI yaml — annotated separately
    "node_modules",
    "site-packages",
}

# Specific files to skip (config files that don't take headers well, etc.).
SKIP_FILES = {
    "package-lock.json",
    "go.sum",
    "go.mod",
    "LICENSE",
    "NOTICE",
    "README.md",
    "CHANGELOG.md",
    ".gitignore",
    ".gitattributes",
}

# What counts as a present header. Any file containing BOTH of these
# anywhere in the first ~30 lines is considered marked.
SPDX_MARKER = "SPDX-License-Identifier"
COPYRIGHT_MARKER = "Thornveil LLC"

# Comment styles per file extension for --fix mode.
HEADER_TEMPLATES = {
    ".go": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".py": (
        "# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "# SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".sh": (
        "# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "# SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".ps1": (
        "# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "# SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".ts": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".tsx": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".js": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".jsx": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".mjs": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
    ".html": (
        "<!--\n"
        "  Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "  SPDX-License-Identifier: LicenseRef-Proprietary\n"
        "-->\n"
    ),
    ".rs": (
        "// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC\n"
        "// SPDX-License-Identifier: LicenseRef-Proprietary\n\n"
    ),
}

# ----------------------------------------------------------------------
# Walker
# ----------------------------------------------------------------------


def iter_source_files(root: Path) -> Iterable[Path]:
    """Walk root yielding every source-extension file not under a
    skip-dir and not matching a skip-file."""
    for p in root.rglob("*"):
        if not p.is_file():
            continue
        if p.suffix not in SOURCE_EXTS:
            continue
        if p.name in SKIP_FILES:
            continue
        # Reject if any path component is a skip-dir.
        rel_parts = p.relative_to(root).parts
        if any(part in SKIP_DIRS for part in rel_parts):
            continue
        # Reject if the relative path matches a multi-part skip-dir entry.
        rel_str = str(p.relative_to(root)).replace("\\", "/")
        if any(rel_str.startswith(d + "/") for d in SKIP_DIRS if "/" in d):
            continue
        yield p


def has_header(fp: Path, scan_lines: int = 30) -> bool:
    """True if the first scan_lines of the file contain BOTH the SPDX
    marker AND the Thornveil copyright."""
    try:
        with fp.open("r", encoding="utf-8", errors="replace") as f:
            head = "".join(next(f, "") for _ in range(scan_lines))
    except Exception:
        return False
    return SPDX_MARKER in head and COPYRIGHT_MARKER in head


# ----------------------------------------------------------------------
# Fix mode -- prepend a header. Smart about shebangs.
# ----------------------------------------------------------------------


def shebang_aware_prepend(content: str, header: str) -> str:
    """If file starts with a shebang, insert header on the next line."""
    if content.startswith("#!"):
        nl = content.find("\n")
        if nl == -1:
            return content + "\n" + header
        return content[: nl + 1] + header + content[nl + 1 :]
    return header + content


def add_header(fp: Path) -> bool:
    """Prepend a comment-style header. Returns True if file was modified."""
    template = HEADER_TEMPLATES.get(fp.suffix)
    if template is None:
        return False
    try:
        original = fp.read_text(encoding="utf-8")
    except Exception as e:
        print(f"  SKIP {fp}: cannot read ({e})")
        return False
    new = shebang_aware_prepend(original, template)
    fp.write_text(new, encoding="utf-8")
    return True


# ----------------------------------------------------------------------
# Main
# ----------------------------------------------------------------------


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--fix", action="store_true",
                    help="Add missing headers (modifies files in place)")
    ap.add_argument("--json", action="store_true",
                    help="Output machine-readable JSON instead of text")
    ap.add_argument("--root", type=Path, default=Path.cwd(),
                    help="Repository root (default: cwd)")
    args = ap.parse_args()

    root = args.root.resolve()
    if not (root / ".git").exists():
        print(f"ERROR: {root} is not a git repository root", file=sys.stderr)
        return 2

    total = 0
    missing = []
    fixed = []
    skipped_no_template = []

    for fp in iter_source_files(root):
        total += 1
        if has_header(fp):
            continue
        rel = fp.relative_to(root)
        missing.append(str(rel).replace("\\", "/"))
        if args.fix:
            if fp.suffix in HEADER_TEMPLATES:
                if add_header(fp):
                    fixed.append(str(rel).replace("\\", "/"))
            else:
                skipped_no_template.append(str(rel).replace("\\", "/"))

    if args.json:
        print(json.dumps({
            "scanned": total,
            "missing": missing,
            "fixed": fixed,
            "skipped_no_template": skipped_no_template,
        }, indent=2))
    else:
        print(f"=== SPDX header audit ===")
        print(f"Scanned:           {total} source files")
        print(f"Missing headers:   {len(missing)}")
        if args.fix:
            print(f"Fixed (header added): {len(fixed)}")
            print(f"Skipped (no template): {len(skipped_no_template)}")
        if missing and not args.fix:
            print()
            print("Files missing both SPDX-License-Identifier + Thornveil copyright:")
            for m in missing[:200]:
                print(f"  {m}")
            if len(missing) > 200:
                print(f"  ... and {len(missing) - 200} more")
            print()
            print("Run with --fix to auto-add the proprietary header.")

    if args.fix:
        # After fixing, only the no-template skips count as remaining issues.
        remaining = len(missing) - len(fixed)
        return 0 if remaining == 0 else 1
    return 0 if not missing else 1


if __name__ == "__main__":
    raise SystemExit(main())
