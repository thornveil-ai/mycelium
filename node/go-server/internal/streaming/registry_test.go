// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestRegistry creates a registry with the given options plus shared test metrics.
func newTestRegistry(opts ...RegistryOption) (*StreamRegistry, *StreamMetrics) {
	m := NewStreamMetrics()
	r := NewStreamRegistry(m, opts...)
	return r, m
}

// registerTestStream is a helper that registers a stream with a no-op cancel.
func registerTestStream(t *testing.T, r *StreamRegistry, id, userID string) (*StreamEntry, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	_ = ctx // context used only for the cancel func
	entry, err := r.Register(id, userID, nil, cancel)
	if err != nil {
		t.Fatalf("Register(%q, %q) unexpected error: %v", id, userID, err)
	}
	return entry, cancel
}

func TestRegisterAndGet(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry()

	entry, _ := registerTestStream(t, r, "stream_001", "user_a")

	got, ok := r.Get("stream_001")
	if !ok {
		t.Fatal("Get returned false for registered stream")
	}
	if got != entry {
		t.Fatal("Get returned different entry than Register")
	}
	if got.ID != "stream_001" {
		t.Errorf("entry.ID = %q, want %q", got.ID, "stream_001")
	}
	if got.UserID != "user_a" {
		t.Errorf("entry.UserID = %q, want %q", got.UserID, "user_a")
	}
	if got.State != StateInitializing {
		t.Errorf("entry.State = %q, want %q", got.State, StateInitializing)
	}
	if got.Buffer == nil {
		t.Error("entry.Buffer should not be nil")
	}
}

func TestRegisterMaxPerUser(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry(WithMaxPerUser(3))

	for i := 0; i < 3; i++ {
		_, cancel := context.WithCancel(context.Background())
		_, err := r.Register(
			"stream_"+string(rune('a'+i)),
			"user_a",
			nil,
			cancel,
		)
		if err != nil {
			t.Fatalf("Register stream %d: unexpected error: %v", i, err)
		}
	}

	// 4th should fail.
	_, cancel := context.WithCancel(context.Background())
	_, err := r.Register("stream_d", "user_a", nil, cancel)
	if err == nil {
		t.Fatal("expected error when exceeding maxPerUser, got nil")
	}

	// Different user should still be able to register.
	_, cancel2 := context.WithCancel(context.Background())
	_, err = r.Register("stream_e", "user_b", nil, cancel2)
	if err != nil {
		t.Fatalf("Register for different user: unexpected error: %v", err)
	}
}

func TestCancel(t *testing.T) {	t.Parallel()

	r, m := newTestRegistry()

	var cancelled atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	_ = ctx
	wrappedCancel := func() {
		cancelled.Store(true)
		cancel()
	}

	_, err := r.Register("stream_001", "user_a", nil, wrappedCancel)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if err := r.Cancel("stream_001"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	if !cancelled.Load() {
		t.Error("cancel func was not called")
	}

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0", r.ActiveCount())
	}

	if m.TotalCancels.Load() != 1 {
		t.Errorf("TotalCancels = %d, want 1", m.TotalCancels.Load())
	}
}

func TestCancelNotFound(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry()

	err := r.Cancel("nonexistent")
	if err == nil {
		t.Fatal("expected error for cancelling non-existent stream, got nil")
	}
}

func TestCancelAllForUser(t *testing.T) {	t.Parallel()

	r, m := newTestRegistry(WithMaxPerUser(5))

	// Register 3 for user_a.
	for i := 0; i < 3; i++ {
		_, cancel := context.WithCancel(context.Background())
		_, err := r.Register("a_"+string(rune('0'+i)), "user_a", nil, cancel)
		if err != nil {
			t.Fatalf("Register user_a stream %d: %v", i, err)
		}
	}

	// Register 1 for user_b.
	_, cancelB := context.WithCancel(context.Background())
	_, err := r.Register("b_0", "user_b", nil, cancelB)
	if err != nil {
		t.Fatalf("Register user_b: %v", err)
	}

	count := r.CancelAllForUser("user_a")
	if count != 3 {
		t.Errorf("CancelAllForUser = %d, want 3", count)
	}

	if r.ActiveForUser("user_a") != 0 {
		t.Errorf("ActiveForUser(user_a) = %d, want 0", r.ActiveForUser("user_a"))
	}

	if r.ActiveForUser("user_b") != 1 {
		t.Errorf("ActiveForUser(user_b) = %d, want 1", r.ActiveForUser("user_b"))
	}

	if m.TotalCancels.Load() != 3 {
		t.Errorf("TotalCancels = %d, want 3", m.TotalCancels.Load())
	}
}

func TestMarkComplete(t *testing.T) {	t.Parallel()

	r, m := newTestRegistry()

	registerTestStream(t, r, "stream_001", "user_a")

	r.MarkComplete("stream_001")

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after MarkComplete", r.ActiveCount())
	}

	// ActiveStreams should have gone +1 (started) then -1 (completed) = 0.
	if m.ActiveStreams.Load() != 0 {
		t.Errorf("ActiveStreams = %d, want 0", m.ActiveStreams.Load())
	}
}

func TestMarkError(t *testing.T) {	t.Parallel()

	r, m := newTestRegistry()

	registerTestStream(t, r, "stream_001", "user_a")

	r.MarkError("stream_001")

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after MarkError", r.ActiveCount())
	}

	if m.TotalErrors.Load() != 1 {
		t.Errorf("TotalErrors = %d, want 1", m.TotalErrors.Load())
	}
}

func TestTouch(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry()

	entry, _ := registerTestStream(t, r, "stream_001", "user_a")

	before := entry.LastActive

	// Poll until wall clock has advanced past the original LastActive.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for clock to advance")
		default:
			if time.Now().After(before) {
				goto clockAdvanced
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
clockAdvanced:

	r.Touch("stream_001")

	entry.mu.Lock()
	after := entry.LastActive
	entry.mu.Unlock()

	if !after.After(before) {
		t.Errorf("Touch did not advance LastActive: before=%v after=%v", before, after)
	}
}

func TestActiveCount(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry()

	registerTestStream(t, r, "s1", "user_a")
	registerTestStream(t, r, "s2", "user_a")
	registerTestStream(t, r, "s3", "user_b")

	if r.ActiveCount() != 3 {
		t.Errorf("ActiveCount = %d, want 3", r.ActiveCount())
	}

	_ = r.Cancel("s1")
	if r.ActiveCount() != 2 {
		t.Errorf("ActiveCount after cancel = %d, want 2", r.ActiveCount())
	}

	r.MarkComplete("s2")
	if r.ActiveCount() != 1 {
		t.Errorf("ActiveCount after complete = %d, want 1", r.ActiveCount())
	}
}

func TestCleanupExpired(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry(
		WithMaxDuration(50*time.Millisecond),
		WithIdleTimeout(10*time.Second), // high so only maxDuration triggers
	)

	// Manually set a very short cleanup interval for testing.
	r.cleanupInterval = 20 * time.Millisecond

	registerTestStream(t, r, "stream_001", "user_a")

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	r.StartCleanup(ctx)

	// Poll until cleanup has removed the expired stream.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for cleanup of expired stream; ActiveCount = %d", r.ActiveCount())
		default:
			if r.ActiveCount() == 0 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestCleanupIdle(t *testing.T) {	t.Parallel()

	r, _ := newTestRegistry(
		WithMaxDuration(10*time.Second), // high so only idle triggers
		WithIdleTimeout(50*time.Millisecond),
	)

	r.cleanupInterval = 20 * time.Millisecond

	registerTestStream(t, r, "stream_001", "user_a")

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	r.StartCleanup(ctx)

	// Poll until cleanup has removed the idle stream.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for cleanup of idle stream; ActiveCount = %d", r.ActiveCount())
		default:
			if r.ActiveCount() == 0 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestShutdown(t *testing.T) {	t.Parallel()

	r, m := newTestRegistry()

	registerTestStream(t, r, "s1", "user_a")
	registerTestStream(t, r, "s2", "user_a")
	registerTestStream(t, r, "s3", "user_b")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := r.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after Shutdown", r.ActiveCount())
	}

	if m.TotalCancels.Load() != 3 {
		t.Errorf("TotalCancels = %d, want 3", m.TotalCancels.Load())
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	r, _ := newTestRegistry(WithMaxPerUser(100))

	const goroutines = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()

			id := "stream_" + time.Now().Format("150405.000000000") + "_" + string(rune('A'+idx%26)) + string(rune('0'+idx/26))
			_, cancel := context.WithCancel(context.Background())
			entry, err := r.Register(id, "user_stress", nil, cancel)
			if err != nil {
				// May fail due to per-user limit; that's fine for concurrent test.
				return
			}

			r.Touch(id)
			_, _ = r.Get(id)

			if idx%3 == 0 {
				_ = r.Cancel(id)
			} else if idx%3 == 1 {
				r.MarkComplete(id)
			} else {
				_ = entry
				// Leave active — will be cleaned up by shutdown.
			}
		}(i)
	}

	wg.Wait()

	// Shutdown to clean up remaining streams.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.Shutdown(ctx)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d after concurrent test + shutdown, want 0", r.ActiveCount())
	}
}
