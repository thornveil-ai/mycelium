#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Meta-Improver: Self-modifying training pipeline.

Inspired by Hyperagents (ArXiv 2603.19461) — the improvement loop itself
becomes improvable. And Learning to Disprove (ArXiv 2603.19514) — symbolic
mutation generates adversarial training data.

This script:
1. Analyzes which training methods produced the best adapters
2. Identifies content areas where the model struggles
3. Generates adversarial training pairs via symbolic mutation
4. Adjusts the training schedule to favor winning methods
5. Logs all decisions for the NEXT run of meta_improver to analyze

The meta-improver's own analysis becomes input to future meta-improver runs,
creating a recursive self-improvement loop on the PIPELINE ITSELF.
"""
import json
import os
import glob
import random
import ast
import re
from datetime import datetime
from collections import Counter

CHECKPOINT_DIR = os.path.expanduser("~/.rigrun/training/checkpoints")
SCORES_DIR = os.path.expanduser("~/.rigrun/training/scores")
PAIRS_DIR = os.path.expanduser("~/.rigrun/training/pairs")
META_LOG = os.path.expanduser("~/.rigrun/training/meta_improver.jsonl")
ADVERSARIAL_OUTPUT = os.path.expanduser("~/.rigrun/training/adversarial-pairs.jsonl")


# ============================================================
# 1. HYPERAGENTS: Analyze and rewrite the training schedule
# ============================================================

def load_training_history():
    """Load metrics from all past training runs."""
    history = []
    for metrics_file in sorted(glob.glob(os.path.join(CHECKPOINT_DIR, "*/metrics.json"))):
        try:
            with open(metrics_file) as f:
                history.append(json.load(f))
        except Exception:
            continue
    return history


def rank_methods(history):
    """Rank training methods by loss × runtime efficiency."""
    stats = {}
    for run in history:
        method = run.get("method", "unknown")
        loss = run.get("train_loss", float("inf"))
        runtime = run.get("train_runtime", 3600) or 3600

        if method not in stats:
            stats[method] = {"losses": [], "runtimes": [], "count": 0}
        stats[method]["losses"].append(loss)
        stats[method]["runtimes"].append(runtime)
        stats[method]["count"] += 1

    rankings = {}
    for method, s in stats.items():
        avg_loss = sum(s["losses"]) / len(s["losses"])
        avg_hours = sum(s["runtimes"]) / len(s["runtimes"]) / 3600
        rankings[method] = {
            "avg_loss": round(avg_loss, 4),
            "avg_hours": round(avg_hours, 2),
            "efficiency": round(avg_loss * (avg_hours + 0.1), 4),
            "runs": s["count"],
        }
    return dict(sorted(rankings.items(), key=lambda x: x[1]["efficiency"]))


# ============================================================
# 2. IDENTIFY WEAK SPOTS from scored conversations
# ============================================================

def identify_weak_spots():
    """Find content types where the model scores poorly."""
    weak = []
    for sf in sorted(glob.glob(os.path.join(SCORES_DIR, "scores-*.jsonl")))[-10:]:
        try:
            with open(sf) as f:
                for line in f:
                    entry = json.loads(line)
                    score = entry.get("reward_score", 0)
                    prompt = entry.get("prompt", "")[:500]
                    response = entry.get("response", "")[:500]

                    if score < -2.0:
                        # Classify
                        p_lower = prompt.lower()
                        if any(k in p_lower for k in ["```", "def ", "class ", "function"]):
                            weak.append(("code", prompt, response, score))
                        elif any(k in p_lower for k in ["fix", "debug", "error", "bug"]):
                            weak.append(("debug", prompt, response, score))
                        elif any(k in p_lower for k in ["explain", "what", "why", "how"]):
                            weak.append(("explanation", prompt, response, score))
                        else:
                            weak.append(("general", prompt, response, score))
        except Exception:
            continue
    return weak


# ============================================================
# 3. LEARNING TO DISPROVE: Symbolic mutation for adversarial data
# ============================================================

def mutate_code_remove_error_handling(code):
    """Remove try/except blocks from code — creates a 'broken' version."""
    # Simple mutation: strip try/except
    lines = code.split("\n")
    mutated = []
    skip_depth = 0
    for line in lines:
        stripped = line.lstrip()
        if stripped.startswith("try:"):
            skip_depth += 1
            continue
        elif stripped.startswith(("except", "except ")) and skip_depth > 0:
            continue
        elif stripped.startswith("finally:") and skip_depth > 0:
            skip_depth = max(0, skip_depth - 1)
            continue
        elif skip_depth > 0 and (stripped.startswith("raise") or stripped == "pass"):
            continue
        else:
            if skip_depth > 0 and not stripped:
                skip_depth = 0
            mutated.append(line)
    return "\n".join(mutated)


def mutate_code_remove_imports(code):
    """Remove import statements — creates a version that will fail at runtime."""
    lines = code.split("\n")
    return "\n".join(l for l in lines if not l.strip().startswith(("import ", "from ")))


def mutate_code_remove_type_hints(code):
    """Strip type hints from function signatures."""
    # Remove ': type' annotations and '-> type' return annotations
    mutated = re.sub(r":\s*\w+(\[[\w,\s\[\]]+\])?\s*(?=[,\)=])", "", code)
    mutated = re.sub(r"\s*->\s*\w+(\[[\w,\s\[\]]+\])?\s*:", ":", mutated)
    return mutated


def mutate_tool_call_remove_required_arg(tool_call_json):
    """Remove a required argument from a tool call — the model should reject this."""
    try:
        call = json.loads(tool_call_json) if isinstance(tool_call_json, str) else tool_call_json
        args = call.get("input", {})
        if len(args) <= 1:
            return None
        # Remove a random argument
        keys = list(args.keys())
        removed_key = random.choice(keys)
        broken = dict(call)
        broken["input"] = {k: v for k, v in args.items() if k != removed_key}
        return broken, removed_key
    except Exception:
        return None


def generate_adversarial_pairs(weak_spots):
    """Generate adversarial training pairs using symbolic mutation.

    For each weak spot:
    - Take the prompt + response
    - Create a mutated (broken) version
    - The original is 'chosen', the mutated is 'rejected'
    """
    pairs = []

    for category, prompt, response, score in weak_spots[:100]:
        if category == "code":
            # Extract code blocks
            code_blocks = re.findall(r"```\w*\n(.*?)```", response, re.DOTALL)
            if not code_blocks:
                continue

            for mutation_fn in [mutate_code_remove_error_handling,
                                mutate_code_remove_imports,
                                mutate_code_remove_type_hints]:
                mutated_response = response
                for block in code_blocks:
                    mutated_block = mutation_fn(block)
                    if mutated_block != block:
                        mutated_response = mutated_response.replace(block, mutated_block, 1)

                if mutated_response != response:
                    pairs.append({
                        "prompt": prompt,
                        "chosen": response,
                        "rejected": mutated_response,
                        "mutation": mutation_fn.__name__,
                        "source": "adversarial_symbolic_mutation",
                    })

    return pairs


# ============================================================
# 4. META-ANALYSIS: The meta-improver improves itself
# ============================================================

def load_meta_history():
    """Load past meta-improver runs to detect trends in the meta-analysis itself."""
    history = []
    if os.path.exists(META_LOG):
        with open(META_LOG) as f:
            for line in f:
                try:
                    history.append(json.loads(line))
                except Exception:
                    continue
    return history


def meta_meta_analysis(meta_history):
    """Analyze trends in the meta-improver's own recommendations.

    This is the Hyperagent recursion: the meta-analysis of meta-analyses.
    If the meta-improver keeps recommending the same method but quality
    isn't improving, it should try something different.
    """
    if len(meta_history) < 3:
        return {"status": "insufficient_history", "runs": len(meta_history)}

    # Check if rankings have been stable (same top method)
    top_methods = []
    for run in meta_history[-5:]:
        rankings = run.get("rankings", {})
        if rankings:
            top_methods.append(list(rankings.keys())[0])

    if len(set(top_methods)) == 1 and len(top_methods) >= 3:
        return {
            "status": "stale_loop",
            "message": f"Same method ({top_methods[0]}) recommended {len(top_methods)} "
                       f"times in a row. The meta-loop is stagnating. "
                       f"Recommendation: force a different method next run.",
            "action": "diversify",
        }

    return {"status": "healthy", "diversity": len(set(top_methods))}


# ============================================================
# MAIN
# ============================================================

def run():
    print("=" * 60)
    print("META-IMPROVER: Self-Modifying Training Pipeline Analysis")
    print(f"Time: {datetime.now().isoformat()}")
    print("Inspired by: Hyperagents (2603.19461) + Learning to Disprove (2603.19514)")
    print("=" * 60)

    # 1. Analyze training history
    history = load_training_history()
    print(f"\n[1/5] Training runs analyzed: {len(history)}")
    rankings = rank_methods(history)
    for method, stats in rankings.items():
        print(f"  {method}: loss={stats['avg_loss']}, "
              f"time={stats['avg_hours']}h, "
              f"efficiency={stats['efficiency']}")

    # 2. Identify weak spots
    weak_spots = identify_weak_spots()
    print(f"\n[2/5] Weak spots found: {len(weak_spots)}")
    categories = Counter(w[0] for w in weak_spots)
    for cat, count in categories.most_common():
        print(f"  {cat}: {count} low-scoring responses")

    # 3. Generate adversarial training data
    adversarial_pairs = generate_adversarial_pairs(weak_spots)
    print(f"\n[3/5] Adversarial pairs generated: {len(adversarial_pairs)}")
    if adversarial_pairs:
        mutation_counts = Counter(p["mutation"] for p in adversarial_pairs)
        for mut, count in mutation_counts.most_common():
            print(f"  {mut}: {count} pairs")

        # Save adversarial pairs
        with open(ADVERSARIAL_OUTPUT, "w") as f:
            for pair in adversarial_pairs:
                f.write(json.dumps(pair) + "\n")
        print(f"  Saved to {ADVERSARIAL_OUTPUT}")

    # 4. Meta-meta analysis
    meta_history = load_meta_history()
    meta_meta = meta_meta_analysis(meta_history)
    print(f"\n[4/5] Meta-loop health: {meta_meta['status']}")
    if meta_meta.get("message"):
        print(f"  {meta_meta['message']}")

    # 5. Log everything
    entry = {
        "timestamp": datetime.now().isoformat(),
        "training_runs": len(history),
        "rankings": rankings,
        "weak_spots_count": len(weak_spots),
        "weak_categories": dict(categories),
        "adversarial_pairs": len(adversarial_pairs),
        "meta_meta": meta_meta,
    }
    os.makedirs(os.path.dirname(META_LOG), exist_ok=True)
    with open(META_LOG, "a") as f:
        f.write(json.dumps(entry) + "\n")

    print(f"\n[5/5] Analysis logged to {META_LOG}")
    print("=" * 60)


if __name__ == "__main__":
    run()
