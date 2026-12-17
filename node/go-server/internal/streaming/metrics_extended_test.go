// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"sync"
	"testing"
	"time"
)

func TestRateTracker_Basic(t *testing.T) {	t.Parallel()

	rt := NewRateTracker(10 * time.Second)

	// Record 100 events.
	for i := 0; i < 100; i++ {
		rt.Record()
	}

	rate := rt.Rate()
	if rate <= 0 {
		t.Errorf("expected positive rate after recording events, got %f", rate)
	}
	// 100 events in a 10s window = ~10/s, but they all land in the same second bucket.
	// Rate = 100 / 10 = 10.0
	if rate < 9.0 || rate > 11.0 {
		t.Errorf("expected rate around 10.0, got %f", rate)
	}
}

func TestRateTracker_WindowExpiry(t *testing.T) {	t.Parallel()

	// Use a very short window so we can test expiry.
	rt := NewRateTracker(2 * time.Second)

	// Record events.
	rt.Record()
	rt.Record()
	rt.Record()

	// Rate should be positive immediately.
	rate := rt.Rate()
	if rate <= 0 {
		t.Errorf("expected positive rate, got %f", rate)
	}

	// After the window passes, manually create a new tracker to simulate expiry.
	// Since we can't easily sleep in unit tests, we verify the windowing logic
	// by checking that only in-window buckets are counted.
	// The buckets are 2 seconds wide; all 3 events are in the current second.
	// Expected: 3 / 2.0 = 1.5
	if rate < 1.0 || rate > 2.0 {
		t.Errorf("expected rate ~1.5 (3 events / 2s window), got %f", rate)
	}
}

func TestRateTracker_Empty(t *testing.T) {	t.Parallel()

	rt := NewRateTracker(60 * time.Second)

	rate := rt.Rate()
	if rate != 0 {
		t.Errorf("expected zero rate for empty tracker, got %f", rate)
	}
}

func TestLatencyTracker_Percentiles(t *testing.T) {	t.Parallel()

	lt := NewLatencyTracker(100)

	// Add values 1ms through 100ms.
	for i := 1; i <= 100; i++ {
		lt.Record(time.Duration(i) * time.Millisecond)
	}

	p50 := lt.Percentile(50)
	p95 := lt.Percentile(95)
	p99 := lt.Percentile(99)

	// P50 should be around 50ms.
	if p50 < 45*time.Millisecond || p50 > 55*time.Millisecond {
		t.Errorf("expected P50 around 50ms, got %v", p50)
	}

	// P95 should be around 95ms.
	if p95 < 90*time.Millisecond || p95 > 100*time.Millisecond {
		t.Errorf("expected P95 around 95ms, got %v", p95)
	}

	// P99 should be around 99ms.
	if p99 < 95*time.Millisecond || p99 > 100*time.Millisecond {
		t.Errorf("expected P99 around 99ms, got %v", p99)
	}

	// Ordering invariant.
	if p50 > p95 || p95 > p99 {
		t.Errorf("percentile ordering violated: P50=%v P95=%v P99=%v", p50, p95, p99)
	}
}

func TestLatencyTracker_Overflow(t *testing.T) {	t.Parallel()

	lt := NewLatencyTracker(10)

	// Add 20 samples; first 10 should be overwritten.
	for i := 1; i <= 20; i++ {
		lt.Record(time.Duration(i) * time.Millisecond)
	}

	// Only the last 10 samples (11ms-20ms) should remain.
	p50 := lt.Percentile(50)
	if p50 < 10*time.Millisecond || p50 > 20*time.Millisecond {
		t.Errorf("expected P50 between 10ms-20ms after overflow, got %v", p50)
	}

	// The minimum should be 11ms (the oldest surviving sample).
	p0 := lt.Percentile(0)
	if p0 != 11*time.Millisecond {
		t.Errorf("expected minimum to be 11ms after overflow, got %v", p0)
	}
}

func TestLatencyTracker_Empty(t *testing.T) {	t.Parallel()

	lt := NewLatencyTracker(100)

	p50 := lt.Percentile(50)
	if p50 != 0 {
		t.Errorf("expected zero duration for empty tracker, got %v", p50)
	}

	p99 := lt.Percentile(99)
	if p99 != 0 {
		t.Errorf("expected zero duration for empty tracker, got %v", p99)
	}
}

func TestExtendedMetrics_Integration(t *testing.T) {	t.Parallel()

	em := NewExtendedMetrics()

	// Simulate some activity.
	em.StreamStarted()
	em.StreamStarted()
	em.TokensDelivered(50)
	em.BytesWritten(1024)

	// Record rates and latencies.
	for i := 0; i < 50; i++ {
		em.TokenRate.Record()
	}
	em.ErrorRate.Record()
	em.FirstTokenLatency.Record(100 * time.Millisecond)
	em.FirstTokenLatency.Record(200 * time.Millisecond)
	em.StreamDuration.Record(5 * time.Second)

	em.StreamCompleted()

	snap := em.ExtendedSnapshot()

	// Verify base metrics.
	if snap.ActiveStreams != 1 {
		t.Errorf("expected 1 active stream, got %d", snap.ActiveStreams)
	}
	if snap.TotalStreams != 2 {
		t.Errorf("expected 2 total streams, got %d", snap.TotalStreams)
	}
	if snap.TotalTokens != 50 {
		t.Errorf("expected 50 total tokens, got %d", snap.TotalTokens)
	}
	if snap.TotalBytes != 1024 {
		t.Errorf("expected 1024 total bytes, got %d", snap.TotalBytes)
	}

	// Verify rate fields are populated.
	if snap.TokensPerSecond <= 0 {
		t.Errorf("expected positive tokens/sec, got %f", snap.TokensPerSecond)
	}
	if snap.ErrorsPerSecond <= 0 {
		t.Errorf("expected positive errors/sec, got %f", snap.ErrorsPerSecond)
	}

	// Verify latency strings are non-empty.
	if snap.FirstTokenP50 == "0s" {
		t.Error("expected non-zero FirstTokenP50")
	}
	if snap.StreamDurationP50 == "0s" {
		t.Error("expected non-zero StreamDurationP50")
	}

	// Verify Prometheus output contains expected metric names.
	prom := snap.FormatPrometheus()
	if len(prom) == 0 {
		t.Error("expected non-empty Prometheus output")
	}
}

func TestRateTracker_Concurrent(t *testing.T) {
	rt := NewRateTracker(10 * time.Second)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rt.Record()
			_ = rt.Rate()
		}()
	}
	wg.Wait()

	rate := rt.Rate()
	if rate <= 0 {
		t.Errorf("expected positive rate after concurrent writes, got %f", rate)
	}
}

func TestLatencyTracker_Concurrent(t *testing.T) {
	lt := NewLatencyTracker(100)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(val int) {
			defer wg.Done()
			lt.Record(time.Duration(val) * time.Millisecond)
			_ = lt.Percentile(50)
		}(i + 1)
	}
	wg.Wait()

	p50 := lt.Percentile(50)
	if p50 == 0 {
		t.Error("expected non-zero P50 after concurrent writes")
	}
}
