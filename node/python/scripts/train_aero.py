#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""AERO training with Unsloth + TRL.

AERO (Advantage-Estimated Reinforcement from Online data, ArXiv 2602.14338)
is a drop-in replacement for GRPO that reduces compute by ~48% with equal
quality. Instead of generating a full group of completions and computing
group-relative advantages, AERO uses an exponential moving average (EMA)
baseline to estimate advantages, requiring fewer rollouts per prompt.

Key difference from GRPO:
  - GRPO: advantage = (reward - group_mean) / group_std
  - AERO: advantage = reward - ema_baseline
  - EMA updated after each batch: ema = beta * ema + (1 - beta) * batch_mean_reward

Falls back to standard GRPO if AERO-specific logic fails.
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
MAX_SEQ_LENGTH = 2048
BATCH_SIZE = 1
GRADIENT_ACCUMULATION = 4
LEARNING_RATE = 1e-6
NUM_EPOCHS = 1
NUM_GENERATIONS = 1  # AERO key advantage: only 1 generation needed (vs 2+ for GRPO)
WARMUP_RATIO = 0.1

# AERO-specific hyperparameters
EMA_BETA = 0.95          # EMA decay rate for baseline (higher = smoother, slower adaptation)
EMA_WARMUP_STEPS = 5     # Use simple mean for first N steps before switching to EMA
CLIP_ADVANTAGE = 5.0     # Clip advantages for stability
LOG_EMA_EVERY = 1        # Log EMA baseline every N steps


def check_gpu_free():
    """Check GPU memory availability."""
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
    """Extract just the prompts from the DPO dataset for AERO."""
    from datasets import load_from_disk, Dataset

    dpo = load_from_disk(DATASET_DIR)
    prompts = [{"prompt": row["prompt"]} for row in dpo]
    return Dataset.from_list(prompts)


class AERORewardWrapper:
    """Wraps a reward function with AERO EMA baseline advantage estimation.

    Instead of GRPO group-relative advantages (which require multiple
    completions to compute a meaningful mean/std), AERO maintains a running
    EMA of reward scores as the baseline. This means:
      - Only 1 completion per prompt is needed (vs 2-16 for GRPO)
      - ~48% compute savings with equal quality
      - Smoother training dynamics from the slowly-adapting baseline

    The wrapper intercepts reward scores, computes advantages against the
    EMA baseline, updates the EMA, and returns modified scores that encode
    the advantage signal.
    """

    def __init__(self, reward_fn, beta=EMA_BETA, warmup_steps=EMA_WARMUP_STEPS,
                 clip=CLIP_ADVANTAGE):
        self.reward_fn = reward_fn
        self.beta = beta
        self.warmup_steps = warmup_steps
        self.clip = clip

        # EMA state
        self.ema_baseline = 0.0
        self.step_count = 0
        self.reward_history = []  # For warmup phase
        self.ema_log = []  # Track EMA evolution

    def __call__(self, completions, prompts=None):
        """Score completions and return EMA-adjusted advantage scores."""
        # Get raw reward scores from the underlying reward model
        raw_scores = self.reward_fn(completions, prompts=prompts)

        # Compute batch mean reward
        batch_mean = sum(raw_scores) / len(raw_scores) if raw_scores else 0.0

        # Update EMA baseline
        self.step_count += 1
        self.reward_history.append(batch_mean)

        if self.step_count <= self.warmup_steps:
            # During warmup, use simple running mean as baseline
            self.ema_baseline = sum(self.reward_history) / len(self.reward_history)
        else:
            # EMA update: baseline = beta * baseline + (1 - beta) * batch_mean
            self.ema_baseline = (
                self.beta * self.ema_baseline + (1 - self.beta) * batch_mean
            )

        # Compute advantages: reward - ema_baseline
        advantages = []
        for score in raw_scores:
            adv = score - self.ema_baseline
            # Clip for stability
            adv = max(-self.clip, min(self.clip, adv))
            advantages.append(adv)

        # Log EMA evolution
        if self.step_count % LOG_EMA_EVERY == 0:
            mean_adv = sum(advantages) / len(advantages) if advantages else 0.0
            self.ema_log.append({
                "step": self.step_count,
                "ema_baseline": round(self.ema_baseline, 4),
                "batch_mean_reward": round(batch_mean, 4),
                "batch_size": len(raw_scores),
                "mean_advantage": round(mean_adv, 4),
            })
            print(
                f"  [AERO step {self.step_count}] "
                f"EMA={self.ema_baseline:.4f}  "
                f"batch_reward={batch_mean:.4f}  "
                f"mean_adv={mean_adv:.4f}"
            )

        return advantages

    def get_ema_log(self):
        """Return the full EMA evolution log for metrics."""
        return self.ema_log

    def get_summary(self):
        """Return summary statistics."""
        mean_overall = 0.0
        if self.reward_history:
            mean_overall = sum(self.reward_history) / len(self.reward_history)
        return {
            "final_ema_baseline": round(self.ema_baseline, 4),
            "total_steps": self.step_count,
            "warmup_steps_used": min(self.step_count, self.warmup_steps),
            "beta": self.beta,
            "reward_history_len": len(self.reward_history),
            "mean_reward_overall": round(mean_overall, 4),
        }


def create_reward_function():
    """Create a reward function using Skywork-Reward-V2."""
    import torch
    from transformers import AutoModelForSequenceClassification, AutoTokenizer

    print("Loading reward model for AERO...")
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


def train_aero():
    """Run AERO training. Falls back to standard GRPO on failure."""
    if not os.path.exists(DATASET_DIR):
        print(f"No dataset at {DATASET_DIR}.")
        sys.exit(1)

    if not check_gpu_free():
        sys.exit(1)

    run_id = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    output_dir = os.path.join(CHECKPOINT_BASE, f"aero-{run_id}")
    adapter_dir = os.path.join(output_dir, "final-adapter")
    os.makedirs(output_dir, exist_ok=True)

    print(f"\n=== AERO Training Run: {run_id} ===")
    print(f"Model: {MODEL_PATH}")
    print(f"EMA beta: {EMA_BETA}")
    print(f"EMA warmup steps: {EMA_WARMUP_STEPS}")
    print(f"Generations per prompt: {NUM_GENERATIONS} (vs 2+ for GRPO)")

    from unsloth import FastLanguageModel
    from trl import GRPOConfig, GRPOTrainer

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
        use_dora=True,
    )

    print("Loading dataset...")
    dataset = build_prompt_dataset()
    print(f"Prompts: {len(dataset)}")

    # Create reward function and wrap with AERO EMA baseline
    raw_reward_fn = create_reward_function()
    aero_reward = AERORewardWrapper(
        raw_reward_fn,
        beta=EMA_BETA,
        warmup_steps=EMA_WARMUP_STEPS,
        clip=CLIP_ADVANTAGE,
    )

    try:
        training_args = GRPOConfig(
            output_dir=output_dir,
            per_device_train_batch_size=BATCH_SIZE,
            gradient_accumulation_steps=GRADIENT_ACCUMULATION,
            learning_rate=LEARNING_RATE,
            num_train_epochs=NUM_EPOCHS,
            num_generations=NUM_GENERATIONS,
            max_completion_length=MAX_SEQ_LENGTH // 2,
            max_prompt_length=MAX_SEQ_LENGTH // 2,
            logging_steps=1,
            save_steps=50,
            save_total_limit=2,
            bf16=True,
            optim="adamw_8bit",
            warmup_ratio=WARMUP_RATIO,
            lr_scheduler_type="cosine",
            report_to="none",
        )

        print("\n--- Training (AERO: EMA-based advantage estimation) ---")
        trainer = GRPOTrainer(
            model=model,
            args=training_args,
            train_dataset=dataset,
            reward_funcs=aero_reward,
            processing_class=tokenizer,
        )

        train_result = trainer.train()
        method_used = "aero"

    except Exception as e:
        print(f"\nAERO training failed: {e}")
        print("Falling back to standard GRPO...")

        # Fallback: use raw reward function with standard GRPO (2 generations)
        fallback_args = GRPOConfig(
            output_dir=output_dir,
            per_device_train_batch_size=BATCH_SIZE,
            gradient_accumulation_steps=GRADIENT_ACCUMULATION,
            learning_rate=LEARNING_RATE,
            num_train_epochs=NUM_EPOCHS,
            num_generations=2,  # Standard GRPO needs >= 2
            max_completion_length=MAX_SEQ_LENGTH // 2,
            max_prompt_length=MAX_SEQ_LENGTH // 2,
            logging_steps=1,
            save_steps=50,
            save_total_limit=2,
            bf16=True,
            optim="adamw_8bit",
            warmup_ratio=WARMUP_RATIO,
            lr_scheduler_type="cosine",
            report_to="none",
        )

        trainer = GRPOTrainer(
            model=model,
            args=fallback_args,
            train_dataset=dataset,
            reward_funcs=raw_reward_fn,
            processing_class=tokenizer,
        )

        train_result = trainer.train()
        method_used = "grpo-fallback"

    print("\nSaving adapter...")
    model.save_pretrained(adapter_dir)
    tokenizer.save_pretrained(adapter_dir)

    # Build metrics
    metrics = {
        "run_id": run_id,
        "method": method_used,
        "dataset_size": len(dataset),
        "train_loss": train_result.training_loss,
        "train_runtime": train_result.metrics.get("train_runtime"),
        "num_generations": NUM_GENERATIONS if method_used == "aero" else 2,
        "lora_r": LORA_R,
        "learning_rate": LEARNING_RATE,
    }

    # Add AERO-specific metrics
    if method_used == "aero":
        aero_summary = aero_reward.get_summary()
        metrics["aero"] = aero_summary
        metrics["aero"]["ema_beta"] = EMA_BETA
        metrics["aero"]["ema_warmup_steps"] = EMA_WARMUP_STEPS
        metrics["aero"]["clip_advantage"] = CLIP_ADVANTAGE

        # Save full EMA evolution log
        ema_log = aero_reward.get_ema_log()
        if ema_log:
            ema_log_path = os.path.join(output_dir, "ema_baseline_log.jsonl")
            with open(ema_log_path, "w") as f:
                for entry in ema_log:
                    f.write(json.dumps(entry) + "\n")
            print(f"EMA baseline log: {ema_log_path}")
            print(f"Final EMA baseline: {aero_summary['final_ema_baseline']}")
            print(f"Mean reward overall: {aero_summary['mean_reward_overall']}")

    with open(os.path.join(output_dir, "metrics.json"), "w") as f:
        json.dump(metrics, f, indent=2)

    print(f"\n=== {method_used.upper()} complete. Loss: {train_result.training_loss:.4f} ===")
    print(f"Adapter: {adapter_dir}")
    return adapter_dir


def convert_to_gguf(adapter_dir):
    """Convert LoRA adapter to GGUF format for llama.cpp."""
    script = os.path.join(LLAMA_CPP_DIR, "convert_lora_to_gguf.py")
    if not os.path.exists(script):
        print(f"WARNING: {script} not found.")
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
    adapter_dir = train_aero()
    if adapter_dir:
        convert_to_gguf(adapter_dir)
