// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestAuditLogger creates an AuthAuditLogger with a known HMAC key
// writing to a bytes.Buffer for inspection. The known key is returned
// so tests can use it with VerifyAuditChain.
func newTestAuditLogger() (*AuthAuditLogger, *bytes.Buffer, []byte) {
	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)
	hmacKey := []byte("test-hmac-key-32-bytes-long!!!!!")
	al := NewAuthAuditLoggerWithHMAC(logger, hmacKey)
	return al, &buf, hmacKey
}

// auditLines splits the buffer into non-empty trimmed lines, suitable
// for passing to VerifyAuditChain.
func auditLines(buf *bytes.Buffer) []string {
	raw := strings.Split(strings.TrimSpace(buf.String()), "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimSpace(l)
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// =============================================================================
// BASIC FORMAT TESTS
// =============================================================================

func TestLogEvent_Format(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user123", "sess_abc", "10.0.0.1", true, map[string]string{
		"method": "password",
	})

	output := buf.String()
	assert.Contains(t, output, "[AUDIT]")
	assert.Contains(t, output, "seq=1")
	assert.Contains(t, output, "type=AUTH_LOGIN_SUCCESS")
	assert.Contains(t, output, "user=user123")
	assert.Contains(t, output, "session=sess_abc")
	assert.Contains(t, output, "ip=10.0.0.1")
	assert.Contains(t, output, "success=true")
	assert.Contains(t, output, "method=password")
	assert.Contains(t, output, "hmac=")
}

func TestLogAuthLogin_Success(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	al.LogAuthLogin("user1", "192.168.1.1", "Mozilla/5.0", true)

	output := buf.String()
	assert.Contains(t, output, "type=AUTH_LOGIN_SUCCESS")
	assert.Contains(t, output, "user=user1")
	assert.Contains(t, output, "ip=192.168.1.1")
	assert.Contains(t, output, "success=true")
	assert.Contains(t, output, "user_agent=Mozilla/5.0")
	assert.Contains(t, output, "hmac=")
}

func TestLogAuthLogin_Failure(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	al.LogAuthLogin("baduser", "10.0.0.5", "curl/7.68", false)

	output := buf.String()
	assert.Contains(t, output, "type=AUTH_LOGIN_FAILURE")
	assert.Contains(t, output, "success=false")
	assert.Contains(t, output, "hmac=")
}

func TestLogSessionEvent(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	sessionEvents := []string{
		EventSessionCreate,
		EventSessionLock,
		EventSessionUnlock,
		EventSessionTimeout,
		EventSessionTerminate,
		EventSessionTerminateAdmin,
	}

	for _, evt := range sessionEvents {
		buf.Reset()
		// Reset the logger state for clean per-event testing.
		al2, buf2, _ := newTestAuditLogger()
		al2.LogSessionEvent(evt, "user1", "sess_xyz")

		output := buf2.String()
		assert.Contains(t, output, "type="+evt, "event %s should appear in output", evt)
		assert.Contains(t, output, "user=user1")
		assert.Contains(t, output, "session=sess_xyz")
		assert.Contains(t, output, "hmac=")
		assert.NotEmpty(t, strings.TrimSpace(output), "event %s should produce output", evt)
	}

	// Suppress unused variable warning for original logger.
	_ = al
}

func TestLogTokenEvent(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	// Token reuse should be marked as failure with CRITICAL metadata.
	al.LogTokenEvent(EventTokenReuseDetected, "user1", "sess_compromised", map[string]string{
		"severity": "CRITICAL",
		"action":   "all_tokens_revoked",
	})

	output := buf.String()
	assert.Contains(t, output, "type=REFRESH_TOKEN_REUSE")
	assert.Contains(t, output, "success=false")
	assert.Contains(t, output, "severity=CRITICAL")
	assert.Contains(t, output, "action=all_tokens_revoked")
	assert.Contains(t, output, "hmac=")

	// Normal token refresh should succeed.
	buf.Reset()
	al2, buf2, _ := newTestAuditLogger()
	al2.LogTokenEvent(EventTokenRefresh, "user1", "sess_ok", nil)

	output = buf2.String()
	assert.Contains(t, output, "type=TOKEN_REFRESH")
	assert.Contains(t, output, "success=true")
	assert.Contains(t, output, "hmac=")
}

// =============================================================================
// HMAC CHAIN TESTS
// =============================================================================

func TestSequentialSeqNo(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	// Write 5 events
	for i := 0; i < 5; i++ {
		al.LogEvent(EventAuthLoginSuccess, "user1", "", "1.2.3.4", true, nil)
	}

	lines := auditLines(buf)
	require.Len(t, lines, 5)

	for i, line := range lines {
		expectedSeq := i + 1
		assert.Contains(t, line, "seq="+strings.Repeat("", 0)+string(rune('0'+expectedSeq)),
			"line %d should have seq=%d", i, expectedSeq)
	}
}

func TestHMACPresent(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	al.LogEvent(EventSessionCreate, "user1", "s1", "", true, nil)
	al.LogEvent(EventSessionLock, "user1", "s1", "", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 2)

	for i, line := range lines {
		assert.Contains(t, line, "hmac=", "line %d should contain hmac=", i)
		// HMAC should be a 64-char hex string (SHA-256 = 32 bytes = 64 hex)
		parts := strings.Split(line, "hmac=")
		require.Len(t, parts, 2, "line %d should have exactly one hmac= field", i)
		hmacVal := strings.TrimSpace(parts[1])
		assert.Len(t, hmacVal, 64, "line %d HMAC should be 64 hex chars, got %d", i, len(hmacVal))
	}
}

func TestVerifyAuditChain_ValidChain(t *testing.T) {	t.Parallel()

	al, buf, hmacKey := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user1", "s1", "10.0.0.1", true, map[string]string{
		"method": "password",
	})
	al.LogEvent(EventSessionCreate, "user1", "s1", "", true, nil)
	al.LogEvent(EventMFAVerifySuccess, "user1", "s1", "10.0.0.1", true, map[string]string{
		"mfa_type": "totp",
	})

	lines := auditLines(buf)
	require.Len(t, lines, 3)

	lastSeq, err := VerifyAuditChain(lines, hmacKey)
	require.NoError(t, err, "valid chain should verify without error")
	assert.Equal(t, uint64(3), lastSeq, "last sequence should be 3")
}

func TestVerifyAuditChain_TamperedLine(t *testing.T) {	t.Parallel()

	al, buf, hmacKey := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user1", "s1", "10.0.0.1", true, nil)
	al.LogEvent(EventSessionCreate, "user1", "s1", "", true, nil)
	al.LogEvent(EventAuthLogout, "user1", "s1", "", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 3)

	// Tamper with the second line: change user to "attacker"
	lines[1] = strings.Replace(lines[1], "user=user1", "user=attacker", 1)

	_, err := VerifyAuditChain(lines, hmacKey)
	require.Error(t, err, "tampered chain should fail verification")
	assert.Contains(t, err.Error(), "HMAC mismatch", "error should indicate HMAC mismatch")
	assert.Contains(t, err.Error(), "seq=2", "error should reference the tampered line")
}

func TestVerifyAuditChain_DeletedLine(t *testing.T) {	t.Parallel()

	al, buf, hmacKey := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user1", "s1", "10.0.0.1", true, nil)
	al.LogEvent(EventSessionCreate, "user1", "s1", "", true, nil)
	al.LogEvent(EventAuthLogout, "user1", "s1", "", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 3)

	// Delete the middle line (seq=2), creating a sequence gap
	deletedLines := []string{lines[0], lines[2]}

	_, err := VerifyAuditChain(deletedLines, hmacKey)
	require.Error(t, err, "chain with deleted line should fail verification")
	assert.Contains(t, err.Error(), "sequence gap", "error should indicate sequence gap")
}

func TestVerifyAuditChain_WrongKey(t *testing.T) {	t.Parallel()

	al, buf, _ := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user1", "s1", "10.0.0.1", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 1)

	// Verify with a different key
	wrongKey := []byte("wrong-key-32-bytes-long-xxxxxxxx")
	_, err := VerifyAuditChain(lines, wrongKey)
	require.Error(t, err, "chain verified with wrong key should fail")
	assert.Contains(t, err.Error(), "HMAC mismatch")
}

func TestVerifyAuditChain_EmptyLines(t *testing.T) {	t.Parallel()

	lastSeq, err := VerifyAuditChain(nil, []byte("any-key"))
	require.NoError(t, err, "empty chain should verify successfully")
	assert.Equal(t, uint64(0), lastSeq, "empty chain should have lastSeq=0")
}

func TestVerifyAuditChain_InsertedLine(t *testing.T) {	t.Parallel()

	al, buf, hmacKey := newTestAuditLogger()

	al.LogEvent(EventAuthLoginSuccess, "user1", "s1", "10.0.0.1", true, nil)
	al.LogEvent(EventAuthLogout, "user1", "s1", "", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 2)

	// Insert a fake line between the two real ones
	fakeLine := "[AUDIT] seq=2 type=FAKE_EVENT user=evil session= ip= success=true hmac=0000000000000000000000000000000000000000000000000000000000000000"
	tamperedLines := []string{lines[0], fakeLine, lines[1]}

	_, err := VerifyAuditChain(tamperedLines, hmacKey)
	require.Error(t, err, "chain with inserted line should fail verification")
}

func TestNewAuthAuditLogger_GeneratesRandomKey(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	al := NewAuthAuditLogger(logger)
	require.NotNil(t, al, "logger should be created")
	require.NotNil(t, al.hmacKey, "HMAC key should be generated")
	assert.Len(t, al.hmacKey, 32, "HMAC key should be 32 bytes")

	// Verify the warning was logged
	assert.Contains(t, buf.String(), "no HMAC key provided")
}

func TestNewAuthAuditLoggerWithHMAC_UsesProvidedKey(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)
	key := []byte("explicit-hmac-key-32-bytes!!!!!")

	al := NewAuthAuditLoggerWithHMAC(logger, key)
	require.NotNil(t, al)
	assert.Equal(t, key, al.hmacKey, "should use the provided key")
	// Should NOT contain the random key warning
	assert.NotContains(t, buf.String(), "no HMAC key provided")
}

func TestNewAuthAuditLoggerWithHMAC_NilKeyFallback(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	al := NewAuthAuditLoggerWithHMAC(logger, nil)
	require.NotNil(t, al)
	assert.Len(t, al.hmacKey, 32, "nil key should fall back to random 32-byte key")
	assert.Contains(t, buf.String(), "no HMAC key provided")
}

func TestSetHMACKey(t *testing.T) {	t.Parallel()

	al, _, _ := newTestAuditLogger()

	newKey := []byte("brand-new-key-32-bytes-long!!!!!")
	al.SetHMACKey(newKey)

	assert.Equal(t, newKey, al.hmacKey, "SetHMACKey should replace the key")
}

// =============================================================================
// CHAIN INTEGRITY: MULTI-EVENT ROUND-TRIP
// =============================================================================

func TestFullChainRoundTrip(t *testing.T) {	t.Parallel()

	al, buf, hmacKey := newTestAuditLogger()

	// Simulate a realistic session lifecycle
	al.LogAuthLogin("admin", "192.168.1.100", "RigRun/1.0", true)
	al.LogEvent(EventMFAVerifySuccess, "admin", "sess_001", "192.168.1.100", true, map[string]string{
		"mfa_type": "totp",
	})
	al.LogSessionEvent(EventSessionCreate, "admin", "sess_001")
	al.LogTokenEvent(EventTokenRefresh, "admin", "sess_001", map[string]string{
		"token_type": "access",
	})
	al.LogSessionEvent(EventSessionLock, "admin", "sess_001")
	al.LogSessionEvent(EventSessionUnlock, "admin", "sess_001")
	al.LogEvent(EventAuthLogout, "admin", "sess_001", "192.168.1.100", true, nil)

	lines := auditLines(buf)
	require.Len(t, lines, 7)

	lastSeq, err := VerifyAuditChain(lines, hmacKey)
	require.NoError(t, err, "full session lifecycle chain should verify")
	assert.Equal(t, uint64(7), lastSeq)
}
