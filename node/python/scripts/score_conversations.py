#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Score conversation logs with Skywork-Reward-V2-Qwen3-0.6B.

Reads JSONL logs from claude-sessions, scores each (prompt, response)
pair with the reward model, and writes results to a scores file.
Runs on CPU (~1.2 GB RAM for the 0.6B model).
"""

import glob
import json
import os
import sys
from datetime import datetime, timezone

import torch
from transformers import AutoModelForSequenceClassification, AutoTokenizer

MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
LOG_DIR = os.path.expanduser("~/.rigrun/conversations/claude-sessions")
SCORES_DIR = os.path.expanduser("~/.rigrun/training/scores")
SCORED_TRACKER = os.path.join(SCORES_DIR, ".scored_offsets.json")

os.makedirs(SCORES_DIR, exist_ok=True)


def load_reward_model():
    """Load Skywork reward model on CPU."""
    print(f"Loading reward model from {MODEL_PATH}...")
    tokenizer = AutoTokenizer.from_pretrained(MODEL_PATH, trust_remote_code=True)
    model = AutoModelForSequenceClassification.from_pretrained(
        MODEL_PATH,
        torch_dtype=torch.float32,
        trust_remote_code=True,
    )
    model.eval()
    print("Reward model loaded (CPU).")
    return model, tokenizer


def score_pair(model, tokenizer, prompt: str, response: str) -> float:
    """Score a (prompt, response) pair. Returns scalar reward."""
    messages = [
        {"role": "user", "content": prompt},
        {"role": "assistant", "content": response},
    ]
    text = tokenizer.apply_chat_template(messages, tokenize=False, add_generation_prompt=False)
    inputs = tokenizer(text, return_tensors="pt", truncation=True, max_length=4096)
    with torch.no_grad():
        score = model(**inputs).logits[0].item()
    return score


def _extract_text_from_content(content) -> str:
    """Extract text from content that may be a string or array of blocks.

    Claude Code sends user messages as arrays:
      [{"type": "text", "text": "..."}, {"type": "tool_result", ...}]
    Plain string content is also supported.
    """
    if isinstance(content, str):
        return content.strip()
    if isinstance(content, list):
        text_parts = []
        for block in content:
            if isinstance(block, dict):
                if block.get("type") == "text":
                    text_parts.append(block.get("text", ""))
                elif block.get("type") == "tool_result":
                    # Include tool result content for context
                    tool_content = block.get("content", "")
                    if isinstance(tool_content, str) and len(tool_content) < 2000:
                        text_parts.append(tool_content)
                    elif isinstance(tool_content, list):
                        for tc in tool_content:
                            if isinstance(tc, dict) and tc.get("type") == "text":
                                t = tc.get("text", "")
                                if len(t) < 2000:
                                    text_parts.append(t)
        return "\n".join(text_parts).strip()
    return ""


def extract_prompt_response(entry: dict) -> tuple[str, str] | None:
    """Extract the last user message and assistant response from a log entry."""
    req = entry.get("request", {})
    resp = entry.get("response", {})

    if entry.get("status") != 200:
        return None

    # Get last user message
    messages = req.get("messages", [])
    user_msgs = [m for m in messages if m.get("role") == "user"]
    if not user_msgs:
        return None

    prompt = _extract_text_from_content(user_msgs[-1].get("content", ""))
    if not prompt or len(prompt) < 10:
        return None

    # Get assistant response text (may include tool_use blocks with text)
    content = resp.get("content", [])
    if isinstance(content, list):
        text_parts = [c.get("text", "") for c in content if c.get("type") == "text"]
        response_text = "\n".join(text_parts).strip()
    elif isinstance(content, str):
        response_text = content.strip()
    else:
        response_text = ""

    if not response_text:
        return None

    # Skip very short responses (likely just tool calls with no explanation)
    if len(response_text) < 20:
        return None

    return prompt, response_text


def load_scored_offsets() -> dict:
    """Track which log entries have already been scored."""
    if os.path.exists(SCORED_TRACKER):
        with open(SCORED_TRACKER) as f:
            return json.load(f)
    return {}


def save_scored_offsets(offsets: dict):
    with open(SCORED_TRACKER, "w") as f:
        json.dump(offsets, f)


def score_all():
    """Score all unscored conversation entries."""
    model, tokenizer = load_reward_model()
    offsets = load_scored_offsets()

    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    scores_file = os.path.join(SCORES_DIR, f"scores-{today}.jsonl")

    scored_count = 0
    skipped = 0

    # Fix 14: Open scores file once outside the loop to avoid reopening per entry
    with open(scores_file, "a", encoding="utf-8") as sf:
        for jsonl_path in sorted(glob.glob(os.path.join(LOG_DIR, "*.jsonl"))):
            filename = os.path.basename(jsonl_path)
            start_offset = offsets.get(filename, 0)

            with open(jsonl_path, encoding="utf-8") as f:
                lines = f.readlines()

            for i, line in enumerate(lines):
                if i < start_offset:
                    continue

                try:
                    entry = json.loads(line)
                except json.JSONDecodeError:
                    continue

                pair = extract_prompt_response(entry)
                if pair is None:
                    skipped += 1
                    continue

                prompt, response = pair
                reward = score_pair(model, tokenizer, prompt, response)

                score_entry = {
                    "timestamp": entry.get("timestamp"),
                    "source_file": filename,
                    "line_index": i,
                    "prompt": prompt,
                    "response": response,
                    "reward_score": round(reward, 4),
                    "scored_at": datetime.now(timezone.utc).isoformat(),
                }

                sf.write(json.dumps(score_entry, ensure_ascii=False) + "\n")

                scored_count += 1
                print(f"  Scored [{reward:+.3f}] {prompt[:60]}...")

            offsets[filename] = len(lines)

    save_scored_offsets(offsets)
    print(f"\nDone. Scored {scored_count} entries, skipped {skipped}.")
    if scored_count > 0:
        print(f"Scores written to {scores_file}")


if __name__ == "__main__":
    score_all()
