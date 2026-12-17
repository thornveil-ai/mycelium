#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Self-quantize Qwen3.5-122B-A10B to NVFP4 with proper layer sensitivity.

Strategy: nvfp4 for MoE expert MLPs ONLY.
All attention, GDN/Mamba, embedding, lm_head, gates stay in BF16/FP16.

This avoids the garbage-output issue from the community checkpoint which
quantized attention layers too aggressively for the hybrid architecture.
"""
import json
import os
import sys

MODEL_PATH = "/models/Qwen3.5-122B-A10B-BF16"
OUTPUT_PATH = "/models/Qwen3.5-122B-A10B-NVFP4-Custom"
CALIB_SIZE = 512

def check_model_downloaded():
    """Verify BF16 model is fully downloaded."""
    index_file = os.path.join(MODEL_PATH, "model.safetensors.index.json")
    if not os.path.exists(index_file):
        print(f"Model not found at {MODEL_PATH}")
        print("Download with: huggingface-cli download Qwen/Qwen3.5-122B-A10B --local-dir " + MODEL_PATH)
        sys.exit(1)

    with open(index_file) as f:
        index = json.load(f)

    expected_files = set(index["weight_map"].values())
    missing = []
    for fn in expected_files:
        if not os.path.exists(os.path.join(MODEL_PATH, fn)):
            missing.append(fn)

    if missing:
        print(f"Missing {len(missing)} shard files:")
        for f in missing[:5]:
            print(f"  {f}")
        sys.exit(1)

    print(f"Model verified: {len(expected_files)} shard files present")
    return True


def create_quantization_config():
    """Create the quantization config that keeps sensitive layers in BF16."""
    # Layers to KEEP in full precision (NOT quantize to FP4)
    skip_patterns = [
        # Embeddings and output
        "*embed_tokens*",
        "*lm_head*",

        # ALL GDN/Mamba linear attention layers (hybrid architecture critical)
        "*linear_attn*",

        # Regular attention layers (sensitive to FP4)
        "*self_attn.q_proj*",
        "*self_attn.k_proj*",
        "*self_attn.v_proj*",
        "*self_attn.o_proj*",

        # Layer norms
        "*layernorm*",
        "*layer_norm*",
        "*norm*",

        # MoE router gates (need precision for routing decisions)
        "*mlp.gate*",
        "*shared_expert_gate*",

        # Shared expert (dense expert, not sparse)
        "*shared_expert.gate_proj*",
        "*shared_expert.up_proj*",
        "*shared_expert.down_proj*",

        # MTP (multi-token prediction) heads
        "*mtp*",

        # First and last blocks (numerically sensitive)
        "model.layers.0.*",
        "model.layers.1.*",
        "model.language_model.layers.0.*",
        "model.language_model.layers.1.*",
    ]

    config = {
        "quant_cfg": {
            "skip_names": skip_patterns,
        }
    }

    config_path = "/tmp/nvfp4_quant_config.json"
    with open(config_path, "w") as f:
        json.dump(config, f, indent=2)

    print(f"Quantization config saved to {config_path}")
    print(f"Layers to skip: {len(skip_patterns)} patterns")
    print("Quantizing ONLY: MoE expert gate_proj, up_proj, down_proj (sparse experts)")

    return config_path


def run_quantization():
    """Run the quantization using nvidia-modelopt."""
    check_model_downloaded()
    config_path = create_quantization_config()

    print(f"\n{'='*60}")
    print(f"NVFP4 QUANTIZATION")
    print(f"  Source: {MODEL_PATH}")
    print(f"  Output: {OUTPUT_PATH}")
    print(f"  Format: nvfp4 (MoE experts only, rest in BF16)")
    print(f"  Calibration: {CALIB_SIZE} samples")
    print(f"{'='*60}\n")

    # Try nvidia-modelopt approach
    try:
        import modelopt.torch.quantization as mtq
        from modelopt.torch.export import export_hf
        from transformers import AutoModelForCausalLM, AutoTokenizer
        import torch

        print("Loading tokenizer...")
        tokenizer = AutoTokenizer.from_pretrained(MODEL_PATH, trust_remote_code=True)

        print("Loading model with low memory mode...")
        model = AutoModelForCausalLM.from_pretrained(
            MODEL_PATH,
            torch_dtype=torch.bfloat16,
            device_map="auto",
            trust_remote_code=True,
            low_cpu_mem_usage=True,
        )

        print(f"Model loaded. Device map: {model.hf_device_map if hasattr(model, 'hf_device_map') else 'single device'}")

        # Define quantization config
        quant_config = mtq.NVFP4_DEFAULT_CFG.copy()

        # Apply skip patterns
        with open(config_path) as f:
            skip_cfg = json.load(f)

        # Register skip patterns
        for pattern in skip_cfg["quant_cfg"]["skip_names"]:
            quant_config["quant_cfg"][pattern] = {"enable": False}

        print("Preparing calibration data...")
        # Use model's own tokenizer with wikitext for calibration
        from datasets import load_dataset
        calib_dataset = load_dataset("wikitext", "wikitext-103-v1", split="train")

        calib_texts = []
        for item in calib_dataset:
            text = item.get("text", "")
            if len(text) > 100:
                calib_texts.append(text)
            if len(calib_texts) >= CALIB_SIZE:
                break

        def calibration_loop():
            """Run calibration samples through the model."""
            for i, text in enumerate(calib_texts):
                inputs = tokenizer(text, return_tensors="pt", max_length=2048, truncation=True)
                inputs = {k: v.to(model.device) for k, v in inputs.items()}
                with torch.no_grad():
                    model(**inputs)
                if (i + 1) % 50 == 0:
                    print(f"  Calibrated {i+1}/{len(calib_texts)} samples")

        print(f"Running quantization with {len(calib_texts)} calibration samples...")
        model = mtq.quantize(model, quant_config, forward_loop=calibration_loop)

        print("Exporting quantized model...")
        os.makedirs(OUTPUT_PATH, exist_ok=True)
        export_hf(model, tokenizer, OUTPUT_PATH)

        print(f"\nQuantization complete! Model saved to {OUTPUT_PATH}")
        print(f"Size: {sum(os.path.getsize(os.path.join(OUTPUT_PATH, f)) for f in os.listdir(OUTPUT_PATH)) / 1e9:.1f} GB")

    except Exception as e:
        print(f"\nmodelopt quantization failed: {e}")
        print("\nFalling back to hf_ptq.py approach...")
        print("Run manually:")
        print(f"  cd /tmp/Model-Optimizer/examples/llm_ptq")
        print(f"  python3 hf_ptq.py \\")
        print(f"    --pyt_ckpt_path {MODEL_PATH} \\")
        print(f"    --qformat nvfp4 \\")
        print(f"    --calib_size {CALIB_SIZE} \\")
        print(f"    --export_path {OUTPUT_PATH} \\")
        print(f"    --low_memory_mode \\")
        print(f"    --trust_remote_code \\")
        print(f"    --batch_size 1")
        raise


if __name__ == "__main__":
    run_quantization()
