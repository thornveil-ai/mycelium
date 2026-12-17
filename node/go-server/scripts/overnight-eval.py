# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary
"""
Overnight Evaluation Sweep — runs test prompts against the current model,
records response quality metrics and Skywork Reward scores.
"""

import argparse
import json
import sys
import time

import requests


def run_eval(prompts_file, output_file, api_url, reward_url):
    with open(prompts_file) as f:
        prompts = json.load(f)

    # Handle both array-of-strings and array-of-objects
    if prompts and isinstance(prompts[0], dict):
        items = [(p.get("category", "general"), p.get("prompt", "")) for p in prompts]
    else:
        items = [("general", p) for p in prompts]

    results = []
    for i, (category, prompt) in enumerate(items):
        print(f"  [{i+1}/{len(items)}] {category}: {prompt[:60]}...", flush=True)
        start = time.time()
        try:
            resp = requests.post(api_url, json={
                "model": "qwen3.5-122b",
                "messages": [{"role": "user", "content": prompt}],
                "max_tokens": 1024,
                "temperature": 0.7,
            }, timeout=120)
            elapsed = time.time() - start

            if resp.ok:
                data = resp.json()
                content = data["choices"][0]["message"]["content"]
                usage = data.get("usage", {})

                # Score with Skywork Reward
                reward_score = None
                try:
                    r = requests.post(f"{reward_url}/score", json={
                        "messages": [
                            {"role": "user", "content": prompt},
                            {"role": "assistant", "content": content},
                        ]
                    }, timeout=30)
                    if r.ok:
                        reward_score = r.json().get("score")
                except Exception:
                    pass

                results.append({
                    "category": category,
                    "prompt": prompt,
                    "response": content,
                    "latency_s": round(elapsed, 2),
                    "tokens": usage.get("completion_tokens", 0),
                    "tok_per_s": round(usage.get("completion_tokens", 0) / max(elapsed, 0.1), 1),
                    "reward_score": reward_score,
                    "timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                })
            else:
                print(f"    ERROR: HTTP {resp.status_code}", flush=True)
        except Exception as e:
            print(f"    ERROR: {e}", flush=True)

        time.sleep(1)  # Gentle pacing

    with open(output_file, "w") as f:
        for r in results:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")

    # Summary
    scores = [r["reward_score"] for r in results if r.get("reward_score") is not None]
    avg_score = sum(scores) / len(scores) if scores else 0
    avg_latency = sum(r["latency_s"] for r in results) / len(results) if results else 0
    avg_tps = sum(r["tok_per_s"] for r in results) / len(results) if results else 0

    print(f"\n  Eval complete: {len(results)}/{len(items)} prompts", flush=True)
    print(f"  Avg reward: {avg_score:.2f}, Avg latency: {avg_latency:.1f}s, Avg tok/s: {avg_tps:.1f}", flush=True)


def main():
    parser = argparse.ArgumentParser(description="Overnight Evaluation Sweep")
    parser.add_argument("--prompts", required=True, help="Path to test-prompts.json")
    parser.add_argument("--output", required=True, help="Output JSONL path")
    parser.add_argument("--api-url", default="http://localhost:8080/v1/chat/completions")
    parser.add_argument("--reward-url", default="http://localhost:8085")
    args = parser.parse_args()

    run_eval(args.prompts, args.output, args.api_url, args.reward_url)


if __name__ == "__main__":
    main()
