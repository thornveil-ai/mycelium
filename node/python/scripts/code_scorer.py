#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Code quality and execution scoring for LLM responses.

Provides:
- Syntax validation (Python via ast, JS via node)
- Execution sandbox (Python only, network-isolated)
- Adaptive scoring weights based on content type
"""

import ast
import os
import re
import subprocess
import tempfile
from typing import Optional


WEIGHT_PROFILES = {
    "code_heavy":  {"reward": 0.30, "code": 0.50, "execution": 0.20},
    "mixed":       {"reward": 0.40, "code": 0.40, "execution": 0.20},
    "text_heavy":  {"reward": 0.70, "code": 0.20, "execution": 0.10},
    "empty":       {"reward": 0.50, "code": 0.50, "execution": 0.00},
}


def extract_code_blocks(text: str) -> list[dict]:
    """Extract fenced code blocks with their language tags."""
    pattern = r'```(\w*)\n(.*?)```'
    blocks = []
    for match in re.finditer(pattern, text, re.DOTALL):
        lang = match.group(1).lower() or "unknown"
        code = match.group(2).strip()
        if code:
            blocks.append({"lang": lang, "code": code})
    return blocks


def check_python_syntax(code: str) -> bool:
    """Check if Python code parses without syntax errors."""
    try:
        ast.parse(code)
        return True
    except SyntaxError:
        return False


def check_js_syntax(code: str) -> bool:
    """Check if JavaScript code parses (requires node)."""
    try:
        result = subprocess.run(
            ["node", "--check", "-e", code],
            capture_output=True, timeout=5,
        )
        return result.returncode == 0
    except (FileNotFoundError, subprocess.TimeoutExpired):
        return True


def run_in_sandbox(code: str, timeout: int = 10, capture_trace: bool = False) -> "float | dict":
    """Execute Python code in a network-isolated sandbox.

    Returns score: 1.0 = success, 0.0 = syntax error,
    0.3 = runtime error, 0.2 = timeout, 0.5 = import error.

    If capture_trace=True (CodeRL+, ArXiv 2510.18471), returns dict with
    score + execution trace (stdout/stderr) for richer training signal.
    """
    with tempfile.TemporaryDirectory() as tmpdir:
        script_path = os.path.join(tmpdir, "test_script.py")
        with open(script_path, "w") as f:
            f.write(code)

        try:
            # Use unshare --net to prevent network access
            # Fall back to plain python if unshare not available or not permitted
            run_env = {"PATH": "/usr/bin:/bin", "HOME": tmpdir,
                       "PYTHONPATH": "", "TMPDIR": tmpdir,
                       "PYTHONDONTWRITEBYTECODE": "1", "PYTHONNOUSERSITE": "1"}
            use_unshare = True
            try:
                result = subprocess.run(
                    ["unshare", "--net", "--",
                     "/opt/rigrun-venv/bin/python3", script_path],
                    capture_output=True, timeout=timeout,
                    cwd=tmpdir, env=run_env,
                )
                # If unshare itself failed (not the script), fall back
                stderr_text = result.stderr.decode(errors="replace")
                if result.returncode != 0 and "unshare" in stderr_text.lower():
                    use_unshare = False
            except FileNotFoundError:
                use_unshare = False

            if not use_unshare:
                # Fix 12: unshare not available - run without network isolation is unsafe
                import logging as _logging
                _logging.getLogger("code_scorer").warning(
                    "unshare not available; running code without network isolation. Scoring as untrusted."
                )
                return 0.1
                # C2 fix: removed unreachable fallback code (was after return)

            stdout_text = result.stdout.decode(errors="replace")[:2000] if result.stdout else ""
            stderr_text = result.stderr.decode(errors="replace")[:2000] if result.stderr else ""

            if result.returncode == 0:
                score = 1.0
            elif "SyntaxError" in stderr_text:
                score = 0.0
            elif "ImportError" in stderr_text or "ModuleNotFoundError" in stderr_text:
                score = 0.5
            else:
                score = 0.3  # Runtime error

            if capture_trace:
                return {
                    "score": score,
                    "stdout": stdout_text,
                    "stderr": stderr_text,
                    "returncode": result.returncode,
                }
            return score

        except subprocess.TimeoutExpired:
            if capture_trace:
                return {"score": 0.2, "stdout": "", "stderr": "TimeoutExpired", "returncode": -1}
            return 0.2


def execution_score(blocks: list[dict]) -> float:
    """Run Python code blocks through the sandbox, return average score."""
    python_blocks = [
        b["code"] for b in blocks
        if b["lang"] in ("python", "py", "python3")
    ]
    if not python_blocks:
        return 0.5  # Neutral for non-Python

    scores = [run_in_sandbox(code) for code in python_blocks]
    return sum(scores) / len(scores)


def execution_score_with_traces(blocks: list) -> dict:
    """Run Python blocks with CodeRL+ trace capture (ArXiv 2510.18471).

    Returns dict with average score AND execution traces for richer
    training signal than binary pass/fail.
    """
    python_blocks = [
        b["code"] for b in blocks
        if b["lang"] in ("python", "py", "python3")
    ]
    if not python_blocks:
        return {"score": 0.5, "traces": [], "has_python": False}

    traces = []
    scores = []
    for code in python_blocks:
        result = run_in_sandbox(code, capture_trace=True)
        if isinstance(result, dict):
            traces.append(result)
            scores.append(result["score"])
        else:
            traces.append({"score": result, "stdout": "", "stderr": "", "returncode": -1})
            scores.append(result)

    return {
        "score": sum(scores) / len(scores),
        "traces": traces,
        "has_python": True,
        "blocks_tested": len(python_blocks),
        "pass_count": sum(1 for s in scores if s >= 0.9),
        "fail_count": sum(1 for s in scores if s < 0.3),
    }


def score_response(response_text: str) -> dict:
    """Score a response for code quality (syntax check only).

    Returns dict with has_code, total_blocks, valid/invalid counts, code_score.
    """
    blocks = extract_code_blocks(response_text)

    if not blocks:
        return {
            "has_code": False,
            "total_blocks": 0,
            "valid_blocks": 0,
            "invalid_blocks": 0,
            "code_score": 0.5,
        }

    valid = 0
    invalid = 0

    for block in blocks:
        lang = block["lang"]
        code = block["code"]

        if lang in ("python", "py", "python3"):
            if check_python_syntax(code):
                valid += 1
            else:
                invalid += 1
        elif lang in ("javascript", "js", "typescript", "ts", "jsx", "tsx"):
            if check_js_syntax(code):
                valid += 1
            else:
                invalid += 1
        elif lang in ("bash", "sh", "shell", "zsh"):
            valid += 1
        else:
            valid += 1

    total = valid + invalid
    code_score = valid / total if total > 0 else 0.5

    return {
        "has_code": True,
        "total_blocks": len(blocks),
        "valid_blocks": valid,
        "invalid_blocks": invalid,
        "code_score": code_score,
    }


def classify_response(response_text: str) -> str:
    """Classify response content type for adaptive weight selection."""
    if not response_text:
        return "empty"

    code_blocks = re.findall(r'```[\s\S]*?```', response_text)
    code_chars = sum(len(b) for b in code_blocks)
    total_chars = len(response_text)

    if total_chars == 0:
        return "empty"

    ratio = code_chars / total_chars
    if ratio > 0.6:
        return "code_heavy"
    elif ratio > 0.2:
        return "mixed"
    return "text_heavy"


def adaptive_score(response_text: str, reward_score: float) -> dict:
    """Compute adaptive combined score based on content type.

    Returns dict with content_type, weights, component scores, and final score.
    """
    content_type = classify_response(response_text)
    weights = WEIGHT_PROFILES[content_type]

    # Component scores
    syntax = score_response(response_text)
    blocks = extract_code_blocks(response_text)
    exec_score = execution_score(blocks) if blocks else 0.5

    # CodeRL+ trace data for training signal
    trace_data = execution_score_with_traces(blocks) if blocks else {"score": 0.5, "traces": []}

    final = (
        weights["reward"] * reward_score
        + weights["code"] * syntax["code_score"]
        + weights["execution"] * exec_score
    )

    return {
        "content_type": content_type,
        "weights": weights,
        "reward_score": round(reward_score, 4),
        "code_score": syntax["code_score"],
        "execution_score": round(exec_score, 4),
        "final_score": round(final, 4),
        "execution_traces": trace_data.get("traces", []),
        "pass_count": trace_data.get("pass_count", 0),
        "fail_count": trace_data.get("fail_count", 0),
    }


if __name__ == "__main__":
    # Self-test
    test_good = '''Here is a function:

```python
def add(a, b):
    return a + b

print(add(2, 3))
```
'''
    test_bad = '''Here is broken code:

```python
def broken(
    return
```
'''
    test_text = "This is just text with no code at all. Pure explanation."

    print("--- Good code ---")
    r = adaptive_score(test_good, reward_score=0.8)
    print(f"  Type: {r['content_type']}, Final: {r['final_score']}")
    print(f"  Code: {r['code_score']}, Exec: {r['execution_score']}")

    print("--- Bad code ---")
    r = adaptive_score(test_bad, reward_score=0.8)
    print(f"  Type: {r['content_type']}, Final: {r['final_score']}")
    print(f"  Code: {r['code_score']}, Exec: {r['execution_score']}")

    print("--- Pure text ---")
    r = adaptive_score(test_text, reward_score=0.8)
    print(f"  Type: {r['content_type']}, Final: {r['final_score']}")

    print("--- Sandbox test ---")
    print(f"  Good code sandbox: {run_in_sandbox('print(42)')}")
    print(f"  Bad syntax sandbox: {run_in_sandbox('def x(')}")
    print(f"  Runtime error sandbox: {run_in_sandbox('1/0')}")
    print(f"  Timeout sandbox: {run_in_sandbox('import time; time.sleep(30)', timeout=2)}")
