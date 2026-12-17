// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 AU-6: Audit Review.
package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// AUDIT REVIEWER CREATION AND CONFIGURATION
// =============================================================================

func TestNewAuditReviewer(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test_audit.log")
	if r == nil {
		t.Fatal("NewAuditReviewer returned nil")
	}
	thresholds := r.GetAlertThresholds()
	if thresholds.FailedLoginThreshold != DefaultFailedLoginThreshold {
		t.Errorf("FailedLoginThreshold = %d, want %d",
			thresholds.FailedLoginThreshold, DefaultFailedLoginThreshold)
	}
	if thresholds.PrivEscalationThreshold != DefaultPrivEscalationThreshold {
		t.Errorf("PrivEscalationThreshold = %d, want %d",
			thresholds.PrivEscalationThreshold, DefaultPrivEscalationThreshold)
	}
	if thresholds.ConfigChangeThreshold != DefaultConfigChangeThreshold {
		t.Errorf("ConfigChangeThreshold = %d, want %d",
			thresholds.ConfigChangeThreshold, DefaultConfigChangeThreshold)
	}
	if thresholds.TimeWindowMinutes != DefaultTimeWindowMinutes {
		t.Errorf("TimeWindowMinutes = %d, want %d",
			thresholds.TimeWindowMinutes, DefaultTimeWindowMinutes)
	}
}

func TestSetAlertThresholds(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test_audit.log")
	custom := AlertThresholds{
		FailedLoginThreshold:    10,
		PrivEscalationThreshold: 5,
		ConfigChangeThreshold:   20,
		TimeWindowMinutes:       30,
		UnusualHourStart:        23,
		UnusualHourEnd:          5,
	}
	r.SetAlertThresholds(custom)
	got := r.GetAlertThresholds()
	if got.FailedLoginThreshold != 10 {
		t.Errorf("FailedLoginThreshold = %d, want 10", got.FailedLoginThreshold)
	}
	if got.UnusualHourStart != 23 {
		t.Errorf("UnusualHourStart = %d, want 23", got.UnusualHourStart)
	}
}

func TestDefaultAlertThresholdsValues(t *testing.T) {	t.Parallel()

	d := DefaultAlertThresholds()
	if d.FailedLoginThreshold != 5 {
		t.Errorf("FailedLoginThreshold = %d, want 5", d.FailedLoginThreshold)
	}
	if d.UnusualHourStart != 22 {
		t.Errorf("UnusualHourStart = %d, want 22", d.UnusualHourStart)
	}
	if d.UnusualHourEnd != 6 {
		t.Errorf("UnusualHourEnd = %d, want 6", d.UnusualHourEnd)
	}
}

// =============================================================================
// ANOMALY DETECTION TESTS
// =============================================================================

func TestAnalyzeLogsWithEmptyFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	r := NewAuditReviewer(logPath)
	result, err := r.AnalyzeLogs(24 * time.Hour)
	if err != nil {
		t.Fatalf("AnalyzeLogs failed: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	if result.TotalEvents != 0 {
		t.Errorf("TotalEvents = %d, want 0", result.TotalEvents)
	}
}

func TestAnalyzeLogsMissingFile(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/nonexistent/path/audit.log")
	_, err := r.AnalyzeLogs(24 * time.Hour)
	if err == nil {
		t.Error("AnalyzeLogs should fail for missing file")
	}
}

func TestDetectAnomaliesCallsAnalyzeLogs(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	result, err := r.DetectAnomalies()
	if err != nil {
		t.Fatalf("DetectAnomalies failed: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
}

func TestIsUnusualHourOvernightRange(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	r.SetAlertThresholds(AlertThresholds{
		UnusualHourStart: 22,
		UnusualHourEnd:   6,
	})
	tests := []struct {
		hour     int
		unusual  bool
	}{
		{23, true},
		{0, true},
		{3, true},
		{5, true},
		{6, false},
		{12, false},
		{21, false},
		{22, true},
	}
	for _, tt := range tests {
		got := r.isUnusualHour(tt.hour)
		if got != tt.unusual {
			t.Errorf("isUnusualHour(%d) = %v, want %v", tt.hour, got, tt.unusual)
		}
	}
}

func TestIsUnusualHourSameDayRange(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	r.SetAlertThresholds(AlertThresholds{
		UnusualHourStart: 1,
		UnusualHourEnd:   5,
	})
	tests := []struct {
		hour    int
		unusual bool
	}{
		{0, false},
		{1, true},
		{3, true},
		{4, true},
		{5, false},
		{12, false},
		{23, false},
	}
	for _, tt := range tests {
		got := r.isUnusualHour(tt.hour)
		if got != tt.unusual {
			t.Errorf("isUnusualHour(%d) = %v, want %v", tt.hour, got, tt.unusual)
		}
	}
}

// =============================================================================
// ALERT MANAGEMENT TESTS
// =============================================================================

func TestGetAlertsEmpty(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	alerts := r.GetAlerts(false)
	if len(alerts) != 0 {
		t.Errorf("expected 0 alerts initially, got %d", len(alerts))
	}
}

func TestAcknowledgeAlertNotFound(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	err := r.AcknowledgeAlert("ALT-99999999-0001")
	if err == nil {
		t.Error("AcknowledgeAlert should fail for nonexistent alert")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should mention not found, got: %v", err)
	}
}

func TestAcknowledgeAlertSuccess(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	// Manually inject an alert for testing
	r.mu.Lock()
	r.alerts = append(r.alerts, AuditAlert{
		ID:           "ALT-20250101-0001",
		Severity:     SeverityHigh,
		EventType:    "TEST_ALERT",
		Message:      "Test alert",
		Acknowledged: false,
	})
	r.mu.Unlock()

	err := r.AcknowledgeAlert("ALT-20250101-0001")
	if err != nil {
		t.Fatalf("AcknowledgeAlert failed: %v", err)
	}

	alerts := r.GetAlerts(false)
	found := false
	for _, a := range alerts {
		if a.ID == "ALT-20250101-0001" {
			found = true
			if !a.Acknowledged {
				t.Error("alert should be acknowledged")
			}
		}
	}
	if !found {
		t.Error("alert not found after acknowledge")
	}
}

func TestAlertIDFormat(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	id := r.generateAlertID()
	if !strings.HasPrefix(id, "ALT-") {
		t.Errorf("alert ID should start with ALT-, got: %s", id)
	}
	parts := strings.Split(id, "-")
	if len(parts) != 3 {
		t.Errorf("alert ID should have 3 parts, got: %s", id)
	}
}

// =============================================================================
// SIEM EXPORT TESTS
// =============================================================================

func TestExportLogsJSON(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	data, err := r.ExportLogs("json", 24*time.Hour)
	if err != nil {
		t.Fatalf("ExportLogs json failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("JSON export should not be empty")
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("JSON export is not valid JSON: %v", err)
	}
	if parsed["format"] != "rigrun-siem-export-v1" {
		t.Errorf("format = %v, want rigrun-siem-export-v1", parsed["format"])
	}
}

func TestExportLogsCSV(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	data, err := r.ExportLogs("csv", 24*time.Hour)
	if err != nil {
		t.Fatalf("ExportLogs csv failed: %v", err)
	}
	// CSV should have header line
	lines := strings.Split(string(data), "\n")
	if len(lines) < 1 {
		t.Fatal("CSV export should have at least header")
	}
	header := lines[0]
	// Check user_id column is present in header
	if !strings.Contains(header, "user_id") {
		t.Error("CSV header should contain user_id column")
	}
	if !strings.Contains(header, "timestamp") {
		t.Error("CSV header should contain timestamp column")
	}
	if !strings.Contains(header, "event_type") {
		t.Error("CSV header should contain event_type column")
	}
}

func TestExportLogsSyslog(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	data, err := r.ExportLogs("syslog", 24*time.Hour)
	if err != nil {
		t.Fatalf("ExportLogs syslog failed: %v", err)
	}
	// Empty log should produce empty syslog export
	if data == nil {
		t.Fatal("syslog export should not be nil")
	}
}

func TestExportLogsCEF(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	data, err := r.ExportLogs("cef", 24*time.Hour)
	if err != nil {
		t.Fatalf("ExportLogs cef failed: %v", err)
	}
	if data == nil {
		t.Fatal("CEF export should not be nil")
	}
}

func TestExportLogsUnsupportedFormat(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	r := NewAuditReviewer(logPath)
	_, err = r.ExportLogs("xml", 24*time.Hour)
	if err == nil {
		t.Error("ExportLogs should fail for unsupported format")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("error should mention unsupported, got: %v", err)
	}
}

func TestGenerateReportJSON(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	data, err := r.GenerateReport("json", 24*time.Hour)
	if err != nil {
		t.Fatalf("GenerateReport json failed: %v", err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("report JSON is invalid: %v", err)
	}
	if parsed["format"] != "rigrun-audit-report-v1" {
		t.Errorf("format = %v, want rigrun-audit-report-v1", parsed["format"])
	}
}

func TestGenerateReportCSV(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	data, err := r.GenerateReport("csv", 24*time.Hour)
	if err != nil {
		t.Fatalf("GenerateReport csv failed: %v", err)
	}
	header := strings.Split(string(data), "\n")[0]
	if !strings.Contains(header, "user_id") {
		t.Error("CSV report header should contain user_id")
	}
}

func TestGenerateReportText(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	data, err := r.GenerateReport("text", 24*time.Hour)
	if err != nil {
		t.Fatalf("GenerateReport text failed: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "AUDIT COMPLIANCE REPORT") {
		t.Error("text report should contain header")
	}
	if !strings.Contains(text, "SUMMARY") {
		t.Error("text report should contain SUMMARY section")
	}
}

func TestGenerateReportUnsupported(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	_, err := r.GenerateReport("yaml", 24*time.Hour)
	if err == nil {
		t.Error("GenerateReport should fail for unsupported format")
	}
}

func TestAuditEntryUserIDField(t *testing.T) {	t.Parallel()

	entry := auditEntry{
		Timestamp: time.Now(),
		EventType: "LOGIN",
		SessionID: "sess-001",
		UserID:    "admin@example.com",
		Status:    "success",
	}
	if entry.UserID != "admin@example.com" {
		t.Errorf("UserID = %q, want admin@example.com", entry.UserID)
	}
}

func TestReadAuditEntriesMissingFile(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/nonexistent/audit.log")
	_, err := r.readAuditEntries(time.Time{}, time.Now())
	if err == nil {
		t.Error("readAuditEntries should fail for missing file")
	}
}

func TestReadAuditEntriesEmptyFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	entries, err := r.readAuditEntries(time.Time{}, time.Now())
	if err != nil {
		t.Fatalf("readAuditEntries failed: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected 0 entries, got %d", len(entries))
	}
}

func TestCorrelateEventsMissingFile(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/nonexistent/audit.log")
	_, err := r.CorrelateEvents()
	if err == nil {
		t.Error("CorrelateEvents should fail for missing file")
	}
}

func TestCorrelateEventsEmptyFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	correlations, err := r.CorrelateEvents()
	if err != nil {
		t.Fatalf("CorrelateEvents failed: %v", err)
	}
	if len(correlations) != 0 {
		t.Errorf("expected 0 correlations, got %d", len(correlations))
	}
}

func TestSearchLogsMissingFile(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/nonexistent/audit.log")
	_, err := r.SearchLogs("test")
	if err == nil {
		t.Error("SearchLogs should fail for missing file")
	}
}

func TestSearchLogsEmptyFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	results, err := r.SearchLogs("LOGIN")
	if err != nil {
		t.Fatalf("SearchLogs failed: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestGenerateStatisticsEmpty(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	stats := r.generateStatistics([]auditEntry{})
	if stats.TotalEvents != 0 {
		t.Errorf("TotalEvents = %d, want 0", stats.TotalEvents)
	}
	if stats.UniqueSessions != 0 {
		t.Errorf("UniqueSessions = %d, want 0", stats.UniqueSessions)
	}
}

func TestGenerateStatisticsWithEntries(t *testing.T) {	t.Parallel()

	r := NewAuditReviewer("/tmp/test.log")
	entries := []auditEntry{
		{Timestamp: time.Now(), EventType: "LOGIN", SessionID: "sess-001", UserID: "user1", Status: "success"},
		{Timestamp: time.Now(), EventType: "QUERY", SessionID: "sess-001", UserID: "user1", Status: "success"},
		{Timestamp: time.Now(), EventType: "LOGIN", SessionID: "sess-002", UserID: "user2", Status: "error: bad password"},
	}
	stats := r.generateStatistics(entries)
	if stats.TotalEvents != 3 {
		t.Errorf("TotalEvents = %d, want 3", stats.TotalEvents)
	}
	if stats.UniqueSessions != 2 {
		t.Errorf("UniqueSessions = %d, want 2", stats.UniqueSessions)
	}
	if stats.SuccessCount != 2 {
		t.Errorf("SuccessCount = %d, want 2", stats.SuccessCount)
	}
	if stats.ErrorCount != 1 {
		t.Errorf("ErrorCount = %d, want 1", stats.ErrorCount)
	}
}

func TestSetGlobalAuditReviewer(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")
	_ = os.WriteFile(logPath, []byte(""), 0644)
	r := NewAuditReviewer(logPath)
	SetGlobalAuditReviewer(r)
}

func TestAnalysisResultStructure(t *testing.T) {	t.Parallel()

	result := &AnalysisResult{
		StartTime:       time.Now().Add(-1 * time.Hour),
		EndTime:         time.Now(),
		TotalEvents:     42,
		TriggeredAlerts: make([]AuditAlert, 0),
		Findings:        []string{"finding 1"},
	}
	if result.TotalEvents != 42 {
		t.Errorf("TotalEvents = %d, want 42", result.TotalEvents)
	}
	if len(result.Findings) != 1 {
		t.Errorf("Findings len = %d, want 1", len(result.Findings))
	}
}

func TestAuditAlertStructure(t *testing.T) {	t.Parallel()

	alert := AuditAlert{
		ID:           "ALT-20250101-0001",
		Timestamp:    time.Now(),
		Severity:     SeverityCritical,
		EventType:    "FAILED_LOGIN_SPIKE",
		Message:      "too many failed logins",
		EventCount:   15,
		TimeWindow:   time.Hour,
		Acknowledged: false,
		Details:      map[string]string{"threshold": "5"},
	}
	if alert.Severity != SeverityCritical {
		t.Errorf("Severity = %q, want critical", alert.Severity)
	}
	if alert.EventCount != 15 {
		t.Errorf("EventCount = %d, want 15", alert.EventCount)
	}
}
