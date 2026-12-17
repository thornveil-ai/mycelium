// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"sync/atomic"
	"time"
)

// StreamMetrics tracks streaming performance metrics using atomic operations.
type StreamMetrics struct {
	ActiveStreams    atomic.Int64
	TotalStreams     atomic.Int64
	TotalTokens     atomic.Int64
	TotalErrors     atomic.Int64
	TotalReconnects atomic.Int64
	TotalCancels    atomic.Int64
	TotalBytes      atomic.Int64
}

// MetricsSnapshot is a point-in-time copy of streaming metrics for serialization.
type MetricsSnapshot struct {
	ActiveStreams    int64     `json:"active_streams"`
	TotalStreams     int64     `json:"total_streams"`
	TotalTokens     int64     `json:"total_tokens"`
	TotalErrors     int64     `json:"total_errors"`
	TotalReconnects int64     `json:"total_reconnects"`
	TotalCancels    int64     `json:"total_cancels"`
	TotalBytes      int64     `json:"total_bytes"`
	Timestamp       time.Time `json:"timestamp"`
}

// NewStreamMetrics creates a new zero-valued StreamMetrics.
func NewStreamMetrics() *StreamMetrics {
	return &StreamMetrics{}
}

// StreamStarted records a new stream opening.
func (m *StreamMetrics) StreamStarted() {
	m.ActiveStreams.Add(1)
	m.TotalStreams.Add(1)
}

// StreamCompleted records a stream completing normally.
func (m *StreamMetrics) StreamCompleted() {
	m.ActiveStreams.Add(-1)
}

// StreamError records a stream error.
func (m *StreamMetrics) StreamError() {
	m.TotalErrors.Add(1)
	m.ActiveStreams.Add(-1)
}

// StreamCancelled records a stream cancellation.
func (m *StreamMetrics) StreamCancelled() {
	m.TotalCancels.Add(1)
	m.ActiveStreams.Add(-1)
}

// TokensDelivered records tokens sent to a client.
func (m *StreamMetrics) TokensDelivered(count int64) {
	m.TotalTokens.Add(count)
}

// BytesWritten records bytes written to a client.
func (m *StreamMetrics) BytesWritten(count int64) {
	m.TotalBytes.Add(count)
}

// ReconnectAttempt records a client reconnection attempt.
func (m *StreamMetrics) ReconnectAttempt() {
	m.TotalReconnects.Add(1)
}

// Snapshot returns a point-in-time copy of all metrics.
func (m *StreamMetrics) Snapshot() MetricsSnapshot {
	return MetricsSnapshot{
		ActiveStreams:    m.ActiveStreams.Load(),
		TotalStreams:     m.TotalStreams.Load(),
		TotalTokens:     m.TotalTokens.Load(),
		TotalErrors:     m.TotalErrors.Load(),
		TotalReconnects: m.TotalReconnects.Load(),
		TotalCancels:    m.TotalCancels.Load(),
		TotalBytes:      m.TotalBytes.Load(),
		Timestamp:       time.Now(),
	}
}
