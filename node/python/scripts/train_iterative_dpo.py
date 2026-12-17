#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Iterative DPO with Verifiable Rewards (DPO-VP).

Based on ArXiv 2503.12854. Multi-round DPO where each round:
1. Generate completions from the current model
2. Score with code_scorer (verifiable) + Skywork reward model
3. Build preference pairs from scored completions
4. Train DPO on new pairs
5. Repeat until convergence or max rounds

Key insight: iterative refinement produces stronger alignment than
single-shot DPO because each round trains on increasingly difficult
preference pairs that the current policy finds challenging.

Uses existing train_dpo.py for base training logic and code_scorer.py
for verifiable reward signals on code-containing responses.
"""

import json
import os
import subprocess
import sys
from datetime import datetime, timezone
from typing import Optional

import requests

# Reuse paths and config from the base training scripts
MODEL_PATH = "/models/Qwen3.5-122B-A10B-GPTQ-Int4"
REWARD_MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
DATASET_DIR = os.path.expanduser("~/.rigrun/training/dpo-dataset")
CHECKPOINT_BASE = os.path.expanduser("~/.rigrun/training/checkpoints")
LLAMA_CPP_DIR = "/opt/llama.cpp"
SCRIPTS_DIR = os.path.dirname(os.path.abspath(__file__))

# Iterative DPO config
MAX_ROUNDS = 3              # Maximum training rounds
N_COMPLETIONS = 4           # Completions per prompt per round
CONVERGENCE_THRESHOLD = 0.005  # Stop if loss delta < this between rounds
TEMPERATURE = 0.8           # Generation temperature
MAX_TOKENS = 2048           # Max tokens per completion
MAX_PROMPTS_PER_ROUND = 50  # Limit prompts per round for compute budget

# DPO training hyperparameters (same as train_dpo.py defaults)
LORA_R = 16
LORA_ALPHA = 32
MAX_SEQ_LENGTH = 4096
BATCH_SIZE = 1
GRADIENT_ACCUMULATION = 8
LEARNING_RATE = 5e-6
NUM_EPOCHS = 1
DPO_BETA = 0.1
WARMUP_RATIO = 0.1

# Scoring
LLAMA_URL = "http://127.0.0.1:8080/v1/chat/completions"
REWARD_URL = "http://localhost:8085/score"

# Import code_scorer from same directory
sys.path.insert(0, SCRIPTS_DIR)


def check_gpu_free():
    """Verify GPU memory is mostly free."""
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


def load_prompts():
    """Load prompts from the existing DPO dataset."""
    from datasets import load_from_disk

    if not os.path.exists(DATASET_DIR):
        print(f"No dataset at {DATASET_DIR}. Run build_dpo_dataset.py first.")
        sys.exit(1)

    dpo = load_from_disk(DATASET_DIR)
    prompts = []
    seen = set()
    for row in dpo:
        prompt = row["prompt"]
        key = prompt[:200]
        if key not in seen:
            seen.add(key)
            prompts.append(prompt)

    # Limit to budget
    prompts = prompts[:MAX_PROMPTS_PER_ROUND]
    print(f"Loaded {len(prompts)} unique prompts for iterative DPO.")
    return prompts


def generate_completions(prompt, n=N_COMPLETIONS, server_url=LLAMA_URL):
    """Generate N completions for a prompt using the inference server."""
    completions = []
    for i in range(n):
        try:
            resp = requests.post(server_url, json={
                "model": "qwen3.5-122b",
                "messages": [{"role": "user", "content": prompt}],
                "max_tokens": MAX_TOKENS,
                "temperature": TEMPERATURE,
                "seed": i * 1000,
            }, timeout=300)
            if resp.status_code == 200:
                text = resp.json()["choices"][0]["message"]["content"]
                completions.append(text)
        except Exception as e:
            print(f"  Generation {i} failed: {e}")
    return completions


def score_completion(prompt, completion):
    """Score a completion using code_scorer (verifiable) + reward model.

    For code-containing responses, code_scorer provides a verifiable signal
    via syntax checking and sandboxed execution. For text-heavy responses,
    the Skywork reward model provides the primary signal.

    Returns a dict with component scores and final combined score.
    """
    from code_scorer import adaptive_score

    # Try the Skywork reward endpoint
    reward_score = 0.0
    try:
        resp = requests.post(REWARD_URL, json={
            "prompt": prompt,
            "response": completion,
        }, timeout=10)
        if resp.status_code == 200:
            reward_score = resp.json().get("score", 0.0)
    except Exception:
        # Fallback: load reward model locally
        reward_score = _score_with_local_reward(prompt, completion)

    # Get adaptive score (combines reward + code quality + execution)
    result = adaptive_score(completion, reward_score)
    return result


# Cache for the local reward model (loaded once)
_local_reward_model = None
_local_reward_tokenizer = None


def _score_with_local_reward(prompt, completion):
    """Fallback: score with locally-loaded Skywork reward model."""
    global _local_reward_model, _local_reward_tokenizer

    if _local_reward_model is None:
        import torch
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        print("  Loading local reward model (fallback)...")
        _local_reward_tokenizer = AutoTokenizer.from_pretrained(
            REWARD_MODEL_PATH, trust_remote_code=True
        )
        _local_reward_model = AutoModelForSequenceClassification.from_pretrained(
            REWARD_MODEL_PATH, torch_dtype=torch.float32, trust_remote_code=True,
        )
        _local_reward_model.eval()

    import torch
    messages = [
        {"role": "user", "content": prompt},
        {"role": "assistant", "content": completion},
    ]
    text = _local_reward_tokenizer.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=False
    )
    inputs = _local_reward_tokenizer(text, return_tensors="pt", truncation=True, max_length=4096)
    with torch.no_grad():
        return _local_reward_model(**inputs).logits[0].item()


def build_pairs_from_scored(prompts_with_scores):
    """Build DPO preference pairs from scored completions.

    For each prompt, pick the best and worst completions as chosen/rejected.
    Filters out pairs where the score gap is too small.
    """
    from datasets import Dataset

    MIN_SCORE_GAP = 0.1
    pairs = []

    for item in prompts_with_scores:
        prompt = item["prompt"]
        scored = item["scored_completions"]

        if len(scored) < 2:
            continue

        # Sort by final_score descending
        scored.sort(key=lambda x: x["final_score"], reverse=True)
        best = scored[0]
        worst = scored[-1]

        gap = best["final_score"] - worst["final_score"]
        if gap < MIN_SCORE_GAP:
            continue

        pairs.append({
            "prompt": json.dumps([{"role": "user", "content": prompt}]),
            "chosen": best["text"],
            "rejected": worst["text"],
        })

    if not pairs:
        return None

    return Dataset.from_list(pairs)


def train_dpo_round(dataset, round_num, run_id, prev_adapter_dir=None):
    """Run a single round of DPO training.

    Args:
        dataset: HuggingFace Dataset with prompt/chosen/rejected columns
        round_num: Current round number (1-indexed)
        run_id: Parent run ID
        prev_adapter_dir: Path to previous round adapter (for warm-start)

    Returns:
        (adapter_dir, train_loss) tuple
    """
    from unsloth import FastLanguageModel
    from trl import DPOConfig, DPOTrainer

    output_dir = os.path.join(CHECKPOINT_BASE, f"iterative-dpo-{run_id}", f"round-{round_num}")
    adapter_dir = os.path.join(output_dir, "final-adapter")
    os.makedirs(output_dir, exist_ok=True)

    print(f"\n--- Round {round_num} DPO Training ---")
    print(f"  Dataset: {len(dataset)} pairs")
    print(f"  Output: {output_dir}")
    if prev_adapter_dir:
        print(f"  Warm-starting from: {prev_adapter_dir}")

    # Load model
    print("  Loading model...")
    model, tokenizer = FastLanguageModel.from_pretrained(
        model_name=MODEL_PATH,
        max_seq_length=MAX_SEQ_LENGTH,
        load_in_4bit=True,
    )

    # Apply LoRA
    print("  Applying LoRA adapter...")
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

    # If warm-starting from a previous round, load the adapter weights
    if prev_adapter_dir and os.path.exists(prev_adapter_dir):
        from peft import PeftModel
        print(f"  Loading adapter weights from round {round_num - 1}...")
        # Merge previous adapter weights as warm start
        try:
            model.load_adapter(prev_adapter_dir, adapter_name="prev_round")
            model.set_adapter("default")
            print("  Warm-start adapter loaded.")
        except Exception as e:
            print(f"  Could not load previous adapter: {e}")
            print("  Training from scratch this round.")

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
        report_to="none",
    )

    trainer = DPOTrainer(
        model=model,
        args=training_args,
        train_dataset=dataset,
        processing_class=tokenizer,
    )

    train_result = trainer.train()

    print("  Saving adapter...")
    model.save_pretrained(adapter_dir)
    tokenizer.save_pretrained(adapter_dir)

    loss = train_result.training_loss
    print(f"  Round {round_num} loss: {loss:.4f}")
    return adapter_dir, loss


def reload_adapter_to_server(adapter_dir):
    """Hot-reload the adapter into the running inference server.

    SGLang supports LoRA hot-swap. If the server is not running
    (we are in offline mode), this is a no-op.
    """
    try:
        # Check if the server is running
        resp = requests.get("http://127.0.0.1:8080/health", timeout=2)
        if resp.status_code != 200:
            return False
    except Exception:
        return False

    # SGLang LoRA swap via API (if supported)
    try:
        resp = requests.post("http://127.0.0.1:8080/update_lora", json={
            "lora_path": adapter_dir,
        }, timeout=30)
        if resp.status_code == 200:
            print(f"  Hot-reloaded adapter into inference server.")
            return True
    except Exception:
        pass

    print("  Could not hot-reload adapter (server may need restart).")
    return False


def iterative_train():
    """Run the full iterative DPO-VP pipeline."""
    run_id = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    run_dir = os.path.join(CHECKPOINT_BASE, f"iterative-dpo-{run_id}")
    os.makedirs(run_dir, exist_ok=True)

    print(f"\n{'=' * 60}")
    print(f"Iterative DPO-VP Training Run: {run_id}")
    print(f"Max rounds: {MAX_ROUNDS}")
    print(f"Completions per prompt: {N_COMPLETIONS}")
    print(f"Convergence threshold: {CONVERGENCE_THRESHOLD}")
    print(f"{'=' * 60}")

    if not check_gpu_free():
        sys.exit(1)

    # Load prompts
    prompts = load_prompts()
    if not prompts:
        print("No prompts available.")
        sys.exit(1)

    prev_adapter_dir = None
    prev_loss = None
    round_metrics = []

    for round_num in range(1, MAX_ROUNDS + 1):
        print(f"\n{'=' * 40}")
        print(f"  ROUND {round_num}/{MAX_ROUNDS}")
        print(f"{'=' * 40}")

        # Step 1: Generate completions from current model
        print(f"\n[Round {round_num}] Generating {N_COMPLETIONS} completions per prompt...")
        prompts_with_scores = []

        # Check if inference server is available for generation
        server_available = False
        try:
            resp = requests.get("http://127.0.0.1:8080/health", timeout=2)
            server_available = resp.status_code == 200
        except Exception:
            pass

        if not server_available and round_num == 1:
            # For round 1 without a server, use the existing DPO dataset
            print("Inference server not running. Using existing dataset for round 1.")
            from datasets import load_from_disk
            dataset = load_from_disk(DATASET_DIR)
        elif not server_available:
            print("Inference server not running. Cannot generate new completions.")
            print("Stopping after round", round_num - 1)
            break
        else:
            # Generate and score completions
            for idx, prompt in enumerate(prompts):
                if idx % 5 == 0:
                    print(f"  Generating for prompt {idx+1}/{len(prompts)}...")

                completions = generate_completions(prompt)
                if len(completions) < 2:
                    continue

                # Step 2: Score with verifiable rewards
                scored = []
                for comp in completions:
                    score_result = score_completion(prompt, comp)
                    scored.append({
                        "text": comp,
                        "final_score": score_result["final_score"],
                        "code_score": score_result["code_score"],
                        "execution_score": score_result["execution_score"],
                        "reward_score": score_result["reward_score"],
                        "content_type": score_result["content_type"],
                    })

                prompts_with_scores.append({
                    "prompt": prompt,
                    "scored_completions": scored,
                })

            if not prompts_with_scores:
                print(f"No scored completions in round {round_num}. Stopping.")
                break

            # Step 3: Build preference pairs from scored completions
            print(f"\n[Round {round_num}] Building preference pairs...")
            dataset = build_pairs_from_scored(prompts_with_scores)
            if dataset is None or len(dataset) == 0:
                print(f"No valid pairs in round {round_num}. Stopping.")
                break

            print(f"  Built {len(dataset)} preference pairs.")

        # Step 4: Train DPO on new pairs
        adapter_dir, loss = train_dpo_round(
            dataset, round_num, run_id, prev_adapter_dir
        )

        # Record metrics
        round_info = {
            "round": round_num,
            "loss": loss,
            "dataset_size": len(dataset),
            "adapter_dir": adapter_dir,
        }
        round_metrics.append(round_info)

        # Step 5: Convergence check
        if prev_loss is not None:
            delta = abs(prev_loss - loss)
            print(f"\n  Loss delta: {delta:.4f} (threshold: {CONVERGENCE_THRESHOLD})")
            if delta < CONVERGENCE_THRESHOLD:
                print(f"  Converged! Delta {delta:.4f} < {CONVERGENCE_THRESHOLD}")
                print(f"  Stopping after round {round_num}.")
                prev_adapter_dir = adapter_dir
                break

        prev_loss = loss
        prev_adapter_dir = adapter_dir

        # Between rounds: try to hot-reload the new adapter for generation
        if round_num < MAX_ROUNDS:
            reload_adapter_to_server(adapter_dir)

    # Save overall metrics
    final_metrics = {
        "run_id": run_id,
        "method": "iterative-dpo-vp",
        "total_rounds": len(round_metrics),
        "max_rounds": MAX_ROUNDS,
        "convergence_threshold": CONVERGENCE_THRESHOLD,
        "n_completions": N_COMPLETIONS,
        "rounds": round_metrics,
        "final_loss": round_metrics[-1]["loss"] if round_metrics else None,
        "final_adapter": prev_adapter_dir,
        "lora_r": LORA_R,
        "learning_rate": LEARNING_RATE,
        "dpo_beta": DPO_BETA,
    }
    metrics_path = os.path.join(run_dir, "metrics.json")
    with open(metrics_path, "w") as f:
        json.dump(final_metrics, f, indent=2)

    print(f"\n{'=' * 60}")
    print(f"Iterative DPO-VP Complete")
    print(f"  Rounds completed: {len(round_metrics)}")
    if round_metrics:
        print(f"  Final loss: {round_metrics[-1]['loss']:.4f}")
        if len(round_metrics) > 1:
            print(f"  Loss trajectory: {' -> '.join(f'{r['loss']:.4f}' for r in round_metrics)}")
    print(f"  Final adapter: {prev_adapter_dir}")
    print(f"  Metrics: {metrics_path}")
    print(f"{'=' * 60}")

    return prev_adapter_dir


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
    adapter_dir = iterative_train()
    if adapter_dir:
        gguf_path = convert_to_gguf(adapter_dir)
        if gguf_path:
            print(f"\nReady! Add to server with: --lora {gguf_path}")
        else:
            print("\nAdapter saved but GGUF conversion failed.")
