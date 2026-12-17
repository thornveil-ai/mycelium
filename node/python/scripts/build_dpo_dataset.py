#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Build DPO training dataset from scored preference pairs.

Reads pairs-*.jsonl files, filters by agreement score,
deduplicates, and creates a HuggingFace Dataset for TRL DPOTrainer.

Also merges synthetic tool-use training data when available.
"""

import glob
import json
import os

from datasets import Dataset

PAIRS_DIR = os.path.expanduser("~/.rigrun/training/pairs")
DATASET_DIR = os.path.expanduser("~/.rigrun/training/dpo-dataset")
TOOL_DATA_PATH = os.path.expanduser("~/.rigrun/training/tool-training-data.jsonl")
AGREEMENT_THRESHOLD = 0.4  # Minimum agreement to include

# RAFT filtering (ArXiv 2504.11343): keep only partially-correct samples
# Filter out all-pass (both high) and all-fail (both low) — keep informative signal
RAFT_MIN_SCORE_GAP = 0.1     # Minimum gap between chosen/rejected scores
RAFT_ALL_PASS_THRESHOLD = 0.8  # Both scores above this = trivially correct
RAFT_ALL_FAIL_THRESHOLD = 0.2  # Both scores below this = trivially wrong


def load_all_pairs() -> tuple[list[dict], int]:
    """Load all preference pairs, filtering by agreement."""
    pairs = []
    filtered = 0
    seen_prompts = set()

    for path in sorted(glob.glob(os.path.join(PAIRS_DIR, "pairs-*.jsonl"))):
        with open(path, encoding="utf-8") as f:
            for line in f:
                try:
                    pair = json.loads(line)
                except json.JSONDecodeError:
                    continue

                # Deduplicate
                key = pair["prompt"][:200]
                if key in seen_prompts:
                    continue
                seen_prompts.add(key)

                # Filter by agreement
                agreement = pair.get("agreement_score", 1.0)
                if agreement < AGREEMENT_THRESHOLD:
                    filtered += 1
                    continue

                # RAFT filtering: discard all-pass and all-fail pairs
                chosen_score = pair.get("chosen_score", 0.5)
                rejected_score = pair.get("rejected_score", 0.5)
                score_gap = abs(chosen_score - rejected_score)

                if score_gap < RAFT_MIN_SCORE_GAP:
                    filtered += 1
                    continue  # Not informative — scores too similar

                if chosen_score > RAFT_ALL_PASS_THRESHOLD and rejected_score > RAFT_ALL_PASS_THRESHOLD:
                    filtered += 1
                    continue  # Both high — trivially correct, no learning signal

                if chosen_score < RAFT_ALL_FAIL_THRESHOLD and rejected_score < RAFT_ALL_FAIL_THRESHOLD:
                    filtered += 1
                    continue  # Both low — trivially wrong, no learning signal

                pairs.append(pair)

    return pairs, filtered


def merge_tool_training(records: list[dict], tool_data_path: str) -> list[dict]:
    """Merge synthetic tool-use training data into the DPO dataset.

    Reads tool-training-data.jsonl and appends each pair in the same
    {prompt, chosen, rejected} format used by the rest of the pipeline.

    Args:
        records: Existing DPO records (mutated in-place and returned).
        tool_data_path: Path to the tool training JSONL file.

    Returns:
        The records list with tool-training pairs appended.
    """
    if not os.path.exists(tool_data_path):
        print(f"No tool training data at {tool_data_path} — skipping merge.")
        return records

    tool_count = 0
    # Use hash of full prompt for dedup (tool-training prompts share a long
    # system prefix, so truncated keys collide).
    import hashlib
    seen_hashes = {hashlib.md5(r["prompt"].encode()).hexdigest() for r in records}

    with open(tool_data_path, encoding="utf-8") as f:
        for line in f:
            try:
                pair = json.loads(line)
            except json.JSONDecodeError:
                continue

            # The tool-training data already has prompt/chosen/rejected in the
            # correct format. Just deduplicate against existing records.
            key = hashlib.md5(pair["prompt"].encode()).hexdigest()
            if key in seen_hashes:
                continue
            seen_hashes.add(key)

            records.append({
                "prompt": pair["prompt"],
                "chosen": pair["chosen"],
                "rejected": pair["rejected"],
            })
            tool_count += 1

    print(f"Merged {tool_count} tool-use training pairs from {tool_data_path}")
    return records


def build_dataset():
    """Convert preference pairs to HuggingFace Dataset for DPO."""
    pairs, filtered = load_all_pairs()

    # Curriculum ordering (ArXiv 2505.20075): sort by difficulty (score gap)
    # Present easier pairs first (larger gap = clearer signal = easier)
    pairs.sort(key=lambda p: p.get("score_gap", abs(p.get("chosen_score", 0) - p.get("rejected_score", 0))), reverse=True)

    records = []
    for pair in pairs:
        prompt_messages = pair.get("messages", [
            {"role": "user", "content": pair["prompt"]}
        ])
        records.append({
            "prompt": json.dumps(prompt_messages),
            "chosen": pair["chosen"],
            "rejected": pair["rejected"],
        })

    organic_count = len(records)

    # Merge synthetic tool-use training data
    records = merge_tool_training(records, TOOL_DATA_PATH)

    if not records:
        print("No preference pairs found. Run best_of_n.py and/or generate_tool_training.py first.")
        return None

    dataset = Dataset.from_list(records)
    dataset.save_to_disk(DATASET_DIR)

    print(f"Built DPO dataset: {len(records)} total preference pairs")
    print(f"  Organic (best-of-n):     {organic_count}")
    print(f"  Synthetic (tool-use):    {len(records) - organic_count}")
    print(f"  Filtered out:            {filtered}")
    print(f"Saved to: {DATASET_DIR}")

    # Stats (only for organic pairs that have scores)
    scores = [(p.get("chosen_score", 0), p.get("rejected_score", 0),
               p.get("score_gap", 0), p.get("agreement_score", 0)) for p in pairs]
    if scores:
        avg_gap = sum(s[2] for s in scores) / len(scores)
        avg_agreement = sum(s[3] for s in scores) / len(scores)
        print(f"Organic avg score gap: {avg_gap:.3f}")
        print(f"Organic avg agreement: {avg_agreement:.3f}")

    return len(records)


if __name__ == "__main__":
    count = build_dataset()
    if count is not None:
        print(f"\nDataset ready for training with {count} pairs.")
