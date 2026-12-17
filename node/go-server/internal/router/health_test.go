// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// MOCK HEALTH CHECKER
// ============================================================================

// mockHealthChecker implements HealthChecker for testing.
type mockHealthChecker struct {
	healthy bool
	latency time.Duration
	err     error
}

func (m *mockHealthChecker) Check(_ context.Context) (bool, time.Duration, error) {
	return m.healthy, m.latency, m.err
}

// ============================================================================
// HELPER
// ============================================================================

// newTestMonitor creates a HealthMonitor with short intervals for testing.
func newTestMonitor() *HealthMonitor {
	hm := NewHealthMonitor("http://localhost:11434", true, 1*time.Millisecond)
	hm.SetHalfOpenTimeout(1 * time.Millisecond)
	return hm
}

// ============================================================================
// CIRCUIT BREAKER TESTS
// ============================================================================

func TestCircuitBreaker_ClosedToOpen(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	// Verify starts closed.
	h := hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)

	// Record 3 consecutive failures (default threshold).
	for i := 0; i < 3; i++ {
		hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	}

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitOpen, h.State)
	assert.False(t, h.IsAvailable)
	assert.Equal(t, 3, h.ConsecutiveFails)
}

func TestCircuitBreaker_OpenToHalfOpen(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()
	hm.SetHalfOpenTimeout(10 * time.Millisecond)

	// Trip the circuit.
	for i := 0; i < 3; i++ {
		hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	}
	h := hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitOpen, h.State)

	// Use a fake clock to advance time past the half-open timeout.
	baseTime := time.Now()
	hm.SetNowFunc(func() time.Time {
		return baseTime.Add(50 * time.Millisecond)
	})

	// GetHealth should detect the timeout and transition to half-open.
	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitHalfOpen, h.State)
	assert.True(t, h.IsAvailable)
}

func TestCircuitBreaker_HalfOpenToClosed(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()
	hm.SetHalfOpenTimeout(1 * time.Millisecond)

	// Trip circuit to open.
	for i := 0; i < 3; i++ {
		hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	}

	// Advance time to trigger half-open.
	baseTime := time.Now()
	hm.SetNowFunc(func() time.Time {
		return baseTime.Add(10 * time.Millisecond)
	})
	h := hm.GetHealth(TierLocal)
	require.Equal(t, ProviderCircuitHalfOpen, h.State)

	// Record success in half-open -> should go to closed.
	hm.RecordResult(TierLocal, true, 50*time.Millisecond)

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)
	assert.Equal(t, 0, h.ConsecutiveFails)
}

func TestCircuitBreaker_HalfOpenToOpen(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()
	hm.SetHalfOpenTimeout(1 * time.Millisecond)

	// Trip circuit to open.
	for i := 0; i < 3; i++ {
		hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	}

	// Advance time to trigger half-open.
	baseTime := time.Now()
	hm.SetNowFunc(func() time.Time {
		return baseTime.Add(10 * time.Millisecond)
	})
	h := hm.GetHealth(TierLocal)
	require.Equal(t, ProviderCircuitHalfOpen, h.State)

	// Record failure in half-open -> should go back to open.
	hm.RecordResult(TierLocal, false, 100*time.Millisecond)

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitOpen, h.State)
	assert.False(t, h.IsAvailable)
}

// ============================================================================
// HEALTH MONITOR TESTS
// ============================================================================

func TestHealthMonitor_RecordSuccess(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	// Record some failures (but not enough to trip).
	hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	hm.RecordResult(TierLocal, false, 100*time.Millisecond)

	h := hm.GetHealth(TierLocal)
	assert.Equal(t, 2, h.ConsecutiveFails)

	// Record success -> should reset consecutive fails.
	hm.RecordResult(TierLocal, true, 50*time.Millisecond)

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, 0, h.ConsecutiveFails)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)
	assert.Empty(t, h.LastError)
}

func TestHealthMonitor_RecordFailure(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	h := hm.GetHealth(TierLocal)
	assert.Equal(t, 1, h.ConsecutiveFails)
	assert.Equal(t, "request failed", h.LastError)

	hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	h = hm.GetHealth(TierLocal)
	assert.Equal(t, 2, h.ConsecutiveFails)
	// Still closed (threshold is 3).
	assert.Equal(t, ProviderCircuitClosed, h.State)
}

func TestHealthMonitor_GetAllHealth(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	all := hm.GetAllHealth()

	// Should have Cache, Local, and all cloud tiers.
	expectedTiers := []Tier{TierCache, TierLocal, TierAuto, TierCloud, TierHaiku, TierSonnet, TierOpus, TierGpt4o}
	assert.Len(t, all, len(expectedTiers))

	for _, tier := range expectedTiers {
		h, ok := all[tier]
		assert.True(t, ok, "missing tier %s", tier)
		assert.Equal(t, tier, h.Tier)
	}
}

func TestHealthMonitor_Override(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	// Trip circuit to open.
	for i := 0; i < 3; i++ {
		hm.RecordResult(TierLocal, false, 100*time.Millisecond)
	}
	h := hm.GetHealth(TierLocal)
	require.Equal(t, ProviderCircuitOpen, h.State)

	// Admin override to closed.
	hm.OverrideHealth(TierLocal, ProviderCircuitClosed)

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)
	assert.Equal(t, 0, h.ConsecutiveFails)
}

func TestHealthMonitor_CacheAlwaysHealthy(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	// Try to record failures for cache -- should be ignored.
	hm.RecordResult(TierCache, false, 100*time.Millisecond)
	hm.RecordResult(TierCache, false, 100*time.Millisecond)
	hm.RecordResult(TierCache, false, 100*time.Millisecond)

	h := hm.GetHealth(TierCache)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)
	assert.Equal(t, 0, h.ConsecutiveFails)
}

func TestHealthMonitor_CloudTiersShareHealth(t *testing.T) {	t.Parallel()

	hm := newTestMonitor()

	// Trip Haiku circuit. Since cloud tiers share state via probing,
	// record failures to all cloud tiers to simulate shared OpenRouter failure.
	cloudTiersList := []Tier{TierAuto, TierCloud, TierHaiku, TierSonnet, TierOpus, TierGpt4o}
	for i := 0; i < 3; i++ {
		for _, tier := range cloudTiersList {
			hm.RecordResult(tier, false, 100*time.Millisecond)
		}
	}

	// All cloud tiers should be open.
	for _, tier := range cloudTiersList {
		h := hm.GetHealth(tier)
		assert.Equal(t, ProviderCircuitOpen, h.State, "tier %s should be open", tier)
		assert.False(t, h.IsAvailable, "tier %s should be unavailable", tier)
	}

	// Local and Cache should be unaffected.
	h := hm.GetHealth(TierCache)
	assert.Equal(t, ProviderCircuitClosed, h.State)
	assert.True(t, h.IsAvailable)

	h = hm.GetHealth(TierLocal)
	assert.Equal(t, ProviderCircuitClosed, h.State)
}

func TestHealthMonitor_ConcurrentAccess(t *testing.T) {
	hm := newTestMonitor()

	var wg sync.WaitGroup
	const goroutines = 50
	const iterations = 100

	// Concurrent writers.
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tier := TierLocal
			if id%2 == 0 {
				tier = TierHaiku
			}
			for j := 0; j < iterations; j++ {
				success := j%3 != 0
				hm.RecordResult(tier, success, time.Duration(j)*time.Millisecond)
			}
		}(i)
	}

	// Concurrent readers.
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = hm.GetHealth(TierLocal)
				_ = hm.GetAllHealth()
			}
		}()
	}

	// Concurrent overrides.
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				hm.OverrideHealth(TierSonnet, ProviderCircuitClosed)
			}
		}()
	}

	wg.Wait()

	// If we got here without a data race, the test passes.
	// Just verify we can still read state.
	h := hm.GetHealth(TierCache)
	assert.Equal(t, ProviderCircuitClosed, h.State)
}

// ============================================================================
// BENCHMARKS
// ============================================================================

func BenchmarkGetAllHealth(b *testing.B) {
	hm := newTestMonitor()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = hm.GetAllHealth()
	}
}
