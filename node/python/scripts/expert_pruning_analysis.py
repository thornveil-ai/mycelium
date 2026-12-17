#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Expert pruning analysis for MoE models (MoNE, ArXiv 2507.00390).

Analyzes router weight distributions to identify least-activated experts
that could be pruned with minimal quality loss. This is READ-ONLY analysis;
it does NOT modify the model.

For Qwen3.5-122B-A10B:
  - 256 routed experts per MoE layer
  - 8 experts activated per token (top-k routing)
  - 48 layers (mix of linear_attention + full_attention with MoE FFN)
  - 1 shared expert per layer (always active, not prunable)

Usage:
    python3 expert_pruning_analysis.py [--model-path PATH] [--top-n 32] [--output FILE]
"""

import argparse
import json
import logging
import os
import sys
from collections import defaultdict
from pathlib import Path

import numpy as np

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
logger = logging.getLogger("expert_pruning")

DEFAULT_MODEL_PATH = "/models/Qwen3.5-122B-A10B-GPTQ-Int4"


def load_model_config(model_path: str) -> dict:
    """Load and validate model config.json."""
    config_path = os.path.join(model_path, "config.json")
    if not os.path.exists(config_path):
        raise FileNotFoundError(f"Model config not found: {config_path}")

    with open(config_path) as f:
        config = json.load(f)

    text_config = config.get("text_config", config)
    return {
        "num_experts": text_config.get("num_experts", 0),
        "num_experts_per_tok": text_config.get("num_experts_per_tok", 0),
        "num_hidden_layers": text_config.get("num_hidden_layers", 0),
        "hidden_size": text_config.get("hidden_size", 0),
        "moe_intermediate_size": text_config.get("moe_intermediate_size", 0),
        "shared_expert_intermediate_size": text_config.get("shared_expert_intermediate_size", 0),
        "model_type": config.get("model_type", "unknown"),
    }


def load_router_weights(model_path: str, model_config: dict) -> dict:
    """Extract router gate weights from safetensors files.

    Router weights are small (hidden_size x num_experts per layer),
    so this is memory-efficient even for large models.
    """
    try:
        from safetensors import safe_open
    except ImportError:
        logger.error("safetensors package required: pip install safetensors")
        sys.exit(1)

    index_path = os.path.join(model_path, "model.safetensors.index.json")
    if not os.path.exists(index_path):
        raise FileNotFoundError(f"Safetensors index not found: {index_path}")

    with open(index_path) as f:
        index = json.load(f)

    weight_map = index.get("weight_map", {})

    # Find router/gate weight keys
    # Qwen MoE pattern: model.layers.{N}.mlp.gate.weight
    router_keys = {}
    for key, shard_file in weight_map.items():
        if "gate" in key and "weight" in key and "mlp" in key:
            # Extract layer number
            parts = key.split(".")
            for i, part in enumerate(parts):
                if part == "layers" and i + 1 < len(parts):
                    try:
                        layer_idx = int(parts[i + 1])
                        router_keys[layer_idx] = (key, shard_file)
                    except ValueError:
                        pass
                    break

    if not router_keys:
        logger.warning("No router gate weights found. Trying alternative patterns...")
        for key, shard_file in weight_map.items():
            if "router" in key.lower() and "weight" in key.lower():
                parts = key.split(".")
                for i, part in enumerate(parts):
                    if part.isdigit():
                        router_keys[int(part)] = (key, shard_file)
                        break

    logger.info("Found router weights for %d layers", len(router_keys))

    # Load router weights layer by layer (memory efficient)
    router_weights = {}
    loaded_shards = {}

    for layer_idx in sorted(router_keys.keys()):
        key, shard_file = router_keys[layer_idx]
        shard_path = os.path.join(model_path, shard_file)

        if shard_file not in loaded_shards:
            loaded_shards[shard_file] = safe_open(shard_path, framework="numpy")

        tensor = loaded_shards[shard_file].get_tensor(key)
        router_weights[layer_idx] = tensor
        logger.debug("Layer %d router: shape=%s", layer_idx, tensor.shape)

    return router_weights


def analyze_expert_importance(router_weights: dict, model_config: dict) -> dict:
    """Analyze expert importance from router weight magnitudes.

    MoNE (ArXiv 2507.00390) shows that expert importance correlates with
    router weight magnitude. Experts with consistently low gate weights
    across layers are candidates for pruning.

    Returns per-layer and aggregate importance scores.
    """
    num_experts = model_config["num_experts"]
    num_layers = len(router_weights)

    # Per-layer analysis
    layer_results = {}
    aggregate_importance = np.zeros(num_experts)

    for layer_idx, weights in sorted(router_weights.items()):
        # weights shape: (num_experts, hidden_size) or (hidden_size, num_experts)
        if weights.shape[0] == num_experts:
            gate_matrix = weights  # (num_experts, hidden_size)
        elif weights.shape[1] == num_experts:
            gate_matrix = weights.T  # transpose to (num_experts, hidden_size)
        else:
            logger.warning(
                "Layer %d: unexpected gate shape %s, skipping", layer_idx, weights.shape
            )
            continue

        # L2 norm of each expert's gate vector = importance proxy
        expert_norms = np.linalg.norm(gate_matrix.astype(np.float32), axis=1)

        # Normalize to [0, 1] within layer
        max_norm = expert_norms.max()
        if max_norm > 0:
            normalized = expert_norms / max_norm
        else:
            normalized = expert_norms

        # Sort experts by importance (ascending = least important first)
        ranking = np.argsort(expert_norms)

        layer_results[layer_idx] = {
            "expert_norms": expert_norms,
            "normalized_importance": normalized,
            "ranking": ranking,
            "mean_norm": float(expert_norms.mean()),
            "std_norm": float(expert_norms.std()),
            "min_norm": float(expert_norms.min()),
            "max_norm": float(expert_norms.max()),
        }

        aggregate_importance += normalized

    # Average across layers
    if num_layers > 0:
        aggregate_importance /= num_layers

    # Global ranking
    global_ranking = np.argsort(aggregate_importance)

    return {
        "layer_results": layer_results,
        "aggregate_importance": aggregate_importance,
        "global_ranking": global_ranking,
        "num_layers_analyzed": num_layers,
    }


def estimate_vram_savings(
    num_pruned: int, model_config: dict, quantization_bits: int = 4
) -> dict:
    """Estimate VRAM savings from pruning N experts.

    Each routed expert has:
      - gate_proj: hidden_size x moe_intermediate_size
      - up_proj:   hidden_size x moe_intermediate_size
      - down_proj: moe_intermediate_size x hidden_size

    With GPTQ-Int4, each parameter is ~0.5 bytes.
    """
    hidden = model_config["hidden_size"]
    intermediate = model_config["moe_intermediate_size"]
    num_layers = model_config["num_hidden_layers"]

    # Parameters per expert per layer
    params_per_expert = (
        hidden * intermediate  # gate_proj
        + hidden * intermediate  # up_proj
        + intermediate * hidden  # down_proj
    )

    total_params_pruned = params_per_expert * num_pruned * num_layers
    bytes_per_param = quantization_bits / 8
    vram_saved_bytes = total_params_pruned * bytes_per_param
    vram_saved_gb = vram_saved_bytes / (1024 ** 3)

    # Current total expert params
    total_experts = model_config["num_experts"]
    total_expert_params = params_per_expert * total_experts * num_layers
    total_expert_vram_gb = total_expert_params * bytes_per_param / (1024 ** 3)

    return {
        "params_per_expert_per_layer": params_per_expert,
        "total_params_pruned": total_params_pruned,
        "vram_saved_gb": round(vram_saved_gb, 3),
        "total_expert_vram_gb": round(total_expert_vram_gb, 3),
        "percent_reduction": round(100 * num_pruned / total_experts, 1),
        "remaining_experts": total_experts - num_pruned,
    }


def generate_report(analysis: dict, model_config: dict, top_n: int) -> str:
    """Generate human-readable pruning analysis report."""
    lines = []
    lines.append("=" * 72)
    lines.append("EXPERT PRUNING ANALYSIS REPORT")
    lines.append(f"Model: {model_config['model_type']}")
    lines.append(f"Experts: {model_config['num_experts']} routed, "
                 f"{model_config['num_experts_per_tok']} active/token")
    lines.append(f"Layers analyzed: {analysis['num_layers_analyzed']}")
    lines.append(f"Reference: MoNE (ArXiv 2507.00390)")
    lines.append("=" * 72)

    # Global least-important experts
    ranking = analysis["global_ranking"]
    importance = analysis["aggregate_importance"]

    lines.append(f"\nTOP {top_n} LEAST IMPORTANT EXPERTS (pruning candidates):")
    lines.append(f"{'Rank':<6} {'Expert':<10} {'Avg Importance':<18} {'Assessment'}")
    lines.append("-" * 55)
    for rank, expert_idx in enumerate(ranking[:top_n], 1):
        score = importance[expert_idx]
        if score < 0.3:
            assessment = "SAFE to prune"
        elif score < 0.5:
            assessment = "Likely safe"
        elif score < 0.7:
            assessment = "CAUTION"
        else:
            assessment = "HIGH RISK"
        lines.append(f"{rank:<6} {expert_idx:<10} {score:<18.4f} {assessment}")

    # VRAM savings table
    lines.append(f"\nVRAM SAVINGS ESTIMATES (GPTQ-Int4):")
    lines.append(f"{'Experts Pruned':<18} {'VRAM Saved':<14} {'% Reduction':<14} {'Remaining'}")
    lines.append("-" * 60)
    for n in [8, 16, 32, 64, 128]:
        if n > model_config["num_experts"]:
            break
        savings = estimate_vram_savings(n, model_config)
        lines.append(
            f"{n:<18} {savings['vram_saved_gb']:<14.3f}GB "
            f"{savings['percent_reduction']:<14.1f}% "
            f"{savings['remaining_experts']}"
        )

    # Per-layer statistics
    lines.append(f"\nPER-LAYER GATE WEIGHT STATISTICS:")
    lines.append(f"{'Layer':<8} {'Mean Norm':<12} {'Std':<12} {'Min':<12} {'Max':<12} {'Least Important'}")
    lines.append("-" * 72)
    for layer_idx, lr in sorted(analysis["layer_results"].items()):
        bottom3 = ", ".join(str(int(e)) for e in lr["ranking"][:3])
        lines.append(
            f"{layer_idx:<8} {lr['mean_norm']:<12.4f} {lr['std_norm']:<12.4f} "
            f"{lr['min_norm']:<12.4f} {lr['max_norm']:<12.4f} [{bottom3}]"
        )

    # Consistency analysis
    lines.append(f"\nCONSISTENCY ANALYSIS:")
    # Find experts that appear in bottom-N across multiple layers
    bottom_n_per_layer = 32
    expert_bottom_count = defaultdict(int)
    for lr in analysis["layer_results"].values():
        for expert_idx in lr["ranking"][:bottom_n_per_layer]:
            expert_bottom_count[int(expert_idx)] += 1

    num_layers = analysis["num_layers_analyzed"]
    consistently_low = sorted(
        expert_bottom_count.items(), key=lambda x: -x[1]
    )[:top_n]

    lines.append(f"Experts consistently in bottom-{bottom_n_per_layer} across layers:")
    lines.append(f"{'Expert':<10} {'Layers in Bottom-32':<25} {'Consistency %'}")
    lines.append("-" * 50)
    for expert_idx, count in consistently_low:
        pct = 100 * count / num_layers if num_layers else 0
        lines.append(f"{expert_idx:<10} {count:<25} {pct:.1f}%")

    lines.append("\n" + "=" * 72)
    lines.append("NOTE: This is static weight analysis only. For production pruning,")
    lines.append("validate with perplexity benchmarks on representative data.")
    lines.append("See MoNE (ArXiv 2507.00390) for dynamic expert selection methods.")
    lines.append("=" * 72)

    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(
        description="MoE expert pruning analysis (MoNE, ArXiv 2507.00390)"
    )
    parser.add_argument(
        "--model-path", default=DEFAULT_MODEL_PATH,
        help="Path to model directory (default: %(default)s)"
    )
    parser.add_argument(
        "--top-n", type=int, default=32,
        help="Number of pruning candidates to show (default: 32)"
    )
    parser.add_argument(
        "--output", default=None,
        help="Output file path (default: stdout + /opt/rigrun/reports/)"
    )
    parser.add_argument(
        "--json", action="store_true",
        help="Output machine-readable JSON instead of text report"
    )
    args = parser.parse_args()

    logger.info("Loading model config from %s", args.model_path)
    model_config = load_model_config(args.model_path)
    logger.info(
        "Model: %s — %d experts, %d active/token, %d layers",
        model_config["model_type"],
        model_config["num_experts"],
        model_config["num_experts_per_tok"],
        model_config["num_hidden_layers"],
    )

    logger.info("Loading router weights...")
    router_weights = load_router_weights(args.model_path, model_config)

    if not router_weights:
        logger.error("No router weights found. Cannot analyze.")
        sys.exit(1)

    logger.info("Analyzing expert importance...")
    analysis = analyze_expert_importance(router_weights, model_config)

    if args.json:
        output = json.dumps({
            "model_config": model_config,
            "global_ranking": analysis["global_ranking"].tolist(),
            "aggregate_importance": analysis["aggregate_importance"].tolist(),
            "num_layers_analyzed": analysis["num_layers_analyzed"],
            "vram_savings": {
                str(n): estimate_vram_savings(n, model_config)
                for n in [8, 16, 32, 64, 128]
                if n <= model_config["num_experts"]
            },
        }, indent=2)
    else:
        output = generate_report(analysis, model_config, args.top_n)

    print(output)

    # Save to reports directory
    output_path = args.output
    if not output_path:
        os.makedirs("/opt/rigrun/reports", exist_ok=True)
        ext = ".json" if args.json else ".txt"
        output_path = f"/opt/rigrun/reports/expert_pruning_analysis{ext}"

    with open(output_path, "w") as f:
        f.write(output)
    logger.info("Report saved to %s", output_path)


if __name__ == "__main__":
    main()
