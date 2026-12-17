// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
)

// =============================================================================
// AUTH AUDIT EVENT TYPE CONSTANTS
// =============================================================================

const (
	EventAuthLoginSuccess      = "AUTH_LOGIN_SUCCESS"
	EventAuthLoginFailure      = "AUTH_LOGIN_FAILURE"
	EventAuthLogout            = "AUTH_LOGOUT"
	EventMFAEnrollStart        = "MFA_ENROLL_START"
	EventMFAEnrollComplete     = "MFA_ENROLL_COMPLETE"
	EventMFAVerifySuccess      = "MFA_VERIFY_SUCCESS"
	EventMFAVerifyFailure      = "MFA_VERIFY_FAILURE"
	EventMFADisable            = "MFA_DISABLE"
	EventMFABackupCodeUsed     = "MFA_BACKUP_CODE_USED"
	EventSessionCreate         = "SESSION_CREATE"
	EventSessionLock           = "SESSION_LOCK"
	EventSessionUnlock         = "SESSION_UNLOCK"
	EventSessionTimeout        = "SESSION_TIMEOUT"
	EventSessionTerminate      = "SESSION_TERMINATE"
	EventSessionTerminateAdmin = "SESSION_TERMINATE_ADMIN"
	EventTokenRefresh          = "TOKEN_REFRESH"
	EventTokenRefreshFailure   = "TOKEN_REFRESH_FAILURE"
	EventTokenRevoke           = "TOKEN_REVOKE"
	EventTokenReuseDetected    = "REFRESH_TOKEN_REUSE"
	EventAPIKeyCreate          = "API_KEY_CREATE"
	EventAPIKeyRevoke          = "API_KEY_REVOKE"
	EventAPIKeyUsed            = "API_KEY_USED"
	EventPasswordChange        = "PASSWORD_CHANGE"
	EventPasswordResetRequest  = "PASSWORD_RESET_REQUEST"
	EventPasswordResetComplete = "PASSWORD_RESET_COMPLETE"
	EventLockoutTrigger        = "AUTH_LOCKOUT"
	EventLockoutRelease        = "AUTH_UNLOCK"
	EventBiometricSuccess      = "BIOMETRIC_VERIFY_SUCCESS"
	EventBiometricFailure      = "BIOMETRIC_VERIFY_FAILURE"
)

// =============================================================================
// AUTH AUDIT LOGGER
// =============================================================================

// AuthAuditLogger wraps the standard library logger to produce structured
// audit log lines for authentication and session events.
// Each entry is signed with HMAC-SHA256 and chained to the previous entry
// via prevHash for tamper detection (NIST 800-53 AU-9).
type AuthAuditLogger struct {
	logger   *log.Logger
	mu       sync.Mutex   // protect concurrent writes
	seqNo    uint64       // monotonic sequence counter
	prevHash [32]byte     // SHA-256 of previous log entry for chain integrity
	hmacKey  []byte       // HMAC-SHA256 key for entry signing
}

// NewAuthAuditLogger creates a new AuthAuditLogger backed by the given standard library logger.
// A random 32-byte HMAC key is generated and a warning is logged. For production use,
// prefer NewAuthAuditLoggerWithHMAC to supply a configured key.
func NewAuthAuditLogger(logger *log.Logger) *AuthAuditLogger {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		// This should never happen; if it does, the system's CSPRNG is broken.
		logger.Printf("[AUDIT][WARN] failed to generate random HMAC key: %v", err)
	}
	logger.Printf("[AUDIT][WARN] no HMAC key provided, generated random key — set via config for persistence across restarts")
	return &AuthAuditLogger{
		logger:  logger,
		hmacKey: key,
	}
}

// NewAuthAuditLoggerWithHMAC creates a new AuthAuditLogger with an explicit HMAC key.
// If hmacKey is nil or empty, a random 32-byte key is generated and a warning is logged.
func NewAuthAuditLoggerWithHMAC(logger *log.Logger, hmacKey []byte) *AuthAuditLogger {
	if len(hmacKey) == 0 {
		return NewAuthAuditLogger(logger)
	}
	return &AuthAuditLogger{
		logger:  logger,
		hmacKey: hmacKey,
	}
}

// SetHMACKey replaces the HMAC key used for signing subsequent entries.
// This does not re-sign previous entries; use VerifyAuditChain with the old key
// to validate entries signed before the rotation.
func (a *AuthAuditLogger) SetHMACKey(key []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hmacKey = key
}

// LogEvent writes a structured audit line in the format:
//
//	[AUDIT] seq=N type=EVENT_TYPE user=USER_ID session=SESS_ID ip=IP success=true/false [metadata...] hmac=HEX
//
// Each entry is chained: the HMAC covers prevHash||entryBody, and prevHash is
// updated to SHA-256 of the full log line (including hmac). This makes any
// insertion, deletion, or modification of log entries detectable.
func (a *AuthAuditLogger) LogEvent(eventType, userID, sessionID, ipAddress string, success bool, metadata map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Step 1: Increment sequence number
	a.seqNo++

	// Step 2: Build the entry body (everything before hmac)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[AUDIT] seq=%d type=%s user=%s session=%s ip=%s success=%t",
		a.seqNo, eventType, userID, sessionID, ipAddress, success))

	if len(metadata) > 0 {
		// Sort keys for deterministic output (important for testing and log parsing).
		keys := make([]string, 0, len(metadata))
		for k := range metadata {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			sb.WriteString(fmt.Sprintf(" %s=%s", k, metadata[k]))
		}
	}

	entryBody := sb.String()

	// Step 3: Compute HMAC-SHA256(prevHash || entryBody, hmacKey)
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write(a.prevHash[:])
	mac.Write([]byte(entryBody))
	hmacHex := hex.EncodeToString(mac.Sum(nil))

	// Step 4: Build the full log line with hmac appended
	fullLine := fmt.Sprintf("%s hmac=%s", entryBody, hmacHex)

	// Step 5: Update prevHash = SHA-256 of the full log line
	a.prevHash = sha256.Sum256([]byte(fullLine))

	// Step 6: Write the log line
	a.logger.Println(fullLine)
}

// LogAuthLogin is a convenience method for login events.
func (a *AuthAuditLogger) LogAuthLogin(userID, ipAddress, userAgent string, success bool) {
	eventType := EventAuthLoginSuccess
	if !success {
		eventType = EventAuthLoginFailure
	}
	a.LogEvent(eventType, userID, "", ipAddress, success, map[string]string{
		"user_agent": userAgent,
	})
}

// LogSessionEvent is a convenience method for session lifecycle events.
func (a *AuthAuditLogger) LogSessionEvent(eventType, userID, sessionID string) {
	a.LogEvent(eventType, userID, sessionID, "", true, nil)
}

// LogTokenEvent is a convenience method for token-related events.
func (a *AuthAuditLogger) LogTokenEvent(eventType, userID, sessionID string, metadata map[string]string) {
	success := true
	if eventType == EventTokenRefreshFailure || eventType == EventTokenReuseDetected {
		success = false
	}
	a.LogEvent(eventType, userID, sessionID, "", success, metadata)
}

// =============================================================================
// AUDIT CHAIN VERIFICATION
// =============================================================================

// VerifyAuditChain reads audit log lines and verifies the HMAC chain is unbroken.
// Each line must have the format produced by LogEvent, including seq=N and hmac=HEX.
// Returns (lastSeq, nil) on success, or (failedSeq, error) on integrity violation.
//
// Verification checks:
//  1. Each line has a valid seq number that increments by exactly 1
//  2. The HMAC on each line matches HMAC-SHA256(prevHash || entryBody, hmacKey)
//  3. prevHash chains correctly (SHA-256 of previous full line)
func VerifyAuditChain(lines []string, hmacKey []byte) (uint64, error) {
	if len(lines) == 0 {
		return 0, nil
	}

	var prevHash [32]byte // starts as zero value (matching logger init)
	var expectedSeq uint64

	for i, line := range lines {
		// Trim any trailing newline/whitespace from the line
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Extract seq number from the line
		seq, err := extractSeqNo(line)
		if err != nil {
			return uint64(i), fmt.Errorf("line %d: %w", i+1, err)
		}

		// Check sequence continuity
		expectedSeq++
		if seq != expectedSeq {
			return seq, fmt.Errorf("line %d: sequence gap — expected seq=%d, got seq=%d", i+1, expectedSeq, seq)
		}

		// Split line into entryBody and hmac value
		entryBody, hmacHex, err := splitHMAC(line)
		if err != nil {
			return seq, fmt.Errorf("line %d (seq=%d): %w", i+1, seq, err)
		}

		// Recompute HMAC: HMAC-SHA256(prevHash || entryBody, hmacKey)
		mac := hmac.New(sha256.New, hmacKey)
		mac.Write(prevHash[:])
		mac.Write([]byte(entryBody))
		expectedHMAC := hex.EncodeToString(mac.Sum(nil))

		if !hmac.Equal([]byte(hmacHex), []byte(expectedHMAC)) {
			return seq, fmt.Errorf("line %d (seq=%d): HMAC mismatch — chain integrity violation", i+1, seq)
		}

		// Update prevHash = SHA-256 of the full line (entryBody + " hmac=" + hmacHex)
		fullLine := fmt.Sprintf("%s hmac=%s", entryBody, hmacHex)
		prevHash = sha256.Sum256([]byte(fullLine))
	}

	return expectedSeq, nil
}

// extractSeqNo parses the seq=N field from an audit log line.
func extractSeqNo(line string) (uint64, error) {
	// Find "seq=" in the line
	idx := strings.Index(line, "seq=")
	if idx < 0 {
		return 0, fmt.Errorf("missing seq= field")
	}

	// Extract the number after "seq="
	rest := line[idx+4:]
	end := strings.IndexByte(rest, ' ')
	if end < 0 {
		end = len(rest)
	}

	var seq uint64
	_, err := fmt.Sscanf(rest[:end], "%d", &seq)
	if err != nil {
		return 0, fmt.Errorf("invalid seq= value: %w", err)
	}

	return seq, nil
}

// splitHMAC splits an audit log line into the entry body and the HMAC hex string.
// The line format is: "...entryBody hmac=HEXVALUE"
func splitHMAC(line string) (entryBody, hmacHex string, err error) {
	// Find the last occurrence of " hmac=" to split
	idx := strings.LastIndex(line, " hmac=")
	if idx < 0 {
		return "", "", fmt.Errorf("missing hmac= field")
	}

	entryBody = line[:idx]
	hmacHex = line[idx+6:] // skip " hmac="

	if hmacHex == "" {
		return "", "", fmt.Errorf("empty hmac value")
	}

	return entryBody, hmacHex, nil
}
