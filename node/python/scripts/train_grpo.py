#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""GRPO training with Unsloth + TRL + DAPO enhancements.

GRPO (Group Relative Policy Optimization) generates multiple
completions per prompt during training, scores them with a reward
model, and optimizes policy based on relative rankings within
each group. More sample-efficient than DPO.

DAPO enhancements (ArXiv 2503.14476):
- Clip-Higher: asymmetric clipping (epsilon=0.2, epsilon_high=0.28)
  prevents entropy collapse by allowing the policy to increase
  probability of good actions more freely than it decreases them.
- Dynamic Sampling: filters out prompts where all completions score
  uniformly (all good or all bad), keeping only informative signal.

Requires the reward model to be loaded for scoring.
"""

import json
import os
import subprocess
import sys
from datetime import datetime, timezone

MODEL_PATH = "/models/Qwen3.5-122B-A10B-GPTQ-Int4"
REWARD_MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
DATASET_DIR = os.path.expanduser("~/.rigrun/training/dpo-dataset")
CHECKPOINT_BASE = os.path.expanduser("~/.rigrun/training/checkpoints")
LLAMA_CPP_DIR = "/opt/llama.cpp"

LORA_R = 16
LORA_ALPHA = 32
MAX_SEQ_LENGTH = 2048  # Shorter for GRPO (generates multiple completions)
BATCH_SIZE = 1
GRADIENT_ACCUMULATION = 4
LEARNING_RATE = 1e-6  # Lower LR for GRPO (more aggressive updates)
NUM_EPOCHS = 1
NUM_GENERATIONS = 2  # 2-GRPO: 98% of 16-GRPO perf at 12.5% compute (ArXiv 2510.00977)
WARMUP_RATIO = 0.1

# DAPO Clip-Higher (ArXiv 2503.14476)
# Standard PPO clips ratio to [1-epsilon, 1+epsilon].
# DAPO uses asymmetric: [1-epsilon, 1+epsilon_high] where epsilon_high > epsilon.
# This prevents entropy collapse by allowing probability increases more freely.
EPSILON = 0.2       # Lower clip bound (standard)
EPSILON_HIGH = 0.28  # Upper clip bound (DAPO: higher to prevent entropy collapse)

# DAPO Dynamic Sampling thresholds
# Filter out prompts where all completions score similarly (no learning signal).
DYNAMIC_SAMPLING_ENABLED = True
DYNAMIC_SAMPLING_STD_THRESHOLD = 0.05  # Min std-dev of reward scores within a group


def check_gpu_free():
    try:
        result = subprocess.run(
            ["nvidia-smi", "--query-gpu=memory.used,memory.total", "--format=csv,noheader,nounits"],
            capture_output=True, text=True,
        )
        used, total = [int(x.strip()) for x in result.stdout.strip().split(",")]
        free_pct = (total - used) / total * 100
        print(f"GPU Memory: {used} / {total} MiB ({free_pct:.1f}% free)")
        if free_pct < 50:
            print("WARNING: Less than 50% GPU memory free.")
            return False
        return True
    except Exception:
        return True


def build_prompt_dataset():
    """Extract just the prompts from the DPO dataset for GRPO."""
    from datasets import load_from_disk, Dataset

    dpo = load_from_disk(DATASET_DIR)
    prompts = [{"prompt": row["prompt"]} for row in dpo]
    return Dataset.from_list(prompts)


def create_reward_function():
    """Create a reward function using Skywork-Reward-V2."""
    import torch
    from transformers import AutoModelForSequenceClassification, AutoTokenizer

    print("Loading reward model for GRPO...")
    tokenizer = AutoTokenizer.from_pretrained(REWARD_MODEL_PATH, trust_remote_code=True)
    model = AutoModelForSequenceClassification.from_pretrained(
        REWARD_MODEL_PATH, torch_dtype=torch.float32, trust_remote_code=True,
    )
    model.eval()

    def reward_fn(completions, prompts=None):
        """Score a batch of completions."""
        scores = []
        for i, completion in enumerate(completions):
            prompt = prompts[i] if prompts else ""
            messages = [
                {"role": "user", "content": prompt},
                {"role": "assistant", "content": completion},
            ]
            text = tokenizer.apply_chat_template(
                messages, tokenize=False, add_generation_prompt=False
            )
            inputs = tokenizer(text, return_tensors="pt", truncation=True, max_length=4096)
            with torch.no_grad():
                score = model(**inputs).logits[0].item()
            scores.append(score)
        return scores

    return reward_fn


def apply_dynamic_sampling(dataset):
    """DAPO Dynamic Sampling: pre-filter prompts that are too easy or too hard.

    Uses the reward model to pre-score a small set of completions per prompt.
    Filters out prompts where all completions score uniformly (std < threshold),
    indicating either trivially easy (all good) or trivially hard (all bad) prompts.

    This is a pre-training filter -- the actual GRPO training will generate its
    own completions, but this removes prompts unlikely to produce learning signal.
    """
    if not DYNAMIC_SAMPLING_ENABLED:
        print("Dynamic Sampling disabled, using full dataset.")
        return dataset

    import requests
    import numpy as np
    from datasets import Dataset as HFDataset

    print(f"\n--- DAPO Dynamic Sampling (std threshold={DYNAMIC_SAMPLING_STD_THRESHOLD}) ---")

    # Use the inference server to generate quick completions for filtering
    LLAMA_URL = "http://127.0.0.1:8080/v1/chat/completions"
    N_PROBE = 3  # Quick probe completions per prompt
    filtered_prompts = []
    removed_uniform = 0

    # Try the reward scoring endpoint first (faster if available)
    REWARD_URL = "http://localhost:8085/score"
    use_reward_endpoint = False
    try:
        resp = requests.get("http://localhost:8085/health", timeout=2)
        use_reward_endpoint = resp.status_code == 200
    except Exception:
        pass

    for idx, row in enumerate(dataset):
        prompt = row["prompt"]
        if idx % 10 == 0:
            print(f"  Probing {idx+1}/{len(dataset)}...")

        # Generate quick probe completions
        scores = []
        for seed in range(N_PROBE):
            try:
                resp = requests.post(LLAMA_URL, json={
                    "model": "qwen3.5-122b",
                    "messages": [{"role": "user", "content": prompt}],
                    "max_tokens": 256,  # Short probes
                    "temperature": 0.9,
                    "seed": seed * 100 + idx,
                }, timeout=60)
                if resp.status_code != 200:
                    continue
                completion = resp.json()["choices"][0]["message"]["content"]

                # Score the probe completion
                if use_reward_endpoint:
                    score_resp = requests.post(REWARD_URL, json={
                        "prompt": prompt,
                        "response": completion,
                    }, timeout=10)
                    if score_resp.status_code == 200:
                        scores.append(score_resp.json().get("score", 0.0))
                else:
                    # Fallback: use length-normalized heuristic for quick filtering
                    scores.append(len(completion) / 256.0)  # Rough proxy
            except Exception:
                continue

        if len(scores) < 2:
            # Could not probe enough -- keep the prompt (benefit of the doubt)
            filtered_prompts.append(row)
            continue

        std = float(np.std(scores))
        if std < DYNAMIC_SAMPLING_STD_THRESHOLD:
            removed_uniform += 1
            continue

        filtered_prompts.append(row)

    print(f"  Dynamic Sampling: kept {len(filtered_prompts)}/{len(dataset)} prompts")
    print(f"  Removed {removed_uniform} uniform-scoring prompts")

    if not filtered_prompts:
        print("  WARNING: All prompts filtered! Using original dataset.")
        return dataset

    return HFDataset.from_list(filtered_prompts)


def train():
    if not os.path.exists(DATASET_DIR):
        print(f"No dataset at {DATASET_DIR}.")
        sys.exit(1)

    if not check_gpu_free():
        sys.exit(1)

    run_id = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    output_dir = os.path.join(CHECKPOINT_BASE, f"grpo-{run_id}")
    adapter_dir = os.path.join(output_dir, "final-adapter")
    os.makedirs(output_dir, exist_ok=True)

    print(f"\n=== GRPO Training Run: {run_id} ===")
    print(f"Model: {MODEL_PATH}")
    print(f"Generations per prompt: {NUM_GENERATIONS}")
    print(f"DAPO Clip-Higher: epsilon={EPSILON}, epsilon_high={EPSILON_HIGH}")
    print(f"DAPO Dynamic Sampling: {'enabled' if DYNAMIC_SAMPLING_ENABLED else 'disabled'}")

    from unsloth import FastLanguageModel
    from trl import GRPOConfig, GRPOTrainer
    from datasets import load_from_disk

    print("Loading model...")
    model, tokenizer = FastLanguageModel.from_pretrained(
        model_name=MODEL_PATH,
        max_seq_length=MAX_SEQ_LENGTH,
        load_in_4bit=True,
    )

    print("Applying LoRA adapter...")
    model = FastLanguageModel.get_peft_model(
        model,
        r=LORA_R,
        target_modules=[
            "q_proj", "k_proj", "v_proj", "o_proj",
            "gate_proj", "up_proj", "down_proj",
        ],
        lora_alpha=LORA_ALPHA,
        lora_dropout=0,
        bias="none",
        use_gradient_checkpointing="unsloth",
        use_dora=True,  # DoRA: +3-4% quality, zero inference overhead (ArXiv 2402.09353)
    )

    print("Loading dataset...")
    dataset = build_prompt_dataset()
    print(f"Raw prompts: {len(dataset)}")

    # DAPO Dynamic Sampling: filter uninformative prompts
    # This requires the inference server to be running for probe completions.
    # If the server is not available (stopped for training), we skip dynamic sampling
    # and rely on the RAFT filtering already applied in build_dpo_dataset.py.
    import requests
    try:
        requests.get("http://127.0.0.1:8080/health", timeout=2)
        dataset = apply_dynamic_sampling(dataset)
    except Exception:
        print("Inference server not available -- skipping dynamic sampling pre-filter.")
        print("(RAFT filtering from build_dpo_dataset.py is still applied.)")

    print(f"Final prompts for training: {len(dataset)}")

    reward_fn = create_reward_function()

    training_args = GRPOConfig(
        output_dir=output_dir,
        per_device_train_batch_size=BATCH_SIZE,
        gradient_accumulation_steps=GRADIENT_ACCUMULATION,
        learning_rate=LEARNING_RATE,
        num_train_epochs=NUM_EPOCHS,
        num_generations=NUM_GENERATIONS,
        max_completion_length=MAX_SEQ_LENGTH // 2,
        max_prompt_length=MAX_SEQ_LENGTH // 2,
        # DAPO Clip-Higher (ArXiv 2503.14476):
        # TRL 0.24.0 supports epsilon (lower clip) and epsilon_high (upper clip).
        # Standard PPO: ratio clipped to [1-epsilon, 1+epsilon] = [0.8, 1.2]
        # DAPO:         ratio clipped to [1-epsilon, 1+epsilon_high] = [0.8, 1.28]
        # The asymmetric clip allows the model to increase probability of good
        # actions more aggressively while still constraining probability decreases,
        # preventing the entropy collapse that plagues standard GRPO training.
        epsilon=EPSILON,
        epsilon_high=EPSILON_HIGH,
        logging_steps=1,
        save_steps=50,
        save_total_limit=2,
        bf16=True,
        optim="adamw_8bit",
        warmup_ratio=WARMUP_RATIO,
        lr_scheduler_type="cosine",
        report_to="none",
    )

    print("\n--- Training (GRPO with DAPO Clip-Higher) ---")
    trainer = GRPOTrainer(
        model=model,
        args=training_args,
        train_dataset=dataset,
        reward_funcs=reward_fn,
        processing_class=tokenizer,
    )

    train_result = trainer.train()

    print("\nSaving adapter...")
    model.save_pretrained(adapter_dir)
    tokenizer.save_pretrained(adapter_dir)

    metrics = {
        "run_id": run_id,
        "method": "grpo",
        "dapo_enhancements": {
            "clip_higher": {"epsilon": EPSILON, "epsilon_high": EPSILON_HIGH},
            "dynamic_sampling": DYNAMIC_SAMPLING_ENABLED,
            "dynamic_sampling_std_threshold": DYNAMIC_SAMPLING_STD_THRESHOLD,
        },
        "dataset_size": len(dataset),
        "train_loss": train_result.training_loss,
        "train_runtime": train_result.metrics.get("train_runtime"),
        "num_generations": NUM_GENERATIONS,
        "lora_r": LORA_R,
        "learning_rate": LEARNING_RATE,
    }
    with open(os.path.join(output_dir, "metrics.json"), "w") as f:
        json.dump(metrics, f, indent=2)

    print(f"\n=== GRPO complete. Loss: {train_result.training_loss:.4f} ===")
    print(f"Adapter: {adapter_dir}")
    return adapter_dir


def convert_to_gguf(adapter_dir):
    script = os.path.join(LLAMA_CPP_DIR, "convert_lora_to_gguf.py")
    if not os.path.exists(script):
        return None
    gguf_path = os.path.join(adapter_dir, "adapter.gguf")
    result = subprocess.run(
        [sys.executable, script, "--outfile", gguf_path, adapter_dir],
        capture_output=True, text=True,
    )
    if result.returncode == 0:
        print(f"GGUF adapter: {gguf_path}")
        return gguf_path
    print(f"GGUF conversion failed: {result.stderr}")
    return None


if __name__ == "__main__":
    adapter_dir = train()
    if adapter_dir:
        convert_to_gguf(adapter_dir)
