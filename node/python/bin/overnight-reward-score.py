# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary
"""
Overnight Reward Scoring — batch-scores recent conversations via Skywork Reward.
Creates preference data for future SimPO training.
"""

import argparse
import json
import os
import sqlite3
import time

import requests


def score_conversations(reward_url, output_path, db_path="/opt/rigrun/data/rigrun.db"):
    if not os.path.exists(db_path):
        print(f"  No database found at {db_path}", flush=True)
        return

    try:
        conn = sqlite3.connect(db_path, timeout=5)
        conn.row_factory = sqlite3.Row
        cursor = conn.execute("""
            SELECT id, role, content FROM messages
            WHERE role IN ('user', 'assistant')
            ORDER BY id DESC LIMIT 200
        """)
        rows = cursor.fetchall()
        conn.close()
    except Exception as e:
        print(f"  DB query failed (schema may differ): {e}", flush=True)
        return

    if not rows:
        print("  No messages to score", flush=True)
        return

    # Group into user-assistant pairs (chronological)
    pairs = []
    rows_list = list(reversed(rows))
    i = 0
    while i < len(rows_list) - 1:
        if rows_list[i]["role"] == "user" and rows_list[i + 1]["role"] == "assistant":
            pairs.append((rows_list[i]["content"], rows_list[i + 1]["content"]))
            i += 2
        else:
            i += 1

    scored = 0
    with open(output_path, "a") as f:
        for user_msg, asst_msg in pairs[-50:]:
            try:
                resp = requests.post(
                    f"{reward_url}/score",
                    json={
                        "messages": [
                            {"role": "user", "content": user_msg},
                            {"role": "assistant", "content": asst_msg},
                        ]
                    },
                    timeout=30,
                )
                if resp.ok:
                    score = resp.json().get("score", 0.0)
                    f.write(json.dumps({
                        "prompt": user_msg[:500],
                        "response": asst_msg[:2000],
                        "reward_score": score,
                        "timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                    }) + "\n")
                    scored += 1
            except Exception:
                pass

    print(f"  Scored {scored} conversation pairs", flush=True)


def main():
    parser = argparse.ArgumentParser(description="Overnight Reward Scoring")
    parser.add_argument("--reward-url", default="http://localhost:8085")
    parser.add_argument("--output", default="/opt/rigrun/training/data/reward_scores.jsonl")
    parser.add_argument("--db", default="/opt/rigrun/data/rigrun.db")
    args = parser.parse_args()

    score_conversations(args.reward_url, args.output, args.db)


if __name__ == "__main__":
    main()
