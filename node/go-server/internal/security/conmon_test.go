// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 CA-7: Continuous Monitoring.
// Covers monitor lifecycle, metric checking, threshold configuration,
// security posture, alerts, and report generation.
package security

import (
	"strings"
	"testing"
	"time"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestMonitor creates a ContinuousMonitor with minimum interval for testing.
func newTestMonitor(t *testing.T) *ContinuousMonitor {
	t.Helper()
	return NewContinuousMonitor(time.Minute)
}

// waitForMetrics polls until the monitoring loop has performed its initial check,
// replacing a fixed time.Sleep. It checks that the "failed_logins" metric has a
// non-zero LastChecked timestamp, which is set by performMonitoringCheck().
func waitForMetrics(t *testing.T, cm *ContinuousMonitor) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for monitoring metrics to be initialized")
		default:
			metric, err := cm.CheckMetric("failed_logins")
			if err == nil && metric != nil && !metric.LastChecked.IsZero() {
				return
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
}

// =============================================================================
// TESTS: MONITOR CREATION AND LIFECYCLE
// =============================================================================

func TestNewContinuousMonitor(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)
	if cm == nil {
		t.Fatal("NewContinuousMonitor returned nil")
	}

	if cm.interval < time.Minute {
		t.Errorf("expected minimum interval of 1 minute, got %v", cm.interval)
	}

	// Sub-minute interval should be clamped to 1 minute
	cmFast := NewContinuousMonitor(10 * time.Second)
	if cmFast.interval != time.Minute {
		t.Errorf("expected interval clamped to 1 minute, got %v", cmFast.interval)
	}
}

func TestMonitorLifecycle(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	// Initially not running
	if cm.IsRunning() {
		t.Fatal("expected IsRunning to be false initially")
	}

	// Start monitoring
	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}
	defer func() {
		// Cleanup: stop monitoring to avoid goroutine leak
		_ = cm.StopMonitoring()
	}()

	if !cm.IsRunning() {
		t.Fatal("expected IsRunning to be true after StartMonitoring")
	}

	// Starting again should fail
	if err := cm.StartMonitoring(); err == nil {
		t.Fatal("expected error when starting monitoring twice")
	}

	// Stop monitoring
	if err := cm.StopMonitoring(); err != nil {
		t.Fatalf("StopMonitoring failed: %v", err)
	}

	if cm.IsRunning() {
		t.Fatal("expected IsRunning to be false after StopMonitoring")
	}
}

func TestDoubleStopDoesNotPanic(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}

	// First stop should succeed
	if err := cm.StopMonitoring(); err != nil {
		t.Fatalf("first StopMonitoring failed: %v", err)
	}

	// Second stop should return error (not running) but must not panic
	err := cm.StopMonitoring()
	if err == nil {
		t.Fatal("expected error on second StopMonitoring")
	}
	// The important thing is we reached here without panicking
}

// =============================================================================
// TESTS: SECURITY POSTURE AND ALERTS
// =============================================================================

func TestGetSecurityPosture(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	// Start so metrics get initialized
	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}
	defer func() { _ = cm.StopMonitoring() }()

	// Wait for the initial monitoring check to complete
	waitForMetrics(t, cm)

	posture := cm.GetSecurityPosture()
	if posture == nil {
		t.Fatal("GetSecurityPosture returned nil")
	}

	if posture.OverallScore < 0 || posture.OverallScore > 100 {
		t.Errorf("expected score 0-100, got %d", posture.OverallScore)
	}

	if posture.Status == "" {
		t.Error("expected non-empty status")
	}

	if posture.Metrics == nil {
		t.Error("expected non-nil metrics map")
	}

	if posture.Timestamp.IsZero() {
		t.Error("expected non-zero timestamp")
	}
}

func TestGetAlertsInitiallyEmpty(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	alerts := cm.GetAlerts()
	if alerts == nil {
		t.Fatal("GetAlerts returned nil, expected empty slice")
	}
	if len(alerts) != 0 {
		t.Fatalf("expected 0 alerts initially, got %d", len(alerts))
	}
}

// =============================================================================
// TESTS: METRIC OPERATIONS
// =============================================================================

func TestCheckMetric(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	// Start so metrics get initialized
	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}
	defer func() { _ = cm.StopMonitoring() }()

	// Wait for the initial monitoring check to complete
	waitForMetrics(t, cm)

	t.Run("existing metric", func(t *testing.T) {		t.Parallel()

		metric, err := cm.CheckMetric("failed_logins")
		if err != nil {
			t.Fatalf("CheckMetric('failed_logins') failed: %v", err)
		}
		if metric == nil {
			t.Fatal("CheckMetric returned nil metric")
		}
		if metric.Name != "failed_logins" {
			t.Errorf("expected metric name 'failed_logins', got %q", metric.Name)
		}
		if metric.LastChecked.IsZero() {
			t.Error("expected non-zero LastChecked")
		}
	})

	t.Run("nonexistent metric", func(t *testing.T) {		t.Parallel()

		_, err := cm.CheckMetric("nonexistent_metric")
		if err == nil {
			t.Fatal("expected error for nonexistent metric")
		}
	})
}

func TestSetThreshold(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	// Start so metrics get initialized
	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}
	defer func() { _ = cm.StopMonitoring() }()

	// Wait for the initial monitoring check to complete
	waitForMetrics(t, cm)

	// Set threshold on existing metric
	err := cm.SetThreshold("failed_logins", 10)
	if err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	// Verify threshold was updated
	metric, err := cm.CheckMetric("failed_logins")
	if err != nil {
		t.Fatalf("CheckMetric after SetThreshold failed: %v", err)
	}
	if metric.Threshold != 10 {
		t.Errorf("expected threshold 10, got %v", metric.Threshold)
	}

	// Set threshold on nonexistent metric should fail
	err = cm.SetThreshold("nonexistent_metric", 5)
	if err == nil {
		t.Fatal("expected error setting threshold on nonexistent metric")
	}
}

// =============================================================================
// TESTS: REPORT GENERATION
// =============================================================================

func TestGeneratePostureReport(t *testing.T) {	t.Parallel()

	cm := newTestMonitor(t)

	// Start so metrics get initialized
	if err := cm.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring failed: %v", err)
	}
	defer func() { _ = cm.StopMonitoring() }()

	// Wait for the initial monitoring check to complete
	waitForMetrics(t, cm)

	report := cm.GeneratePostureReport()
	if report == "" {
		t.Fatal("GeneratePostureReport returned empty string")
	}

	// Report should contain expected sections
	if !strings.Contains(report, "CA-7 Security Posture Report") {
		t.Error("report missing 'CA-7 Security Posture Report' header")
	}
	if !strings.Contains(report, "Overall Score:") {
		t.Error("report missing 'Overall Score' line")
	}
	if !strings.Contains(report, "Monitoring Metrics") {
		t.Error("report missing 'Monitoring Metrics' section")
	}
	if !strings.Contains(report, "End Report") {
		t.Error("report missing 'End Report' footer")
	}
}
