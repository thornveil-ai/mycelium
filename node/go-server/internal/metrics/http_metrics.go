// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package metrics

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HTTPMetrics tracks per-endpoint HTTP request metrics: counts, latencies, and errors.
type HTTPMetrics struct {
	mu        sync.RWMutex
	endpoints map[string]*EndpointMetrics

	// Global counters
	TotalRequests atomic.Int64
	TotalErrors   atomic.Int64 // 4xx + 5xx
}

// EndpointMetrics tracks metrics for a single endpoint (method + normalized path).
type EndpointMetrics struct {
	RequestCount atomic.Int64
	ErrorCount   atomic.Int64 // 4xx + 5xx

	// Latency tracking (circular buffer, last 1000 samples)
	latencyMu  sync.Mutex
	latencies  []time.Duration
	latencyIdx int
	latencyCap int
}

// NewHTTPMetrics creates a new HTTPMetrics instance.
func NewHTTPMetrics() *HTTPMetrics {
	return &HTTPMetrics{
		endpoints: make(map[string]*EndpointMetrics),
	}
}

// Record records a request's metrics.
func (m *HTTPMetrics) Record(endpoint string, statusCode int, duration time.Duration) {
	m.TotalRequests.Add(1)

	isError := statusCode >= 400
	if isError {
		m.TotalErrors.Add(1)
	}

	ep := m.getOrCreate(endpoint)
	ep.RequestCount.Add(1)
	if isError {
		ep.ErrorCount.Add(1)
	}
	ep.recordLatency(duration)
}

// getOrCreate returns the EndpointMetrics for the given endpoint, creating it if needed.
func (m *HTTPMetrics) getOrCreate(endpoint string) *EndpointMetrics {
	m.mu.RLock()
	ep, ok := m.endpoints[endpoint]
	m.mu.RUnlock()
	if ok {
		return ep
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// Double-check after acquiring write lock.
	if ep, ok = m.endpoints[endpoint]; ok {
		return ep
	}
	ep = &EndpointMetrics{
		latencies:  make([]time.Duration, 0, 1000),
		latencyCap: 1000,
	}
	m.endpoints[endpoint] = ep
	return ep
}

func (ep *EndpointMetrics) recordLatency(d time.Duration) {
	ep.latencyMu.Lock()
	defer ep.latencyMu.Unlock()

	if len(ep.latencies) < ep.latencyCap {
		ep.latencies = append(ep.latencies, d)
	} else {
		ep.latencies[ep.latencyIdx] = d
	}
	ep.latencyIdx = (ep.latencyIdx + 1) % ep.latencyCap
}

// Percentile returns the latency at the given percentile (0–100).
func (ep *EndpointMetrics) Percentile(p float64) time.Duration {
	ep.latencyMu.Lock()
	defer ep.latencyMu.Unlock()

	n := len(ep.latencies)
	if n == 0 {
		return 0
	}

	sorted := make([]time.Duration, n)
	copy(sorted, ep.latencies)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	idx := int(p / 100.0 * float64(n-1))
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// uuidPattern matches UUID-like path segments.
var uuidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// numericPattern matches purely numeric path segments.
var numericPattern = regexp.MustCompile(`^[0-9]+$`)

// NormalizeEndpoint returns a method + normalized path suitable for metric grouping.
// UUIDs and numeric IDs in path segments are replaced with {id}.
func NormalizeEndpoint(method, path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if uuidPattern.MatchString(p) || numericPattern.MatchString(p) {
			parts[i] = "{id}"
		}
	}
	return method + " " + strings.Join(parts, "/")
}

// EndpointSnapshot is a point-in-time snapshot of one endpoint's metrics.
type EndpointSnapshot struct {
	Endpoint     string        `json:"endpoint"`
	RequestCount int64         `json:"request_count"`
	ErrorCount   int64         `json:"error_count"`
	P50          time.Duration `json:"p50"`
	P95          time.Duration `json:"p95"`
	P99          time.Duration `json:"p99"`
}

// Snapshot returns a point-in-time snapshot of all endpoint metrics.
func (m *HTTPMetrics) Snapshot() []EndpointSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snaps := make([]EndpointSnapshot, 0, len(m.endpoints))
	for name, ep := range m.endpoints {
		snaps = append(snaps, EndpointSnapshot{
			Endpoint:     name,
			RequestCount: ep.RequestCount.Load(),
			ErrorCount:   ep.ErrorCount.Load(),
			P50:          ep.Percentile(50),
			P95:          ep.Percentile(95),
			P99:          ep.Percentile(99),
		})
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Endpoint < snaps[j].Endpoint })
	return snaps
}

// FormatPrometheus returns all HTTP metrics in Prometheus text exposition format.
func (m *HTTPMetrics) FormatPrometheus() string {
	var b strings.Builder

	totalReqs := m.TotalRequests.Load()
	totalErrs := m.TotalErrors.Load()

	b.WriteString("# HELP rigrun_http_requests_total Total HTTP requests\n")
	b.WriteString("# TYPE rigrun_http_requests_total counter\n")
	fmt.Fprintf(&b, "rigrun_http_requests_total %d\n", totalReqs)

	b.WriteString("# HELP rigrun_http_errors_total Total HTTP errors (4xx+5xx)\n")
	b.WriteString("# TYPE rigrun_http_errors_total counter\n")
	fmt.Fprintf(&b, "rigrun_http_errors_total %d\n", totalErrs)

	snaps := m.Snapshot()
	if len(snaps) > 0 {
		b.WriteString("# HELP rigrun_http_endpoint_requests_total Requests per endpoint\n")
		b.WriteString("# TYPE rigrun_http_endpoint_requests_total counter\n")
		for _, s := range snaps {
			fmt.Fprintf(&b, "rigrun_http_endpoint_requests_total{endpoint=%q} %d\n", s.Endpoint, s.RequestCount)
		}

		b.WriteString("# HELP rigrun_http_endpoint_errors_total Errors per endpoint\n")
		b.WriteString("# TYPE rigrun_http_endpoint_errors_total counter\n")
		for _, s := range snaps {
			fmt.Fprintf(&b, "rigrun_http_endpoint_errors_total{endpoint=%q} %d\n", s.Endpoint, s.ErrorCount)
		}

		b.WriteString("# HELP rigrun_http_endpoint_latency_p50_seconds P50 latency per endpoint\n")
		b.WriteString("# TYPE rigrun_http_endpoint_latency_p50_seconds gauge\n")
		for _, s := range snaps {
			fmt.Fprintf(&b, "rigrun_http_endpoint_latency_p50_seconds{endpoint=%q} %.6f\n", s.Endpoint, s.P50.Seconds())
		}

		b.WriteString("# HELP rigrun_http_endpoint_latency_p95_seconds P95 latency per endpoint\n")
		b.WriteString("# TYPE rigrun_http_endpoint_latency_p95_seconds gauge\n")
		for _, s := range snaps {
			fmt.Fprintf(&b, "rigrun_http_endpoint_latency_p95_seconds{endpoint=%q} %.6f\n", s.Endpoint, s.P95.Seconds())
		}

		b.WriteString("# HELP rigrun_http_endpoint_latency_p99_seconds P99 latency per endpoint\n")
		b.WriteString("# TYPE rigrun_http_endpoint_latency_p99_seconds gauge\n")
		for _, s := range snaps {
			fmt.Fprintf(&b, "rigrun_http_endpoint_latency_p99_seconds{endpoint=%q} %.6f\n", s.Endpoint, s.P99.Seconds())
		}
	}

	return b.String()
}

// statusRecorder wraps http.ResponseWriter to capture the status code.
type statusRecorder struct {
	http.ResponseWriter
	statusCode int
	written    bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if !sr.written {
		sr.statusCode = code
		sr.written = true
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if !sr.written {
		sr.statusCode = http.StatusOK
		sr.written = true
	}
	return sr.ResponseWriter.Write(b)
}

// Unwrap supports http.ResponseController and http.Flusher detection.
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

// Flush implements http.Flusher by delegating to the wrapped ResponseWriter.
func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// MetricsMiddleware returns HTTP middleware that records request count,
// latency, and error rate per endpoint.
func MetricsMiddleware(metrics *HTTPMetrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sr := &statusRecorder{ResponseWriter: w, statusCode: 200}
			next.ServeHTTP(sr, r)
			duration := time.Since(start)
			endpoint := NormalizeEndpoint(r.Method, r.URL.Path)
			metrics.Record(endpoint, sr.statusCode, duration)
		})
	}
}

// CostGauge tracks cumulative LLM cost in USD for Prometheus export.
type CostGauge struct {
	mu          sync.Mutex
	totalUSD    float64
	lastQueryAt time.Time
}

// NewCostGauge creates a new CostGauge.
func NewCostGauge() *CostGauge {
	return &CostGauge{}
}

// Add records a cost in USD.
func (cg *CostGauge) Add(usd float64) {
	cg.mu.Lock()
	defer cg.mu.Unlock()
	cg.totalUSD += usd
	cg.lastQueryAt = time.Now()
}

// TotalUSD returns the cumulative cost.
func (cg *CostGauge) TotalUSD() float64 {
	cg.mu.Lock()
	defer cg.mu.Unlock()
	return cg.totalUSD
}

// FormatPrometheus returns the cost metric in Prometheus format.
func (cg *CostGauge) FormatPrometheus() string {
	usd := cg.TotalUSD()
	return fmt.Sprintf("# HELP rigrun_llm_cost_usd_total Cumulative LLM cost in USD\n"+
		"# TYPE rigrun_llm_cost_usd_total counter\n"+
		"rigrun_llm_cost_usd_total %.6f\n", usd)
}
