// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 RA-5: Vulnerability Scanning.
package security

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// SCANNER CREATION AND INITIAL STATE
// =============================================================================

func TestNewVulnScanner(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()
	if vs == nil {
		t.Fatal("NewVulnScanner returned nil")
	}

	// Verify initial state is empty
	vulns := vs.GetVulnerabilities()
	if len(vulns) != 0 {
		t.Errorf("GetVulnerabilities returned %d, want 0 on new scanner", len(vulns))
	}

	lastScan := vs.GetLastScanTime()
	if !lastScan.IsZero() {
		t.Errorf("GetLastScanTime = %v, want zero time on new scanner", lastScan)
	}

	summary := vs.GetScanSummary()
	if len(summary) != 0 {
		t.Errorf("GetScanSummary returned %d entries, want 0 on new scanner", len(summary))
	}
}

// =============================================================================
// VULNERABILITY FILTERING
// =============================================================================

func TestVulnFilteringBySeverityAndComponent(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	// Manually add vulnerabilities for testing
	vs.mu.Lock()
	vs.vulnerabilities = append(vs.vulnerabilities,
		Vulnerability{
			ID:           "TEST-001",
			Severity:     SeverityCritical,
			Component:    "TestComponent",
			Description:  "Critical test vulnerability",
			DiscoveredAt: time.Now(),
		},
		Vulnerability{
			ID:           "TEST-002",
			Severity:     SeverityHigh,
			Component:    "OtherComponent",
			Description:  "High test vulnerability",
			DiscoveredAt: time.Now(),
		},
		Vulnerability{
			ID:           "TEST-003",
			Severity:     SeverityCritical,
			Component:    "TestComponent",
			Description:  "Another critical test vulnerability",
			DiscoveredAt: time.Now(),
		},
	)
	vs.mu.Unlock()

	// Filter by severity
	critical := vs.GetVulnBySeverity(SeverityCritical)
	if len(critical) != 2 {
		t.Errorf("GetVulnBySeverity(Critical) returned %d, want 2", len(critical))
	}

	high := vs.GetVulnBySeverity(SeverityHigh)
	if len(high) != 1 {
		t.Errorf("GetVulnBySeverity(High) returned %d, want 1", len(high))
	}

	// Empty filter
	low := vs.GetVulnBySeverity(SeverityLow)
	if len(low) != 0 {
		t.Errorf("GetVulnBySeverity(Low) returned %d, want 0", len(low))
	}

	// Filter by component
	testComp := vs.GetVulnByComponent("TestComponent")
	if len(testComp) != 2 {
		t.Errorf("GetVulnByComponent(TestComponent) returned %d, want 2", len(testComp))
	}

	// Component filter is case-insensitive substring match
	testCompLower := vs.GetVulnByComponent("testcomponent")
	if len(testCompLower) != 2 {
		t.Errorf("GetVulnByComponent(testcomponent) returned %d, want 2 (case-insensitive)", len(testCompLower))
	}

	// No matching component
	noMatch := vs.GetVulnByComponent("NonexistentComponent")
	if len(noMatch) != 0 {
		t.Errorf("GetVulnByComponent(NonexistentComponent) returned %d, want 0", len(noMatch))
	}

	// Verify GetScanSummary counts
	summary := vs.GetScanSummary()
	if summary[SeverityCritical] != 2 {
		t.Errorf("summary[Critical] = %d, want 2", summary[SeverityCritical])
	}
	if summary[SeverityHigh] != 1 {
		t.Errorf("summary[High] = %d, want 1", summary[SeverityHigh])
	}
}

// =============================================================================
// CLEAR VULNERABILITIES
// =============================================================================

func TestClearVulnerabilities(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	// Add some vulnerabilities
	vs.mu.Lock()
	vs.vulnerabilities = append(vs.vulnerabilities,
		Vulnerability{ID: "V-1", Severity: SeverityHigh, DiscoveredAt: time.Now()},
		Vulnerability{ID: "V-2", Severity: SeverityLow, DiscoveredAt: time.Now()},
	)
	vs.mu.Unlock()

	if len(vs.GetVulnerabilities()) != 2 {
		t.Fatal("expected 2 vulnerabilities before clear")
	}

	vs.ClearVulnerabilities()

	if len(vs.GetVulnerabilities()) != 0 {
		t.Errorf("GetVulnerabilities returned %d after Clear, want 0", len(vs.GetVulnerabilities()))
	}

	summary := vs.GetScanSummary()
	if len(summary) != 0 {
		t.Errorf("GetScanSummary returned %d entries after Clear, want 0", len(summary))
	}
}

// =============================================================================
// EXPORT REPORTS
// =============================================================================

func TestExportReportJSON(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	// Add a vulnerability
	vs.mu.Lock()
	vs.vulnerabilities = append(vs.vulnerabilities, Vulnerability{
		ID:           "EXP-001",
		Severity:     SeverityMedium,
		Component:    "ExportTest",
		Description:  "Test vulnerability for export",
		DiscoveredAt: time.Now(),
	})
	vs.mu.Unlock()

	var buf bytes.Buffer
	err := vs.ExportReport("json", &buf)
	if err != nil {
		t.Fatalf("ExportReport(json) error: %v", err)
	}

	output := buf.String()
	if output == "" {
		t.Fatal("ExportReport(json) produced empty output")
	}

	// Verify it is valid JSON
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("ExportReport(json) produced invalid JSON: %v", err)
	}

	// Check expected fields exist
	if _, ok := parsed["scan_time"]; !ok {
		t.Error("JSON report missing 'scan_time' field")
	}
	if _, ok := parsed["total_count"]; !ok {
		t.Error("JSON report missing 'total_count' field")
	}
	if _, ok := parsed["vulnerabilities"]; !ok {
		t.Error("JSON report missing 'vulnerabilities' field")
	}
	totalCount, ok := parsed["total_count"].(float64)
	if !ok || int(totalCount) != 1 {
		t.Errorf("JSON report total_count = %v, want 1", parsed["total_count"])
	}
}

func TestExportReportCSV(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	// Add a vulnerability
	vs.mu.Lock()
	vs.vulnerabilities = append(vs.vulnerabilities, Vulnerability{
		ID:           "CSV-001",
		Severity:     SeverityLow,
		Component:    "CSVTest",
		Description:  "Test for CSV export",
		DiscoveredAt: time.Now(),
	})
	vs.mu.Unlock()

	var buf bytes.Buffer
	err := vs.ExportReport("csv", &buf)
	if err != nil {
		t.Fatalf("ExportReport(csv) error: %v", err)
	}

	output := buf.String()
	if output == "" {
		t.Fatal("ExportReport(csv) produced empty output")
	}

	// Verify header row
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 2 {
		t.Fatalf("ExportReport(csv) produced %d lines, want at least 2 (header + data)", len(lines))
	}

	header := lines[0]
	if !strings.Contains(header, "ID") || !strings.Contains(header, "Severity") {
		t.Errorf("CSV header missing expected fields: %q", header)
	}

	// Verify data row contains our vulnerability
	dataRow := lines[1]
	if !strings.Contains(dataRow, "CSV-001") {
		t.Errorf("CSV data row missing vulnerability ID: %q", dataRow)
	}
}

func TestExportReportInvalidFormat(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	var buf bytes.Buffer
	err := vs.ExportReport("invalid", &buf)
	if err == nil {
		t.Error("ExportReport(invalid) expected error, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported format") {
		t.Errorf("error message = %q, want it to contain 'unsupported format'", err.Error())
	}
}

// =============================================================================
// TLS CONFIG SCAN
// =============================================================================

func TestScanTLSConfig(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	vulns, err := vs.ScanTLSConfig()
	if err != nil {
		t.Fatalf("ScanTLSConfig error: %v", err)
	}

	// ScanTLSConfig checks default tls.Config which has MinVersion=0 (below TLS 1.2),
	// so it should flag at least TLS-001
	if len(vulns) == 0 {
		t.Error("ScanTLSConfig returned no vulnerabilities; expected TLS-001 for default config")
	}

	foundTLS001 := false
	for _, v := range vulns {
		if v.ID == "TLS-001" {
			foundTLS001 = true
			if v.Severity != SeverityHigh {
				t.Errorf("TLS-001 severity = %q, want %q", v.Severity, SeverityHigh)
			}
		}
	}
	if !foundTLS001 {
		t.Error("expected TLS-001 vulnerability for default TLS config")
	}
}

// =============================================================================
// SCAN CONFIG (CONFIG FILE SCANNING)
// =============================================================================

func TestScanConfigNoFile(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	// ScanConfig should not panic even if no config file exists
	vulns, err := vs.ScanConfig()
	if err != nil {
		t.Fatalf("ScanConfig returned unexpected error: %v", err)
	}
	// When no config file is found, it returns nil, nil
	_ = vulns
}

// =============================================================================
// SORT BY SEVERITY
// =============================================================================

func TestSortBySeverity(t *testing.T) {	t.Parallel()

	vulns := []Vulnerability{
		{ID: "V-1", Severity: SeverityLow},
		{ID: "V-2", Severity: SeverityCritical},
		{ID: "V-3", Severity: SeverityMedium},
		{ID: "V-4", Severity: SeverityHigh},
		{ID: "V-5", Severity: "info"},
	}

	SortBySeverity(vulns)

	expectedOrder := []string{SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow, "info"}
	for i, v := range vulns {
		if v.Severity != expectedOrder[i] {
			t.Errorf("vulns[%d].Severity = %q, want %q", i, v.Severity, expectedOrder[i])
		}
	}
}

// =============================================================================
// VULNERABILITY TIMESTAMP
// =============================================================================

func TestVulnerabilityTimestamp(t *testing.T) {	t.Parallel()

	now := time.Date(2025, 6, 15, 10, 30, 45, 0, time.UTC)
	v := Vulnerability{
		ID:           "TS-001",
		DiscoveredAt: now,
	}

	ts := v.Timestamp()
	expected := "2025-06-15 10:30:45"
	if ts != expected {
		t.Errorf("Timestamp() = %q, want %q", ts, expected)
	}
}

// =============================================================================
// CVSS TO SEVERITY CONVERSION
// =============================================================================

func TestCvssToSeverity(t *testing.T) {	t.Parallel()

	vs := NewVulnScanner()

	tests := []struct {
		cvss     float64
		expected string
	}{
		{9.5, SeverityCritical},
		{9.0, SeverityCritical},
		{7.0, SeverityHigh},
		{8.5, SeverityHigh},
		{4.0, SeverityMedium},
		{6.9, SeverityMedium},
		{0.1, SeverityLow},
		{3.9, SeverityLow},
		{0.0, "info"},
	}

	for _, tc := range tests {
		got := vs.cvssToSeverity(tc.cvss)
		if got != tc.expected {
			t.Errorf("cvssToSeverity(%.1f) = %q, want %q", tc.cvss, got, tc.expected)
		}
	}
}
