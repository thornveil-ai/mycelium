// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/metrics"
	"github.com/jeranaias/mycelium/internal/streaming"
)

// discardLogger returns a logger that writes to io.Discard (for tests).
var discardLogger = log.New(io.Discard, "", 0)

// =============================================================================
// W15a: CostTracker wiring tests
// =============================================================================

func TestServer_CostTracker_NilByDefault(t *testing.T) {
	t.Parallel()

	s := NewServer(0)
	if s.costTracker != nil {
		t.Error("costTracker should be nil by default (opt-in only)")
	}
}

func TestServer_CostTracker_WiredViaConfig(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	tracker, err := metrics.NewCostTracker(tmpDir)
	if err != nil {
		t.Fatalf("NewCostTracker failed: %v", err)
	}

	s := NewServerWithConfig(0, ServerConfig{
		CostTracker: tracker,
	})

	if s.costTracker == nil {
		t.Fatal("costTracker should be set via ServerConfig")
	}
	if s.costTracker != tracker {
		t.Error("costTracker should be the same instance passed in config")
	}
}

func TestServer_CostTracker_NilGuardNoOp(t *testing.T) {
	t.Parallel()

	// Verify that a server with nil costTracker does not panic
	// when the stats recording path runs. We simulate this by
	// calling the internal nil-guard pattern directly.
	s := NewServer(0)

	// This mirrors the nil-guard pattern used in handleNonStreamingCompletion
	// and handleStreamingCompletion. It must not panic.
	if s.costTracker != nil {
		s.costTracker.RecordQuery("local", 100, 200, time.Second, "test")
	}

	// If we reach here without panic, the nil guard works.
}

func TestServer_CostTracker_RecordQueryIntegration(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	tracker, err := metrics.NewCostTracker(tmpDir)
	if err != nil {
		t.Fatalf("NewCostTracker failed: %v", err)
	}

	s := NewServerWithConfig(0, ServerConfig{
		CostTracker: tracker,
	})

	// Simulate what handleNonStreamingCompletion does
	tier := "local"
	promptTokens := 100
	completionTokens := 200
	duration := 500 * time.Millisecond
	prompt := "What is the capital of France?"

	if s.costTracker != nil {
		s.costTracker.RecordQuery(tier, promptTokens, completionTokens, duration, prompt)
	}

	// Verify the query was recorded
	session := tracker.GetCurrentSession()
	if session == nil {
		t.Fatal("session is nil")
	}

	if session.LocalTokens.Input != 100 {
		t.Errorf("local input tokens: got %d, want 100", session.LocalTokens.Input)
	}
	if session.LocalTokens.Output != 200 {
		t.Errorf("local output tokens: got %d, want 200", session.LocalTokens.Output)
	}
	if len(session.TopQueries) != 1 {
		t.Errorf("top queries count: got %d, want 1", len(session.TopQueries))
	}
	if len(session.TopQueries) > 0 && session.TopQueries[0].Prompt != prompt {
		t.Errorf("recorded prompt: got %q, want %q", session.TopQueries[0].Prompt, prompt)
	}
}

func TestServer_CostTracker_StreamingRecordQuery(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	tracker, err := metrics.NewCostTracker(tmpDir)
	if err != nil {
		t.Fatalf("NewCostTracker failed: %v", err)
	}

	s := NewServerWithConfig(0, ServerConfig{
		CostTracker: tracker,
	})

	// Simulate the streaming path (output tokens only, no prompt tokens)
	tier := "cloud"
	totalTokens := 500
	prompt := "Explain quantum computing"

	if s.costTracker != nil {
		s.costTracker.RecordQuery(tier, 0, totalTokens, 2*time.Second, prompt)
	}

	session := tracker.GetCurrentSession()
	if session == nil {
		t.Fatal("session is nil")
	}

	if session.CloudTokens.Output != 500 {
		t.Errorf("cloud output tokens: got %d, want 500", session.CloudTokens.Output)
	}
	if session.CloudTokens.Input != 0 {
		t.Errorf("cloud input tokens: got %d, want 0", session.CloudTokens.Input)
	}
}

// =============================================================================
// W15c: Trace ID propagation tests
// =============================================================================

func TestTraceMiddleware_SetsContextAndHeader(t *testing.T) {
	t.Parallel()

	var capturedTraceID string
	handler := TraceMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedTraceID = TraceIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	// Check that trace ID was set in context
	if capturedTraceID == "" {
		t.Error("TraceIDFromContext should return non-empty trace ID")
	}

	// Check that trace ID was set in response header
	headerTraceID := w.Header().Get("X-Trace-ID")
	if headerTraceID == "" {
		t.Error("X-Trace-ID response header should be set")
	}

	// Context trace ID and header should match
	if capturedTraceID != headerTraceID {
		t.Errorf("trace ID mismatch: context=%q header=%q", capturedTraceID, headerTraceID)
	}

	// Should be a 16-character hex string
	if len(capturedTraceID) != 16 {
		t.Errorf("trace ID length: got %d, want 16", len(capturedTraceID))
	}
}

func TestTraceMiddleware_UniquePerRequest(t *testing.T) {
	t.Parallel()

	traceIDs := make(map[string]bool)
	handler := TraceMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceIDs[TraceIDFromContext(r.Context())] = true
		w.WriteHeader(http.StatusOK)
	}))

	// Send 10 requests and verify all trace IDs are unique
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	if len(traceIDs) != 10 {
		t.Errorf("expected 10 unique trace IDs, got %d", len(traceIDs))
	}
}

func TestTraceIDFromContext_EmptyWithoutMiddleware(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	traceID := TraceIDFromContext(ctx)
	if traceID != "" {
		t.Errorf("TraceIDFromContext without middleware should return empty, got %q", traceID)
	}
}

func TestSSEWriter_SetTraceID_InjectsIntoEvents(t *testing.T) {
	t.Parallel()

	w := httptest.NewRecorder()
	sw, err := streaming.NewSSEWriter(w)
	if err != nil {
		t.Fatalf("NewSSEWriter failed: %v", err)
	}

	traceID := "abc123def456ghij"
	sw.SetTraceID(traceID)
	sw.WriteHeaders()

	// Write a typed event
	eventErr := sw.WriteEvent("test_event", map[string]string{"key": "value"})
	if eventErr != nil {
		t.Fatalf("WriteEvent failed: %v", eventErr)
	}

	body := w.Body.String()
	if !strings.Contains(body, `"trace_id":"abc123def456ghij"`) {
		t.Errorf("SSE event should contain trace_id, got:\n%s", body)
	}
}

func TestSSEWriter_NoTraceID_OmitsField(t *testing.T) {
	t.Parallel()

	w := httptest.NewRecorder()
	sw, err := streaming.NewSSEWriter(w)
	if err != nil {
		t.Fatalf("NewSSEWriter failed: %v", err)
	}

	sw.WriteHeaders()

	// Write event without setting trace ID
	eventErr := sw.WriteEvent("test_event", map[string]string{"key": "value"})
	if eventErr != nil {
		t.Fatalf("WriteEvent failed: %v", eventErr)
	}

	body := w.Body.String()
	if strings.Contains(body, "trace_id") {
		t.Errorf("SSE event should NOT contain trace_id when not set, got:\n%s", body)
	}
}

// =============================================================================
// W15d: Request duration middleware tests (validates existing LoggingMiddleware)
// =============================================================================

func TestLoggingMiddleware_SetsRequestIDHeader(t *testing.T) {
	t.Parallel()

	handler := LoggingMiddleware(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	requestID := w.Header().Get("X-Request-ID")
	if requestID == "" {
		t.Error("X-Request-ID header should be set by LoggingMiddleware")
	}
}

func TestLoggingMiddleware_CapturesStatusCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int
	}{
		{"ok", http.StatusOK},
		{"not_found", http.StatusNotFound},
		{"server_error", http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler := LoggingMiddleware(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
			}))

			req := httptest.NewRequest("GET", "/test", nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			if w.Code != tt.statusCode {
				t.Errorf("status code: got %d, want %d", w.Code, tt.statusCode)
			}
		})
	}
}

func TestMetricsMiddleware_RecordsDuration(t *testing.T) {
	t.Parallel()

	m := metrics.NewHTTPMetrics()

	handler := metrics.MetricsMiddleware(m)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Simulate some work
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if got := m.TotalRequests.Load(); got != 1 {
		t.Errorf("TotalRequests = %d, want 1", got)
	}

	snaps := m.Snapshot()
	if len(snaps) != 1 {
		t.Fatalf("expected 1 endpoint snapshot, got %d", len(snaps))
	}

	if snaps[0].P50 < 5*time.Millisecond {
		t.Errorf("P50 latency %v should be >= 5ms", snaps[0].P50)
	}
}

func TestMiddlewareChain_FullStack(t *testing.T) {
	t.Parallel()

	m := metrics.NewHTTPMetrics()

	// Build a realistic middleware chain like Start() does
	var capturedTraceID string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedTraceID = TraceIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	handler := Chain(
		RecoveryMiddleware(),
		SecurityHeadersMiddleware(),
		LoggingMiddleware(discardLogger),
		metrics.MetricsMiddleware(m),
		TraceMiddleware(),
	)(inner)

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// Verify all middleware effects
	if capturedTraceID == "" {
		t.Error("TraceMiddleware should set trace ID in context")
	}
	if w.Header().Get("X-Request-ID") == "" {
		t.Error("LoggingMiddleware should set X-Request-ID header")
	}
	if w.Header().Get("X-Trace-ID") == "" {
		t.Error("TraceMiddleware should set X-Trace-ID header")
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("SecurityHeadersMiddleware should set X-Content-Type-Options")
	}
	if got := m.TotalRequests.Load(); got != 1 {
		t.Errorf("MetricsMiddleware should record 1 request, got %d", got)
	}
}
