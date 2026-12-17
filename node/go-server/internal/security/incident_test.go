// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
// incident_test.go - Tests for NIST 800-53 IR-4/IR-6 incident management
// and automated response capabilities.
//
// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/config"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestIncidentManager creates an IncidentManager for testing that writes
// to a temporary directory and uses the provided auto-response config.
func newTestIncidentManager(t *testing.T, autoResp config.IncidentAutoResponse) *IncidentManager {
	t.Helper()
	tmpDir := t.TempDir()
	incidentFile := filepath.Join(tmpDir, "incidents.json")

	m := &IncidentManager{
		incidentFile: incidentFile,
		incidents:    make([]Incident, 0),
		shutdownChan: make(chan struct{}),
		autoResponse: autoResp,
	}
	return m
}

// reportIncidentLocked creates and persists an incident with the lock held,
// including auto-response evaluation. This mirrors Report() but allows
// controlling the CreatedAt time for threshold window tests.
func reportIncidentAt(t *testing.T, m *IncidentManager, severity, category, desc string, createdAt time.Time) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()

	id := m.generateID()
	incident := Incident{
		ID:          id,
		CreatedAt:   createdAt,
		ReportedBy:  "test-user",
		Severity:    strings.ToLower(severity),
		Category:    strings.ToLower(category),
		Description: desc,
		Status:      StatusOpen,
		AuditTrail: []IncidentEvent{
			{
				Timestamp: createdAt,
				Action:    "CREATED",
				User:      "test-user",
				Details:   "test incident",
			},
		},
	}
	m.incidents = append(m.incidents, incident)
	// Skip save for tests (no need to write to disk)
	m.evaluateAutoResponse(&incident)
}

// =============================================================================
// IR-4: AUTOMATED RESPONSE TESTS
// =============================================================================

// TestCriticalIncidentTriggersReadOnly verifies that a CRITICAL incident
// with CriticalAction="read_only" transitions the system to read-only mode.
func TestCriticalIncidentTriggersReadOnly(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "read_only",
		CriticalThreshold:  10, // High threshold so threshold-based shutdown doesn't trigger
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	// Verify not read-only initially
	if m.IsReadOnly() {
		t.Fatal("expected IsReadOnly() == false before any incident")
	}

	// Report a CRITICAL incident using the public API
	_, err := m.Report(SeverityCritical, CategorySecurity, "Test critical incident")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	// Verify system is now read-only
	if !m.IsReadOnly() {
		t.Fatal("expected IsReadOnly() == true after CRITICAL incident with read_only action")
	}
}

// TestCriticalThresholdTriggersShutdown verifies that when the number of
// CRITICAL incidents within the configured window reaches the threshold,
// the shutdown channel is closed.
func TestCriticalThresholdTriggersShutdown(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only", // Don't trigger immediate shutdown
		CriticalThreshold:  3,
		CriticalWindowSecs: 300, // 5 minutes
		HighAction:         "notify_only",
	})

	now := time.Now()

	// Report 2 CRITICAL incidents -- should NOT trigger shutdown
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "critical-1", now.Add(-2*time.Minute))
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "critical-2", now.Add(-1*time.Minute))

	// Verify shutdown channel is still open
	select {
	case <-m.ShutdownChan():
		t.Fatal("shutdown channel should NOT be closed after 2 CRITICAL incidents (threshold=3)")
	default:
		// Expected: channel still open
	}

	// Report 3rd CRITICAL incident -- should trigger shutdown
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "critical-3", now)

	// Verify shutdown channel is now closed
	select {
	case <-m.ShutdownChan():
		// Expected: channel is closed
	default:
		t.Fatal("shutdown channel should be closed after 3 CRITICAL incidents (threshold=3)")
	}
}

// TestCriticalThresholdWindowExpiry verifies that CRITICAL incidents
// outside the time window are not counted toward the threshold.
func TestCriticalThresholdWindowExpiry(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  3,
		CriticalWindowSecs: 300, // 5 minutes
		HighAction:         "notify_only",
	})

	now := time.Now()

	// Report 2 CRITICAL incidents outside the window (>5 min ago)
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "old-1", now.Add(-10*time.Minute))
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "old-2", now.Add(-8*time.Minute))

	// Report 2 within the window -- still below threshold of 3
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "recent-1", now.Add(-2*time.Minute))
	reportIncidentAt(t, m, SeverityCritical, CategorySecurity, "recent-2", now)

	// Verify shutdown NOT triggered (only 2 within window, need 3)
	select {
	case <-m.ShutdownChan():
		t.Fatal("shutdown should NOT trigger -- only 2 CRITICAL incidents within window")
	default:
		// Expected
	}
}

// TestHighIncidentTerminateSessions verifies that a HIGH incident with
// HighAction="terminate_sessions" logs the session termination action.
func TestHighIncidentTerminateSessions(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "read_only",
		CriticalThreshold:  10,
		CriticalWindowSecs: 300,
		HighAction:         "terminate_sessions",
	})

	// Report a HIGH incident
	_, err := m.Report(SeverityHigh, CategorySecurity, "Test high incident")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	// Verify system is NOT read-only (that's only for CRITICAL)
	if m.IsReadOnly() {
		t.Fatal("expected IsReadOnly() == false after HIGH incident")
	}

	// The terminateAllSessions() call is a placeholder that logs.
	// We verify it didn't panic and the incident was recorded.
	incidents, err := m.List(IncidentFilter{Severity: SeverityHigh})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(incidents) != 1 {
		t.Fatalf("expected 1 HIGH incident, got %d", len(incidents))
	}
}

// TestWebhookSendsHMACSignedPOST verifies that the auto-response webhook
// sends an HTTP POST with a correct HMAC-SHA256 signature in the
// X-Webhook-Signature header.
func TestWebhookSendsHMACSignedPOST(t *testing.T) {
	t.Parallel()
	hmacKey := "test-secret-key-for-webhook-hmac"
	var (
		receivedBody      []byte
		receivedSignature string
		receivedMethod    string
		mu                sync.Mutex
		done              = make(chan struct{})
	)

	// Start a test HTTP server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		receivedMethod = r.Method
		receivedSignature = r.Header.Get("X-Webhook-Signature")
		body, _ := io.ReadAll(r.Body)
		receivedBody = body
		w.WriteHeader(http.StatusOK)
		close(done)
	}))
	defer server.Close()

	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  10,
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
		WebhookURL:         server.URL,
		WebhookHMACKey:     hmacKey,
	})

	// Report an incident which will trigger the webhook
	_, err := m.Report(SeverityCritical, CategorySecurity, "Webhook test incident")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	// Wait for webhook to be received (with timeout)
	select {
	case <-done:
		// Received
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for webhook delivery")
	}

	mu.Lock()
	defer mu.Unlock()

	// Verify HTTP method
	if receivedMethod != http.MethodPost {
		t.Fatalf("expected POST method, got %s", receivedMethod)
	}

	// Verify the body is valid JSON with expected fields
	var payload map[string]interface{}
	if err := json.Unmarshal(receivedBody, &payload); err != nil {
		t.Fatalf("webhook body is not valid JSON: %v", err)
	}
	if payload["severity"] != SeverityCritical {
		t.Fatalf("expected severity=%q in payload, got %v", SeverityCritical, payload["severity"])
	}

	// Verify HMAC signature
	mac := hmac.New(sha256.New, []byte(hmacKey))
	mac.Write(receivedBody)
	expectedSig := hex.EncodeToString(mac.Sum(nil))

	if receivedSignature != expectedSig {
		t.Fatalf("HMAC signature mismatch:\n  got:      %s\n  expected: %s", receivedSignature, expectedSig)
	}
}

// TestIsReadOnlyReturnsTrueAfterCritical verifies the IsReadOnly() accessor
// reflects the correct state before and after a CRITICAL incident.
func TestIsReadOnlyReturnsTrueAfterCritical(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "read_only",
		CriticalThreshold:  10,
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	// Before any incident
	if m.IsReadOnly() {
		t.Fatal("IsReadOnly() should be false initially")
	}

	// Report CRITICAL
	_, err := m.Report(SeverityCritical, CategorySecurity, "IsReadOnly test")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	// After CRITICAL incident
	if !m.IsReadOnly() {
		t.Fatal("IsReadOnly() should be true after CRITICAL incident")
	}

	// ClearReadOnly should reset it
	m.ClearReadOnly()
	if m.IsReadOnly() {
		t.Fatal("IsReadOnly() should be false after ClearReadOnly()")
	}
}

// TestNotifyOnlyDoesNotTriggerActions verifies that "notify_only" actions
// do not transition to read-only or trigger shutdown.
func TestNotifyOnlyDoesNotTriggerActions(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  100, // Very high threshold
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	// Report both CRITICAL and HIGH incidents
	_, err := m.Report(SeverityCritical, CategorySecurity, "notify only critical")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}
	_, err = m.Report(SeverityHigh, CategorySecurity, "notify only high")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	// Neither should trigger read-only or shutdown
	if m.IsReadOnly() {
		t.Fatal("notify_only should not trigger read-only mode")
	}
	select {
	case <-m.ShutdownChan():
		t.Fatal("notify_only should not trigger shutdown")
	default:
		// Expected
	}
}

// TestShutdownActionOnCritical verifies that CriticalAction="shutdown"
// immediately closes the shutdown channel on the first CRITICAL incident.
func TestShutdownActionOnCritical(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "shutdown",
		CriticalThreshold:  100, // High threshold -- immediate action should fire first
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	_, err := m.Report(SeverityCritical, CategorySecurity, "immediate shutdown test")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	select {
	case <-m.ShutdownChan():
		// Expected: shutdown was triggered
	default:
		t.Fatal("CriticalAction=shutdown should close shutdownChan immediately")
	}
}

// TestLowMediumIncidentsNoAutoResponse verifies that LOW and MEDIUM severity
// incidents do not trigger any automatic response actions.
func TestLowMediumIncidentsNoAutoResponse(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "shutdown",
		CriticalThreshold:  1,
		CriticalWindowSecs: 300,
		HighAction:         "terminate_sessions",
	})

	// Report LOW and MEDIUM incidents
	_, err := m.Report(SeverityLow, CategorySecurity, "low severity test")
	if err != nil {
		t.Fatalf("Report(low) failed: %v", err)
	}
	_, err = m.Report(SeverityMedium, CategoryAvailability, "medium severity test")
	if err != nil {
		t.Fatalf("Report(medium) failed: %v", err)
	}

	// No auto-response should be triggered
	if m.IsReadOnly() {
		t.Fatal("LOW/MEDIUM incidents should not trigger read-only")
	}
	select {
	case <-m.ShutdownChan():
		t.Fatal("LOW/MEDIUM incidents should not trigger shutdown")
	default:
		// Expected
	}
}

// TestWebhookWithoutHMACKey verifies that when WebhookHMACKey is empty,
// the X-Webhook-Signature header is not sent.
func TestWebhookWithoutHMACKey(t *testing.T) {
	t.Parallel()
	var (
		receivedSignature string
		mu                sync.Mutex
		done              = make(chan struct{})
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		receivedSignature = r.Header.Get("X-Webhook-Signature")
		w.WriteHeader(http.StatusOK)
		close(done)
	}))
	defer server.Close()

	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  10,
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
		WebhookURL:         server.URL,
		WebhookHMACKey:     "", // No HMAC key
	})

	_, err := m.Report(SeverityCritical, CategorySecurity, "no-hmac webhook test")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for webhook")
	}

	mu.Lock()
	defer mu.Unlock()

	if receivedSignature != "" {
		t.Fatalf("expected no X-Webhook-Signature header when HMAC key is empty, got: %s", receivedSignature)
	}
}

// TestExistingIncidentFunctionalityPreserved verifies that the original
// incident lifecycle operations (report, update, resolve, close) still
// work correctly after adding auto-response.
func TestExistingIncidentFunctionalityPreserved(t *testing.T) {
	t.Parallel()
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  100,
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	// Report
	inc, err := m.Report(SeverityHigh, CategoryIntegrity, "lifecycle test")
	if err != nil {
		t.Fatalf("Report() failed: %v", err)
	}
	if inc.Status != StatusOpen {
		t.Fatalf("expected status=%q, got %q", StatusOpen, inc.Status)
	}

	// Update status
	if err := m.UpdateStatus(inc.ID, StatusInvestigating, "investigating now"); err != nil {
		t.Fatalf("UpdateStatus() failed: %v", err)
	}

	// Get and verify
	got, err := m.Get(inc.ID)
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}
	if got.Status != StatusInvestigating {
		t.Fatalf("expected status=%q, got %q", StatusInvestigating, got.Status)
	}

	// Add note
	if err := m.AddNote(inc.ID, "test note"); err != nil {
		t.Fatalf("AddNote() failed: %v", err)
	}

	// Resolve
	if err := m.Resolve(inc.ID, "fixed the issue"); err != nil {
		t.Fatalf("Resolve() failed: %v", err)
	}

	// Close
	if err := m.Close(inc.ID); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	// Verify final state
	got, err = m.Get(inc.ID)
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}
	if got.Status != StatusClosed {
		t.Fatalf("expected status=%q, got %q", StatusClosed, got.Status)
	}
	if got.Resolution != "fixed the issue" {
		t.Fatalf("expected resolution=%q, got %q", "fixed the issue", got.Resolution)
	}
	if len(got.AuditTrail) < 4 {
		t.Fatalf("expected at least 4 audit trail entries, got %d", len(got.AuditTrail))
	}

	// Verify count
	counts := m.Count()
	if counts[StatusClosed] != 1 {
		t.Fatalf("expected 1 closed incident, got %d", counts[StatusClosed])
	}
}

// TestConcurrentIncidentReporting verifies thread safety of the incident
// manager under concurrent access.
func TestConcurrentIncidentReporting(t *testing.T) {
	m := newTestIncidentManager(t, config.IncidentAutoResponse{
		CriticalAction:     "notify_only",
		CriticalThreshold:  100,
		CriticalWindowSecs: 300,
		HighAction:         "notify_only",
	})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			severity := SeverityLow
			if n%4 == 0 {
				severity = SeverityCritical
			} else if n%3 == 0 {
				severity = SeverityHigh
			}
			_, _ = m.Report(severity, CategorySecurity, "concurrent test")
		}(i)
	}
	wg.Wait()

	all, err := m.List(IncidentFilter{})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(all) != 20 {
		t.Fatalf("expected 20 incidents from concurrent reports, got %d", len(all))
	}
}

// =============================================================================
// HELPER: Suppress disk writes during tests
// =============================================================================

func init() {
	// Set HOME to a temp dir to avoid touching real incident files during tests.
	// Only applies when running tests, does not affect production.
	if os.Getenv("RIGRUN_TEST_HOME") == "" {
		tmpHome, err := os.MkdirTemp("", "rigrun-incident-test-*")
		if err == nil {
			os.Setenv("HOME", tmpHome)
			os.Setenv("USERPROFILE", tmpHome)
			// Create the .rigrun directory
			os.MkdirAll(filepath.Join(tmpHome, ".rigrun"), 0700)
		}
	}
}
