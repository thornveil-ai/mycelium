// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPMetrics_Record(t *testing.T) {
	m := NewHTTPMetrics()

	m.Record("GET /health", 200, 5*time.Millisecond)
	m.Record("GET /health", 200, 10*time.Millisecond)
	m.Record("POST /v1/chat/completions", 200, 100*time.Millisecond)
	m.Record("POST /v1/chat/completions", 500, 200*time.Millisecond)

	if got := m.TotalRequests.Load(); got != 4 {
		t.Errorf("TotalRequests = %d, want 4", got)
	}
	if got := m.TotalErrors.Load(); got != 1 {
		t.Errorf("TotalErrors = %d, want 1", got)
	}

	snaps := m.Snapshot()
	if len(snaps) != 2 {
		t.Fatalf("got %d endpoints, want 2", len(snaps))
	}

	// Snaps are sorted by endpoint name.
	health := snaps[0]
	chat := snaps[1]

	if health.RequestCount != 2 {
		t.Errorf("health RequestCount = %d, want 2", health.RequestCount)
	}
	if health.ErrorCount != 0 {
		t.Errorf("health ErrorCount = %d, want 0", health.ErrorCount)
	}
	if chat.RequestCount != 2 {
		t.Errorf("chat RequestCount = %d, want 2", chat.RequestCount)
	}
	if chat.ErrorCount != 1 {
		t.Errorf("chat ErrorCount = %d, want 1", chat.ErrorCount)
	}
}

func TestHTTPMetrics_Percentile(t *testing.T) {
	ep := &EndpointMetrics{
		latencies:  make([]time.Duration, 0, 100),
		latencyCap: 100,
	}

	// Record 100 samples: 1ms, 2ms, ..., 100ms
	for i := 1; i <= 100; i++ {
		ep.recordLatency(time.Duration(i) * time.Millisecond)
	}

	p50 := ep.Percentile(50)
	p95 := ep.Percentile(95)
	p99 := ep.Percentile(99)

	// p50 should be around 50ms
	if p50 < 45*time.Millisecond || p50 > 55*time.Millisecond {
		t.Errorf("P50 = %v, want ~50ms", p50)
	}
	if p95 < 90*time.Millisecond || p95 > 100*time.Millisecond {
		t.Errorf("P95 = %v, want ~95ms", p95)
	}
	if p99 < 95*time.Millisecond || p99 > 100*time.Millisecond {
		t.Errorf("P99 = %v, want ~99ms", p99)
	}
}

func TestHTTPMetrics_EmptyPercentile(t *testing.T) {
	ep := &EndpointMetrics{
		latencies:  make([]time.Duration, 0, 100),
		latencyCap: 100,
	}
	if got := ep.Percentile(50); got != 0 {
		t.Errorf("empty Percentile(50) = %v, want 0", got)
	}
}

func TestNormalizeEndpoint(t *testing.T) {
	tests := []struct {
		method, path string
		want         string
	}{
		{"GET", "/health", "GET /health"},
		{"POST", "/v1/chat/completions", "POST /v1/chat/completions"},
		{"GET", "/v1/conversations/550e8400-e29b-41d4-a716-446655440000", "GET /v1/conversations/{id}"},
		{"GET", "/v1/conversations/12345/messages", "GET /v1/conversations/{id}/messages"},
		{"DELETE", "/v1/files/550e8400-e29b-41d4-a716-446655440000", "DELETE /v1/files/{id}"},
	}

	for _, tt := range tests {
		got := NormalizeEndpoint(tt.method, tt.path)
		if got != tt.want {
			t.Errorf("NormalizeEndpoint(%q, %q) = %q, want %q", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestMetricsMiddleware(t *testing.T) {
	metrics := NewHTTPMetrics()

	handler := MetricsMiddleware(metrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	}))

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if got := metrics.TotalRequests.Load(); got != 1 {
		t.Errorf("TotalRequests = %d, want 1", got)
	}
	if got := metrics.TotalErrors.Load(); got != 0 {
		t.Errorf("TotalErrors = %d, want 0", got)
	}
}

func TestMetricsMiddleware_Error(t *testing.T) {
	metrics := NewHTTPMetrics()

	handler := MetricsMiddleware(metrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if got := metrics.TotalErrors.Load(); got != 1 {
		t.Errorf("TotalErrors = %d, want 1", got)
	}
}

func TestFormatPrometheus(t *testing.T) {
	m := NewHTTPMetrics()
	m.Record("GET /health", 200, 5*time.Millisecond)
	m.Record("POST /v1/chat/completions", 500, 100*time.Millisecond)

	prom := m.FormatPrometheus()

	expected := []string{
		"rigrun_http_requests_total 2",
		"rigrun_http_errors_total 1",
		"rigrun_http_endpoint_requests_total",
		"rigrun_http_endpoint_errors_total",
		"rigrun_http_endpoint_latency_p50_seconds",
		"rigrun_http_endpoint_latency_p95_seconds",
		"rigrun_http_endpoint_latency_p99_seconds",
	}

	for _, s := range expected {
		if !strings.Contains(prom, s) {
			t.Errorf("FormatPrometheus missing %q\ngot:\n%s", s, prom)
		}
	}
}

func TestCostGauge(t *testing.T) {
	cg := NewCostGauge()
	cg.Add(0.05)
	cg.Add(0.10)

	got := cg.TotalUSD()
	if got < 0.149 || got > 0.151 {
		t.Errorf("TotalUSD = %f, want ~0.15", got)
	}

	prom := cg.FormatPrometheus()
	if !strings.Contains(prom, "rigrun_llm_cost_usd_total 0.150000") {
		t.Errorf("FormatPrometheus = %q, want cost value", prom)
	}
}

func TestStatusRecorder_Flush(t *testing.T) {
	w := httptest.NewRecorder()
	sr := &statusRecorder{ResponseWriter: w, statusCode: 200}

	// Should not panic when underlying supports Flush.
	sr.Flush()
}

func TestStatusRecorder_DefaultStatus(t *testing.T) {
	w := httptest.NewRecorder()
	sr := &statusRecorder{ResponseWriter: w, statusCode: 200}

	// Write without explicit WriteHeader should set 200.
	sr.Write([]byte("hello"))
	if sr.statusCode != 200 {
		t.Errorf("statusCode = %d, want 200", sr.statusCode)
	}
}
