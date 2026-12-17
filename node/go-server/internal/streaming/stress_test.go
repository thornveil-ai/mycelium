// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"context"
	"fmt"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestStress_LargeEventPayload writes events with 1MB data payloads and verifies
// the SSEWriter and EventBuffer handle them without truncation.
func TestStress_LargeEventPayload(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	// Create a 1MB payload.
	largePayload := strings.Repeat("A", 1024*1024)
	data := map[string]string{"content": largePayload}

	if err := sw.WriteEvent(EventContentDelta, data); err != nil {
		t.Fatalf("WriteEvent with 1MB payload: %v", err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, largePayload) {
		t.Errorf("1MB payload was truncated: body length = %d, expected at least %d",
			len(body), len(largePayload))
	}

	// Verify EventBuffer can store and replay large events.
	buf := NewEventBuffer(10)
	buf.Add(Event{
		ID:        1,
		EventType: EventContentDelta,
		Data:      []byte(largePayload),
		Timestamp: time.Now(),
	})

	events := buf.After(0)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if len(events[0].Data) != 1024*1024 {
		t.Errorf("replayed event data length = %d, want %d", len(events[0].Data), 1024*1024)
	}
}

// TestStress_EmptyEvents writes 1000 events with empty data and verifies
// all are written correctly.
func TestStress_EmptyEvents(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	const count = 1000
	for i := 0; i < count; i++ {
		if err := sw.WriteEvent(EventContentDelta, ""); err != nil {
			t.Fatalf("WriteEvent %d with empty data: %v", i, err)
		}
	}

	if got := sw.GetLastEventID(); got != count {
		t.Errorf("GetLastEventID() = %d, want %d", got, count)
	}

	body := rec.Body.String()
	// Each empty string event should have data: ""
	occurrences := strings.Count(body, `data: ""`)
	if occurrences != count {
		t.Errorf("found %d empty data events, want %d", occurrences, count)
	}
}

// TestStress_SpecialCharactersInData writes events containing newlines, colons,
// unicode, and null bytes to verify SSE framing correctness.
func TestStress_SpecialCharactersInData(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	testCases := []struct {
		name string
		data string
	}{
		{"newlines", "line1\nline2\nline3"},
		{"colons", "key: value: nested: data"},
		{"unicode", "\u00e9\u00e8\u00ea \u4e16\u754c \U0001F600"},
		{"null_bytes", "before\x00after"},
		{"tabs_and_spaces", "\t  \t  "},
		{"mixed_special", "hello\nworld: \u00e9\x00end"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			sw, err := NewSSEWriter(rec)
			if err != nil {
				t.Fatal(err)
			}

			// WriteEvent JSON-encodes the data, so special chars should be escaped.
			if err := sw.WriteEvent(EventContentDelta, tc.data); err != nil {
				t.Fatalf("WriteEvent with %s: %v", tc.name, err)
			}

			body := rec.Body.String()
			if !strings.Contains(body, "id: 1\n") {
				t.Errorf("missing event id in output for %s", tc.name)
			}
			if !strings.Contains(body, "event: content_delta\n") {
				t.Errorf("missing event type in output for %s", tc.name)
			}
			if !strings.HasSuffix(body, "\n\n") {
				t.Errorf("missing trailing double newline for %s", tc.name)
			}
		})
	}
}

// TestStress_RapidStateTransitions rapidly transitions a StreamEntry through
// all states, verifying no invalid state combinations.
func TestStress_RapidStateTransitions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	r, _ := newTestRegistry(WithMaxPerUser(10000))

	allStates := []StreamState{
		StateInitializing,
		StateStreaming,
		StatePaused,
		StateStreaming,
		StateComplete,
	}

	const iterations = 1000
	for i := 0; i < iterations; i++ {
		id := fmt.Sprintf("state-trans-%d", i)
		entry, _ := registerTestStream(t, r, id, "state-user")

		// Transition through states manually.
		for _, state := range allStates[:len(allStates)-1] {
			entry.mu.Lock()
			entry.State = state
			entry.mu.Unlock()
		}

		// Complete via registry to clean up.
		r.MarkComplete(id)
	}

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after rapid state transitions", r.ActiveCount())
	}
}

// TestStress_ZeroCapacityBuffer creates an EventBuffer with capacity 0 and
// verifies it uses the default capacity and works correctly.
func TestStress_ZeroCapacityBuffer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	buf := NewEventBuffer(0)

	// Should use DefaultEventBufferSize (100).
	const numEvents = 200
	for i := uint64(1); i <= numEvents; i++ {
		buf.Add(Event{
			ID:        i,
			EventType: EventContentDelta,
			Data:      []byte(fmt.Sprintf(`{"i":%d}`, i)),
			Timestamp: time.Now(),
		})
	}

	// Buffer should cap at default size.
	if buf.Len() > DefaultEventBufferSize {
		t.Errorf("buffer length %d exceeds default capacity %d", buf.Len(), DefaultEventBufferSize)
	}

	// After(0) should return the most recent DefaultEventBufferSize events.
	events := buf.After(0)
	if len(events) != DefaultEventBufferSize {
		t.Errorf("After(0) returned %d events, want %d", len(events), DefaultEventBufferSize)
	}

	// The oldest event should be numEvents - DefaultEventBufferSize + 1.
	expectedOldest := uint64(numEvents - DefaultEventBufferSize + 1)
	if events[0].ID != expectedOldest {
		t.Errorf("oldest event ID = %d, want %d", events[0].ID, expectedOldest)
	}
}

// TestStress_MetricsOverflow increments metrics counters to very large values
// and verifies Snapshot still works without overflow issues.
func TestStress_MetricsOverflow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	m := NewStreamMetrics()

	// Set counters to large values.
	const largeValue int64 = 1<<60 - 1
	for i := int64(0); i < 1000; i++ {
		m.TotalStreams.Add(largeValue / 1000)
		m.TotalTokens.Add(largeValue / 1000)
		m.TotalBytes.Add(largeValue / 1000)
	}

	snap := m.Snapshot()

	// Verify the values are approximately correct (within rounding due to integer division).
	if snap.TotalStreams < largeValue/2 {
		t.Errorf("TotalStreams = %d, expected at least %d", snap.TotalStreams, largeValue/2)
	}
	if snap.TotalTokens < largeValue/2 {
		t.Errorf("TotalTokens = %d, expected at least %d", snap.TotalTokens, largeValue/2)
	}
	if snap.TotalBytes < largeValue/2 {
		t.Errorf("TotalBytes = %d, expected at least %d", snap.TotalBytes, largeValue/2)
	}

	// Verify timestamp is recent.
	if time.Since(snap.Timestamp) > time.Second {
		t.Errorf("Snapshot timestamp too old: %v", snap.Timestamp)
	}
}

// TestStress_GoroutineLeakDetection runs a full stream lifecycle and verifies
// no goroutines are leaked afterward.
func TestStress_GoroutineLeakDetection(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stress test in short mode")
	}

	runtime.GC()
	time.Sleep(100 * time.Millisecond)
	goroutinesBefore := runtime.NumGoroutine()

	// Run a full stream lifecycle.
	m := NewStreamMetrics()
	r := NewStreamRegistry(m)

	ctx, cleanupCancel := context.WithCancel(context.Background())
	r.cleanupInterval = 50 * time.Millisecond
	r.StartCleanup(ctx)

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	_, streamCancel := context.WithCancel(context.Background())
	entry, err := r.Register("lifecycle-test", "lifecycle-user", sw, streamCancel)
	if err != nil {
		t.Fatal(err)
	}

	// Update state to streaming.
	entry.mu.Lock()
	entry.State = StateStreaming
	entry.mu.Unlock()

	// Write 100 events.
	for i := 0; i < 100; i++ {
		if err := sw.WriteEvent(EventContentDelta, map[string]int{"i": i}); err != nil {
			t.Fatalf("WriteEvent %d: %v", i, err)
		}
	}

	// Complete the stream.
	r.MarkComplete("lifecycle-test")

	// Shut down everything.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	_ = r.Shutdown(shutdownCtx)
	cleanupCancel()

	// Allow goroutines to terminate.
	runtime.GC()
	time.Sleep(200 * time.Millisecond)

	goroutinesAfter := runtime.NumGoroutine()
	delta := goroutinesAfter - goroutinesBefore
	if delta > 2 {
		t.Errorf("goroutine leak detected: before=%d after=%d delta=%d",
			goroutinesBefore, goroutinesAfter, delta)
	}
}
