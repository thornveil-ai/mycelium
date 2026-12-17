#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""DPO training with Unsloth + TRL on Qwen3.5-122B-A10B GPTQ.

Loads the GPTQ-Int4 model with Unsloth LoRA, trains DPO on
preference pairs, and saves the LoRA adapter for GGUF conversion.

IMPORTANT: All inference services must be stopped before running
this script — the 122B model needs most of the 96 GB VRAM.
"""

import json
import os
import subprocess
import sys
from datetime import datetime, timezone

# === Configuration ===
MODEL_PATH = "/models/Qwen3.5-122B-A10B-GPTQ-Int4"
DATASET_DIR = os.path.expanduser("~/.rigrun/training/dpo-dataset")
CHECKPOINT_BASE = os.path.expanduser("~/.rigrun/training/checkpoints")
LLAMA_CPP_DIR = "/opt/llama.cpp"

# LoRA parameters
LORA_R = 16
LORA_ALPHA = 32
LORA_DROPOUT = 0
MAX_SEQ_LENGTH = 4096

# Training parameters
BATCH_SIZE = 1
GRADIENT_ACCUMULATION = 8
LEARNING_RATE = 5e-6
NUM_EPOCHS = 1
DPO_BETA = 0.1
WARMUP_RATIO = 0.1


def check_gpu_free():
    """Verify GPU memory is mostly free (services should be stopped)."""
    try:
        result = subprocess.run(
            ["nvidia-smi", "--query-gpu=memory.used,memory.total", "--format=csv,noheader,nounits"],
            capture_output=True, text=True,
        )
        used, total = [int(x.strip()) for x in result.stdout.strip().split(",")]
        free_pct = (total - used) / total * 100
        print(f"GPU Memory: {used} / {total} MiB ({free_pct:.1f}% free)")
        if free_pct < 50:
            print("WARNING: Less than 50% GPU memory free. Are inference services still running?")
            print("Stop them with: sudo systemctl stop llama-server llama-embed llama-rerank llama-classify llama-vision rigrun")
            return False
        return True
    except Exception as e:
        print(f"Could not check GPU: {e}")
        return True


def train():
    """Run DPO training."""
    if not os.path.exists(DATASET_DIR):
        print(f"No dataset at {DATASET_DIR}. Run build_dpo_dataset.py first.")
        sys.exit(1)

    if not check_gpu_free():
        print("Aborting — free GPU memory first.")
        sys.exit(1)

    # Timestamp for this run
    run_id = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    output_dir = os.path.join(CHECKPOINT_BASE, f"dpo-{run_id}")
    adapter_dir = os.path.join(output_dir, "final-adapter")
    os.makedirs(output_dir, exist_ok=True)

    print(f"\n=== DPO Training Run: {run_id} ===")
    print(f"Model: {MODEL_PATH}")
    print(f"Dataset: {DATASET_DIR}")
    print(f"Output: {output_dir}")
    print(f"LoRA: r={LORA_R}, alpha={LORA_ALPHA}")
    print(f"Training: bs={BATCH_SIZE}, grad_accum={GRADIENT_ACCUMULATION}, lr={LEARNING_RATE}")
    print()

    # Import heavy deps only when training
    from unsloth import FastLanguageModel
    from trl import DPOConfig, DPOTrainer
    from datasets import load_from_disk

    # Load model with Unsloth
    print("Loading model...")
    model, tokenizer = FastLanguageModel.from_pretrained(
        model_name=MODEL_PATH,
        max_seq_length=MAX_SEQ_LENGTH,
        load_in_4bit=True,
    )

    # Apply LoRA
    print("Applying LoRA adapter...")
    model = FastLanguageModel.get_peft_model(
        model,
        r=LORA_R,
        target_modules=[
            "q_proj", "k_proj", "v_proj", "o_proj",
            "gate_proj", "up_proj", "down_proj",
        ],
        lora_alpha=LORA_ALPHA,
        lora_dropout=LORA_DROPOUT,
        bias="none",
        use_gradient_checkpointing="unsloth",
        use_dora=True,  # DoRA: +3-4% quality, zero inference overhead (ArXiv 2402.09353)
    )

    # Load dataset
    print("Loading dataset...")
    dataset = load_from_disk(DATASET_DIR)
    print(f"Dataset size: {len(dataset)} preference pairs")

    # DPO training config
    training_args = DPOConfig(
        output_dir=output_dir,
        per_device_train_batch_size=BATCH_SIZE,
        gradient_accumulation_steps=GRADIENT_ACCUMULATION,
        learning_rate=LEARNING_RATE,
        num_train_epochs=NUM_EPOCHS,
        beta=DPO_BETA,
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
        report_to="none",  # Set to "wandb" to enable W&B logging
    )

    # Create trainer
    print("Initializing DPO trainer...")
    trainer = DPOTrainer(
        model=model,
        args=training_args,
        train_dataset=dataset,
        processing_class=tokenizer,
    )

    # Train
    print("\n--- Training ---")
    train_result = trainer.train()

    # Save
    print("\nSaving adapter...")
    model.save_pretrained(adapter_dir)
    tokenizer.save_pretrained(adapter_dir)

    # Save training metrics
    metrics = {
        "run_id": run_id,
        "dataset_size": len(dataset),
        "train_loss": train_result.training_loss,
        "train_runtime": train_result.metrics.get("train_runtime"),
        "model": MODEL_PATH,
        "lora_r": LORA_R,
        "lora_alpha": LORA_ALPHA,
        "learning_rate": LEARNING_RATE,
        "epochs": NUM_EPOCHS,
        "dpo_beta": DPO_BETA,
    }
    metrics_path = os.path.join(output_dir, "metrics.json")
    with open(metrics_path, "w") as f:
        json.dump(metrics, f, indent=2)

    print(f"\n=== Training complete ===")
    print(f"Loss: {train_result.training_loss:.4f}")
    print(f"Adapter saved to: {adapter_dir}")
    print(f"Metrics saved to: {metrics_path}")

    return adapter_dir


def convert_adapter_to_gguf(adapter_dir: str) -> str | None:
    """Convert LoRA adapter to GGUF format for llama.cpp."""
    convert_script = os.path.join(LLAMA_CPP_DIR, "convert_lora_to_gguf.py")
    if not os.path.exists(convert_script):
        print(f"WARNING: {convert_script} not found. Cannot convert to GGUF.")
        return None

    gguf_path = os.path.join(adapter_dir, "adapter.gguf")
    print(f"\nConverting adapter to GGUF: {gguf_path}")

    result = subprocess.run(
        [
            sys.executable, convert_script,
            "--outfile", gguf_path,
            adapter_dir,
        ],
        capture_output=True, text=True,
    )

    if result.returncode == 0:
        print(f"GGUF adapter saved to: {gguf_path}")
        return gguf_path
    else:
        print(f"GGUF conversion failed:\n{result.stderr}")
        return None


if __name__ == "__main__":
    adapter_dir = train()
    if adapter_dir:
        gguf_path = convert_adapter_to_gguf(adapter_dir)
        if gguf_path:
            print(f"\nReady! Add to llama-server with: --lora {gguf_path}")
        else:
            print("\nAdapter saved but GGUF conversion failed.")
            print("You can convert manually later with convert_lora_to_gguf.py")
