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
// V2 ROUTER OPTIONS
// ============================================================================

// RouterOptionsV2 configures the V2 routing pipeline.
type RouterOptionsV2 struct {
	// Paranoid blocks all cloud requests when true.
	Paranoid bool
	// SliderPosition controls speed vs quality tradeoff.
	// 0.0=Speed, 0.5=Balanced, 1.0=Quality
	SliderPosition float64
	// MaxTier caps the maximum tier that can be selected.
	MaxTier *Tier
	// DisabledTiers lists tiers that should be excluded from selection.
	DisabledTiers []Tier
	// DailyBudgetCents is the daily spending limit in cents. 0 = unlimited.
	DailyBudgetCents float64
	// SpentTodayCents is the amount already spent today in cents.
	SpentTodayCents float64
	// SessionBudgetCents is the per-session spending limit in cents.
	SessionBudgetCents float64
	// SpentSessionCents is the amount already spent this session in cents.
	SpentSessionCents float64
	// LatencyBudgetMs is the maximum acceptable latency in milliseconds.
	// If set (> 0), tiers exceeding this budget are marked ineligible.
	LatencyBudgetMs int
}

// ============================================================================
// V2 ROUTING DECISION
// ============================================================================

// RoutingDecisionV2 is the structured result of a V2 routing decision.
type RoutingDecisionV2 struct {
	Tier               Tier               `json:"tier"`
	TierName           string             `json:"tier_name"`
	ModelName          string             `json:"model_name"`
	Explanation        RoutingExplanation `json:"explanation"`
	EstimatedCostCents float64            `json:"estimated_cost_cents"`
	EstimatedLatencyMs int                `json:"estimated_latency_ms"`
	WasFailover        bool               `json:"was_failover"`
	OriginalTier       *Tier              `json:"original_tier,omitempty"`
	Timestamp          time.Time          `json:"timestamp"`
	QueryMeta          QueryMetadata      `json:"query_meta"`
}

// RoutingExplanation provides structured reasoning for the routing decision.
type RoutingExplanation struct {
	PrimaryReason string             `json:"primary_reason"`
	FactorScores  map[string]float64 `json:"factor_scores"`
	Alternatives  []AlternativeTier  `json:"alternatives"`
	Constraints   []string           `json:"constraints"`
}

// AlternativeTier represents a tier that was considered but not chosen.
type AlternativeTier struct {
	Tier         Tier    `json:"tier"`
	TierName     string  `json:"tier_name"`
	Score        float64 `json:"score"`
	WhyNotChosen string  `json:"why_not_chosen"`
}

// QueryMetadata contains metadata about the analyzed query.
type QueryMetadata struct {
	Complexity      string `json:"complexity"`
	QueryType       string `json:"query_type"`
	EstimatedTokens int    `json:"estimated_tokens"`
	Classification  string `json:"classification"`
}

// ============================================================================
// INTERNAL SCORING TYPES
// ============================================================================

// scoredTier holds a tier and its computed score for selection.
type scoredTier struct {
	Tier     Tier
	Score    float64
	Eligible bool
	Reason   string
}

// ============================================================================
// TIER MODEL NAMES
// ============================================================================

// tierModelName returns the human-readable model name for a tier.
func tierModelName(t Tier) string {
	switch t {
	case TierCache:
		return "Semantic Cache"
	case TierLocal:
		return "Ollama Local"
	case TierAuto:
		return "OpenRouter Auto"
	case TierCloud:
		return "OpenRouter Cloud"
	case TierHaiku:
		return "Claude 3.5 Haiku"
	case TierSonnet:
		return "Claude 3.5 Sonnet"
	case TierOpus:
		return "Claude Opus 4.5"
	case TierGpt4o:
		return "GPT-4o"
	default:
		return "Unknown"
	}
}

// ============================================================================
// ALL TIERS (ordered for scoring)
// ============================================================================

// allTiers returns every routable tier in order.
// This is used by both V2 router and the scorer for tier enumeration.
func allTiers() []Tier {
	return []Tier{
		TierCache,
		TierLocal,
		TierAuto,
		TierCloud,
		TierHaiku,
		TierSonnet,
		TierOpus,
		TierGpt4o,
	}
}

// ============================================================================
// SCORING FUNCTIONS
// ============================================================================

// complexityFitV2 scores how well a tier fits a given complexity level.
// Higher scores mean the tier is a better match for the complexity.
func complexityFitV2(tier Tier, complexity QueryComplexity) float64 {
	// Map complexity to an ideal tier order
	var idealOrder int
	switch complexity {
	case ComplexityTrivial:
		idealOrder = 0 // Cache
	case ComplexitySimple:
		idealOrder = 1 // Local
	case ComplexityModerate:
		idealOrder = 4 // Haiku
	case ComplexityComplex:
		idealOrder = 5 // Sonnet
	case ComplexityExpert:
		idealOrder = 6 // Opus
	default:
		idealOrder = 1
	}

	tierOrder := tier.Order()
	distance := math.Abs(float64(tierOrder - idealOrder))

	// Score decreases with distance from ideal, but overshoot (higher tier) is
	// penalized less than undershoot (lower tier) for quality reasons.
	if tierOrder < idealOrder {
		// Undershoot: tier is too weak for the complexity
		return math.Max(0, 1.0-distance*0.3)
	}
	// Exact match or overshoot
	return math.Max(0, 1.0-distance*0.15)
}

// costScoreV2 scores a tier by cost efficiency.
// Free tiers get 1.0, paid tiers scale down by cost.
func costScoreV2(tier Tier) float64 {
	cost := tier.InputCostPer1K() + tier.OutputCostPer1K()
	if cost <= 0 {
		return 1.0
	}
	// Inverse cost scaling. Haiku ~0.48 = ~0.68 score, Opus ~9.0 = ~0.10 score
	return 1.0 / (1.0 + cost)
}

// latencyScoreV2 scores a tier by expected latency.
// Lower latency = higher score.
func latencyScoreV2(tier Tier) float64 {
	latency := float64(tier.TypicalLatencyMs())
	if latency <= 0 {
		return 1.0
	}
	// Normalize: 1ms cache = 1.0, 3000ms Opus ~ 0.25
	return 1.0 / (1.0 + latency/1000.0)
}

// qualityScoreV2 scores a tier by quality potential, influenced by the slider.
// slider=0.0 favors speed (lower tiers), slider=1.0 favors quality (higher tiers).
func qualityScoreV2(tier Tier, sliderPosition float64) float64 {
	// Normalize tier order to 0.0-1.0 range
	maxOrder := float64(TierGpt4o) // highest tier
	if maxOrder == 0 {
		return 0.5
	}
	tierNorm := float64(tier.Order()) / maxOrder

	// When slider=1.0 (quality), higher tiers score higher.
	// When slider=0.0 (speed), lower tiers score higher.
	qualityScore := tierNorm * sliderPosition
	speedScore := (1.0 - tierNorm) * (1.0 - sliderPosition)

	return qualityScore + speedScore
}

// ============================================================================
// BUDGET CHECK
// ============================================================================

// budgetAllows checks whether the estimated cost of routing to a tier is
// within daily and session budget constraints.
func budgetAllows(tier Tier, estimatedTokens int, opts *RouterOptionsV2) bool {
	if opts == nil {
		return true
	}

	// Estimate cost: assume input tokens given, output ~3x input
	estimatedCost := EstimateCost(estimatedTokens, tier)

	// Check daily budget
	if opts.DailyBudgetCents > 0 {
		if opts.SpentTodayCents+estimatedCost > opts.DailyBudgetCents {
			return false
		}
	}

	// Check session budget
	if opts.SessionBudgetCents > 0 {
		if opts.SpentSessionCents+estimatedCost > opts.SessionBudgetCents {
			return false
		}
	}

	return true
}

// ============================================================================
// EXPLANATION BUILDER
// ============================================================================

// buildExplanation constructs a structured RoutingExplanation from scored tiers.
// chosenIdx is the index of the selected tier in scores.
func buildExplanation(scores []scoredTier, chosenIdx int, constraints []string) RoutingExplanation {
	chosen := scores[chosenIdx]

	// Build factor scores for the chosen tier
	factorScores := map[string]float64{
		"total": chosen.Score,
	}

	// Collect up to 3 alternatives (eligible tiers that were not chosen)
	var alternatives []AlternativeTier
	for i, st := range scores {
		if i == chosenIdx {
			continue
		}
		reason := st.Reason
		if !st.Eligible {
			reason = "ineligible: " + st.Reason
		} else if st.Score < chosen.Score {
			reason = fmt.Sprintf("lower score (%.3f vs %.3f)", st.Score, chosen.Score)
		}

		alternatives = append(alternatives, AlternativeTier{
			Tier:         st.Tier,
			TierName:     st.Tier.String(),
			Score:        st.Score,
			WhyNotChosen: reason,
		})
	}

	// Sort alternatives by score descending, then limit to 3
	sort.Slice(alternatives, func(i, j int) bool {
		return alternatives[i].Score > alternatives[j].Score
	})
	if len(alternatives) > 3 {
		alternatives = alternatives[:3]
	}

	primaryReason := fmt.Sprintf("%s selected with score %.3f", chosen.Tier.String(), chosen.Score)
	if chosen.Reason != "" && chosen.Reason != "eligible" {
		primaryReason = chosen.Reason
	}

	return RoutingExplanation{
		PrimaryReason: primaryReason,
		FactorScores:  factorScores,
		Alternatives:  alternatives,
		Constraints:   constraints,
	}
}

// ============================================================================
// V2 ENTRY POINT
// ============================================================================

// RouteQueryV2 is the main V2 routing entry point. It performs multi-factor
// scoring across all tiers and returns a structured decision with full
// explanation, cost estimate, and query metadata.
//
// SECURITY CRITICAL: Classification enforcement is the FIRST check.
// CUI and higher classifications ALWAYS force TierLocal.
// Paranoid mode ALWAYS forces TierLocal.
//
// Steps:
//  1. Classification check — CUI+ forces TierLocal immediately
//  2. Paranoid mode — forces TierLocal
//  3. Query validation — reject >100KB
//  4. Classify complexity and type
//  5. Estimate tokens
//  6. Score all tiers with multi-factor scoring
//  7. Apply constraints (disabled tiers, max tier, budget)
//  8. Select highest-scoring eligible tier
//  9. Build explanation with top alternatives
//  10. Return RoutingDecisionV2
func RouteQueryV2(query string, classification security.ClassificationLevel, opts *RouterOptionsV2) *RoutingDecisionV2 {
	now := time.Now()

	if opts == nil {
		opts = &RouterOptionsV2{
			SliderPosition: 0.5, // balanced default
		}
	}

	// Clamp slider to [0, 1]
	if opts.SliderPosition < 0 {
		opts.SliderPosition = 0
	}
	if opts.SliderPosition > 1.0 {
		opts.SliderPosition = 1.0
	}

	// Pre-compute query analysis for all code paths
	complexity := ClassifyComplexity(query)
	queryType := ClassifyType(query)
	estimatedTokens := EstimateTokens(query)

	meta := QueryMetadata{
		Complexity:      complexity.String(),
		QueryType:       queryType.String(),
		EstimatedTokens: estimatedTokens,
		Classification:  classification.String(),
	}

	// Helper to build a forced-local decision
	forcedLocal := func(reason string, constraints []string) *RoutingDecisionV2 {
		return &RoutingDecisionV2{
			Tier:               TierLocal,
			TierName:           TierLocal.String(),
			ModelName:          tierModelName(TierLocal),
			EstimatedCostCents: 0.0,
			EstimatedLatencyMs: int(TierLocal.TypicalLatencyMs()),
			WasFailover:        false,
			Timestamp:          now,
			QueryMeta:          meta,
			Explanation: RoutingExplanation{
				PrimaryReason: reason,
				FactorScores:  map[string]float64{"total": 1.0},
				Alternatives:  nil,
				Constraints:   constraints,
			},
		}
	}

	// ========================================================================
	// SECURITY CHECK #1: Classification enforcement (MUST BE FIRST)
	// ========================================================================
	if classificationBlocksCloud(classification) {
		return forcedLocal(
			fmt.Sprintf("Classification %s blocks cloud routing", classification.String()),
			[]string{fmt.Sprintf("%s classification blocks cloud tiers", classification.String())},
		)
	}

	// ========================================================================
	// SECURITY CHECK #2: Paranoid mode
	// ========================================================================
	if opts.Paranoid {
		return forcedLocal(
			"Paranoid mode blocks all cloud routing",
			[]string{"paranoid mode enabled"},
		)
	}

	// ========================================================================
	// CHECK #3: Query validation
	// ========================================================================
	if err := validateQuery(query); err != nil {
		return forcedLocal(
			fmt.Sprintf("Query rejected: %s", err.Error()),
			[]string{"query validation failed"},
		)
	}

	// ========================================================================
	// CHECK #4: Empty query
	// ========================================================================
	if len(query) == 0 {
		return forcedLocal(
			"Empty query defaults to local",
			[]string{"empty query"},
		)
	}

	// ========================================================================
	// STEP 5-6: Score all tiers
	// ========================================================================
	var constraints []string

	// Build disabled tier set for O(1) lookup
	disabledSet := make(map[Tier]bool, len(opts.DisabledTiers))
	for _, t := range opts.DisabledTiers {
		disabledSet[t] = true
	}

	scores := make([]scoredTier, 0, len(allTiers()))
	for _, tier := range allTiers() {
		st := scoredTier{
			Tier:     tier,
			Eligible: true,
			Reason:   "eligible",
		}

		// Compute multi-factor score
		cFit := complexityFitV2(tier, complexity)
		cCost := costScoreV2(tier)
		cLatency := latencyScoreV2(tier)
		cQuality := qualityScoreV2(tier, opts.SliderPosition)

		// Weighted combination
		// Weights shift based on slider: speed slider emphasizes cost+latency,
		// quality slider emphasizes complexity fit + quality.
		speedWeight := 1.0 - opts.SliderPosition
		qualWeight := opts.SliderPosition

		st.Score = cFit*0.35 +
			cCost*(0.15+0.15*speedWeight) +
			cLatency*(0.10+0.15*speedWeight) +
			cQuality*(0.20+0.20*qualWeight)

		// ================================================================
		// STEP 7: Apply constraints
		// ================================================================

		// Disabled tiers
		if disabledSet[tier] {
			st.Eligible = false
			st.Reason = "tier disabled by configuration"
		}

		// Max tier cap
		if opts.MaxTier != nil && tier.Order() > opts.MaxTier.Order() {
			st.Eligible = false
			st.Reason = fmt.Sprintf("exceeds max tier %s", opts.MaxTier.String())
		}

		// Budget gate
		if st.Eligible && tier.IsPaid() && !budgetAllows(tier, estimatedTokens, opts) {
			st.Eligible = false
			st.Reason = "budget exceeded"
		}

		// Latency budget gate — exclude tiers whose typical latency exceeds the budget
		if st.Eligible && opts.LatencyBudgetMs > 0 {
			if int(tier.TypicalLatencyMs()) > opts.LatencyBudgetMs {
				st.Eligible = false
				st.Reason = fmt.Sprintf("latency %dms exceeds budget %dms", tier.TypicalLatencyMs(), opts.LatencyBudgetMs)
			}
		}

		scores = append(scores, st)
	}

	// Record constraint descriptions for the explanation
	if opts.MaxTier != nil {
		constraints = append(constraints, fmt.Sprintf("max tier capped at %s", opts.MaxTier.String()))
	}
	if len(opts.DisabledTiers) > 0 {
		constraints = append(constraints, fmt.Sprintf("%d tier(s) disabled", len(opts.DisabledTiers)))
	}
	if opts.DailyBudgetCents > 0 {
		constraints = append(constraints, fmt.Sprintf("daily budget %.2f cents (%.2f spent)", opts.DailyBudgetCents, opts.SpentTodayCents))
	}
	if opts.SessionBudgetCents > 0 {
		constraints = append(constraints, fmt.Sprintf("session budget %.2f cents (%.2f spent)", opts.SessionBudgetCents, opts.SpentSessionCents))
	}
	if opts.LatencyBudgetMs > 0 {
		constraints = append(constraints, fmt.Sprintf("latency budget %dms", opts.LatencyBudgetMs))
	}

	// ========================================================================
	// STEP 8: Select best eligible tier
	// ========================================================================
	bestIdx := -1
	bestScore := -1.0
	for i, st := range scores {
		if st.Eligible && st.Score > bestScore {
			bestScore = st.Score
			bestIdx = i
		}
	}

	// Fallback: if no tier is eligible (all disabled / over budget), force local
	if bestIdx < 0 {
		return forcedLocal(
			"No eligible tier found, falling back to local",
			append(constraints, "all tiers ineligible"),
		)
	}

	chosen := scores[bestIdx]

	// ========================================================================
	// STEP 9: Build explanation
	// ========================================================================
	explanation := buildExplanation(scores, bestIdx, constraints)

	// Estimate cost and latency for chosen tier
	estimatedCost := EstimateCost(estimatedTokens, chosen.Tier)
	estimatedLatency := int(chosen.Tier.TypicalLatencyMs())

	return &RoutingDecisionV2{
		Tier:               chosen.Tier,
		TierName:           chosen.Tier.String(),
		ModelName:          tierModelName(chosen.Tier),
		Explanation:        explanation,
		EstimatedCostCents: estimatedCost,
		EstimatedLatencyMs: estimatedLatency,
		WasFailover:        false,
		OriginalTier:       nil,
		Timestamp:          now,
		QueryMeta:          meta,
	}
}
