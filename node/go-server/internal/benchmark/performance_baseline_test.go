// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package benchmark provides performance baseline benchmarks with threshold assertions.
//
// These benchmarks establish performance baselines for critical operations and
// enforce thresholds via b.Fatalf() to catch regressions in CI.
//
// Run with: go test -bench=. -benchmem ./internal/benchmark/
package benchmark

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/cache"
	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/security"
	"github.com/jeranaias/mycelium/internal/session"
)

// =============================================================================
// THRESHOLD CONSTANTS
// =============================================================================

const (
	// thresholdRouterClassification is the max allowed ns/op for router classification.
	// Predicted: ~200us, threshold: 1ms (5x margin for CI variability).
	thresholdRouterClassification int64 = 1_000_000 // 1ms

	// thresholdAuditEventWrite is the max allowed ns/op for audit event writes.
	// Predicted: ~100us without fsync, but AU-5 compliance requires file.Sync()
	// on every write. fsync latency varies by OS/disk: ~2-5ms on CI runners.
	// Threshold: 10ms (generous margin for CI disk variability).
	thresholdAuditEventWrite int64 = 10_000_000 // 10ms

	// thresholdSecretRedaction is the max allowed ns/op for secret redaction.
	// Predicted: ~20us, threshold: 100us (5x margin).
	thresholdSecretRedaction int64 = 100_000 // 100us

	// thresholdSessionCheck is the max allowed ns/op for session expiry check.
	// Predicted: ~2us, threshold: 10us (5x margin).
	thresholdSessionCheck int64 = 10_000 // 10us

	// thresholdCacheHit is the max allowed ns/op for cache hits.
	// Predicted: ~10us, threshold: 50us (5x margin).
	thresholdCacheHit int64 = 50_000 // 50us

	// thresholdCacheMiss is the max allowed ns/op for cache misses.
	// Predicted: ~20us, threshold: 100us (5x margin).
	thresholdCacheMiss int64 = 100_000 // 100us

	// thresholdHMACCompute is the max allowed ns/op for HMAC-SHA256 computation.
	// Predicted: ~50us, threshold: 200us (4x margin).
	thresholdHMACCompute int64 = 200_000 // 200us

	// thresholdTLSCipherValidation is the max allowed ns/op for TLS cipher validation.
	// Predicted: ~1us, threshold: 5us (5x margin).
	thresholdTLSCipherValidation int64 = 5_000 // 5us
)

// =============================================================================
// 1. ROUTER CLASSIFICATION
// =============================================================================

// BenchmarkRouterClassification benchmarks ClassifyComplexity + ClassifyType together,
// which is the core routing classification path.
// Threshold: 1ms/op (predicted ~200us with string matching + map lookups).
func BenchmarkRouterClassification(b *testing.B) {
	queries := []string{
		"what is a goroutine",
		"explain the differences between channels and mutexes in Go concurrency",
		"architect a microservices system with event sourcing and CQRS for a trading platform",
		"fix the nil pointer dereference in handler.go line 42",
		"list all environment variables",
		"how does the garbage collector work in Go and why does it use a tri-color mark and sweep algorithm",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		_ = router.ClassifyComplexity(q)
		_ = router.ClassifyType(q)
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdRouterClassification {
		b.Fatalf("RouterClassification exceeded threshold: %dns/op > %dns", nsPerOp, thresholdRouterClassification)
	}
}

// =============================================================================
// 2. AUDIT EVENT WRITE
// =============================================================================

// BenchmarkAuditEventWrite benchmarks writing an audit event to a temp file.
// Threshold: 500us/op (predicted ~100us for JSON marshal + file append + sync).
func BenchmarkAuditEventWrite(b *testing.B) {
	// Create temp dir for audit logs
	tmpDir := b.TempDir()
	auditPath := filepath.Join(tmpDir, "bench_audit.log")

	logger, err := security.NewAuditLogger(auditPath)
	if err != nil {
		b.Fatalf("failed to create audit logger: %v", err)
	}
	defer logger.Close()

	// Disable halt-on-failure for benchmarking
	logger.SetHaltOnFailure(false)

	event := security.AuditEvent{
		Timestamp: time.Now(),
		EventType: "BENCHMARK_TEST",
		SessionID: "bench_session_001",
		UserID:    "bench_user",
		Tier:      "local",
		Query:     "benchmark query for performance testing",
		Tokens:    150,
		Cost:      0.0,
		Success:   true,
		Metadata: map[string]string{
			"source": "benchmark",
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		event.Timestamp = time.Now()
		if logErr := logger.Log(event); logErr != nil {
			b.Fatalf("audit log failed: %v", logErr)
		}
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdAuditEventWrite {
		b.Fatalf("AuditEventWrite exceeded threshold: %dns/op > %dns", nsPerOp, thresholdAuditEventWrite)
	}
}

// =============================================================================
// 3. SECRET REDACTION
// =============================================================================

// BenchmarkSecretRedaction benchmarks the standalone RedactSecrets function
// which applies all default secret patterns (OpenAI, GitHub, AWS, JWT, etc.).
// Threshold: 100us/op (predicted ~20us for regex replacements).
func BenchmarkSecretRedaction(b *testing.B) {
	inputs := []string{
		"My API key is sk-1234567890abcdefghijklmnop and my token is ghp_" + "abcdefghijklmnopqrstuvwxyz1234567890",
		"Set password=SuperSecret123 and Bearer " + "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
		"AWS key AKIA" + "IOSFODNN7EXAMPLE with Anthropic sk-ant-" + "api03-abcdefghijklmnopqrstu",
		"Clean text without any secrets or sensitive data to redact at all",
		"OpenRouter key sk-or-" + "v1-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ01 here",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		input := inputs[i%len(inputs)]
		_ = security.RedactSecrets(input)
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdSecretRedaction {
		b.Fatalf("SecretRedaction exceeded threshold: %dns/op > %dns", nsPerOp, thresholdSecretRedaction)
	}
}

// =============================================================================
// 4. SESSION CHECK
// =============================================================================

// BenchmarkSessionCheck benchmarks session expiry and validity checks.
// Uses session.Manager.IsExpired() which acquires a mutex and compares timestamps.
// Threshold: 10us/op (predicted ~2us for mutex lock + time comparison).
func BenchmarkSessionCheck(b *testing.B) {
	cfg := session.Config{
		Timeout:          15 * time.Minute,
		WarningBefore:    2 * time.Minute,
		AutoSaveEnabled:  false,
		AutoSaveInterval: 30 * time.Second,
	}
	mgr := session.NewManager(cfg)
	// Record initial activity so session is not expired
	mgr.RecordActivity()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = mgr.IsExpired()
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdSessionCheck {
		b.Fatalf("SessionCheck exceeded threshold: %dns/op > %dns", nsPerOp, thresholdSessionCheck)
	}
}

// =============================================================================
// 5. CACHE HIT
// =============================================================================

// BenchmarkCacheHit benchmarks exact cache lookups that result in a hit.
// Uses CacheManager.Lookup() which tries ExactCache.Get() (SHA-256 hash + map lookup).
// Threshold: 50us/op (predicted ~10us for hash + map lookup + LRU update).
func BenchmarkCacheHit(b *testing.B) {
	cm := cache.NewCacheManager(nil, nil)

	// Pre-populate cache with test entries
	queries := []string{
		"what is a goroutine",
		"explain channels in Go",
		"how to use interfaces",
		"list all Go keywords",
		"fix nil pointer error",
	}
	for _, q := range queries {
		cm.Store(q, "cached response for: "+q, "local")
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		_, _ = cm.Lookup(q)
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdCacheHit {
		b.Fatalf("CacheHit exceeded threshold: %dns/op > %dns", nsPerOp, thresholdCacheHit)
	}
}

// =============================================================================
// 6. CACHE MISS
// =============================================================================

// BenchmarkCacheMiss benchmarks exact cache lookups that result in a miss.
// Uses CacheManager.Lookup() on queries not in cache (SHA-256 hash + map lookup + miss path).
// Threshold: 100us/op (predicted ~20us for hash + map lookup miss).
func BenchmarkCacheMiss(b *testing.B) {
	cm := cache.NewCacheManager(nil, nil)

	// Do NOT populate cache -- all lookups will miss
	queries := []string{
		"query that does not exist 1",
		"query that does not exist 2",
		"query that does not exist 3",
		"query that does not exist 4",
		"query that does not exist 5",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		_, _ = cm.Lookup(q)
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdCacheMiss {
		b.Fatalf("CacheMiss exceeded threshold: %dns/op > %dns", nsPerOp, thresholdCacheMiss)
	}
}

// =============================================================================
// 7. HMAC COMPUTE
// =============================================================================

// BenchmarkHMACCompute benchmarks HMAC-SHA256 computation, which is the same
// algorithm used by AuditProtector.computeHash() for audit log integrity.
// Threshold: 200us/op (predicted ~50us for HMAC-SHA256 on typical audit data).
func BenchmarkHMACCompute(b *testing.B) {
	// Use a realistic 32-byte key (same size as MinHMACKeyLength)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}

	// Simulate typical audit event data (~500 bytes JSON)
	data := []byte(`{"timestamp":"2025-01-15T10:30:00Z","event_type":"QUERY","session_id":"sess_abc123","user_id":"user_001","tier":"local","query":"how does the garbage collector work","tokens":150,"cost_cents":0.0,"success":true,"metadata":{"source":"benchmark","classification":"UNCLASSIFIED"}}`)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mac := hmac.New(sha256.New, key)
		mac.Write(data)
		_ = mac.Sum(nil)
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdHMACCompute {
		b.Fatalf("HMACCompute exceeded threshold: %dns/op > %dns", nsPerOp, thresholdHMACCompute)
	}
}

// =============================================================================
// 8. TLS CIPHER VALIDATION
// =============================================================================

// BenchmarkTLSCipherValidation benchmarks checking whether a cipher suite is
// in the approved list and not in the weak list. This mirrors the validation
// logic used in transport.go and crypto.go for SC-8/SC-13 compliance.
// Threshold: 5us/op (predicted ~1us for slice + map lookups).
func BenchmarkTLSCipherValidation(b *testing.B) {
	// Pre-fetch the approved and weak cipher suite lists
	approvedSuites := security.GetApprovedCipherSuites()
	weakSuites := security.WeakCipherSuites

	// Test cipher suites: mix of approved, weak, and unknown
	testSuites := []uint16{
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,   // approved
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, // approved
		tls.TLS_RSA_WITH_RC4_128_SHA,                 // weak
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,            // weak
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,   // approved
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		suite := testSuites[i%len(testSuites)]

		// Check if approved (linear scan, same as production code)
		approved := false
		for _, s := range approvedSuites {
			if s == suite {
				approved = true
				break
			}
		}

		// Check if weak (map lookup, same as production code)
		_, weak := weakSuites[suite]

		// Combine result to prevent dead code elimination
		_ = approved && !weak
	}
	b.StopTimer()

	elapsed := b.Elapsed()
	nsPerOp := elapsed.Nanoseconds() / int64(b.N)
	b.ReportMetric(float64(nsPerOp), "ns/op-actual")
	if nsPerOp > thresholdTLSCipherValidation {
		b.Fatalf("TLSCipherValidation exceeded threshold: %dns/op > %dns", nsPerOp, thresholdTLSCipherValidation)
	}
}

// =============================================================================
// TEST MAIN - Suppress audit logger side effects
// =============================================================================

func TestMain(m *testing.M) {
	// Suppress audit logger initialization side effects during benchmarks
	// by setting the global logger to a temp dir logger
	tmpDir, err := os.MkdirTemp("", "rigrun-bench-*")
	if err == nil {
		auditPath := filepath.Join(tmpDir, "bench_audit.log")
		logger, logErr := security.NewAuditLogger(auditPath)
		if logErr == nil {
			logger.SetHaltOnFailure(false)
			security.SetGlobalAuditLogger(logger)
			defer logger.Close()
		}
		defer os.RemoveAll(tmpDir)
	}

	os.Exit(m.Run())
}
