// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// ============================================================================
// CIRCUIT STATE
// ============================================================================

// CircuitState represents the state of a circuit breaker for a tier.
type CircuitState int

const (
	// CircuitClosed means the tier is healthy and accepting requests.
	CircuitClosed CircuitState = iota
	// CircuitOpen means the tier is unhealthy and requests are blocked.
	CircuitOpen
	// CircuitHalfOpen means the tier is being tested with limited requests.
	CircuitHalfOpen
)

// String returns the human-readable name of the circuit state.
func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "Closed"
	case CircuitOpen:
		return "Open"
	case CircuitHalfOpen:
		return "HalfOpen"
	default:
		return "Unknown"
	}
}

// ============================================================================
// HEALTH STATE
// ============================================================================

// HealthState represents the health status of a tier as reported by the
// health monitor. Used as input to the scoring algorithm.
type HealthState struct {
	// State is the circuit breaker state for this tier.
	State CircuitState
	// LastCheck is the timestamp of the last health check.
	LastCheck time.Time
	// Latency is the observed latency from the last health check.
	Latency time.Duration
}

// ============================================================================
// QUERY REQUIREMENTS
// ============================================================================

// QueryRequirements describes the capabilities needed to handle a query.
type QueryRequirements struct {
	// NeedsVision indicates the query requires vision/image understanding.
	NeedsVision bool
	// NeedsTools indicates the query requires tool/function calling.
	NeedsTools bool
	// MinContextWindow is the minimum context window size in tokens.
	MinContextWindow int
	// LatencyBudgetMs is the maximum acceptable latency in milliseconds.
	// If set (> 0), tiers with typical latency exceeding this are ineligible.
	LatencyBudgetMs int
}

// ============================================================================
// FACTOR WEIGHTS
// ============================================================================

// FactorWeights controls the relative importance of each routing factor.
type FactorWeights struct {
	// Complexity measures how well the tier handles the query complexity.
	Complexity float64
	// Cost measures cost efficiency (lower cost = higher score).
	Cost float64
	// Latency measures speed (lower latency = higher score).
	Latency float64
	// Capability measures model capability match (vision, tools, context).
	Capability float64
	// Preference measures user preference alignment (slider position).
	Preference float64
}

// Sum returns the sum of all weights.
func (w FactorWeights) Sum() float64 {
	return w.Complexity + w.Cost + w.Latency + w.Capability + w.Preference
}

// DefaultWeights returns balanced weights summing to 1.0.
func DefaultWeights() FactorWeights {
	return FactorWeights{
		Complexity: 0.30,
		Cost:       0.25,
		Latency:    0.15,
		Capability: 0.15,
		Preference: 0.15,
	}
}

// WeightsFromSlider returns weights interpolated from a slider position.
//   - position 0.0 = Speed: emphasizes latency and cost
//   - position 0.5 = Balanced: matches DefaultWeights
//   - position 1.0 = Quality: emphasizes complexity and capability
//
// Interpolation is smooth (linear between endpoints and midpoint).
func WeightsFromSlider(position float64) FactorWeights {
	// Clamp position to [0.0, 1.0]
	if position < 0.0 {
		position = 0.0
	}
	if position > 1.0 {
		position = 1.0
	}

	// Speed endpoint (position = 0.0)
	speed := FactorWeights{
		Complexity: 0.10,
		Cost:       0.35,
		Latency:    0.35,
		Capability: 0.10,
		Preference: 0.10,
	}

	// Balanced midpoint (position = 0.5)
	balanced := DefaultWeights()

	// Quality endpoint (position = 1.0)
	quality := FactorWeights{
		Complexity: 0.40,
		Cost:       0.10,
		Latency:    0.05,
		Capability: 0.35,
		Preference: 0.10,
	}

	// Interpolate between speed<->balanced (0.0-0.5) or balanced<->quality (0.5-1.0)
	if position <= 0.5 {
		t := position / 0.5 // normalize to [0, 1]
		return lerpWeights(speed, balanced, t)
	}
	t := (position - 0.5) / 0.5 // normalize to [0, 1]
	return lerpWeights(balanced, quality, t)
}

// lerpWeights linearly interpolates between two FactorWeights.
func lerpWeights(a, b FactorWeights, t float64) FactorWeights {
	return FactorWeights{
		Complexity: a.Complexity + (b.Complexity-a.Complexity)*t,
		Cost:       a.Cost + (b.Cost-a.Cost)*t,
		Latency:    a.Latency + (b.Latency-a.Latency)*t,
		Capability: a.Capability + (b.Capability-a.Capability)*t,
		Preference: a.Preference + (b.Preference-a.Preference)*t,
	}
}

// ============================================================================
// TIER SCORE
// ============================================================================

// TierScore holds the scoring result for a single tier.
type TierScore struct {
	// Tier is the model tier being scored.
	Tier Tier
	// TotalScore is the weighted sum of all factor scores (0.0-1.0).
	TotalScore float64
	// FactorScores maps factor names to their individual scores (0.0-1.0).
	FactorScores map[string]float64
	// Eligible indicates whether this tier can be used for the query.
	Eligible bool
	// IneligibleReason explains why the tier is ineligible (empty if eligible).
	IneligibleReason string
}

// ============================================================================
// SCORING FUNCTIONS
// ============================================================================

// ScoreAllTiers scores all 8 tiers for the given query and returns them
// sorted by TotalScore descending. Ineligible tiers are sorted last.
//
// Parameters:
//   - query: the user's query text
//   - classification: security classification level (CUI+ blocks cloud)
//   - complexity: the assessed query complexity
//   - queryType: the classified query type
//   - weights: factor weights controlling scoring balance
//   - requirements: capability requirements for the query
//   - healthStates: circuit breaker states from the health monitor (can be nil)
//   - disabledTiers: tiers explicitly disabled by the user (can be nil)
//   - budgetRemaining: remaining budget in cents (nil = unlimited)
func ScoreAllTiers(
	query string,
	classification security.ClassificationLevel,
	complexity QueryComplexity,
	queryType QueryType,
	weights FactorWeights,
	requirements QueryRequirements,
	healthStates map[Tier]HealthState,
	disabledTiers []Tier,
	budgetRemaining *float64,
) []TierScore {
	estimatedTokens := EstimateTokens(query)
	sliderPosition := sliderFromWeights(weights)

	// Build disabled set for O(1) lookup
	disabledSet := make(map[Tier]bool, len(disabledTiers))
	for _, t := range disabledTiers {
		disabledSet[t] = true
	}

	classificationBlocksCloudTiers := classificationBlocksCloud(classification)

	scores := make([]TierScore, 0, 8)
	for _, tier := range allTiers() {
		ts := TierScore{
			Tier:         tier,
			FactorScores: make(map[string]float64, 5),
			Eligible:     true,
		}

		// Check eligibility: disabled tier
		if disabledSet[tier] {
			ts.Eligible = false
			ts.IneligibleReason = "tier disabled by user"
		}

		// Check eligibility: circuit open
		if ts.Eligible && healthStates != nil {
			if hs, ok := healthStates[tier]; ok && hs.State == CircuitOpen {
				ts.Eligible = false
				ts.IneligibleReason = "circuit breaker open"
			}
		}

		// Check eligibility: classification blocks cloud
		if ts.Eligible && classificationBlocksCloudTiers && tier.IsPaid() {
			ts.Eligible = false
			ts.IneligibleReason = "classification blocks cloud routing"
		}

		// Check eligibility: budget exceeded
		if ts.Eligible && budgetRemaining != nil && tier.IsPaid() {
			estimatedCost := tier.CalculateCostCents(uint32(estimatedTokens), uint32(estimatedTokens*3))
			if estimatedCost > *budgetRemaining {
				ts.Eligible = false
				ts.IneligibleReason = "budget exceeded"
			}
		}

		// Check eligibility: vision requirement — images must go to vision-capable models
		if ts.Eligible && requirements.NeedsVision {
			caps := GetCapabilities(tier)
			if !caps.SupportsVision {
				ts.Eligible = false
				ts.IneligibleReason = "does not support vision"
			}
		}

		// Check eligibility: tools requirement — tool queries must go to tool-capable models
		if ts.Eligible && requirements.NeedsTools {
			caps := GetCapabilities(tier)
			if !caps.SupportsTools {
				ts.Eligible = false
				ts.IneligibleReason = "does not support tools"
			}
		}

		// Check eligibility: latency budget — exclude tiers exceeding the budget
		if ts.Eligible && requirements.LatencyBudgetMs > 0 {
			if int(tier.TypicalLatencyMs()) > requirements.LatencyBudgetMs {
				ts.Eligible = false
				ts.IneligibleReason = fmt.Sprintf("latency %dms exceeds budget %dms", tier.TypicalLatencyMs(), requirements.LatencyBudgetMs)
			}
		}

		// Compute factor scores regardless of eligibility (for transparency)
		cFit := complexityFit(tier, complexity)
		cEff := costEfficiency(tier, estimatedTokens)
		lScore := latencyScore(tier)
		capMatch := capabilityMatch(tier, requirements)
		pScore := preferenceScore(tier, sliderPosition)

		ts.FactorScores["complexity"] = cFit
		ts.FactorScores["cost"] = cEff
		ts.FactorScores["latency"] = lScore
		ts.FactorScores["capability"] = capMatch
		ts.FactorScores["preference"] = pScore

		// Compute weighted total
		ts.TotalScore = weights.Complexity*cFit +
			weights.Cost*cEff +
			weights.Latency*lScore +
			weights.Capability*capMatch +
			weights.Preference*pScore

		scores = append(scores, ts)
	}

	// Sort: eligible first, then by TotalScore descending
	sort.Slice(scores, func(i, j int) bool {
		if scores[i].Eligible != scores[j].Eligible {
			return scores[i].Eligible // eligible before ineligible
		}
		return scores[i].TotalScore > scores[j].TotalScore
	})

	return scores
}

// sliderFromWeights infers an approximate slider position from weights.
// Used internally to compute preferenceScore.
func sliderFromWeights(w FactorWeights) float64 {
	// Quality indicators: high complexity + capability weights
	qualitySignal := w.Complexity + w.Capability
	// Speed indicators: high latency + cost weights
	speedSignal := w.Latency + w.Cost

	total := qualitySignal + speedSignal
	if total == 0 {
		return 0.5
	}
	// Map quality proportion to slider position
	return qualitySignal / total
}

// complexityFit returns a 0.0-1.0 score for how well a tier handles the given
// complexity level. Trivial queries score highest on Cache/Local; Expert queries
// score highest on Opus/GPT-4o.
func complexityFit(tier Tier, complexity QueryComplexity) float64 {
	// Matrix: rows = complexity, cols = tier
	// Tiers: Cache, Local, Auto, Cloud, Haiku, Sonnet, Opus, GPT-4o
	fitMatrix := [5][8]float64{
		// Trivial
		{1.0, 0.9, 0.5, 0.5, 0.6, 0.4, 0.2, 0.4},
		// Simple
		{0.6, 1.0, 0.7, 0.7, 0.8, 0.5, 0.3, 0.5},
		// Moderate
		{0.1, 0.5, 0.8, 0.8, 0.9, 0.8, 0.6, 0.8},
		// Complex
		{0.0, 0.2, 0.6, 0.6, 0.6, 0.9, 0.8, 0.9},
		// Expert
		{0.0, 0.1, 0.4, 0.4, 0.3, 0.7, 1.0, 0.8},
	}

	cIdx := int(complexity)
	tIdx := int(tier)

	if cIdx < 0 || cIdx >= 5 || tIdx < 0 || tIdx >= 8 {
		return 0.5 // safe fallback
	}

	return fitMatrix[cIdx][tIdx]
}

// costEfficiency returns a 0.0-1.0 score based on the cost of using a tier.
// Free tiers (Cache, Local) get 1.0. More expensive tiers get lower scores.
func costEfficiency(tier Tier, estimatedTokens int) float64 {
	if !tier.IsPaid() {
		return 1.0
	}

	// Calculate estimated cost for this query (assume 3:1 output ratio)
	outputTokens := estimatedTokens * 3
	cost := tier.CalculateCostCents(uint32(estimatedTokens), uint32(outputTokens))

	if cost <= 0 {
		return 1.0
	}

	// Use exponential decay: score = e^(-cost * k)
	// Calibrated so Haiku (~0.56 cents for 500 tokens) scores ~0.7
	// and Opus (~11.25 cents) scores ~0.15
	k := 0.7
	score := math.Exp(-cost * k)

	// Clamp to [0.05, 1.0] so no tier is completely zeroed out
	if score < 0.05 {
		score = 0.05
	}
	return score
}

// latencyScore returns a 0.0-1.0 score based on the typical latency of a tier.
// Faster tiers score higher.
func latencyScore(tier Tier) float64 {
	switch tier {
	case TierCache:
		return 1.0
	case TierLocal:
		return 0.9
	case TierHaiku:
		return 0.75
	case TierAuto, TierCloud:
		return 0.65
	case TierGpt4o:
		return 0.6
	case TierSonnet:
		return 0.5
	case TierOpus:
		return 0.3
	default:
		return 0.5
	}
}

// capabilityMatch returns a 0.0-1.0 score based on whether the tier supports
// the required capabilities (vision, tools, large context).
func capabilityMatch(tier Tier, req QueryRequirements) float64 {
	// If no special requirements, all tiers match equally
	if !req.NeedsVision && !req.NeedsTools && req.MinContextWindow <= 0 {
		return 1.0
	}

	score := 1.0
	factors := 0

	// Vision capability
	if req.NeedsVision {
		factors++
		switch tier {
		case TierSonnet, TierOpus, TierGpt4o:
			// These tiers support vision
			score += 1.0
		case TierHaiku:
			score += 0.8
		default:
			// Cache, Local, Auto, Cloud - limited/no vision
			score += 0.0
		}
	}

	// Tool/function calling capability
	if req.NeedsTools {
		factors++
		switch tier {
		case TierSonnet, TierOpus, TierGpt4o:
			score += 1.0
		case TierHaiku:
			score += 0.7
		case TierAuto, TierCloud:
			score += 0.5
		default:
			score += 0.1
		}
	}

	// Context window
	if req.MinContextWindow > 0 {
		factors++
		contextSize := tierContextWindow(tier)
		if contextSize >= req.MinContextWindow {
			score += 1.0
		} else if contextSize > 0 {
			score += float64(contextSize) / float64(req.MinContextWindow)
		} else {
			score += 0.1
		}
	}

	if factors == 0 {
		return 1.0
	}

	// Average across the base 1.0 and capability checks
	return score / float64(factors+1)
}

// tierContextWindow returns the approximate context window size for a tier.
func tierContextWindow(tier Tier) int {
	switch tier {
	case TierCache:
		return 0 // N/A
	case TierLocal:
		return 8192 // Typical Ollama model
	case TierAuto, TierCloud:
		return 128000 // Varies by selected model
	case TierHaiku:
		return 200000
	case TierSonnet:
		return 200000
	case TierOpus:
		return 200000
	case TierGpt4o:
		return 128000
	default:
		return 4096
	}
}

// preferenceScore returns a 0.0-1.0 score aligning the tier with user preference.
// Slider 0.0 prefers cheap/fast tiers, 1.0 prefers powerful tiers.
func preferenceScore(tier Tier, sliderPosition float64) float64 {
	// Map each tier to a "power level" on the 0-1 scale
	tierPower := tierPowerLevel(tier)

	// Score is highest when tier power matches slider position
	// Use a Gaussian-like curve centered on the slider position
	diff := math.Abs(tierPower - sliderPosition)
	// sigma controls how forgiving the match is
	sigma := 0.35
	score := math.Exp(-(diff * diff) / (2 * sigma * sigma))

	return score
}

// tierPowerLevel maps a tier to a 0.0-1.0 power scale.
func tierPowerLevel(tier Tier) float64 {
	switch tier {
	case TierCache:
		return 0.0
	case TierLocal:
		return 0.15
	case TierAuto:
		return 0.4
	case TierCloud:
		return 0.4
	case TierHaiku:
		return 0.45
	case TierSonnet:
		return 0.7
	case TierOpus:
		return 1.0
	case TierGpt4o:
		return 0.75
	default:
		return 0.5
	}
}
