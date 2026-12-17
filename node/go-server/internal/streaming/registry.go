// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// StreamEntry represents a tracked active stream.
type StreamEntry struct {
	ID         string
	UserID     string
	State      StreamState
	Writer     *SSEWriter
	Buffer     *EventBuffer
	Batcher    *TokenBatcher
	Metrics    *StreamMetrics // shared metrics ref
	Cancel     context.CancelFunc
	CreatedAt  time.Time
	LastActive time.Time
	mu         sync.Mutex
}

// isActive returns true if the stream is in an active state (initializing, streaming, or paused).
func (e *StreamEntry) isActive() bool {
	return e.State == StateInitializing || e.State == StateStreaming || e.State == StatePaused
}

// StreamRegistry manages all active streaming connections.
type StreamRegistry struct {
	streams         map[string]*StreamEntry
	mu              sync.RWMutex
	metrics         *StreamMetrics
	maxPerUser      int
	maxDuration     time.Duration
	idleTimeout     time.Duration
	cleanupInterval time.Duration
	done            chan struct{}
}

// RegistryOption configures a StreamRegistry.
type RegistryOption func(*StreamRegistry)

// WithMaxPerUser sets the maximum number of concurrent streams per user.
func WithMaxPerUser(n int) RegistryOption {
	return func(r *StreamRegistry) {
		r.maxPerUser = n
	}
}

// WithMaxDuration sets the maximum lifetime for a single stream.
func WithMaxDuration(d time.Duration) RegistryOption {
	return func(r *StreamRegistry) {
		r.maxDuration = d
	}
}

// WithIdleTimeout sets the idle timeout after which streams are cancelled.
func WithIdleTimeout(d time.Duration) RegistryOption {
	return func(r *StreamRegistry) {
		r.idleTimeout = d
	}
}

// NewStreamRegistry creates a new StreamRegistry with the given metrics and options.
func NewStreamRegistry(metrics *StreamMetrics, opts ...RegistryOption) *StreamRegistry {
	r := &StreamRegistry{
		streams:         make(map[string]*StreamEntry),
		metrics:         metrics,
		maxPerUser:      DefaultMaxConcurrentStreams,
		maxDuration:     DefaultMaxStreamDuration,
		idleTimeout:     DefaultIdleTimeout,
		cleanupInterval: 30 * time.Second,
		done:            make(chan struct{}),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Register registers a new stream and enforces per-user limits.
// Returns an error if the user already has maxPerUser active streams.
func (r *StreamRegistry) Register(id, userID string, writer *SSEWriter, cancel context.CancelFunc) (*StreamEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Check per-user limit.
	count := 0
	for _, entry := range r.streams {
		if entry.UserID == userID && entry.isActive() {
			count++
		}
	}
	if count >= r.maxPerUser {
		return nil, fmt.Errorf("streaming: user %q has reached the maximum of %d concurrent streams", userID, r.maxPerUser)
	}

	now := time.Now()
	entry := &StreamEntry{
		ID:         id,
		UserID:     userID,
		State:      StateInitializing,
		Writer:     writer,
		Buffer:     NewEventBuffer(DefaultEventBufferSize),
		Metrics:    r.metrics,
		Cancel:     cancel,
		CreatedAt:  now,
		LastActive: now,
	}
	r.streams[id] = entry
	r.metrics.StreamStarted()
	return entry, nil
}

// Get returns the stream entry for the given ID, or false if not found.
func (r *StreamRegistry) Get(id string) (*StreamEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.streams[id]
	return entry, ok
}

// Cancel cancels a specific stream by ID and updates its state and metrics.
func (r *StreamRegistry) Cancel(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.streams[id]
	if !ok {
		return fmt.Errorf("streaming: stream %q not found", id)
	}

	entry.mu.Lock()
	if !entry.isActive() {
		entry.mu.Unlock()
		return nil
	}
	entry.State = StateCancelled
	entry.mu.Unlock()

	entry.Cancel()
	r.metrics.StreamCancelled()
	delete(r.streams, id)
	return nil
}

// CancelAllForUser cancels every active stream belonging to the given user
// and returns the number of streams cancelled.
func (r *StreamRegistry) CancelAllForUser(userID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	cancelled := 0
	for id, entry := range r.streams {
		if entry.UserID != userID {
			continue
		}
		entry.mu.Lock()
		if entry.isActive() {
			entry.State = StateCancelled
			entry.mu.Unlock()
			entry.Cancel()
			r.metrics.StreamCancelled()
			delete(r.streams, id)
			cancelled++
		} else {
			entry.mu.Unlock()
		}
	}
	return cancelled
}

// MarkComplete marks a stream as complete and removes it from the registry.
func (r *StreamRegistry) MarkComplete(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.streams[id]
	if !ok {
		return
	}

	entry.mu.Lock()
	entry.State = StateComplete
	entry.mu.Unlock()

	r.metrics.StreamCompleted()
	delete(r.streams, id)
}

// MarkError marks a stream as errored and removes it from the registry.
func (r *StreamRegistry) MarkError(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.streams[id]
	if !ok {
		return
	}

	entry.mu.Lock()
	entry.State = StateError
	entry.mu.Unlock()

	r.metrics.StreamError()
	delete(r.streams, id)
}

// Touch updates the LastActive timestamp for the given stream.
func (r *StreamRegistry) Touch(id string) {
	r.mu.RLock()
	entry, ok := r.streams[id]
	r.mu.RUnlock()
	if !ok {
		return
	}

	entry.mu.Lock()
	entry.LastActive = time.Now()
	entry.mu.Unlock()
}

// ActiveCount returns the number of active streams in the registry.
func (r *StreamRegistry) ActiveCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.streams)
}

// ActiveForUser returns the number of active streams for a specific user.
func (r *StreamRegistry) ActiveForUser(userID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	count := 0
	for _, entry := range r.streams {
		if entry.UserID == userID && entry.isActive() {
			count++
		}
	}
	return count
}

// StartCleanup starts a background goroutine that periodically checks for
// streams exceeding maxDuration or idleTimeout and cancels them.
func (r *StreamRegistry) StartCleanup(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(r.cleanupInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-r.done:
				return
			case <-ticker.C:
				r.cleanupExpired()
			}
		}
	}()
}

// cleanupExpired cancels streams that have exceeded maxDuration or idleTimeout.
// Collects expired entries first, then cancels them after releasing the registry
// lock to avoid deadlocks (Cancel() callbacks may re-enter the registry).
func (r *StreamRegistry) cleanupExpired() {
	now := time.Now()

	// Phase 1: Under lock, identify and remove expired entries.
	type expiredEntry struct {
		id     string
		entry  *StreamEntry
	}
	var toCancel []expiredEntry

	r.mu.Lock()
	for id, entry := range r.streams {
		entry.mu.Lock()
		active := entry.isActive()
		created := entry.CreatedAt
		lastActive := entry.LastActive

		if !active {
			entry.mu.Unlock()
			continue
		}

		expired := now.Sub(created) > r.maxDuration || now.Sub(lastActive) > r.idleTimeout
		if expired {
			entry.State = StateCancelled
			entry.mu.Unlock()
			delete(r.streams, id)
			toCancel = append(toCancel, expiredEntry{id, entry})
		} else {
			entry.mu.Unlock()
		}
	}
	r.mu.Unlock()

	// Phase 2: Cancel expired entries without holding the registry lock.
	for _, e := range toCancel {
		e.entry.Cancel()
		r.metrics.StreamCancelled()
	}
}

// Shutdown gracefully cancels all active streams and waits for completion
// or the context deadline.
func (r *StreamRegistry) Shutdown(ctx context.Context) error {
	// Signal the cleanup goroutine to stop.
	select {
	case <-r.done:
		// Already closed.
	default:
		close(r.done)
	}

	r.mu.Lock()
	for id, entry := range r.streams {
		entry.mu.Lock()
		if entry.isActive() {
			entry.State = StateCancelled
			entry.mu.Unlock()
			entry.Cancel()
			r.metrics.StreamCancelled()
		} else {
			entry.mu.Unlock()
		}
		delete(r.streams, id)
	}
	r.mu.Unlock()

	return nil
}

// remove removes a stream entry from the registry map.
// The caller must hold the write lock on r.mu.
func (r *StreamRegistry) remove(id string) {
	delete(r.streams, id)
}
