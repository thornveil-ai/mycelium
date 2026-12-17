// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// RateTracker tracks events per second using a sliding window.
type RateTracker struct {
	mu      sync.Mutex
	window  time.Duration // typically 60 seconds
	buckets []rateBucket  // per-second buckets
	current int           // current bucket index
}

type rateBucket struct {
	count     int64
	timestamp time.Time
}

// NewRateTracker creates a rate tracker with the given window duration.
func NewRateTracker(window time.Duration) *RateTracker {
	seconds := int(window.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	buckets := make([]rateBucket, seconds)
	return &RateTracker{
		window:  window,
		buckets: buckets,
	}
}

// Record records one event.
func (rt *RateTracker) Record() {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	now := time.Now()
	rt.advanceTo(now)
	rt.buckets[rt.current].count++
}

// Rate returns the events-per-second rate over the window.
func (rt *RateTracker) Rate() float64 {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	now := time.Now()
	rt.advanceTo(now)

	var total int64
	cutoff := now.Add(-rt.window)
	for _, b := range rt.buckets {
		if !b.timestamp.IsZero() && !b.timestamp.Before(cutoff) {
			total += b.count
		}
	}

	return float64(total) / rt.window.Seconds()
}

// advanceTo advances the current bucket pointer to cover the given time.
// Caller must hold rt.mu.
func (rt *RateTracker) advanceTo(now time.Time) {
	cur := rt.buckets[rt.current]
	if cur.timestamp.IsZero() {
		// First use: initialize current bucket.
		rt.buckets[rt.current] = rateBucket{count: 0, timestamp: now.Truncate(time.Second)}
		return
	}

	curSec := cur.timestamp.Truncate(time.Second)
	nowSec := now.Truncate(time.Second)
	if nowSec.Equal(curSec) {
		return // still in the same second
	}

	// Advance through each second between curSec and nowSec.
	steps := int(nowSec.Sub(curSec).Seconds())
	if steps > len(rt.buckets) {
		steps = len(rt.buckets)
	}
	for i := 0; i < steps; i++ {
		rt.current = (rt.current + 1) % len(rt.buckets)
		rt.buckets[rt.current] = rateBucket{count: 0, timestamp: curSec.Add(time.Duration(i+1) * time.Second)}
	}
}

// LatencyTracker tracks P50/P95/P99 latencies using a sorted insertion approach.
// Uses a fixed-size circular buffer for memory efficiency.
type LatencyTracker struct {
	mu       sync.Mutex
	samples  []time.Duration
	capacity int
	count    int
	head     int
}

// NewLatencyTracker creates a new LatencyTracker with the given capacity.
func NewLatencyTracker(capacity int) *LatencyTracker {
	if capacity < 1 {
		capacity = 1
	}
	return &LatencyTracker{
		samples:  make([]time.Duration, 0, capacity),
		capacity: capacity,
	}
}

// Record records a latency sample.
func (lt *LatencyTracker) Record(d time.Duration) {
	lt.mu.Lock()
	defer lt.mu.Unlock()

	if len(lt.samples) < lt.capacity {
		lt.samples = append(lt.samples, d)
	} else {
		lt.samples[lt.head] = d
	}
	lt.head = (lt.head + 1) % lt.capacity
	lt.count++
}

// Percentile returns the value at the given percentile (0-100).
func (lt *LatencyTracker) Percentile(p float64) time.Duration {
	lt.mu.Lock()
	defer lt.mu.Unlock()

	n := len(lt.samples)
	if n == 0 {
		return 0
	}

	// Make a sorted copy.
	sorted := make([]time.Duration, n)
	copy(sorted, lt.samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	// Calculate the index for the percentile.
	idx := int(p / 100.0 * float64(n-1))
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// ExtendedMetrics wraps StreamMetrics with rate and latency tracking.
type ExtendedMetrics struct {
	*StreamMetrics
	TokenRate         *RateTracker
	ErrorRate         *RateTracker
	FirstTokenLatency *LatencyTracker
	StreamDuration    *LatencyTracker
}

// NewExtendedMetrics creates a new ExtendedMetrics with sensible defaults.
func NewExtendedMetrics() *ExtendedMetrics {
	return &ExtendedMetrics{
		StreamMetrics:     NewStreamMetrics(),
		TokenRate:         NewRateTracker(60 * time.Second),
		ErrorRate:         NewRateTracker(60 * time.Second),
		FirstTokenLatency: NewLatencyTracker(1000),
		StreamDuration:    NewLatencyTracker(1000),
	}
}

// ExtendedSnapshot includes rate and percentile data.
type ExtendedSnapshot struct {
	MetricsSnapshot
	TokensPerSecond   float64 `json:"tokens_per_second"`
	ErrorsPerSecond   float64 `json:"errors_per_second"`
	FirstTokenP50     string  `json:"first_token_p50"`
	FirstTokenP95     string  `json:"first_token_p95"`
	FirstTokenP99     string  `json:"first_token_p99"`
	StreamDurationP50 string  `json:"stream_duration_p50"`
	StreamDurationP95 string  `json:"stream_duration_p95"`
	StreamDurationP99 string  `json:"stream_duration_p99"`
}

// ExtendedSnapshot returns a point-in-time snapshot with rate and latency data.
func (em *ExtendedMetrics) ExtendedSnapshot() ExtendedSnapshot {
	return ExtendedSnapshot{
		MetricsSnapshot:   em.StreamMetrics.Snapshot(),
		TokensPerSecond:   em.TokenRate.Rate(),
		ErrorsPerSecond:   em.ErrorRate.Rate(),
		FirstTokenP50:     formatDuration(em.FirstTokenLatency.Percentile(50)),
		FirstTokenP95:     formatDuration(em.FirstTokenLatency.Percentile(95)),
		FirstTokenP99:     formatDuration(em.FirstTokenLatency.Percentile(99)),
		StreamDurationP50: formatDuration(em.StreamDuration.Percentile(50)),
		StreamDurationP95: formatDuration(em.StreamDuration.Percentile(95)),
		StreamDurationP99: formatDuration(em.StreamDuration.Percentile(99)),
	}
}

// formatDuration formats a time.Duration as a human-readable string.
func formatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	if d < time.Millisecond {
		return fmt.Sprintf("%dus", d.Microseconds())
	}
	if d < time.Second {
		return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000.0)
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

// FormatPrometheus returns the metrics in Prometheus exposition format.
func (es ExtendedSnapshot) FormatPrometheus() string {
	return fmt.Sprintf(`# HELP rigrun_active_streams Number of currently active streams
# TYPE rigrun_active_streams gauge
rigrun_active_streams %d
# HELP rigrun_total_streams_total Total streams created
# TYPE rigrun_total_streams_total counter
rigrun_total_streams_total %d
# HELP rigrun_total_tokens_total Total tokens delivered
# TYPE rigrun_total_tokens_total counter
rigrun_total_tokens_total %d
# HELP rigrun_total_errors_total Total stream errors
# TYPE rigrun_total_errors_total counter
rigrun_total_errors_total %d
# HELP rigrun_total_reconnects_total Total reconnection attempts
# TYPE rigrun_total_reconnects_total counter
rigrun_total_reconnects_total %d
# HELP rigrun_total_cancels_total Total stream cancellations
# TYPE rigrun_total_cancels_total counter
rigrun_total_cancels_total %d
# HELP rigrun_total_bytes_total Total bytes written
# TYPE rigrun_total_bytes_total counter
rigrun_total_bytes_total %d
# HELP rigrun_tokens_per_second Current token throughput
# TYPE rigrun_tokens_per_second gauge
rigrun_tokens_per_second %.6f
# HELP rigrun_errors_per_second Current error rate
# TYPE rigrun_errors_per_second gauge
rigrun_errors_per_second %.6f
`,
		es.ActiveStreams,
		es.TotalStreams,
		es.TotalTokens,
		es.TotalErrors,
		es.TotalReconnects,
		es.TotalCancels,
		es.TotalBytes,
		es.TokensPerSecond,
		es.ErrorsPerSecond,
	)
}

// FormatBasicPrometheus returns basic metrics (without rates) in Prometheus exposition format.
func FormatBasicPrometheus(ms MetricsSnapshot) string {
	return fmt.Sprintf(`# HELP rigrun_active_streams Number of currently active streams
# TYPE rigrun_active_streams gauge
rigrun_active_streams %d
# HELP rigrun_total_streams_total Total streams created
# TYPE rigrun_total_streams_total counter
rigrun_total_streams_total %d
# HELP rigrun_total_tokens_total Total tokens delivered
# TYPE rigrun_total_tokens_total counter
rigrun_total_tokens_total %d
# HELP rigrun_total_errors_total Total stream errors
# TYPE rigrun_total_errors_total counter
rigrun_total_errors_total %d
# HELP rigrun_total_reconnects_total Total reconnection attempts
# TYPE rigrun_total_reconnects_total counter
rigrun_total_reconnects_total %d
# HELP rigrun_total_cancels_total Total stream cancellations
# TYPE rigrun_total_cancels_total counter
rigrun_total_cancels_total %d
# HELP rigrun_total_bytes_total Total bytes written
# TYPE rigrun_total_bytes_total counter
rigrun_total_bytes_total %d
`,
		ms.ActiveStreams,
		ms.TotalStreams,
		ms.TotalTokens,
		ms.TotalErrors,
		ms.TotalReconnects,
		ms.TotalCancels,
		ms.TotalBytes,
	)
}
