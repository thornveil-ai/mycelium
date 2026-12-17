// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package training provides the dataset builder and fine-tuning pipeline
// for the Elite continuous improvement system. It converts feedback,
// conversations, and test harness results into training data for LoRA
// fine-tuning of local models.
package training

import "time"

// =============================================================================
// DATASET ENTRY
// =============================================================================

// DatasetEntry is a single training example in instruction-tuning format.
type DatasetEntry struct {
	// System is the optional system prompt context.
	System string `json:"system,omitempty"`
	// Instruction is the user's input/prompt.
	Instruction string `json:"instruction"`
	// Output is the target response (either approved original or user correction).
	Output string `json:"output"`
	// Category classifies the entry: "conversation", "test_harness", "correction".
	Category string `json:"category"`
	// Source identifies where this entry came from.
	Source string `json:"source"`
	// Quality is a score from 0.0 to 1.0 (1.0 = thumbs up, 0.8 = correction, etc.)
	Quality float64 `json:"quality"`
	// Model is which model generated the original response.
	Model string `json:"model,omitempty"`
}

// =============================================================================
// DATASET BUILD JOB
// =============================================================================

// BuildStatus tracks the state of a dataset build.
type BuildStatus struct {
	// ID is the unique build identifier.
	ID string `json:"id"`
	// Status is "pending", "building", "complete", "failed".
	Status string `json:"status"`
	// TotalEntries is the number of entries in the final dataset.
	TotalEntries int `json:"total_entries"`
	// ByCategory breaks down entries by category.
	ByCategory map[string]int `json:"by_category"`
	// StartedAt is when the build started.
	StartedAt time.Time `json:"started_at"`
	// CompletedAt is when the build finished (zero if not done).
	CompletedAt time.Time `json:"completed_at,omitempty"`
	// Error is set if the build failed.
	Error string `json:"error,omitempty"`
}

// =============================================================================
// LOSS TYPE
// =============================================================================

// LossType selects the training algorithm.
type LossType string

const (
	// LossSFT is standard supervised fine-tuning with instruction data.
	LossSFT LossType = "sft"
	// LossSimPO is Simple Preference Optimization (CPOTrainer with loss_type="simpo").
	LossSimPO LossType = "simpo"
	// LossGRPO is Group Relative Policy Optimization.
	LossGRPO LossType = "grpo"
	// LossSAPO is Self-play Alignment from Preference Optimization (GRPOTrainer with loss_type="sapo").
	LossSAPO LossType = "sapo"
	// LossDPO is Direct Preference Optimization.
	LossDPO LossType = "dpo"
	// LossAERO is Adaptive EMA-Relative Optimization (ArXiv 2602.14338). 48% compute reduction vs GRPO.
	LossAERO LossType = "aero"
	// LossIterDPO is Iterative DPO with Verifiable Rewards (ArXiv 2503.12854). Multi-round DPO.
	LossIterDPO LossType = "iter_dpo"
)

// =============================================================================
// PREFERENCE PAIR
// =============================================================================

// PreferencePair is a single preference example for SimPO/DPO training.
type PreferencePair struct {
	// Prompt is the user input.
	Prompt string `json:"prompt"`
	// Chosen is the preferred response.
	Chosen string `json:"chosen"`
	// Rejected is the dispreferred response.
	Rejected string `json:"rejected"`
}

// =============================================================================
// TRAINING JOB
// =============================================================================

// TrainingConfig defines parameters for a fine-tuning run.
type TrainingConfig struct {
	// BaseModel is the model to fine-tune (e.g., "qwen3.5:27b").
	BaseModel string `json:"base_model"`
	// OutputModel is the name for the fine-tuned model (e.g., "rigrun-elite:v1").
	OutputModel string `json:"output_model"`
	// LossType selects the training algorithm: sft, simpo, grpo, sapo, dpo, aero, iter_dpo.
	LossType LossType `json:"loss_type"`
	// LoRAR is the LoRA rank (default 64).
	LoRAR int `json:"lora_r"`
	// LoRAAlpha is the LoRA alpha (default 128).
	LoRAAlpha int `json:"lora_alpha"`
	// UseDoRA enables Weight-Decomposed Low-Rank Adaptation (default true).
	UseDoRA bool `json:"use_dora"`
	// LoadIn4Bit loads the base model in 4-bit quantization (default false for 96GB).
	LoadIn4Bit bool `json:"load_in_4bit"`
	// UseFP8 uses FP8 LoRA quantization for GRPO memory savings (default false).
	UseFP8 bool `json:"use_fp8"`
	// Epochs is the number of training epochs (default 3).
	Epochs int `json:"epochs"`
	// BatchSize is the training batch size (default 4).
	BatchSize int `json:"batch_size"`
	// LearningRate is the learning rate (default 2e-4).
	LearningRate float64 `json:"learning_rate"`
	// MaxSeqLength is the maximum sequence length (default 8192).
	MaxSeqLength int `json:"max_seq_length"`
	// Quantize is the output quantization (e.g., "q6_k", "q4_k_m").
	Quantize string `json:"quantize"`
	// NumGenerations is the number of completions per prompt for GRPO/AERO (default 2, per 2-GRPO).
	NumGenerations int `json:"num_generations,omitempty"`
	// SaveSteps is the checkpoint interval in steps (default 50).
	SaveSteps int `json:"save_steps,omitempty"`
	// IterDPORounds is the number of rounds for iterative DPO (default 3).
	IterDPORounds int `json:"iter_dpo_rounds,omitempty"`
	// AEROEMADecay is the EMA decay factor for AERO baseline (default 0.99).
	AEROEMADecay float64 `json:"aero_ema_decay,omitempty"`
}

// DefaultTrainingConfig returns sensible defaults for 27B LoRA bf16 fine-tuning on 96GB VRAM.
func DefaultTrainingConfig() TrainingConfig {
	return TrainingConfig{
		BaseModel:      "qwen3.5:27b",
		OutputModel:    "rigrun-elite:v1",
		LossType:       LossSFT,
		LoRAR:          64,
		LoRAAlpha:      128,
		UseDoRA:        true,
		LoadIn4Bit:     false,
		UseFP8:         false,
		Epochs:         3,
		BatchSize:      4,
		LearningRate:   2e-4,
		MaxSeqLength:   8192,
		Quantize:       "q6_k",
		NumGenerations: 2, // 2-GRPO: 98% of 16-GRPO perf at 12.5% compute (ArXiv 2510.00977)
		SaveSteps:      50,
	}
}

// TrainingJob tracks a fine-tuning run's lifecycle.
type TrainingJob struct {
	// ID is the unique job identifier.
	ID string `json:"id"`
	// Status is "preparing"|"training"|"converting"|"registering"|"evaluating"|"ready"|"failed".
	Status string `json:"status"`
	// Config is the training configuration.
	Config TrainingConfig `json:"config"`
	// Progress is the completion fraction (0.0-1.0).
	Progress float64 `json:"progress"`
	// Loss is the current/final training loss.
	Loss float64 `json:"loss"`
	// DatasetSize is the number of training examples used.
	DatasetSize int `json:"dataset_size"`
	// StartedAt is when training started.
	StartedAt time.Time `json:"started_at"`
	// CompletedAt is when training finished.
	CompletedAt time.Time `json:"completed_at,omitempty"`
	// Error is set if training failed.
	Error string `json:"error,omitempty"`
}
