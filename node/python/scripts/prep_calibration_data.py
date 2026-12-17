#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Prepare calibration dataset for NVFP4 quantization.

Mixes tool-use DPO pairs (domain-specific) with general text
to ensure all 256 MoE experts see calibration data.
"""
import json
import os
import random

TOOL_DATA = os.path.expanduser('~/.rigrun/training/tool-training-data.jsonl')
OUTPUT = '/tmp/calibration_data.json'
TARGET_SAMPLES = 512

def load_tool_samples():
    samples = []
    if os.path.exists(TOOL_DATA):
        with open(TOOL_DATA) as f:
            for line in f:
                try:
                    pair = json.loads(line)
                    # Use the prompt + chosen response as calibration text
                    text = pair.get('prompt', '') + '\n' + pair.get('chosen', '')
                    if len(text) > 100:
                        samples.append(text[:4096])
                except:
                    continue
    print(f'Loaded {len(samples)} tool-use samples')
    return samples

def load_conversation_samples():
    log_dir = os.path.expanduser('~/.rigrun/conversations/claude-sessions')
    samples = []
    if os.path.exists(log_dir):
        for fn in sorted(os.listdir(log_dir)):
            if not fn.endswith('.jsonl'):
                continue
            with open(os.path.join(log_dir, fn)) as f:
                for line in f:
                    try:
                        entry = json.loads(line)
                        msgs = entry.get('request', {}).get('messages', [])
                        for msg in msgs:
                            content = msg.get('content', '')
                            if isinstance(content, str) and len(content) > 100:
                                samples.append(content[:4096])
                            elif isinstance(content, list):
                                text = ' '.join(
                                    b.get('text', '') for b in content
                                    if isinstance(b, dict) and b.get('type') == 'text'
                                )
                                if len(text) > 100:
                                    samples.append(text[:4096])
                    except:
                        continue
    print(f'Loaded {len(samples)} conversation samples')
    return samples

def generate_diverse_prompts():
    """Generate diverse prompts to activate different expert pathways."""
    prompts = [
        # Code tasks (different languages)
        'Write a Python function to implement binary search on a sorted array.',
        'Create a Go HTTP server with middleware for logging and authentication.',
        'Write a React component that fetches data from an API and displays it in a table.',
        'Implement a Rust function for parallel merge sort using rayon.',
        'Write a SQL query to find the top 10 customers by revenue with window functions.',
        # Reasoning tasks
        'Explain the difference between TCP and UDP protocols.',
        'What are the SOLID principles in software engineering? Give examples.',
        'Compare and contrast microservices and monolithic architectures.',
        # Creative/diverse
        'Write a haiku about machine learning.',
        'Translate this to French: The weather is beautiful today.',
        # Math/logic
        'Prove that the square root of 2 is irrational.',
        'What is the time complexity of Dijkstras algorithm?',
        # Long-form
        'Write a detailed technical specification for a REST API that manages a library system with books, authors, and borrowing records.',
    ]
    print(f'Generated {len(prompts)} diverse prompts')
    return prompts

def main():
    tool_samples = load_tool_samples()
    conv_samples = load_conversation_samples()
    diverse = generate_diverse_prompts()

    all_samples = tool_samples + conv_samples + diverse
    random.shuffle(all_samples)

    # Deduplicate by first 200 chars
    seen = set()
    unique = []
    for s in all_samples:
        key = s[:200]
        if key not in seen:
            seen.add(key)
            unique.append(s)

    # Take up to TARGET_SAMPLES
    calibration = unique[:TARGET_SAMPLES]
    print(f'Final calibration set: {len(calibration)} unique samples')

    with open(OUTPUT, 'w') as f:
        json.dump(calibration, f)

    print(f'Saved to {OUTPUT}')

if __name__ == '__main__':
    main()
