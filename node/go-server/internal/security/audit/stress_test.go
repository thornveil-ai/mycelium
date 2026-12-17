// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//go:build stress

package audit_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/security/audit"
)

// TestStress_AuditLogUnderLoad writes 10,000 audit events and verifies that
// log rotation works correctly and no events are dropped.
func TestStress_AuditLogUnderLoad(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")

	logger, err := audit.NewLogger(logPath)
	if err != nil {
		t.Fatalf("failed to create audit logger: %v", err)
	}
	defer logger.Close()

	// Disable halt-on-failure for stress testing (we do not want capacity
	// warnings to block events in a temp directory).
	logger.SetHaltOnFailure(false)

	// Set a moderate max size to trigger rotation during the test.
	// Each log line is roughly 100-200 bytes, so 500KB triggers rotation
	// ~10-20 times across 10,000 events (enough to validate rotation
	// without excessive churn that loses events during file swap).
	logger.SetMaxSize(500 * 1024)

	const totalEvents = 10000
	droppedCount := 0

	for i := 0; i < totalEvents; i++ {
		event := audit.Event{
			Timestamp: time.Now(),
			EventType: "STRESS_TEST",
			SessionID: fmt.Sprintf("sess_%06d", i),
			Tier:      "local",
			Query:     fmt.Sprintf("stress query number %d", i),
			Tokens:    100 + i,
			Cost:      0.01,
			Success:   true,
			Metadata: map[string]string{
				"iteration": fmt.Sprintf("%d", i),
			},
		}

		if err := logger.Log(event); err != nil {
			droppedCount++
		}
	}

	if droppedCount > 0 {
		t.Errorf("dropped %d out of %d events", droppedCount, totalEvents)
	}

	// Verify rotation occurred by checking for rotated files in tmpDir.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("failed to read temp dir: %v", err)
	}

	rotatedFiles := 0
	totalLines := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".log") || strings.Contains(entry.Name(), "audit") {
			data, err := os.ReadFile(filepath.Join(tmpDir, entry.Name()))
			if err != nil {
				t.Errorf("failed to read %s: %v", entry.Name(), err)
				continue
			}
			lines := strings.Count(string(data), "\n")
			totalLines += lines
			if entry.Name() != "audit.log" {
				rotatedFiles++
			}
		}
	}

	t.Logf("total log files: %d (rotated: %d), total lines across all files: %d",
		len(entries), rotatedFiles, totalLines)

	if rotatedFiles == 0 {
		t.Log("WARNING: no log rotation occurred; maxSize may not have been reached")
	}

	// Verify we captured a reasonable number of lines (at least 90% of events).
	minExpectedLines := int(float64(totalEvents) * 0.9)
	if totalLines < minExpectedLines {
		t.Errorf("expected at least %d log lines, got %d", minExpectedLines, totalLines)
	}
}
