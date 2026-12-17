// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// ============================================================================
// V2 ROUTER TESTS
// ============================================================================

func TestRouteQueryV2_TrivialQuery_ChoosesLocal(t *testing.T) {	t.Parallel()

	result := RouteQueryV2("hello", security.ClassificationUnclassified, nil)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// Trivial queries should route to Cache or Local (the cheapest/fastest tiers)
	if result.Tier != TierCache && result.Tier != TierLocal {
		t.Errorf("expected Cache or Local for trivial query, got %s", result.TierName)
	}
}

func TestRouteQueryV2_ComplexQuery_ChoosesHigherTier(t *testing.T) {	t.Parallel()

	query := "Explain the architectural trade-offs between microservices and monolith approaches for our distributed system design"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 0.5,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// Complex/expert queries with balanced slider should choose a tier higher than Local
	if result.Tier <= TierLocal {
		t.Errorf("expected tier higher than Local for complex query, got %s", result.TierName)
	}
}

func TestRouteQueryV2_CUI_ForcesLocal(t *testing.T) {	t.Parallel()

	query := "Explain the microservice architecture for our defense system"
	result := RouteQueryV2(query, security.ClassificationCUI, &RouterOptionsV2{
		SliderPosition: 1.0, // quality slider should not override classification
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Tier != TierLocal {
		t.Errorf("expected TierLocal for CUI classification, got %s", result.TierName)
	}
	// Explanation should mention classification
	if result.Explanation.PrimaryReason == "" {
		t.Error("expected non-empty explanation for CUI block")
	}
}

func TestRouteQueryV2_Paranoid_ForcesLocal(t *testing.T) {	t.Parallel()

	query := "Explain complex distributed systems architecture with trade-offs"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		Paranoid:       true,
		SliderPosition: 1.0,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Tier != TierLocal {
		t.Errorf("expected TierLocal for paranoid mode, got %s", result.TierName)
	}
}

func TestRouteQueryV2_DisabledTier_Skipped(t *testing.T) {	t.Parallel()

	// Disable all cloud tiers except Opus to verify disabled tiers are skipped
	query := "Explain distributed systems architecture with pros and cons"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 0.8,
		DisabledTiers:  []Tier{TierAuto, TierCloud, TierHaiku, TierSonnet, TierGpt4o},
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// With those tiers disabled, result should be Cache, Local, or Opus
	disabledSet := map[Tier]bool{
		TierAuto: true, TierCloud: true, TierHaiku: true, TierSonnet: true, TierGpt4o: true,
	}
	if disabledSet[result.Tier] {
		t.Errorf("disabled tier %s was selected", result.TierName)
	}
}

func TestRouteQueryV2_MaxTier_Respected(t *testing.T) {	t.Parallel()

	query := "Explain the architectural trade-offs of a complex system with pros and cons"
	maxTier := TierHaiku
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 1.0,
		MaxTier:        &maxTier,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Tier.Order() > maxTier.Order() {
		t.Errorf("expected tier <= %s, got %s", maxTier.String(), result.TierName)
	}
}

func TestRouteQueryV2_BudgetExceeded_DowngradesLocal(t *testing.T) {	t.Parallel()

	query := "Explain microservices architecture in detail with trade-offs"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition:   0.5,
		DailyBudgetCents: 0.001, // tiny budget
		SpentTodayCents:  0.001, // already spent it all
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// With budget exceeded, only free tiers should be eligible
	if result.Tier.IsPaid() {
		t.Errorf("expected free tier when budget exceeded, got %s (paid=%v)", result.TierName, result.Tier.IsPaid())
	}
}

func TestRouteQueryV2_QualitySlider_PrefersOpus(t *testing.T) {	t.Parallel()

	query := "Explain the architectural design patterns for distributed systems with trade-offs"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 1.0,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// At max quality slider with an expert-level query, should pick a high tier
	if result.Tier.Order() < TierSonnet.Order() {
		t.Errorf("expected Sonnet or higher at quality=1.0, got %s", result.TierName)
	}
}

func TestRouteQueryV2_SpeedSlider_PrefersFast(t *testing.T) {	t.Parallel()

	query := "hello world"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 0.0,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// At speed=0.0 with a trivial query, should pick Cache or Local
	if result.Tier != TierCache && result.Tier != TierLocal {
		t.Errorf("expected Cache or Local at speed=0.0, got %s", result.TierName)
	}
}

func TestRouteQueryV2_ExplanationPresent(t *testing.T) {	t.Parallel()

	query := "Explain architectural patterns for microservices"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition: 0.5,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}

	if result.Explanation.PrimaryReason == "" {
		t.Error("expected non-empty PrimaryReason")
	}
	if result.Explanation.FactorScores == nil || len(result.Explanation.FactorScores) == 0 {
		t.Error("expected non-empty FactorScores")
	}
	// Should have at least 1 alternative (we have 8 tiers total)
	if len(result.Explanation.Alternatives) == 0 {
		t.Error("expected at least one alternative tier")
	}
	// Alternatives should be capped at 3
	if len(result.Explanation.Alternatives) > 3 {
		t.Errorf("expected at most 3 alternatives, got %d", len(result.Explanation.Alternatives))
	}
}

func TestRouteQueryV2_QueryMetadata(t *testing.T) {	t.Parallel()

	query := "How do I fix this bug in the code?"
	result := RouteQueryV2(query, security.ClassificationUnclassified, nil)
	if result == nil {
		t.Fatal("expected non-nil result")
	}

	if result.QueryMeta.Complexity == "" {
		t.Error("expected non-empty Complexity in metadata")
	}
	if result.QueryMeta.QueryType == "" {
		t.Error("expected non-empty QueryType in metadata")
	}
	if result.QueryMeta.EstimatedTokens <= 0 {
		t.Errorf("expected positive EstimatedTokens, got %d", result.QueryMeta.EstimatedTokens)
	}
	if result.QueryMeta.Classification == "" {
		t.Error("expected non-empty Classification in metadata")
	}
}

func TestRouteQueryV2_EmptyQuery(t *testing.T) {	t.Parallel()

	result := RouteQueryV2("", security.ClassificationUnclassified, nil)
	if result == nil {
		t.Fatal("expected non-nil result for empty query")
	}
	// Empty query should default to local
	if result.Tier != TierLocal {
		t.Errorf("expected TierLocal for empty query, got %s", result.TierName)
	}
}

func TestRouteQueryV2_BackwardCompatibility(t *testing.T) {	t.Parallel()

	// Verify CUI behavior matches RouteQuery: CUI must always route to TierLocal
	queries := []string{
		"hello",
		"Explain the architectural trade-offs of microservices and monolith",
		"What is Go?",
		"Write a complex distributed system with error handling",
	}

	for _, query := range queries {
		v1Result := RouteQuery(query, security.ClassificationCUI, false, nil)
		v2Result := RouteQueryV2(query, security.ClassificationCUI, nil)

		if v1Result != TierLocal {
			t.Errorf("v1 should force TierLocal for CUI, got %s for query %q", v1Result.String(), query)
		}
		if v2Result.Tier != TierLocal {
			t.Errorf("v2 should force TierLocal for CUI, got %s for query %q", v2Result.TierName, query)
		}
	}

	// Also verify Secret and TopSecret
	for _, classification := range []security.ClassificationLevel{
		security.ClassificationSecret,
		security.ClassificationTopSecret,
	} {
		v1Result := RouteQuery("test", classification, false, nil)
		v2Result := RouteQueryV2("test", classification, nil)

		if v1Result != TierLocal {
			t.Errorf("v1 should force TierLocal for %s, got %s", classification.String(), v1Result.String())
		}
		if v2Result.Tier != TierLocal {
			t.Errorf("v2 should force TierLocal for %s, got %s", classification.String(), v2Result.TierName)
		}
	}
}

func TestRouteQueryV2_LatencyBudget_ExcludesSlowTiers(t *testing.T) {	t.Parallel()

	query := "hello world"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		SliderPosition:  0.5,
		LatencyBudgetMs: 600,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// Tiers with latency > 600ms should have been excluded.
	// Opus (3000ms) and Sonnet (1500ms) are too slow.
	if result.Tier == TierOpus || result.Tier == TierSonnet {
		t.Errorf("tier %s exceeds 600ms latency budget, should not have been chosen", result.TierName)
	}
}

func TestRouteQueryV2_LatencyBudget_ConstraintListed(t *testing.T) {	t.Parallel()

	query := "hello"
	result := RouteQueryV2(query, security.ClassificationUnclassified, &RouterOptionsV2{
		LatencyBudgetMs: 500,
	})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	found := false
	for _, c := range result.Explanation.Constraints {
		if c == "latency budget 500ms" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected latency budget constraint in explanation, got: %v", result.Explanation.Constraints)
	}
}

// ============================================================================
// BENCHMARK
// ============================================================================

func BenchmarkRouteQueryV2(b *testing.B) {
	opts := &RouterOptionsV2{
		SliderPosition:     0.5,
		DailyBudgetCents:   100.0,
		SpentTodayCents:    5.0,
		SessionBudgetCents: 10.0,
		SpentSessionCents:  1.0,
	}

	query := "Explain the architectural trade-offs between microservices and monolith"

	b.ResetTimer()
	start := time.Now()

	for i := 0; i < b.N; i++ {
		result := RouteQueryV2(query, security.ClassificationUnclassified, opts)
		if result == nil {
			b.Fatal("nil result")
		}
	}

	elapsed := time.Since(start)
	avgMs := float64(elapsed.Milliseconds()) / float64(b.N)

	// Target: <10ms typical, expect <1ms
	if b.N > 100 && avgMs > 10.0 {
		b.Errorf("RouteQueryV2 too slow: %.3f ms/op (target <10ms)", avgMs)
	}
}
