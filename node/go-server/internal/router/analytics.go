// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"math"
	"sync"
	"time"
)

// ============================================================================
// ANALYTICS DECISION
// ============================================================================

// AnalyticsDecision records a single routing decision for analytics.
type AnalyticsDecision struct {
	// Tier is the tier that was selected for this query.
	Tier Tier
	// Query is the first 100 characters of the query text.
	Query string
	// Classification is the query classification label.
	Classification string
	// Complexity is the assessed complexity level.
	Complexity string
	// EstimatedCostCents is the estimated cost before execution.
	EstimatedCostCents float64
	// ActualCostCents is the actual cost after execution.
	ActualCostCents float64
	// LatencyMs is the response latency in milliseconds.
	LatencyMs int64
	// Timestamp is when the decision was made.
	Timestamp time.Time
	// WasFailover indicates whether this was a failover from another tier.
	WasFailover bool
	// OriginalTier is the originally-selected tier if WasFailover is true.
	OriginalTier Tier
}

// ============================================================================
// ANALYTICS SUMMARY
// ============================================================================

// HourlyCost represents cost data for a single hour.
type HourlyCost struct {
	Hour      time.Time
	CostCents float64
	Decisions int
}

// AnalyticsSummary contains aggregated analytics for a time period.
type AnalyticsSummary struct {
	// Period is the time period this summary covers ("1h", "24h", "7d", "30d").
	Period string
	// TotalDecisions is the total number of routing decisions in this period.
	TotalDecisions int
	// TierDistribution maps tier name to the number of decisions routed there.
	TierDistribution map[string]int
	// TotalCostCents is the total actual cost in cents.
	TotalCostCents float64
	// TotalSavingsCents is the total savings vs Opus in cents.
	TotalSavingsCents float64
	// AvgLatencyMs is the average latency in milliseconds.
	AvgLatencyMs float64
	// FailoverCount is the number of decisions that were failovers.
	FailoverCount int
	// DecisionsPerHour is the rate of decisions per hour.
	DecisionsPerHour float64
	// TopTier is the tier with the most decisions.
	TopTier string
	// CostTrend contains hourly cost data (last 24 entries).
	CostTrend []HourlyCost
}

// ============================================================================
// ROUTING ANALYTICS (RING BUFFER)
// ============================================================================

// RoutingAnalytics tracks routing decisions in a fixed-size ring buffer.
// Thread-safe for concurrent access.
type RoutingAnalytics struct {
	mu       sync.RWMutex
	buffer   []AnalyticsDecision
	capacity int
	head     int  // next write position
	count    int  // number of valid entries
	full     bool // whether buffer has wrapped
}

// NewRoutingAnalytics creates a new RoutingAnalytics with the given ring buffer capacity.
func NewRoutingAnalytics(capacity int) *RoutingAnalytics {
	if capacity <= 0 {
		capacity = 1000
	}
	return &RoutingAnalytics{
		buffer:   make([]AnalyticsDecision, capacity),
		capacity: capacity,
	}
}

// RecordDecision appends a routing decision to the ring buffer.
// If the buffer is full, the oldest entry is overwritten.
// Thread-safe.
func (ra *RoutingAnalytics) RecordDecision(decision *AnalyticsDecision) {
	if decision == nil {
		return
	}

	ra.mu.Lock()
	defer ra.mu.Unlock()

	// Truncate query to 100 chars
	q := decision.Query
	if len(q) > 100 {
		q = q[:100]
	}

	entry := *decision
	entry.Query = q

	ra.buffer[ra.head] = entry
	ra.head = (ra.head + 1) % ra.capacity
	if ra.count < ra.capacity {
		ra.count++
	} else {
		ra.full = true
	}
}

// decisions returns a snapshot of all valid decisions (caller must hold at least RLock).
func (ra *RoutingAnalytics) decisions() []AnalyticsDecision {
	result := make([]AnalyticsDecision, ra.count)
	if ra.count == 0 {
		return result
	}

	if ra.count < ra.capacity {
		// Buffer hasn't wrapped yet — entries are [0, count)
		copy(result, ra.buffer[:ra.count])
	} else {
		// Buffer wrapped — oldest is at head, read head..end then 0..head
		n := copy(result, ra.buffer[ra.head:ra.capacity])
		copy(result[n:], ra.buffer[:ra.head])
	}
	return result
}

// GetSummary returns an AnalyticsSummary for the given period.
// Valid periods: "1h", "24h", "7d", "30d".
func (ra *RoutingAnalytics) GetSummary(period string) AnalyticsSummary {
	ra.mu.RLock()
	all := ra.decisions()
	ra.mu.RUnlock()

	now := time.Now()
	cutoff := parsePeriodCutoff(now, period)

	// Filter decisions by period
	var filtered []AnalyticsDecision
	for _, d := range all {
		if !d.Timestamp.Before(cutoff) {
			filtered = append(filtered, d)
		}
	}

	summary := AnalyticsSummary{
		Period:           period,
		TierDistribution: make(map[string]int),
	}

	if len(filtered) == 0 {
		return summary
	}

	var totalLatency int64
	for _, d := range filtered {
		summary.TotalDecisions++
		summary.TierDistribution[d.Tier.String()]++
		summary.TotalCostCents += d.ActualCostCents
		totalLatency += d.LatencyMs
		if d.WasFailover {
			summary.FailoverCount++
		}
	}

	summary.AvgLatencyMs = float64(totalLatency) / float64(summary.TotalDecisions)

	// Calculate savings vs Opus
	summary.TotalSavingsCents = ra.calculateTotalSavings(filtered)

	// Decisions per hour
	periodDuration := now.Sub(cutoff)
	if periodDuration > 0 {
		hours := periodDuration.Hours()
		if hours > 0 {
			summary.DecisionsPerHour = float64(summary.TotalDecisions) / hours
		}
	}

	// Top tier
	maxCount := 0
	for tier, count := range summary.TierDistribution {
		if count > maxCount {
			maxCount = count
			summary.TopTier = tier
		}
	}

	// Hourly cost trend (last 24 entries)
	summary.CostTrend = ra.buildHourlyCostTrend(filtered, now)

	return summary
}

// parsePeriodCutoff returns the cutoff time for the given period.
func parsePeriodCutoff(now time.Time, period string) time.Time {
	switch period {
	case "1h":
		return now.Add(-1 * time.Hour)
	case "24h":
		return now.Add(-24 * time.Hour)
	case "7d":
		return now.Add(-7 * 24 * time.Hour)
	case "30d":
		return now.Add(-30 * 24 * time.Hour)
	default:
		return now.Add(-24 * time.Hour)
	}
}

// calculateTotalSavings computes total savings vs Opus for the given decisions.
// Uses a heuristic: for each decision, estimate tokens from cost and compute Opus cost.
func (ra *RoutingAnalytics) calculateTotalSavings(decisions []AnalyticsDecision) float64 {
	var totalSavings float64
	for _, d := range decisions {
		totalSavings += calculateSavings(d.Tier, d.ActualCostCents)
	}
	return totalSavings
}

// calculateSavings calculates how much was saved vs using Opus for the same work.
// Uses actual cost to reverse-engineer token count and compute Opus equivalent.
func calculateSavings(tier Tier, actualCostCents float64) float64 {
	if tier == TierOpus {
		return 0 // No savings when already using Opus
	}

	// For free tiers, estimate tokens from a typical query (500 input, 1500 output)
	if tier == TierCache || tier == TierLocal {
		// Assume a typical query that would cost Opus money
		// 500 input + 1500 output tokens
		opusCost := TierOpus.CalculateCostCents(500, 1500)
		return opusCost
	}

	// For paid tiers, reverse-engineer the token ratio to estimate Opus cost
	// Use combined rate (assume 1:3 input:output ratio)
	pricing := GetTierPricing(tier)
	if pricing == nil || actualCostCents == 0 {
		return 0
	}

	// Combined cost per 1K tokens with 1:3 ratio: (input + 3*output) / 4 per 1K
	tierCombinedPer1K := (pricing.Input + 3*pricing.Output) / 4
	opusPricing := GetTierPricing(TierOpus)
	opusCombinedPer1K := (opusPricing.Input + 3*opusPricing.Output) / 4

	if tierCombinedPer1K == 0 {
		return 0
	}

	ratio := opusCombinedPer1K / tierCombinedPer1K
	opusCost := actualCostCents * ratio
	return opusCost - actualCostCents
}

// buildHourlyCostTrend builds hourly cost aggregation for the last 24 entries.
func (ra *RoutingAnalytics) buildHourlyCostTrend(decisions []AnalyticsDecision, now time.Time) []HourlyCost {
	if len(decisions) == 0 {
		return nil
	}

	// Build a map of truncated hour -> aggregated cost
	hourMap := make(map[time.Time]*HourlyCost)
	for _, d := range decisions {
		h := d.Timestamp.Truncate(time.Hour)
		if entry, ok := hourMap[h]; ok {
			entry.CostCents += d.ActualCostCents
			entry.Decisions++
		} else {
			hourMap[h] = &HourlyCost{
				Hour:      h,
				CostCents: d.ActualCostCents,
				Decisions: 1,
			}
		}
	}

	// Collect and sort by hour (most recent last), cap at 24
	var hours []time.Time
	for h := range hourMap {
		hours = append(hours, h)
	}

	// Simple insertion sort (small N)
	for i := 1; i < len(hours); i++ {
		for j := i; j > 0 && hours[j].Before(hours[j-1]); j-- {
			hours[j], hours[j-1] = hours[j-1], hours[j]
		}
	}

	// Take last 24
	start := 0
	if len(hours) > 24 {
		start = len(hours) - 24
	}

	result := make([]HourlyCost, 0, int(math.Min(float64(len(hours)), 24)))
	for i := start; i < len(hours); i++ {
		result = append(result, *hourMap[hours[i]])
	}
	return result
}

// Count returns the total number of recorded decisions in the ring buffer.
func (ra *RoutingAnalytics) Count() int {
	ra.mu.RLock()
	defer ra.mu.RUnlock()
	return ra.count
}
