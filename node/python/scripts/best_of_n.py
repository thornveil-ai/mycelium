#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Best-of-N generator with consistency scoring for DPO pair construction.

Generates N completions per prompt, scores them with:
- Reward model (Skywork-Reward-V2)
- Code quality + execution (adaptive weights)
- Inter-response agreement (TF-IDF cosine similarity)

Picks best/worst as (chosen, rejected) DPO pairs.
"""

import glob
import json
import os
import sys
from datetime import datetime, timezone

import numpy as np
import requests
from sklearn.feature_extraction.text import TfidfVectorizer
from sklearn.metrics.pairwise import cosine_similarity

sys.path.insert(0, os.path.dirname(__file__))
from code_scorer import adaptive_score

LLAMA_URL = "http://127.0.0.1:8080/v1/chat/completions"
PAIRS_DIR = os.path.expanduser("~/.rigrun/training/pairs")
LOG_DIR = os.path.expanduser("~/.rigrun/conversations/claude-sessions")

N_COMPLETIONS = 4
TEMPERATURE = 0.8
MAX_TOKENS = 2048
SCORE_GAP_THRESHOLD = 0.5
AGREEMENT_THRESHOLD = 0.4  # Min agreement to include in DPO dataset
MAX_PROMPTS_PER_RUN = 50

os.makedirs(PAIRS_DIR, exist_ok=True)


def load_reward_model():
    """Lazy-load reward model."""
    import torch
    from transformers import AutoModelForSequenceClassification, AutoTokenizer

    MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
    tokenizer = AutoTokenizer.from_pretrained(MODEL_PATH, trust_remote_code=True)
    model = AutoModelForSequenceClassification.from_pretrained(
        MODEL_PATH, torch_dtype=torch.float32, trust_remote_code=True,
    )
    model.eval()
    return model, tokenizer


def score_with_reward(model, tokenizer, prompt: str, response: str) -> float:
    """Score a pair with the reward model."""
    import torch

    messages = [
        {"role": "user", "content": prompt},
        {"role": "assistant", "content": response},
    ]
    text = tokenizer.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=False
    )
    inputs = tokenizer(text, return_tensors="pt", truncation=True, max_length=4096)
    with torch.no_grad():
        return model(**inputs).logits[0].item()


def compute_agreement(completions: list[str]) -> float:
    """Compute mean pairwise TF-IDF cosine similarity."""
    if len(completions) < 2:
        return 1.0
    try:
        vectorizer = TfidfVectorizer(max_features=5000)
        tfidf_matrix = vectorizer.fit_transform(completions)
        sim = cosine_similarity(tfidf_matrix)
        n = sim.shape[0]
        upper = sim[np.triu_indices(n, k=1)]
        return float(upper.mean())
    except Exception:
        return 0.5  # Fallback on error


def generate_completion(messages: list[dict], seed: int) -> str | None:
    """Generate a single completion from llama-server."""
    try:
        resp = requests.post(LLAMA_URL, json={
            "model": "qwen3.5-122b",
            "messages": messages,
            "max_tokens": MAX_TOKENS,
            "temperature": TEMPERATURE,
            "seed": seed,
        }, timeout=300)
        resp.raise_for_status()
        return resp.json()["choices"][0]["message"]["content"]
    except Exception as e:
        print(f"  Generation failed (seed={seed}): {e}")
        return None


def collect_prompts() -> list[dict]:
    """Collect unique prompts from conversation logs."""
    seen = set()
    prompts = []
    tracker_path = os.path.join(PAIRS_DIR, ".processed_prompts.json")

    processed = set()
    if os.path.exists(tracker_path):
        with open(tracker_path) as f:
            processed = set(json.load(f))

    for jsonl_path in sorted(glob.glob(os.path.join(LOG_DIR, "*.jsonl"))):
        with open(jsonl_path, encoding="utf-8") as f:
            for line in f:
                try:
                    entry = json.loads(line)
                except json.JSONDecodeError:
                    continue

                if entry.get("status") != 200:
                    continue

                messages = entry.get("request", {}).get("messages", [])
                user_msgs = [m for m in messages if m.get("role") == "user"]
                if not user_msgs:
                    continue

                prompt_text = user_msgs[-1].get("content", "")
                if not isinstance(prompt_text, str) or len(prompt_text) < 10:
                    continue

                prompt_key = prompt_text[:200]
                if prompt_key in seen or prompt_key in processed:
                    continue
                seen.add(prompt_key)

                prompts.append({
                    "prompt": prompt_text,
                    "messages": messages,
                })

    return prompts[:MAX_PROMPTS_PER_RUN]


def build_pairs():
    """Generate completions, score with agreement, build preference pairs."""
    prompts = collect_prompts()
    if not prompts:
        print("No new prompts to process.")
        return

    print(f"Found {len(prompts)} prompts to process.")
    print("Loading reward model...")
    reward_model, tokenizer = load_reward_model()

    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    pairs_file = os.path.join(PAIRS_DIR, f"pairs-{today}.jsonl")
    pair_count = 0
    filtered_low_agreement = 0

    for idx, item in enumerate(prompts):
        prompt = item["prompt"]
        messages = item["messages"]
        print(f"\n[{idx+1}/{len(prompts)}] {prompt[:60]}...")

        # Generate N completions
        completions = []
        for i in range(N_COMPLETIONS):
            text = generate_completion(messages, seed=i * 1000 + idx)
            if text:
                completions.append(text)

        if len(completions) < 2:
            print(f"  Only {len(completions)} completions, skipping.")
            continue

        # Compute agreement
        agreement = compute_agreement(completions)
        print(f"  Agreement: {agreement:.3f}")

        if agreement < AGREEMENT_THRESHOLD:
            print(f"  Low agreement ({agreement:.3f} < {AGREEMENT_THRESHOLD}), skipping.")
            filtered_low_agreement += 1
            continue

        # Score all completions with adaptive weights
        scored = []
        for comp in completions:
            reward = score_with_reward(reward_model, tokenizer, prompt, comp)
            adaptive = adaptive_score(comp, reward)
            # Apply agreement modifier
            base = adaptive["final_score"]
            modified = base * (0.5 + 0.5 * agreement)
            scored.append({
                "text": comp,
                "reward": round(reward, 4),
                "code_score": adaptive["code_score"],
                "execution_score": adaptive["execution_score"],
                "content_type": adaptive["content_type"],
                "base_score": round(base, 4),
                "final_score": round(modified, 4),
            })

        scored.sort(key=lambda x: x["final_score"], reverse=True)
        best = scored[0]
        worst = scored[-1]

        gap = best["final_score"] - worst["final_score"]
        print(f"  Best: {best['final_score']:+.3f}  Worst: {worst['final_score']:+.3f}  Gap: {gap:.3f}")

        if gap < SCORE_GAP_THRESHOLD:
            print(f"  Gap too small ({gap:.3f} < {SCORE_GAP_THRESHOLD}), skipping.")
            continue

        pair = {
            "prompt": prompt,
            "messages": messages,
            "chosen": best["text"],
            "rejected": worst["text"],
            "chosen_score": best["final_score"],
            "rejected_score": worst["final_score"],
            "score_gap": round(gap, 4),
            "agreement_score": round(agreement, 4),
            "content_type": best["content_type"],
            "created_at": datetime.now(timezone.utc).isoformat(),
        }

        with open(pairs_file, "a", encoding="utf-8") as f:
            f.write(json.dumps(pair, ensure_ascii=False) + "\n")
        pair_count += 1

    # Track processed prompts
    tracker_path = os.path.join(PAIRS_DIR, ".processed_prompts.json")
    processed = set()
    if os.path.exists(tracker_path):
        with open(tracker_path) as f:
            processed = set(json.load(f))
    for item in prompts:
        processed.add(item["prompt"][:200])
    with open(tracker_path, "w") as f:
        json.dump(list(processed), f)

    print(f"\nDone. Created {pair_count} preference pairs.")
    print(f"Filtered {filtered_low_agreement} prompts for low agreement.")
    if pair_count > 0:
        print(f"Pairs written to {pairs_file}")


if __name__ == "__main__":
    build_pairs()
