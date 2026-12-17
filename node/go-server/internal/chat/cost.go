// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

// ============================================================================
// MODEL PRICING
// ============================================================================

// ModelPricing holds per-token pricing in cents per million tokens.
type ModelPricing struct {
	InputCentsPerMillion  float64
	OutputCentsPerMillion float64
}

// modelPricing is a lookup table for model pricing (cents per million tokens).
var modelPricing = map[string]ModelPricing{
	// Anthropic
	"claude-opus-4-5-20251101": {InputCentsPerMillion: 1500, OutputCentsPerMillion: 7500},
	"claude-sonnet-4-20250514": {InputCentsPerMillion: 300, OutputCentsPerMillion: 1500},
	"claude-3-5-sonnet":        {InputCentsPerMillion: 300, OutputCentsPerMillion: 1500},
	"claude-3-haiku":           {InputCentsPerMillion: 25, OutputCentsPerMillion: 125},
	"claude-3-opus":            {InputCentsPerMillion: 1500, OutputCentsPerMillion: 7500},

	// OpenAI
	"gpt-4o":      {InputCentsPerMillion: 250, OutputCentsPerMillion: 1000},
	"gpt-4o-mini": {InputCentsPerMillion: 15, OutputCentsPerMillion: 60},
	"gpt-4":       {InputCentsPerMillion: 3000, OutputCentsPerMillion: 6000},
	"gpt-4-turbo": {InputCentsPerMillion: 1000, OutputCentsPerMillion: 3000},
	"o1":          {InputCentsPerMillion: 1500, OutputCentsPerMillion: 6000},
	"o1-mini":     {InputCentsPerMillion: 300, OutputCentsPerMillion: 1200},

	// Meta (via cloud providers)
	"llama-3.1-70b": {InputCentsPerMillion: 59, OutputCentsPerMillion: 79},
	"llama-3.1-8b":  {InputCentsPerMillion: 6, OutputCentsPerMillion: 6},

	// RigRun shortcuts
	"opus":   {InputCentsPerMillion: 1500, OutputCentsPerMillion: 7500},
	"sonnet": {InputCentsPerMillion: 300, OutputCentsPerMillion: 1500},
	"haiku":  {InputCentsPerMillion: 25, OutputCentsPerMillion: 125},

	// Free tiers
	"cache":  {InputCentsPerMillion: 0, OutputCentsPerMillion: 0},
	"local":  {InputCentsPerMillion: 0, OutputCentsPerMillion: 0},
	"ollama": {InputCentsPerMillion: 0, OutputCentsPerMillion: 0},
}

// ============================================================================
// COST CALCULATION
// ============================================================================

// CalculateCost returns the cost in cents for a given model and token counts.
// Returns 0 for unknown models or free tiers.
func CalculateCost(model string, inputTokens, outputTokens int) float64 {
	pricing, ok := modelPricing[model]
	if !ok {
		return 0
	}
	inputCost := float64(inputTokens) * pricing.InputCentsPerMillion / 1_000_000
	outputCost := float64(outputTokens) * pricing.OutputCentsPerMillion / 1_000_000
	return inputCost + outputCost
}

// GetModelPricing returns the pricing for a model, or nil if unknown.
func GetModelPricing(model string) *ModelPricing {
	p, ok := modelPricing[model]
	if !ok {
		return nil
	}
	return &p
}

// IsFreeTier returns true if the model has zero cost (local, cache, ollama).
func IsFreeTier(model string) bool {
	p, ok := modelPricing[model]
	if !ok {
		return false
	}
	return p.InputCentsPerMillion == 0 && p.OutputCentsPerMillion == 0
}
