// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"fmt"
	"strings"

	"github.com/jeranaias/mycelium/internal/architect"
)

// ModelRecommendation is the suggestion the CLI prints during
// `mycelium-node init`. It does NOT auto-download anything; the user
// installs the model themselves using the listed URL or pulls it via
// Ollama / llama-server / vLLM.
type ModelRecommendation struct {
	// Model is the canonical model identifier (HF repo style or Ollama tag).
	Model string `json:"model" yaml:"model"`

	// DisplayName is a human-friendly name for CLI output.
	DisplayName string `json:"display_name" yaml:"display_name"`

	// Quantization is the recommended quant scheme (Q4_K_M, FP8, BF16, ...).
	Quantization string `json:"quantization" yaml:"quantization"`

	// SizeGB is the approximate on-disk size of the recommended quant,
	// in GiB. Used to warn the user before they download.
	SizeGB float64 `json:"size_gb" yaml:"size_gb"`

	// ContextWindow is the recommended max context the node should
	// advertise (model native ceiling, not the framework default).
	ContextWindow int `json:"context_window" yaml:"context_window"`

	// LlamaServerArgs is the recommended `llama-server` invocation
	// fragment (e.g. expert-offload trick for AMD Vulkan). Empty if the
	// model is not commonly run via llama.cpp.
	LlamaServerArgs string `json:"llama_server_args,omitempty" yaml:"llama_server_args,omitempty"`

	// VLLMArgs is the recommended vLLM invocation fragment for this
	// model + tier combination. Empty if vLLM is not the recommended
	// backend.
	VLLMArgs string `json:"vllm_args,omitempty" yaml:"vllm_args,omitempty"`

	// DownloadURL is where the user can fetch the recommended quant.
	DownloadURL string `json:"download_url,omitempty" yaml:"download_url,omitempty"`

	// Notes is freeform commentary appended after the main recommendation
	// (e.g. "AMD Vulkan: use the -ot offload trick for full speed").
	Notes string `json:"notes,omitempty" yaml:"notes,omitempty"`
}

// RecommendModel returns the default model recommendation for a given
// tier + hardware combination. The hardware info is consulted because the
// recommendation differs by GPU vendor (NVIDIA vs AMD vs Apple Silicon)
// even within the same tier.
func RecommendModel(tier architect.HardwareTier, info HardwareInfo) ModelRecommendation {
	vendor := primaryVendor(info)
	switch tier {
	case architect.TierFortress:
		return fortressRecommendation()
	case architect.TierPower:
		return powerRecommendation(vendor)
	case architect.TierStandard:
		return standardRecommendation(vendor)
	case architect.TierEdge:
		return edgeRecommendation(vendor, info)
	case architect.TierMicro:
		return microRecommendation()
	default:
		return microRecommendation()
	}
}

// primaryVendor returns the lowercased vendor string of the host's
// largest GPU, or empty string if no GPU was detected.
func primaryVendor(info HardwareInfo) string {
	if !info.HasGPU() {
		return ""
	}
	return strings.ToLower(info.PrimaryGPU().Vendor)
}

// All model identifiers below are verified against vendor blog posts and
// HuggingFace as of May 2026. Notable real-world facts that drive these
// picks (do NOT silently change without re-verifying):
//
//   - Gemma 4 lineup: E2B, E4B, 26B-A4B (MoE, 4B active), 31B (dense).
//     There is no Gemma 4 12B or 27B; those were Gemma 3.
//   - Llama 4 lineup: Scout (17B/109B/16E), Maverick (17B/400B/128E).
//     Maverick has an FP8 quant variant inside the same repo.
//   - Phi-4-mini (microsoft/Phi-4-mini) is 3.8B, the smallest viable
//     mainstream model for under-8 GB hosts.

func fortressRecommendation() ModelRecommendation {
	return ModelRecommendation{
		Model:         "meta-llama/Llama-4-Maverick-17B-128E",
		DisplayName:   "Llama 4 Maverick (400B MoE, 17B active, FP8)",
		Quantization:  "FP8",
		SizeGB:        207,
		ContextWindow: 1_000_000,
		VLLMArgs:      "--quantization fp8 --tensor-parallel-size 1 --max-model-len 200000 --kv-cache-dtype fp8",
		DownloadURL:   "https://huggingface.co/meta-llama/Llama-4-Maverick-17B-128E",
		Notes:         "Datacenter-class. 400B total parameters with 17B active per token via 128 experts. Native 1M context; cap to your VRAM ceiling. FP8 quant lives inside the same repo as the BF16 weights.",
	}
}

func powerRecommendation(vendor string) ModelRecommendation {
	switch vendor {
	case "amd":
		return ModelRecommendation{
			Model:           "google/gemma-4-31B-it",
			DisplayName:     "Gemma 4 31B (dense, Q4_K_M)",
			Quantization:    "Q4_K_M",
			SizeGB:          19,
			ContextWindow:   131_072,
			LlamaServerArgs: `--n-gpu-layers 99 --ctx-size 32768 --flash-attn`,
			DownloadURL:     "https://huggingface.co/ggml-org/gemma-4-31B-it-GGUF",
			Notes:           "AMD Power tier: dense 31B fits a 24-32 GB card at Q4 with room for context. For a 4090 and up, also consider Llama 4 Scout (109B MoE) with expert-offload.",
		}
	default: // nvidia, intel, apple, unknown
		return ModelRecommendation{
			Model:         "google/gemma-4-31B-it",
			DisplayName:   "Gemma 4 31B (dense, FP8)",
			Quantization:  "FP8",
			SizeGB:        32,
			ContextWindow: 131_072,
			VLLMArgs:      "--quantization fp8 --max-model-len 32768 --kv-cache-dtype fp8 --gpu-memory-utilization 0.92",
			DownloadURL:   "https://huggingface.co/google/gemma-4-31B-it",
			Notes:         "NVIDIA Power tier: vLLM FP8 fits a 4090/3090 with a 32k context window. Step up to Llama 4 Scout (109B MoE, 17B active) if you have 48 GB+.",
		}
	}
}

func standardRecommendation(vendor string) ModelRecommendation {
	switch vendor {
	case "amd":
		return ModelRecommendation{
			Model:           "google/gemma-4-26B-A4B-it",
			DisplayName:     "Gemma 4 26B-A4B (MoE, 4B active, Q4_K_M)",
			Quantization:    "Q4_K_M",
			SizeGB:          15,
			ContextWindow:   131_072,
			LlamaServerArgs: `-ot "ffn_.*_exps\.weight=CPU" --n-gpu-layers 99 --ctx-size 32768 --flash-attn`,
			DownloadURL:     "https://huggingface.co/ggml-org/gemma-4-26B-A4B-it-GGUF",
			Notes:           "AMD Standard tier: the -ot expert-offload trick lets a 16 GB card run the 26B MoE at ~30 tok/s by routing experts through CPU. Verified on RX 9070 XT.",
		}
	default:
		return ModelRecommendation{
			Model:         "google/gemma-4-26B-A4B-it",
			DisplayName:   "Gemma 4 26B-A4B (MoE, 4B active)",
			Quantization:  "FP8",
			SizeGB:        28,
			ContextWindow: 131_072,
			VLLMArgs:      "--quantization fp8 --max-model-len 32768 --kv-cache-dtype fp8 --gpu-memory-utilization 0.90",
			DownloadURL:   "https://huggingface.co/google/gemma-4-26B-A4B-it",
			Notes:         "Standard tier: MoE only activates 4B params per token, so throughput is ~7B-class even though the model is 26B. Drop to Q4 GGUF if vLLM FP8 won't fit.",
		}
	}
}

func edgeRecommendation(vendor string, info HardwareInfo) ModelRecommendation {
	if vendor == "apple" && info.PrimaryGPU().UMA {
		return ModelRecommendation{
			Model:         "google/gemma-4-E4B-it",
			DisplayName:   "Gemma 4 E4B (effective 4B params)",
			Quantization:  "Q4_K_M",
			SizeGB:        3,
			ContextWindow: 131_072,
			Notes:         "Apple Silicon: prefer LM Studio or llama.cpp with Metal. UMA gives you system RAM as effective VRAM (counted at 50% in tier math).",
			DownloadURL:   "https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF",
		}
	}
	return ModelRecommendation{
		Model:           "google/gemma-4-E4B-it",
		DisplayName:     "Gemma 4 E4B (effective 4B params, Q4_K_M)",
		Quantization:    "Q4_K_M",
		SizeGB:          3,
		ContextWindow:   131_072,
		LlamaServerArgs: "--n-gpu-layers 99 --ctx-size 16384 --flash-attn",
		DownloadURL:     "https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF",
		Notes:           "Edge tier: Gemma 4 E4B is the laptop sweet spot. Step up to Phi-4-mini (3.8B) if you want a different vendor or down to E2B for sub-8 GB hosts.",
	}
}

func microRecommendation() ModelRecommendation {
	return ModelRecommendation{
		Model:           "google/gemma-4-E2B-it",
		DisplayName:     "Gemma 4 E2B (effective 2B params, Q4_K_M)",
		Quantization:    "Q4_K_M",
		SizeGB:          1.5,
		ContextWindow:   131_072,
		LlamaServerArgs: "--n-gpu-layers 0 --ctx-size 4096 --threads -1",
		DownloadURL:     "https://huggingface.co/ggml-org/gemma-4-E2B-it-GGUF",
		Notes:           "Micro tier: built for mobile/edge/browser. CPU-only is fine. For safety-gate routing only; use mesh forwarding for any heavy generation.",
	}
}

// FormatRecommendation renders a ModelRecommendation as multi-line CLI
// output suitable for `mycelium-node init`.
func FormatRecommendation(r ModelRecommendation) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "  Model:         %s\n", r.DisplayName)
	fmt.Fprintf(&sb, "  Identifier:    %s\n", r.Model)
	fmt.Fprintf(&sb, "  Quantization:  %s\n", r.Quantization)
	if r.SizeGB > 0 {
		fmt.Fprintf(&sb, "  Approx size:   %.1f GB on disk\n", r.SizeGB)
	}
	if r.ContextWindow > 0 {
		fmt.Fprintf(&sb, "  Context:       %d tokens\n", r.ContextWindow)
	}
	if r.LlamaServerArgs != "" {
		fmt.Fprintf(&sb, "  llama-server:  %s\n", r.LlamaServerArgs)
	}
	if r.VLLMArgs != "" {
		fmt.Fprintf(&sb, "  vLLM args:     %s\n", r.VLLMArgs)
	}
	if r.DownloadURL != "" {
		fmt.Fprintf(&sb, "  Download:      %s\n", r.DownloadURL)
	}
	if r.Notes != "" {
		fmt.Fprintf(&sb, "  Notes:         %s\n", r.Notes)
	}
	return sb.String()
}
