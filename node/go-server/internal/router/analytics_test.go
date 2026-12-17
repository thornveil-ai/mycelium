// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func makeDecision(tier Tier, costCents float64, latencyMs int64, ts time.Time) *AnalyticsDecision {
	return &AnalyticsDecision{
		Tier:               tier,
		Query:              "test query",
		Classification:     "general",
		Complexity:         "simple",
		EstimatedCostCents: costCents,
		ActualCostCents:    costCents,
		LatencyMs:          latencyMs,
		Timestamp:          ts,
	}
}

func TestAnalytics_RecordAndRetrieve(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))
	ra.RecordDecision(makeDecision(TierHaiku, 0.05, 800, now))

	if ra.Count() != 2 {
		t.Fatalf("expected 2 decisions, got %d", ra.Count())
	}

	summary := ra.GetSummary("1h")
	if summary.TotalDecisions != 2 {
		t.Fatalf("expected 2 total decisions in summary, got %d", summary.TotalDecisions)
	}
}

func TestAnalytics_RingBufferOverflow(t *testing.T) {	t.Parallel()

	capacity := 5
	ra := NewRoutingAnalytics(capacity)

	now := time.Now()
	// Write 8 decisions into a buffer of capacity 5
	for i := 0; i < 8; i++ {
		ra.RecordDecision(makeDecision(TierSonnet, float64(i), 100, now))
	}

	if ra.Count() != capacity {
		t.Fatalf("expected count capped at %d, got %d", capacity, ra.Count())
	}

	// Verify oldest entries were evicted: costs 0,1,2 should be gone
	ra.mu.RLock()
	decisions := ra.decisions()
	ra.mu.RUnlock()

	// Oldest remaining should be cost=3.0
	if decisions[0].ActualCostCents != 3.0 {
		t.Fatalf("expected oldest remaining cost=3.0, got %.1f", decisions[0].ActualCostCents)
	}
	// Newest should be cost=7.0
	if decisions[len(decisions)-1].ActualCostCents != 7.0 {
		t.Fatalf("expected newest cost=7.0, got %.1f", decisions[len(decisions)-1].ActualCostCents)
	}
}

func TestAnalytics_GetSummary_24h(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	// 2 decisions within 24h
	ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now.Add(-1*time.Hour)))
	ra.RecordDecision(makeDecision(TierHaiku, 0.05, 800, now.Add(-2*time.Hour)))
	// 1 decision outside 24h (should be excluded)
	ra.RecordDecision(makeDecision(TierOpus, 1.0, 3000, now.Add(-25*time.Hour)))

	summary := ra.GetSummary("24h")
	if summary.TotalDecisions != 2 {
		t.Fatalf("expected 2 decisions within 24h, got %d", summary.TotalDecisions)
	}
	if summary.Period != "24h" {
		t.Fatalf("expected period '24h', got '%s'", summary.Period)
	}
}

func TestAnalytics_TierDistribution(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	// 3 Sonnet, 2 Haiku, 1 Opus
	for i := 0; i < 3; i++ {
		ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))
	}
	for i := 0; i < 2; i++ {
		ra.RecordDecision(makeDecision(TierHaiku, 0.05, 800, now))
	}
	ra.RecordDecision(makeDecision(TierOpus, 1.0, 3000, now))

	summary := ra.GetSummary("1h")

	if summary.TierDistribution["Sonnet"] != 3 {
		t.Fatalf("expected 3 Sonnet, got %d", summary.TierDistribution["Sonnet"])
	}
	if summary.TierDistribution["Haiku"] != 2 {
		t.Fatalf("expected 2 Haiku, got %d", summary.TierDistribution["Haiku"])
	}
	if summary.TierDistribution["Opus"] != 1 {
		t.Fatalf("expected 1 Opus, got %d", summary.TierDistribution["Opus"])
	}
	if summary.TopTier != "Sonnet" {
		t.Fatalf("expected top tier 'Sonnet', got '%s'", summary.TopTier)
	}
}

func TestAnalytics_CostAccumulation(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(200)

	now := time.Now()
	// 100 Sonnet decisions at 0.27 cents each = 27.0 cents total
	for i := 0; i < 100; i++ {
		ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))
	}

	summary := ra.GetSummary("1h")

	// Allow small floating point tolerance
	expected := 27.0
	if diff := summary.TotalCostCents - expected; diff < -0.01 || diff > 0.01 {
		t.Fatalf("expected total cost ~%.2f cents, got %.4f", expected, summary.TotalCostCents)
	}
}

func TestAnalytics_SavingsCalculation(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	// Local tier decision — should show max savings vs Opus
	ra.RecordDecision(makeDecision(TierLocal, 0.0, 500, now))

	summary := ra.GetSummary("1h")

	if summary.TotalSavingsCents <= 0 {
		t.Fatalf("expected positive savings for Local vs Opus, got %.4f", summary.TotalSavingsCents)
	}
}

func TestAnalytics_FailoverCount(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	// Normal decision
	ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))

	// Failover decision
	failover := makeDecision(TierOpus, 1.0, 3000, now)
	failover.WasFailover = true
	failover.OriginalTier = TierSonnet
	ra.RecordDecision(failover)

	// Another normal decision
	ra.RecordDecision(makeDecision(TierHaiku, 0.05, 800, now))

	summary := ra.GetSummary("1h")
	if summary.FailoverCount != 1 {
		t.Fatalf("expected 1 failover, got %d", summary.FailoverCount)
	}
}

func TestAnalytics_ConcurrentAccess(t *testing.T) {
	ra := NewRoutingAnalytics(1000)
	now := time.Now()

	var wg sync.WaitGroup
	// 10 goroutines writing 100 decisions each
	for g := 0; g < 10; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))
			}
		}()
	}

	// Concurrent reads
	for g := 0; g < 5; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_ = ra.GetSummary("1h")
				_ = ra.Count()
			}
		}()
	}

	wg.Wait()

	if ra.Count() != 1000 {
		t.Fatalf("expected 1000 decisions after concurrent writes, got %d", ra.Count())
	}
}

func TestAnalytics_EmptySummary(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	summary := ra.GetSummary("24h")
	if summary.TotalDecisions != 0 {
		t.Fatalf("expected 0 decisions in empty summary, got %d", summary.TotalDecisions)
	}
	if summary.TotalCostCents != 0 {
		t.Fatalf("expected 0 cost in empty summary, got %.4f", summary.TotalCostCents)
	}
	if summary.AvgLatencyMs != 0 {
		t.Fatalf("expected 0 avg latency in empty summary, got %.4f", summary.AvgLatencyMs)
	}
	if summary.TopTier != "" {
		t.Fatalf("expected empty top tier in empty summary, got '%s'", summary.TopTier)
	}
	if len(summary.CostTrend) != 0 {
		t.Fatalf("expected empty cost trend, got %d entries", len(summary.CostTrend))
	}
}

func TestAnalytics_HourlyCostTrend(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(100)

	now := time.Now()
	// Decisions in 3 different hours
	ra.RecordDecision(makeDecision(TierSonnet, 0.27, 1500, now))
	ra.RecordDecision(makeDecision(TierSonnet, 0.30, 1500, now))
	ra.RecordDecision(makeDecision(TierHaiku, 0.05, 800, now.Add(-1*time.Hour)))
	ra.RecordDecision(makeDecision(TierOpus, 1.0, 3000, now.Add(-2*time.Hour)))

	summary := ra.GetSummary("24h")

	if len(summary.CostTrend) != 3 {
		t.Fatalf("expected 3 hourly entries, got %d", len(summary.CostTrend))
	}

	// Verify sorted ascending by hour
	for i := 1; i < len(summary.CostTrend); i++ {
		if summary.CostTrend[i].Hour.Before(summary.CostTrend[i-1].Hour) {
			t.Fatal("cost trend hours are not sorted ascending")
		}
	}

	// Most recent hour should have 2 decisions
	last := summary.CostTrend[len(summary.CostTrend)-1]
	if last.Decisions != 2 {
		t.Fatalf("expected 2 decisions in most recent hour, got %d", last.Decisions)
	}
}

func TestAnalytics_QueryTruncation(t *testing.T) {	t.Parallel()

	ra := NewRoutingAnalytics(10)

	longQuery := strings.Repeat("a", 200)
	now := time.Now()
	ra.RecordDecision(&AnalyticsDecision{
		Tier:      TierSonnet,
		Query:     longQuery,
		Timestamp: now,
	})

	ra.mu.RLock()
	decisions := ra.decisions()
	ra.mu.RUnlock()

	if len(decisions[0].Query) != 100 {
		t.Fatalf("expected query truncated to 100 chars, got %d", len(decisions[0].Query))
	}
}
