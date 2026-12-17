// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// HMAC CHAIN INTEGRATION TESTS (AU-9)
// =============================================================================

// TestHMACChainIntegrity verifies that events logged through AuditLogger
// are properly signed in the HMAC chain and pass integrity verification.
func TestHMACChainIntegrity(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")

	// Create HMAC key file
	keyPath := filepath.Join(tmpDir, ".audit_hmac_key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyPath, key, 0600))
	t.Setenv("RIGRUN_AUDIT_HMAC_KEY_FILE", keyPath)

	// Create logger and protector
	logger, err := NewAuditLogger(logPath)
	require.NoError(t, err)
	defer logger.Close()

	protector, err := NewAuditProtector(logPath)
	require.NoError(t, err)

	logger.WithProtector(protector)

	// Log 10 events
	for i := 0; i < 10; i++ {
		event := AuditEvent{
			Timestamp: time.Now(),
			EventType: "test_event",
			SessionID: "test-session",
			Success:   true,
		}
		require.NoError(t, logger.Log(event))
	}

	// Verify chain integrity
	valid, issues, err := protector.VerifyLogIntegrity()
	require.NoError(t, err)
	assert.True(t, valid, "chain should be valid after clean writes, issues: %v", issues)
	assert.Empty(t, issues, "should have no integrity issues")
}

// TestHMACTamperDetection verifies that tampering with the chain is detected.
func TestHMACTamperDetection(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")

	keyPath := filepath.Join(tmpDir, ".audit_hmac_key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyPath, key, 0600))
	t.Setenv("RIGRUN_AUDIT_HMAC_KEY_FILE", keyPath)

	logger, err := NewAuditLogger(logPath)
	require.NoError(t, err)
	defer logger.Close()

	protector, err := NewAuditProtector(logPath)
	require.NoError(t, err)

	logger.WithProtector(protector)

	// Log 5 events
	for i := 0; i < 5; i++ {
		event := AuditEvent{
			Timestamp: time.Now(),
			EventType: "test_event",
			SessionID: "test-session",
			Success:   true,
		}
		require.NoError(t, logger.Log(event))
	}

	// Tamper with the chain file by corrupting an entry's hash
	chainFile := filepath.Join(tmpDir, "audit_chain.json")
	data, err := os.ReadFile(chainFile)
	require.NoError(t, err)

	// Replace a character in the middle to corrupt a hash
	corrupted := make([]byte, len(data))
	copy(corrupted, data)
	// Find "event_hash" and corrupt the hex after it
	for i := 0; i < len(corrupted)-20; i++ {
		if string(corrupted[i:i+10]) == "event_hash" {
			// Corrupt a hex digit in the hash value
			for j := i + 14; j < len(corrupted); j++ {
				if corrupted[j] >= 'a' && corrupted[j] <= 'f' {
					corrupted[j] = '0'
					break
				}
				if corrupted[j] >= '0' && corrupted[j] <= '9' {
					if corrupted[j] == '0' {
						corrupted[j] = 'a'
					} else {
						corrupted[j] = '0'
					}
					break
				}
			}
			break
		}
	}
	require.NoError(t, os.WriteFile(chainFile, corrupted, 0600))

	// Reload protector to pick up corrupted chain
	protector2, err := NewAuditProtector(logPath)
	require.NoError(t, err)

	valid, issues, err := protector2.VerifyLogIntegrity()
	require.NoError(t, err)
	assert.False(t, valid, "chain should detect tampering")
	assert.NotEmpty(t, issues, "should report integrity issues")
}

// TestProtectorFailurePreservesAuditEvent verifies that HMAC signing failure
// does NOT prevent the audit event from being logged.
func TestProtectorFailurePreservesAuditEvent(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")

	keyPath := filepath.Join(tmpDir, ".audit_hmac_key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyPath, key, 0600))
	t.Setenv("RIGRUN_AUDIT_HMAC_KEY_FILE", keyPath)

	logger, err := NewAuditLogger(logPath)
	require.NoError(t, err)
	defer logger.Close()

	protector, err := NewAuditProtector(logPath)
	require.NoError(t, err)

	// Make chain file read-only DIRECTORY to force save failure
	chainDir := filepath.Join(tmpDir, "audit_chain.json")
	os.Remove(chainDir) // Remove the file created by NewAuditProtector
	require.NoError(t, os.MkdirAll(chainDir, 0755)) // Create directory instead

	// Set protector to non-strict mode so it doesn't return error
	protector.strictMode = false
	logger.WithProtector(protector)

	event := AuditEvent{
		Timestamp: time.Now(),
		EventType: "test_preserved",
		SessionID: "test-session",
		Success:   true,
	}

	// Log should succeed even though HMAC signing will fail
	err = logger.Log(event)
	assert.NoError(t, err, "audit event must be preserved even when HMAC fails")

	// Verify the event was written to the log file
	logData, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Contains(t, string(logData), "test_preserved", "event must be in audit log")
}

// TestNilProtectorNoOp verifies that Log() works normally without a protector.
func TestNilProtectorNoOp(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "audit.log")

	logger, err := NewAuditLogger(logPath)
	require.NoError(t, err)
	defer logger.Close()

	// No protector set — should work fine
	event := AuditEvent{
		Timestamp: time.Now(),
		EventType: "test_no_protector",
		SessionID: "test-session",
		Success:   true,
	}
	err = logger.Log(event)
	assert.NoError(t, err, "Log() must work without a protector")

	logData, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Contains(t, string(logData), "test_no_protector")
}
