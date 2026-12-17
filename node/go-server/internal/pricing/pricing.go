// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package pricing

import (
	"fmt"
	"strings"
	"sync"
)

// ModelPricing holds the per-token pricing for a specific model.
type ModelPricing struct {
	// ModelID is the canonical model identifier
	ModelID string

	// DisplayName is the human-readable model name
	DisplayName string

	// Provider is the model provider (e.g., "Anthropic", "OpenAI", "Local")
	Provider string

	// InputCostPerMillion is the cost per 1 million input tokens in USD
	InputCostPerMillion float64

	// OutputCostPerMillion is the cost per 1 million output tokens in USD
	OutputCostPerMillion float64
}

// InputCostPer1K returns the cost per 1K input tokens in cents.
func (m *ModelPricing) InputCostPer1K() float64 {
	return m.InputCostPerMillion / 10.0
}

// OutputCostPer1K returns the cost per 1K output tokens in cents.
func (m *ModelPricing) OutputCostPer1K() float64 {
	return m.OutputCostPerMillion / 10.0
}

// CalculateCostCents calculates the total cost in cents for given token counts.
func (m *ModelPricing) CalculateCostCents(inputTokens, outputTokens uint32) float64 {
	inputCost := (float64(inputTokens) / 1000.0) * m.InputCostPer1K()
	outputCost := (float64(outputTokens) / 1000.0) * m.OutputCostPer1K()
	return inputCost + outputCost
}

// PricingTable holds pricing information for all known models.
type PricingTable struct {
	mu     sync.RWMutex
	models map[string]*ModelPricing
}

// NewPricingTable creates an empty pricing table.
func NewPricingTable() *PricingTable {
	return &PricingTable{
		models: make(map[string]*ModelPricing),
	}
}

// AddModel adds or updates a model pricing in the table.
func (pt *PricingTable) AddModel(pricing *ModelPricing) {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	pt.models[strings.ToLower(pricing.ModelID)] = pricing
}

// GetPricing retrieves pricing for a model by ID.
// Tries exact match first, then partial match.
// Returns nil if the model is not found.
func (pt *PricingTable) GetPricing(modelID string) *ModelPricing {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	lower := strings.ToLower(modelID)

	// Exact match
	if p, ok := pt.models[lower]; ok {
		return p
	}

	// Partial match
	for key, p := range pt.models {
		if strings.Contains(lower, key) || strings.Contains(key, lower) {
			return p
		}
	}

	return nil
}

// GetModelCost calculates the cost in cents for a specific model and token counts.
// Returns 0 if the model is not found (assumes free/local).
func (pt *PricingTable) GetModelCost(modelID string, inputTokens, outputTokens uint32) float64 {
	pricing := pt.GetPricing(modelID)
	if pricing == nil {
		return 0.0
	}
	return pricing.CalculateCostCents(inputTokens, outputTokens)
}

// AllModels returns a copy of all model pricing entries.
func (pt *PricingTable) AllModels() []*ModelPricing {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	result := make([]*ModelPricing, 0, len(pt.models))
	for _, p := range pt.models {
		result = append(result, p)
	}
	return result
}

// FormatCost formats a cost in cents for display as dollars.
func FormatCost(cents float64) string {
	if cents == 0 {
		return "free"
	}
	dollars := cents / 100.0
	if dollars < 0.01 {
		return fmt.Sprintf("$%.6f", dollars)
	}
	if dollars < 1.0 {
		return fmt.Sprintf("$%.4f", dollars)
	}
	return fmt.Sprintf("$%.2f", dollars)
}

// FormatCostCents formats a cost in cents with a cent label.
func FormatCostCents(cents float64) string {
	if cents == 0 {
		return "free"
	}
	if cents < 0.01 {
		return fmt.Sprintf("%.4f cents", cents)
	}
	if cents < 1.0 {
		return fmt.Sprintf("%.3f cents", cents)
	}
	return fmt.Sprintf("%.2f cents", cents)
}

// DefaultPricingTable returns a pricing table with hardcoded fallback pricing
// for all known cloud models. Pricing as of January 2026.
func DefaultPricingTable() *PricingTable {
	pt := NewPricingTable()

	// Anthropic Claude Models
	pt.AddModel(&ModelPricing{
		ModelID: "claude-3-haiku-20240307", DisplayName: "Claude 3 Haiku",
		Provider: "Anthropic", InputCostPerMillion: 0.25, OutputCostPerMillion: 1.25,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "claude-3-5-haiku-20241022", DisplayName: "Claude 3.5 Haiku",
		Provider: "Anthropic", InputCostPerMillion: 0.80, OutputCostPerMillion: 4.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "claude-3-5-sonnet-20241022", DisplayName: "Claude 3.5 Sonnet",
		Provider: "Anthropic", InputCostPerMillion: 3.00, OutputCostPerMillion: 15.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "claude-3-opus-20240229", DisplayName: "Claude 3 Opus",
		Provider: "Anthropic", InputCostPerMillion: 15.00, OutputCostPerMillion: 75.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "claude-opus-4-5-20251101", DisplayName: "Claude Opus 4.5",
		Provider: "Anthropic", InputCostPerMillion: 15.00, OutputCostPerMillion: 75.00,
	})

	// Short aliases for tier-based lookups
	pt.AddModel(&ModelPricing{
		ModelID: "haiku", DisplayName: "Claude 3.5 Haiku",
		Provider: "Anthropic", InputCostPerMillion: 0.80, OutputCostPerMillion: 4.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "sonnet", DisplayName: "Claude 3.5 Sonnet",
		Provider: "Anthropic", InputCostPerMillion: 3.00, OutputCostPerMillion: 15.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "opus", DisplayName: "Claude Opus 4.5",
		Provider: "Anthropic", InputCostPerMillion: 15.00, OutputCostPerMillion: 75.00,
	})

	// OpenAI Models
	pt.AddModel(&ModelPricing{
		ModelID: "gpt-4o", DisplayName: "GPT-4o",
		Provider: "OpenAI", InputCostPerMillion: 2.50, OutputCostPerMillion: 10.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "gpt-4o-mini", DisplayName: "GPT-4o Mini",
		Provider: "OpenAI", InputCostPerMillion: 0.15, OutputCostPerMillion: 0.60,
	})

	// OpenRouter Auto-routing (estimated average)
	pt.AddModel(&ModelPricing{
		ModelID: "openrouter/auto", DisplayName: "OpenRouter Auto",
		Provider: "OpenRouter", InputCostPerMillion: 0.30, OutputCostPerMillion: 1.50,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "auto", DisplayName: "OpenRouter Auto",
		Provider: "OpenRouter", InputCostPerMillion: 0.30, OutputCostPerMillion: 1.50,
	})
	pt.AddModel(&ModelPricing{
		ModelID: "cloud", DisplayName: "OpenRouter Auto",
		Provider: "OpenRouter", InputCostPerMillion: 0.30, OutputCostPerMillion: 1.50,
	})

	// Local Models (free)
	for _, name := range []string{
		"llama3", "llama3.1", "qwen2.5-coder", "codellama",
		"deepseek-coder", "mistral", "mixtral", "phi3", "gemma2",
	} {
		pt.AddModel(&ModelPricing{
			ModelID: name, DisplayName: name,
			Provider: "Local", InputCostPerMillion: 0, OutputCostPerMillion: 0,
		})
	}

	return pt
}

// PricingConfigEntry is a single model pricing entry from config.
type PricingConfigEntry struct {
	DisplayName          string  // human-readable name
	Provider             string  // provider name
	InputCostPerMillion  float64 // USD per 1M input tokens
	OutputCostPerMillion float64 // USD per 1M output tokens
}

// PricingConfig represents custom model pricing from configuration.
type PricingConfig struct {
	// Models maps model IDs to their pricing overrides.
	Models map[string]PricingConfigEntry
}

// LoadPricingFromConfig creates a pricing table from config entries,
// using the default table as a base and overriding with config values.
func LoadPricingFromConfig(cfg *PricingConfig) *PricingTable {
	pt := DefaultPricingTable()

	if cfg == nil || len(cfg.Models) == 0 {
		return pt
	}

	for modelID, entry := range cfg.Models {
		pt.AddModel(&ModelPricing{
			ModelID:              modelID,
			DisplayName:          entry.DisplayName,
			Provider:             entry.Provider,
			InputCostPerMillion:  entry.InputCostPerMillion,
			OutputCostPerMillion: entry.OutputCostPerMillion,
		})
	}

	return pt
}

// TierName is a string type for tier-based pricing lookups.
type TierName string

const (
	// TierCache represents cached responses (free).
	TierCache TierName = "cache"
	// TierLocal represents local Ollama inference (free).
	TierLocal TierName = "local"
	// TierAuto represents OpenRouter auto-routing.
	TierAuto TierName = "auto"
	// TierHaiku represents Claude 3.5 Haiku.
	TierHaiku TierName = "haiku"
	// TierSonnet represents Claude 3.5 Sonnet.
	TierSonnet TierName = "sonnet"
	// TierOpus represents Claude Opus 4.5.
	TierOpus TierName = "opus"
	// TierGpt4o represents GPT-4o.
	TierGpt4o TierName = "gpt-4o"
)

// TierInputCostPer1K returns the input cost per 1K tokens in cents for a tier.
func TierInputCostPer1K(tier TierName) float64 {
	table := DefaultPricingTable()
	p := table.GetPricing(string(tier))
	if p == nil {
		return 0.0
	}
	return p.InputCostPer1K()
}

// TierOutputCostPer1K returns the output cost per 1K tokens in cents for a tier.
func TierOutputCostPer1K(tier TierName) float64 {
	table := DefaultPricingTable()
	p := table.GetPricing(string(tier))
	if p == nil {
		return 0.0
	}
	return p.OutputCostPer1K()
}

// Global singleton
var (
	globalTable     *PricingTable
	globalTableOnce sync.Once
)

// GlobalTable returns the global pricing table singleton.
func GlobalTable() *PricingTable {
	globalTableOnce.Do(func() {
		globalTable = DefaultPricingTable()
	})
	return globalTable
}

// SetGlobalTable sets the global pricing table.
func SetGlobalTable(pt *PricingTable) {
	globalTable = pt
}
