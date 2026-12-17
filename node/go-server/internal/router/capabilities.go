// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"math"
	"path/filepath"
	"strings"
)

// ModelCapabilities describes the capabilities of a model/tier.
type ModelCapabilities struct {
	Tier             Tier
	ModelName        string   // e.g., "claude-3-haiku-20241022"
	ContextWindow    int      // max tokens
	SupportsVision   bool
	SupportsTools    bool
	SupportsStreaming bool
	TypicalLatencyMs int      // expected end-to-end latency in milliseconds
	SpeedRating      float64  // 0.0-1.0 (1.0 = fastest)
	QualityRating    float64  // 0.0-1.0 (1.0 = best)
	CostPerMToken    float64  // cost per million tokens (input)
	MaxOutputTokens  int
	SupportedFormats []string // ["text", "json", "code"]
}

// CapabilityRequirements describes what a query needs from a model.
type CapabilityRequirements struct {
	NeedsVision     bool
	NeedsTools      bool
	MinContextWindow int
	NeedsJSON       bool
}

// DefaultCapabilityMatrix returns capabilities for all 8 tiers.
func DefaultCapabilityMatrix() map[Tier]ModelCapabilities {
	return map[Tier]ModelCapabilities{
		TierCache: {
			Tier:             TierCache,
			ModelName:        "cache",
			ContextWindow:    math.MaxInt32,
			SupportsVision:   false,
			SupportsTools:    false,
			SupportsStreaming: false,
			TypicalLatencyMs: 1,
			SpeedRating:      1.0,
			QualityRating:    0.0,
			CostPerMToken:    0.0,
			MaxOutputTokens:  0,
			SupportedFormats: []string{"text"},
		},
		TierLocal: {
			Tier:             TierLocal,
			ModelName:        "llama-3-8b",
			ContextWindow:    8192,
			SupportsVision:   false,
			SupportsTools:    false,
			SupportsStreaming: true,
			TypicalLatencyMs: 500,
			SpeedRating:      0.8,
			QualityRating:    0.3,
			CostPerMToken:    0.0,
			MaxOutputTokens:  4096,
			SupportedFormats: []string{"text", "code"},
		},
		TierAuto: {
			Tier:             TierAuto,
			ModelName:        "openrouter/auto",
			ContextWindow:    128000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 1000,
			SpeedRating:      0.6,
			QualityRating:    0.6,
			CostPerMToken:    0.30,
			MaxOutputTokens:  4096,
			SupportedFormats: []string{"text", "json", "code"},
		},
		TierCloud: {
			Tier:             TierCloud,
			ModelName:        "openrouter/auto",
			ContextWindow:    128000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 1000,
			SpeedRating:      0.6,
			QualityRating:    0.6,
			CostPerMToken:    0.30,
			MaxOutputTokens:  4096,
			SupportedFormats: []string{"text", "json", "code"},
		},
		TierHaiku: {
			Tier:             TierHaiku,
			ModelName:        "claude-3-haiku-20241022",
			ContextWindow:    200000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 800,
			SpeedRating:      0.85,
			QualityRating:    0.5,
			CostPerMToken:    0.80,
			MaxOutputTokens:  4096,
			SupportedFormats: []string{"text", "json", "code"},
		},
		TierSonnet: {
			Tier:             TierSonnet,
			ModelName:        "claude-3-5-sonnet-20241022",
			ContextWindow:    200000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 1500,
			SpeedRating:      0.6,
			QualityRating:    0.8,
			CostPerMToken:    3.00,
			MaxOutputTokens:  8192,
			SupportedFormats: []string{"text", "json", "code"},
		},
		TierOpus: {
			Tier:             TierOpus,
			ModelName:        "claude-opus-4-5-20251101",
			ContextWindow:    200000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 3000,
			SpeedRating:      0.3,
			QualityRating:    1.0,
			CostPerMToken:    15.00,
			MaxOutputTokens:  8192,
			SupportedFormats: []string{"text", "json", "code"},
		},
		TierGpt4o: {
			Tier:             TierGpt4o,
			ModelName:        "openai/gpt-4o",
			ContextWindow:    128000,
			SupportsVision:   true,
			SupportsTools:    true,
			SupportsStreaming: true,
			TypicalLatencyMs: 1200,
			SpeedRating:      0.65,
			QualityRating:    0.75,
			CostPerMToken:    2.50,
			MaxOutputTokens:  4096,
			SupportedFormats: []string{"text", "json", "code"},
		},
	}
}

// GetCapabilities returns the capabilities for a given tier.
// If the tier is not found, returns a zero-value ModelCapabilities with the given tier set.
func GetCapabilities(tier Tier) ModelCapabilities {
	matrix := DefaultCapabilityMatrix()
	if caps, ok := matrix[tier]; ok {
		return caps
	}
	return ModelCapabilities{Tier: tier}
}

// MeetsRequirements checks if the given capabilities meet the specified requirements.
// Returns (true, "") if all requirements are met, or (false, reason) if not.
func MeetsRequirements(caps ModelCapabilities, reqs CapabilityRequirements) (bool, string) {
	if reqs.NeedsVision && !caps.SupportsVision {
		return false, caps.Tier.String() + " does not support vision"
	}
	if reqs.NeedsTools && !caps.SupportsTools {
		return false, caps.Tier.String() + " does not support tools"
	}
	if reqs.MinContextWindow > 0 && caps.ContextWindow < reqs.MinContextWindow {
		return false, caps.Tier.String() + " context window too small"
	}
	if reqs.NeedsJSON {
		hasJSON := false
		for _, f := range caps.SupportedFormats {
			if f == "json" {
				hasJSON = true
				break
			}
		}
		if !hasJSON {
			return false, caps.Tier.String() + " does not support JSON output"
		}
	}
	return true, ""
}

// imageExtensions is the set of file extensions that indicate image attachments.
var imageExtensions = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".gif":  true,
	".webp": true,
}

// toolKeywords is the set of keywords that suggest tool usage is needed.
var toolKeywords = []string{"search", "browse", "calculate", "run", "execute"}

// DetectRequirements auto-detects capability requirements from query content and attachments.
func DetectRequirements(query string, attachments []string) CapabilityRequirements {
	reqs := CapabilityRequirements{}

	// Check for image attachments -> NeedsVision
	for _, att := range attachments {
		ext := strings.ToLower(filepath.Ext(att))
		if imageExtensions[ext] {
			reqs.NeedsVision = true
			break
		}
	}

	lowerQuery := strings.ToLower(query)

	// Check for tool keywords -> NeedsTools
	for _, kw := range toolKeywords {
		if strings.Contains(lowerQuery, kw) {
			reqs.NeedsTools = true
			break
		}
	}

	// Check for JSON request -> NeedsJSON
	if strings.Contains(lowerQuery, "json") || strings.Contains(lowerQuery, "structured output") {
		reqs.NeedsJSON = true
	}

	// Estimate minimum context window from query length.
	// Rough heuristic: ~4 chars per token, plus headroom for conversation history.
	estimatedTokens := len(query) / 4
	if estimatedTokens > 0 {
		// Add 2x headroom for system prompt and conversation history.
		reqs.MinContextWindow = estimatedTokens * 3
	}

	return reqs
}

// FilterEligibleTiers returns only the tiers from the input that meet the given requirements.
func FilterEligibleTiers(tiers []Tier, reqs CapabilityRequirements) []Tier {
	matrix := DefaultCapabilityMatrix()
	var eligible []Tier
	for _, t := range tiers {
		caps, ok := matrix[t]
		if !ok {
			continue
		}
		if meets, _ := MeetsRequirements(caps, reqs); meets {
			eligible = append(eligible, t)
		}
	}
	return eligible
}
