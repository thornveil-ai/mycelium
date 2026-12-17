// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"math"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// ============================================================================
// WEIGHT TESTS
// ============================================================================

func TestDefaultWeights_SumToOne(t *testing.T) {	t.Parallel()

	w := DefaultWeights()
	sum := w.Sum()
	if math.Abs(sum-1.0) > 1e-9 {
		t.Errorf("DefaultWeights sum = %f, want 1.0", sum)
	}
}

func TestWeightsFromSlider_Speed(t *testing.T) {	t.Parallel()

	w := WeightsFromSlider(0.0)
	sum := w.Sum()
	if math.Abs(sum-1.0) > 1e-9 {
		t.Errorf("Speed weights sum = %f, want 1.0", sum)
	}
	// At speed position, latency + cost should be the highest combined weights
	speedWeights := w.Latency + w.Cost
	qualityWeights := w.Complexity + w.Capability
	if speedWeights <= qualityWeights {
		t.Errorf("Speed slider: latency+cost (%f) should exceed complexity+capability (%f)",
			speedWeights, qualityWeights)
	}
}

func TestWeightsFromSlider_Quality(t *testing.T) {	t.Parallel()

	w := WeightsFromSlider(1.0)
	sum := w.Sum()
	if math.Abs(sum-1.0) > 1e-9 {
		t.Errorf("Quality weights sum = %f, want 1.0", sum)
	}
	// At quality position, complexity + capability should be the highest combined weights
	qualityWeights := w.Complexity + w.Capability
	speedWeights := w.Latency + w.Cost
	if qualityWeights <= speedWeights {
		t.Errorf("Quality slider: complexity+capability (%f) should exceed latency+cost (%f)",
			qualityWeights, speedWeights)
	}
}

func TestWeightsFromSlider_Balanced(t *testing.T) {	t.Parallel()

	w := WeightsFromSlider(0.5)
	d := DefaultWeights()
	eps := 1e-9

	if math.Abs(w.Complexity-d.Complexity) > eps ||
		math.Abs(w.Cost-d.Cost) > eps ||
		math.Abs(w.Latency-d.Latency) > eps ||
		math.Abs(w.Capability-d.Capability) > eps ||
		math.Abs(w.Preference-d.Preference) > eps {
		t.Errorf("Balanced slider weights %+v should match DefaultWeights %+v", w, d)
	}
}

// ============================================================================
// SCORE ALL TIERS TESTS
// ============================================================================

func TestScoreAllTiers_TrivialQuery(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"hi",
		security.ClassificationUnclassified,
		ComplexityTrivial,
		QueryTypeGeneral,
		DefaultWeights(),
		QueryRequirements{},
		nil, nil, nil,
	)

	if len(scores) != 8 {
		t.Fatalf("expected 8 tier scores, got %d", len(scores))
	}

	// First (best) tier should be Cache or Local for trivial queries
	best := scores[0]
	if best.Tier != TierCache && best.Tier != TierLocal {
		t.Errorf("trivial query best tier = %s, want Cache or Local", best.Tier)
	}
}

func TestScoreAllTiers_ExpertQuery(t *testing.T) {	t.Parallel()

	// Use quality slider to emphasize capability
	weights := WeightsFromSlider(1.0)
	scores := ScoreAllTiers(
		"design the architecture for a distributed system with trade-offs between consistency and availability",
		security.ClassificationUnclassified,
		ComplexityExpert,
		QueryTypeArchitecture,
		weights,
		QueryRequirements{},
		nil, nil, nil,
	)

	if len(scores) != 8 {
		t.Fatalf("expected 8 tier scores, got %d", len(scores))
	}

	// With quality slider and expert complexity, Opus or Sonnet should win
	best := scores[0]
	if best.Tier != TierOpus && best.Tier != TierSonnet && best.Tier != TierGpt4o {
		t.Errorf("expert query (quality slider) best tier = %s, want Opus, Sonnet, or GPT-4o", best.Tier)
	}
}

func TestScoreAllTiers_CircuitOpen_Ineligible(t *testing.T) {	t.Parallel()

	health := map[Tier]HealthState{
		TierSonnet: {
			State:     CircuitOpen,
			LastCheck: time.Now(),
			Latency:   5 * time.Second,
		},
	}

	scores := ScoreAllTiers(
		"explain monads",
		security.ClassificationUnclassified,
		ComplexityComplex,
		QueryTypeExplanation,
		DefaultWeights(),
		QueryRequirements{},
		health, nil, nil,
	)

	for _, s := range scores {
		if s.Tier == TierSonnet {
			if s.Eligible {
				t.Error("TierSonnet with CircuitOpen should be ineligible")
			}
			if s.IneligibleReason != "circuit breaker open" {
				t.Errorf("wrong ineligible reason: %q", s.IneligibleReason)
			}
			return
		}
	}
	t.Error("TierSonnet not found in scores")
}

func TestScoreAllTiers_DisabledTier_Ineligible(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"hello",
		security.ClassificationUnclassified,
		ComplexityTrivial,
		QueryTypeGeneral,
		DefaultWeights(),
		QueryRequirements{},
		nil,
		[]Tier{TierOpus, TierGpt4o},
		nil,
	)

	for _, s := range scores {
		if s.Tier == TierOpus || s.Tier == TierGpt4o {
			if s.Eligible {
				t.Errorf("%s should be ineligible when disabled", s.Tier)
			}
			if s.IneligibleReason != "tier disabled by user" {
				t.Errorf("wrong ineligible reason for %s: %q", s.Tier, s.IneligibleReason)
			}
		}
	}
}

func TestScoreAllTiers_BudgetExceeded_Ineligible(t *testing.T) {	t.Parallel()

	budget := 0.001 // Nearly zero budget in cents
	scores := ScoreAllTiers(
		"explain the theory of relativity in detail",
		security.ClassificationUnclassified,
		ComplexityComplex,
		QueryTypeExplanation,
		DefaultWeights(),
		QueryRequirements{},
		nil, nil, &budget,
	)

	for _, s := range scores {
		if s.Tier.IsPaid() {
			if s.Eligible {
				t.Errorf("paid tier %s should be ineligible with near-zero budget", s.Tier)
			}
			if s.IneligibleReason != "budget exceeded" {
				t.Errorf("wrong ineligible reason for %s: %q", s.Tier, s.IneligibleReason)
			}
		}
	}

	// Free tiers should still be eligible
	for _, s := range scores {
		if s.Tier == TierCache || s.Tier == TierLocal {
			if !s.Eligible {
				t.Errorf("free tier %s should remain eligible with budget constraint", s.Tier)
			}
		}
	}
}

func TestScoreAllTiers_ClassificationBlocks_Cloud(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"analyze this CUI document",
		security.ClassificationCUI,
		ComplexityComplex,
		QueryTypeExplanation,
		DefaultWeights(),
		QueryRequirements{},
		nil, nil, nil,
	)

	for _, s := range scores {
		if s.Tier.IsPaid() {
			if s.Eligible {
				t.Errorf("cloud tier %s should be ineligible with CUI classification", s.Tier)
			}
			if s.IneligibleReason != "classification blocks cloud routing" {
				t.Errorf("wrong ineligible reason for %s: %q", s.Tier, s.IneligibleReason)
			}
		}
	}

	// Local tiers should be eligible
	for _, s := range scores {
		if s.Tier == TierCache || s.Tier == TierLocal {
			if !s.Eligible {
				t.Errorf("local tier %s should remain eligible with CUI classification", s.Tier)
			}
		}
	}
}

// ============================================================================
// COMPLEXITY FIT TESTS
// ============================================================================

func TestComplexityFit_TrivialOnCache(t *testing.T) {	t.Parallel()

	score := complexityFit(TierCache, ComplexityTrivial)
	if score < 0.9 {
		t.Errorf("complexityFit(Cache, Trivial) = %f, want >= 0.9", score)
	}
}

func TestComplexityFit_ExpertOnLocal(t *testing.T) {	t.Parallel()

	score := complexityFit(TierLocal, ComplexityExpert)
	if score > 0.2 {
		t.Errorf("complexityFit(Local, Expert) = %f, want <= 0.2", score)
	}
}

// ============================================================================
// COST EFFICIENCY TESTS
// ============================================================================

func TestCostEfficiency_FreeTiers(t *testing.T) {	t.Parallel()

	for _, tier := range []Tier{TierCache, TierLocal} {
		score := costEfficiency(tier, 500)
		if score != 1.0 {
			t.Errorf("costEfficiency(%s, 500) = %f, want 1.0", tier, score)
		}
	}
}

// ============================================================================
// LATENCY SCORE TESTS
// ============================================================================

func TestLatencyScore_Ordering(t *testing.T) {	t.Parallel()

	cache := latencyScore(TierCache)
	local := latencyScore(TierLocal)
	haiku := latencyScore(TierHaiku)
	sonnet := latencyScore(TierSonnet)
	opus := latencyScore(TierOpus)

	if !(cache > local) {
		t.Errorf("Cache (%f) should be faster than Local (%f)", cache, local)
	}
	if !(local > haiku) {
		t.Errorf("Local (%f) should be faster than Haiku (%f)", local, haiku)
	}
	if !(haiku > sonnet) {
		t.Errorf("Haiku (%f) should be faster than Sonnet (%f)", haiku, sonnet)
	}
	if !(sonnet > opus) {
		t.Errorf("Sonnet (%f) should be faster than Opus (%f)", sonnet, opus)
	}
}

// ============================================================================
// BENCHMARK
// ============================================================================

func TestScoreAllTiers_VisionRequired_ExcludesNonVision(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"describe what is in this image",
		security.ClassificationUnclassified,
		ComplexityModerate,
		QueryTypeExplanation,
		DefaultWeights(),
		QueryRequirements{NeedsVision: true},
		nil, nil, nil,
	)

	for _, s := range scores {
		if s.Tier == TierCache || s.Tier == TierLocal {
			if s.Eligible {
				t.Errorf("tier %s should be ineligible when vision is required", s.Tier)
			}
			if s.IneligibleReason != "does not support vision" {
				t.Errorf("wrong reason for %s: %q", s.Tier, s.IneligibleReason)
			}
		}
	}
}

func TestScoreAllTiers_ToolsRequired_ExcludesNonTools(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"run the test suite",
		security.ClassificationUnclassified,
		ComplexityModerate,
		QueryTypeGeneral,
		DefaultWeights(),
		QueryRequirements{NeedsTools: true},
		nil, nil, nil,
	)

	for _, s := range scores {
		if s.Tier == TierCache || s.Tier == TierLocal {
			if s.Eligible {
				t.Errorf("tier %s should be ineligible when tools are required", s.Tier)
			}
			if s.IneligibleReason != "does not support tools" {
				t.Errorf("wrong reason for %s: %q", s.Tier, s.IneligibleReason)
			}
		}
	}
}

func TestScoreAllTiers_LatencyBudget_ExcludesSlowTiers(t *testing.T) {	t.Parallel()

	scores := ScoreAllTiers(
		"quick question about Go",
		security.ClassificationUnclassified,
		ComplexitySimple,
		QueryTypeGeneral,
		DefaultWeights(),
		QueryRequirements{LatencyBudgetMs: 600},
		nil, nil, nil,
	)

	for _, s := range scores {
		if s.Tier == TierOpus {
			if s.Eligible {
				t.Errorf("Opus (3000ms) should be ineligible with 600ms latency budget")
			}
		}
		if s.Tier == TierSonnet {
			if s.Eligible {
				t.Errorf("Sonnet (1500ms) should be ineligible with 600ms latency budget")
			}
		}
	}

	// Cache (1ms) and Local (500ms) should remain eligible
	for _, s := range scores {
		if s.Tier == TierCache || s.Tier == TierLocal {
			if !s.Eligible {
				t.Errorf("tier %s should remain eligible with 600ms latency budget", s.Tier)
			}
		}
	}
}

func BenchmarkScoreAllTiers(b *testing.B) {
	weights := DefaultWeights()
	req := QueryRequirements{}
	query := "explain the architecture of a microservices system"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ScoreAllTiers(
			query,
			security.ClassificationUnclassified,
			ComplexityModerate,
			QueryTypeExplanation,
			weights,
			req,
			nil, nil, nil,
		)
	}
}
