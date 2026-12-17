#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""SimPO training with Unsloth + TRL.

SimPO (Simple Preference Optimization) is reference-free -- no need
to load a reference model, saving ~50% memory vs DPO. Often
outperforms DPO on alignment benchmarks.

Uses TRL's CPOTrainer with loss_type="simpo".
"""

import json
import os
import subprocess
import sys
from datetime import datetime, timezone

MODEL_PATH = "/models/Qwen3.5-122B-A10B-GPTQ-Int4"
DATASET_DIR = os.path.expanduser("~/.rigrun/training/dpo-dataset")
CHECKPOINT_BASE = os.path.expanduser("~/.rigrun/training/checkpoints")
LLAMA_CPP_DIR = "/opt/llama.cpp"

LORA_R = 16
LORA_ALPHA = 32
MAX_SEQ_LENGTH = 4096
BATCH_SIZE = 1
GRADIENT_ACCUMULATION = 8
LEARNING_RATE = 5e-6
NUM_EPOCHS = 1
SIMPO_GAMMA = 0.5  # reward margin
WARMUP_RATIO = 0.1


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


def train():
    if not os.path.exists(DATASET_DIR):
        print(f"No dataset at {DATASET_DIR}. Run build_dpo_dataset.py first.")
        sys.exit(1)

    if not check_gpu_free():
        print("Aborting -- free GPU memory first.")
        sys.exit(1)

    run_id = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    output_dir = os.path.join(CHECKPOINT_BASE, f"simpo-{run_id}")
    adapter_dir = os.path.join(output_dir, "final-adapter")
    os.makedirs(output_dir, exist_ok=True)

    print(f"\n=== SimPO Training Run: {run_id} ===")
    print(f"Model: {MODEL_PATH}")
    print(f"SimPO gamma: {SIMPO_GAMMA}")

    from unsloth import FastLanguageModel
    from trl import CPOConfig, CPOTrainer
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
    dataset = load_from_disk(DATASET_DIR)
    print(f"Dataset size: {len(dataset)} preference pairs")

    training_args = CPOConfig(
        output_dir=output_dir,
        per_device_train_batch_size=BATCH_SIZE,
        gradient_accumulation_steps=GRADIENT_ACCUMULATION,
        learning_rate=LEARNING_RATE,
        num_train_epochs=NUM_EPOCHS,
        loss_type="simpo",
        cpo_alpha=0.0,
        simpo_gamma=SIMPO_GAMMA,
        max_length=MAX_SEQ_LENGTH,
        max_prompt_length=MAX_SEQ_LENGTH // 2,
        logging_steps=1,
        save_steps=50,
        save_total_limit=2,
        bf16=True,
        optim="adamw_8bit",
        warmup_ratio=WARMUP_RATIO,
        lr_scheduler_type="cosine",
        remove_unused_columns=False,
        report_to="none",
    )

    print("\n--- Training (SimPO) ---")
    trainer = CPOTrainer(
        model=model,
        args=training_args,
        train_dataset=dataset,
        processing_class=tokenizer,
    )

    train_result = trainer.train()

    print("\nSaving adapter...")
    model.save_pretrained(adapter_dir)
    tokenizer.save_pretrained(adapter_dir)

    metrics = {
        "run_id": run_id,
        "method": "simpo",
        "dataset_size": len(dataset),
        "train_loss": train_result.training_loss,
        "train_runtime": train_result.metrics.get("train_runtime"),
        "simpo_gamma": SIMPO_GAMMA,
        "lora_r": LORA_R,
        "learning_rate": LEARNING_RATE,
    }
    with open(os.path.join(output_dir, "metrics.json"), "w") as f:
        json.dump(metrics, f, indent=2)

    print(f"\n=== SimPO complete. Loss: {train_result.training_loss:.4f} ===")
    print(f"Adapter: {adapter_dir}")
    return adapter_dir


def convert_to_gguf(adapter_dir):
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
    adapter_dir = train()
    if adapter_dir:
        convert_to_gguf(adapter_dir)
