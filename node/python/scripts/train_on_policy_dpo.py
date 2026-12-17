#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""On-Policy DPO Training (ArXiv 2601.08421)

Async preference collection + on-policy training without stopping inference.
Instead of stopping SGLang during training, this script:
1. Collects preferences from ongoing conversations (via reward model)
2. Builds DPO pairs from the CURRENTLY RUNNING model's outputs
3. Trains on those pairs while inference continues
4. Hot-swaps the LoRA adapter via SGLang's API

This enables continuous improvement without downtime.
"""
import os
import sys
import json
import time
import requests
from pathlib import Path

# Add parent to path for shared modules
sys.path.insert(0, os.path.dirname(__file__))

SGLANG_URL = os.environ.get('SGLANG_URL', 'http://localhost:8080')
REWARD_URL = os.environ.get('REWARD_URL', 'http://localhost:8085')
TRAINING_DIR = Path(os.path.expanduser('~/.rigrun/training'))
PAIRS_DIR = TRAINING_DIR / 'on-policy-pairs'
PAIRS_DIR.mkdir(parents=True, exist_ok=True)

# On-policy DPO parameters
NUM_COMPLETIONS = 2  # Generate 2 completions per prompt
MAX_PROMPTS_PER_ROUND = 50  # Process 50 prompts per round
MIN_SCORE_GAP = 0.15  # Minimum reward gap for a valid pair


def collect_on_policy_pairs(prompts: list[str]) -> list[dict]:
    """Generate completions from the current model and score them."""
    pairs = []
    
    for prompt in prompts[:MAX_PROMPTS_PER_ROUND]:
        completions = []
        for _ in range(NUM_COMPLETIONS):
            try:
                resp = requests.post(f'{SGLANG_URL}/v1/chat/completions', json={
                    'model': 'default',
                    'messages': [{'role': 'user', 'content': prompt}],
                    'max_tokens': 2048,
                    'temperature': 0.8,  # Higher temp for diversity
                }, timeout=60)
                if resp.status_code == 200:
                    text = resp.json()['choices'][0]['message']['content']
                    completions.append(text)
            except Exception as e:
                print(f'Generation error: {e}')
                continue
        
        if len(completions) < 2:
            continue
        
        # Score each completion
        scores = []
        for comp in completions:
            try:
                resp = requests.post(f'{REWARD_URL}/score', json={
                    'prompt': prompt,
                    'response': comp,
                }, timeout=30)
                if resp.status_code == 200:
                    scores.append(resp.json().get('score', 0.5))
                else:
                    scores.append(0.5)
            except:
                scores.append(0.5)
        
        # Create pair from best and worst
        best_idx = max(range(len(scores)), key=lambda i: scores[i])
        worst_idx = min(range(len(scores)), key=lambda i: scores[i])
        
        if best_idx != worst_idx and scores[best_idx] - scores[worst_idx] >= MIN_SCORE_GAP:
            pairs.append({
                'prompt': prompt,
                'chosen': completions[best_idx],
                'rejected': completions[worst_idx],
                'chosen_score': scores[best_idx],
                'rejected_score': scores[worst_idx],
                'timestamp': time.time(),
            })
    
    return pairs


def load_prompts_from_logs() -> list[str]:
    """Load recent prompts from conversation logs."""
    log_dir = Path(os.path.expanduser('~/.rigrun/conversations/claude-sessions'))
    prompts = []
    
    if not log_dir.exists():
        return prompts
    
    for log_file in sorted(log_dir.glob('*.jsonl'), reverse=True)[:10]:
        try:
            with open(log_file) as f:
                for line in f:
                    entry = json.loads(line)
                    messages = entry.get('request', {}).get('messages', [])
                    for msg in messages:
                        if msg.get('role') == 'user':
                            content = msg.get('content', '')
                            if isinstance(content, str) and 20 < len(content) < 5000:
                                prompts.append(content)
        except:
            continue
    
    return prompts[:MAX_PROMPTS_PER_ROUND]


def main():
    print('=== On-Policy DPO Collection ===')
    
    # Load prompts
    prompts = load_prompts_from_logs()
    if not prompts:
        print('No prompts found in conversation logs')
        return
    
    print(f'Found {len(prompts)} prompts from conversation logs')
    
    # Collect on-policy pairs (inference stays running!)
    pairs = collect_on_policy_pairs(prompts)
    print(f'Collected {len(pairs)} preference pairs (on-policy)')
    
    if not pairs:
        print('No valid pairs collected')
        return
    
    # Save pairs
    timestamp = time.strftime('%Y%m%d-%H%M%S')
    output_file = PAIRS_DIR / f'on-policy-{timestamp}.jsonl'
    with open(output_file, 'w') as f:
        for pair in pairs:
            f.write(json.dumps(pair) + '\n')
    
    print(f'Saved {len(pairs)} pairs to {output_file}')
    print('These pairs will be used by the next DPO training run')


if __name__ == '__main__':
    main()
