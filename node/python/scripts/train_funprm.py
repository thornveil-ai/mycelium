#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""FunPRM: Function-level Process Reward Model (ArXiv 2601.22249).

Provides per-function-step process rewards for code, better than
outcome-only scoring. Breaks code responses into function-level steps,
scores each function independently using the execution sandbox, and
builds a process reward dataset of (prompt, step_n, step_reward) tuples.

Can be used as an alternative scorer in the overnight pipeline,
replacing or augmenting the outcome-level adaptive_score from code_scorer.py.

Integrates with:
  - code_scorer.py: execution sandbox for Python function scoring
  - Skywork-Reward-V2: for non-code step scoring
  - build_dpo_dataset.py: output format compatible with DPO pipeline
"""

import ast
import json
import os
import re
import sys
import textwrap
from datetime import datetime, timezone
from typing import Optional

sys.path.insert(0, os.path.dirname(__file__))
from code_scorer import (
    extract_code_blocks,
    run_in_sandbox,
    check_python_syntax,
)

REWARD_MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
PAIRS_DIR = os.path.expanduser("~/.rigrun/training/pairs")
SCORES_DIR = os.path.expanduser("~/.rigrun/training/scores")
PROCESS_REWARD_DIR = os.path.expanduser("~/.rigrun/training/process-rewards")

os.makedirs(PROCESS_REWARD_DIR, exist_ok=True)

# Scoring weights for process reward aggregation
STEP_WEIGHT_SYNTAX = 0.2     # Syntax check pass/fail
STEP_WEIGHT_EXECUTION = 0.5  # Sandbox execution result
STEP_WEIGHT_SEMANTIC = 0.3   # Reward model semantic score


def extract_functions_from_code(code: str) -> list[dict]:
    """Parse Python code and extract individual function definitions.

    Returns a list of dicts with:
      - name: function name
      - source: full source code of the function
      - lineno: starting line number
      - end_lineno: ending line number
      - is_async: whether it is an async function
      - decorators: list of decorator names
    """
    try:
        tree = ast.parse(code)
    except SyntaxError:
        return []

    functions = []
    lines = code.splitlines()

    for node in ast.walk(tree):
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            start = node.lineno - 1  # ast is 1-indexed
            end = node.end_lineno if hasattr(node, "end_lineno") and node.end_lineno else start + 1

            # Include decorator lines
            if node.decorator_list:
                first_decorator = node.decorator_list[0]
                start = first_decorator.lineno - 1

            source = "\n".join(lines[start:end])

            decorators = []
            for dec in node.decorator_list:
                if isinstance(dec, ast.Name):
                    decorators.append(dec.id)
                elif isinstance(dec, ast.Attribute):
                    decorators.append(ast.dump(dec))
                elif isinstance(dec, ast.Call):
                    if isinstance(dec.func, ast.Name):
                        decorators.append(dec.func.id)

            functions.append({
                "name": node.name,
                "source": source,
                "lineno": start + 1,
                "end_lineno": end,
                "is_async": isinstance(node, ast.AsyncFunctionDef),
                "decorators": decorators,
            })

    return functions


def extract_classes_from_code(code: str) -> list[dict]:
    """Parse Python code and extract class definitions with their methods."""
    try:
        tree = ast.parse(code)
    except SyntaxError:
        return []

    classes = []
    lines = code.splitlines()

    for node in ast.iter_child_nodes(tree):
        if isinstance(node, ast.ClassDef):
            start = node.lineno - 1
            end = node.end_lineno if hasattr(node, "end_lineno") and node.end_lineno else start + 1
            source = "\n".join(lines[start:end])

            methods = []
            for item in ast.walk(node):
                if isinstance(item, (ast.FunctionDef, ast.AsyncFunctionDef)):
                    m_start = item.lineno - 1
                    m_end = item.end_lineno if hasattr(item, "end_lineno") and item.end_lineno else m_start + 1
                    methods.append({
                        "name": item.name,
                        "source": "\n".join(lines[m_start:m_end]),
                        "lineno": m_start + 1,
                        "end_lineno": m_end,
                    })

            classes.append({
                "name": node.name,
                "source": source,
                "lineno": start + 1,
                "end_lineno": end,
                "methods": methods,
            })

    return classes


def split_response_into_steps(response_text: str) -> list[dict]:
    """Split a response into scoreable steps.

    Steps are:
      1. Individual Python functions (scored by execution sandbox)
      2. Individual Python classes (scored by syntax + method execution)
      3. Non-code text segments (scored by reward model)

    Returns list of dicts with:
      - step_type: "function" | "class" | "text" | "code_block"
      - content: the text/code content
      - metadata: additional info (function name, language, etc.)
    """
    steps = []
    code_blocks = extract_code_blocks(response_text)

    if not code_blocks:
        # Entire response is text
        if response_text.strip():
            steps.append({
                "step_type": "text",
                "content": response_text.strip(),
                "metadata": {},
            })
        return steps

    # Track positions of code blocks to extract interleaved text
    block_pattern = r"```\w*\n.*?```"
    text_parts = re.split(block_pattern, response_text, flags=re.DOTALL)

    block_idx = 0
    for i, text_part in enumerate(text_parts):
        # Add text step if non-trivial
        text_clean = text_part.strip()
        if text_clean and len(text_clean) > 20:
            steps.append({
                "step_type": "text",
                "content": text_clean,
                "metadata": {},
            })

        # Add code block step(s)
        if block_idx < len(code_blocks):
            block = code_blocks[block_idx]
            lang = block["lang"]
            code = block["code"]

            if lang in ("python", "py", "python3"):
                # Try to extract individual functions
                functions = extract_functions_from_code(code)
                classes = extract_classes_from_code(code)

                if functions or classes:
                    # Add each function as a separate step
                    for func in functions:
                        # Skip methods already captured inside classes
                        in_class = False
                        for cls in classes:
                            for method in cls.get("methods", []):
                                if method["name"] == func["name"] and method["lineno"] == func["lineno"]:
                                    in_class = True
                                    break
                        if not in_class:
                            steps.append({
                                "step_type": "function",
                                "content": func["source"],
                                "metadata": {
                                    "name": func["name"],
                                    "language": "python",
                                    "is_async": func["is_async"],
                                    "decorators": func["decorators"],
                                    "full_block": code,
                                },
                            })

                    for cls in classes:
                        steps.append({
                            "step_type": "class",
                            "content": cls["source"],
                            "metadata": {
                                "name": cls["name"],
                                "language": "python",
                                "method_count": len(cls["methods"]),
                                "method_names": [m["name"] for m in cls["methods"]],
                                "full_block": code,
                            },
                        })
                else:
                    # No functions/classes found -- treat entire block as one step
                    steps.append({
                        "step_type": "code_block",
                        "content": code,
                        "metadata": {"language": "python"},
                    })
            else:
                # Non-Python code block
                steps.append({
                    "step_type": "code_block",
                    "content": code,
                    "metadata": {"language": lang},
                })

            block_idx += 1

    return steps


def score_function_step(func_source: str, full_block: str = "") -> dict:
    """Score a single Python function using the execution sandbox.

    Strategy:
      1. Check syntax of the function in isolation
      2. Build a test harness: imports from the full block + the function +
         a basic invocation attempt
      3. Run in sandbox
      4. Return structured score

    Args:
        func_source: The function source code
        full_block: The full code block containing the function (for imports/context)

    Returns:
        dict with score (0.0-1.0), syntax_ok, execution_result, details
    """
    # Step 1: Syntax check
    syntax_ok = check_python_syntax(func_source)
    if not syntax_ok:
        return {
            "score": 0.0,
            "syntax_ok": False,
            "execution_result": "skipped",
            "details": "Syntax error in function",
        }

    # Step 2: Build test harness
    # Extract imports from the full block
    imports = []
    if full_block:
        try:
            tree = ast.parse(full_block)
            for node in ast.iter_child_nodes(tree):
                if isinstance(node, (ast.Import, ast.ImportFrom)):
                    # Get the source line(s) for this import
                    lines = full_block.splitlines()
                    start = node.lineno - 1
                    end = node.end_lineno if hasattr(node, "end_lineno") and node.end_lineno else start + 1
                    import_text = "\n".join(lines[start:end])
                    imports.append(import_text)
        except SyntaxError:
            pass

    # Build the harness: imports + function + basic call
    harness_parts = []
    if imports:
        harness_parts.append("\n".join(imports))
    harness_parts.append(func_source)

    # Try to extract function name for a basic invocation
    try:
        func_tree = ast.parse(func_source)
        for node in ast.walk(func_tree):
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
                func_name = node.name
                # Build a safe test call (no args -- will fail if required, but thats ok)
                harness_parts.append(f"\n# Basic invocation test")
                harness_parts.append(f"try:")
                harness_parts.append(f"    result = {func_name}()")
                harness_parts.append(f"    print(f'OK: {func_name} returned {{type(result).__name__}}')")
                harness_parts.append(f"except TypeError as e:")
                harness_parts.append(f"    if 'argument' in str(e) or 'required' in str(e):")
                harness_parts.append(f"        print(f'OK: {func_name} exists, needs args: {{e}}')")
                harness_parts.append(f"    else:")
                harness_parts.append(f"        print(f'ERROR: {func_name}: {{e}}')")
                harness_parts.append(f"except Exception as e:")
                harness_parts.append(f"    print(f'RUNTIME: {func_name}: {{type(e).__name__}}: {{e}}')")
                break
    except SyntaxError:
        pass

    harness_code = "\n".join(harness_parts)

    # Step 3: Run in sandbox with trace capture
    result = run_in_sandbox(harness_code, timeout=10, capture_trace=True)

    if isinstance(result, dict):
        exec_score = result["score"]
        stdout = result.get("stdout", "")
        stderr = result.get("stderr", "")

        # Refine score based on output analysis
        if exec_score >= 0.9 and "OK:" in stdout:
            exec_score = 1.0
        elif exec_score >= 0.9 and "RUNTIME:" in stdout:
            exec_score = 0.6  # Function exists but has runtime issues
        elif exec_score == 0.5:
            exec_score = 0.4  # Import error -- partial credit

        return {
            "score": exec_score,
            "syntax_ok": True,
            "execution_result": "pass" if exec_score >= 0.9 else "partial" if exec_score >= 0.4 else "fail",
            "details": stdout[:200] if stdout else stderr[:200],
        }
    else:
        return {
            "score": float(result) if isinstance(result, (int, float)) else 0.1,
            "syntax_ok": True,
            "execution_result": "unknown",
            "details": "Sandbox returned non-dict result",
        }


def score_text_step_with_reward(text: str, prompt: str, reward_model=None, reward_tokenizer=None) -> dict:
    """Score a text step using the Skywork reward model.

    Args:
        text: The text content to score
        prompt: The original user prompt for context
        reward_model: Pre-loaded reward model (or None to skip)
        reward_tokenizer: Pre-loaded tokenizer (or None to skip)

    Returns:
        dict with score (0.0-1.0), details
    """
    if reward_model is None or reward_tokenizer is None:
        return {
            "score": 0.5,  # Neutral when no reward model available
            "details": "No reward model loaded",
        }

    import torch

    messages = [
        {"role": "user", "content": prompt},
        {"role": "assistant", "content": text},
    ]
    text_encoded = reward_tokenizer.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=False
    )
    inputs = reward_tokenizer(
        text_encoded, return_tensors="pt", truncation=True, max_length=4096
    )
    with torch.no_grad():
        raw_score = reward_model(**inputs).logits[0].item()

    # Normalize raw reward score to 0-1 range (Skywork typically outputs -5 to +5)
    normalized = max(0.0, min(1.0, (raw_score + 5.0) / 10.0))

    return {
        "score": round(normalized, 4),
        "raw_reward": round(raw_score, 4),
        "details": f"Skywork reward: {raw_score:.4f} -> normalized: {normalized:.4f}",
    }


def compute_process_rewards(prompt: str, response_text: str,
                            reward_model=None, reward_tokenizer=None) -> dict:
    """Compute per-step process rewards for a response.

    This is the core FunPRM function. It:
      1. Splits the response into function-level steps
      2. Scores each step independently
      3. Returns step-level rewards and an aggregate process score

    Args:
        prompt: The original user prompt
        response_text: The full assistant response
        reward_model: Pre-loaded Skywork model (optional)
        reward_tokenizer: Pre-loaded tokenizer (optional)

    Returns:
        dict with steps (list of scored steps), aggregate_score, step_count
    """
    steps = split_response_into_steps(response_text)

    if not steps:
        return {
            "steps": [],
            "aggregate_score": 0.5,
            "step_count": 0,
            "has_code": False,
        }

    scored_steps = []
    has_code = False

    for i, step in enumerate(steps):
        step_result = {
            "step_index": i,
            "step_type": step["step_type"],
            "metadata": step["metadata"],
        }

        if step["step_type"] == "function":
            has_code = True
            full_block = step["metadata"].get("full_block", "")
            func_score = score_function_step(step["content"], full_block=full_block)
            step_result["score"] = func_score["score"]
            step_result["syntax_ok"] = func_score["syntax_ok"]
            step_result["execution_result"] = func_score["execution_result"]
            step_result["details"] = func_score["details"]
            step_result["content_preview"] = step["content"][:100]

        elif step["step_type"] == "class":
            has_code = True
            # Score class by scoring its methods individually
            method_scores = []
            full_block = step["metadata"].get("full_block", "")
            # Check overall class syntax
            syntax_ok = check_python_syntax(step["content"])
            if syntax_ok:
                # Try to extract and score individual methods
                methods = extract_functions_from_code(step["content"])
                if methods:
                    for method in methods:
                        ms = score_function_step(method["source"], full_block=full_block)
                        method_scores.append(ms["score"])
                else:
                    method_scores = [0.7]  # Class with no methods but valid syntax
            else:
                method_scores = [0.0]

            avg_method_score = sum(method_scores) / len(method_scores) if method_scores else 0.5
            step_result["score"] = avg_method_score
            step_result["syntax_ok"] = syntax_ok
            step_result["method_scores"] = method_scores
            step_result["details"] = f"{len(method_scores)} methods scored"
            step_result["content_preview"] = step["content"][:100]

        elif step["step_type"] == "code_block":
            has_code = True
            lang = step["metadata"].get("language", "unknown")
            if lang in ("python", "py", "python3"):
                func_score = score_function_step(step["content"])
                step_result["score"] = func_score["score"]
                step_result["syntax_ok"] = func_score["syntax_ok"]
                step_result["details"] = func_score["details"]
            else:
                # Non-Python code -- syntax check only, neutral score
                step_result["score"] = 0.6
                step_result["details"] = f"Non-Python code ({lang}), no execution scoring"
            step_result["content_preview"] = step["content"][:100]

        elif step["step_type"] == "text":
            text_score = score_text_step_with_reward(
                step["content"], prompt,
                reward_model=reward_model,
                reward_tokenizer=reward_tokenizer,
            )
            step_result["score"] = text_score["score"]
            step_result["details"] = text_score["details"]
            step_result["content_preview"] = step["content"][:100]

        else:
            step_result["score"] = 0.5
            step_result["details"] = f"Unknown step type: {step['step_type']}"

        scored_steps.append(step_result)

    # Aggregate: weighted mean with code steps weighted higher
    total_weight = 0.0
    weighted_sum = 0.0
    for s in scored_steps:
        if s["step_type"] in ("function", "class", "code_block"):
            w = 2.0  # Code steps count double
        else:
            w = 1.0
        weighted_sum += w * s["score"]
        total_weight += w

    aggregate = weighted_sum / total_weight if total_weight > 0 else 0.5

    return {
        "steps": scored_steps,
        "aggregate_score": round(aggregate, 4),
        "step_count": len(scored_steps),
        "has_code": has_code,
        "code_steps": sum(1 for s in scored_steps if s["step_type"] in ("function", "class", "code_block")),
        "text_steps": sum(1 for s in scored_steps if s["step_type"] == "text"),
    }


def build_process_reward_dataset(scores_dir: str = SCORES_DIR) -> int:
    """Build a process reward dataset from scored conversations.

    Reads score files, computes per-step process rewards for each response,
    and writes (prompt, step_n, step_reward) tuples to JSONL.

    Returns the number of process reward entries written.
    """
    import glob

    # Optionally load reward model for text step scoring
    reward_model = None
    reward_tokenizer = None
    try:
        import torch
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        print("Loading Skywork reward model for text step scoring...")
        reward_tokenizer = AutoTokenizer.from_pretrained(
            REWARD_MODEL_PATH, trust_remote_code=True
        )
        reward_model = AutoModelForSequenceClassification.from_pretrained(
            REWARD_MODEL_PATH, torch_dtype=torch.float32, trust_remote_code=True,
        )
        reward_model.eval()
        print("Reward model loaded.")
    except Exception as e:
        print(f"Could not load reward model: {e}")
        print("Text steps will receive neutral scores.")

    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    output_path = os.path.join(PROCESS_REWARD_DIR, f"process-rewards-{today}.jsonl")

    entry_count = 0
    response_count = 0

    score_files = sorted(glob.glob(os.path.join(scores_dir, "scores-*.jsonl")))
    if not score_files:
        print(f"No score files found in {scores_dir}")
        return 0

    print(f"Processing {len(score_files)} score files...")

    with open(output_path, "a", encoding="utf-8") as out_f:
        for score_file in score_files:
            with open(score_file, encoding="utf-8") as f:
                for line in f:
                    try:
                        entry = json.loads(line)
                    except json.JSONDecodeError:
                        continue

                    prompt = entry.get("prompt", "")
                    response = entry.get("response", "")

                    if not prompt or not response:
                        continue

                    # Compute process rewards
                    process_result = compute_process_rewards(
                        prompt, response,
                        reward_model=reward_model,
                        reward_tokenizer=reward_tokenizer,
                    )

                    if not process_result["steps"]:
                        continue

                    response_count += 1

                    # Write each step as a separate entry
                    for step in process_result["steps"]:
                        pr_entry = {
                            "prompt": prompt[:500],  # Truncate for storage
                            "step_index": step["step_index"],
                            "step_type": step["step_type"],
                            "step_score": step["score"],
                            "step_details": step.get("details", ""),
                            "aggregate_score": process_result["aggregate_score"],
                            "total_steps": process_result["step_count"],
                            "content_preview": step.get("content_preview", ""),
                            "scored_at": datetime.now(timezone.utc).isoformat(),
                        }
                        out_f.write(json.dumps(pr_entry, ensure_ascii=False) + "\n")
                        entry_count += 1

    print(f"\nFunPRM process rewards:")
    print(f"  Responses processed: {response_count}")
    print(f"  Step entries written: {entry_count}")
    print(f"  Output: {output_path}")

    return entry_count


def funprm_score_response(prompt: str, response_text: str,
                          reward_model=None, reward_tokenizer=None) -> float:
    """Drop-in replacement for code_scorer.adaptive_score final_score.

    Can be used in best_of_n.py or the overnight pipeline wherever
    adaptive_score is called, to get process-level scoring instead of
    outcome-level scoring.

    Args:
        prompt: User prompt
        response_text: Assistant response
        reward_model: Pre-loaded Skywork model (optional)
        reward_tokenizer: Pre-loaded tokenizer (optional)

    Returns:
        float score in [0.0, 1.0]
    """
    result = compute_process_rewards(
        prompt, response_text,
        reward_model=reward_model,
        reward_tokenizer=reward_tokenizer,
    )
    return result["aggregate_score"]


if __name__ == "__main__":
    import argparse

    parser = argparse.ArgumentParser(description="FunPRM: Function-level Process Reward Model")
    parser.add_argument("--build-dataset", action="store_true",
                        help="Build process reward dataset from scored conversations")
    parser.add_argument("--test", action="store_true",
                        help="Run self-test with example code responses")
    args = parser.parse_args()

    if args.build_dataset:
        count = build_process_reward_dataset()
        if count > 0:
            print(f"\nProcess reward dataset ready with {count} step entries.")
        else:
            print("\nNo entries generated. Check that score files exist.")

    elif args.test:
        # Self-test with example responses
        test_prompt = "Write a Python function to calculate fibonacci numbers."

        test_response = '''Here is a fibonacci implementation:

```python
def fibonacci(n):
    """Calculate the nth fibonacci number."""
    if n <= 0:
        return 0
    elif n == 1:
        return 1
    else:
        return fibonacci(n - 1) + fibonacci(n - 2)


def fibonacci_iterative(n):
    """Calculate fibonacci iteratively (more efficient)."""
    if n <= 0:
        return 0
    a, b = 0, 1
    for _ in range(n - 1):
        a, b = b, a + b
    return b
```

The recursive version is simpler but has exponential time complexity O(2^n).
The iterative version runs in O(n) time and O(1) space.

```python
# Test both implementations
for i in range(10):
    assert fibonacci(i) == fibonacci_iterative(i), f"Mismatch at {i}"
    print(f"fib({i}) = {fibonacci_iterative(i)}")
```
'''

        print("=== FunPRM Self-Test ===\n")
        print(f"Prompt: {test_prompt}\n")

        result = compute_process_rewards(test_prompt, test_response)

        print(f"Total steps: {result['step_count']}")
        print(f"Code steps: {result['code_steps']}")
        print(f"Text steps: {result['text_steps']}")
        print(f"Aggregate score: {result['aggregate_score']}")
        print()

        for step in result["steps"]:
            print(f"  Step {step['step_index']}: [{step['step_type']}] "
                  f"score={step['score']:.2f}  "
                  f"{step.get('details', '')[:60]}")
            if step.get("content_preview"):
                print(f"    Preview: {step['content_preview'][:80]}...")
            print()

        # Test with broken code
        broken_response = '''Here is a broken function:

```python
def broken_func(
    return None
```

And a working one:

```python
def working_func(x):
    return x * 2
```
'''
        print("\n=== Broken Code Test ===\n")
        result2 = compute_process_rewards(test_prompt, broken_response)
        print(f"Aggregate score: {result2['aggregate_score']}")
        for step in result2["steps"]:
            print(f"  Step {step['step_index']}: [{step['step_type']}] "
                  f"score={step['score']:.2f}  "
                  f"{step.get('details', '')[:60]}")

    else:
        parser.print_help()
        print("\nExamples:")
        print("  python3 train_funprm.py --test            # Run self-test")
        print("  python3 train_funprm.py --build-dataset   # Build process reward dataset")
