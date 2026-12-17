// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// AC-9: Previous Logon (Access) Notification
//
// This file implements NIST 800-53 AC-9: Previous Logon Notification.
//
// # DoD STIG Requirements
//
//   - AC-9: Notifies the user, upon successful logon, of the date and time
//     of the last logon, and the number of unsuccessful logon attempts since
//     the last successful logon.
//   - AC-9(1): Notifies the user of the number of unsuccessful logon attempts
//     since the last successful logon.
//   - AU-3: All logon history events must be logged for audit compliance.
package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// =============================================================================
// AC-9 CONSTANTS
// =============================================================================

const (
	// LoginHistoryFile is the filename for persistent login history.
	LoginHistoryFile = "login_history.json"

	// MaxLoginRecords is the maximum number of login records to retain.
	MaxLoginRecords = 1000
)

// =============================================================================
// LOGIN RECORD
// =============================================================================

// LoginRecord represents a single login attempt for AC-9 tracking.
type LoginRecord struct {
	// UserID is the identifier of the user who attempted login.
	UserID string `json:"user_id"`

	// LoginTime is the timestamp of the login attempt.
	LoginTime time.Time `json:"login_time"`

	// Source is the source of the login (IP address or auth method descriptor).
	Source string `json:"source"`

	// AuthMethod is the authentication method used (e.g., "api_key", "certificate").
	AuthMethod string `json:"auth_method"`

	// Success indicates whether the login attempt was successful.
	Success bool `json:"success"`
}

// =============================================================================
// LOGIN HISTORY MANAGER
// =============================================================================

// LoginHistory manages login history records for AC-9 compliance.
// It is thread-safe and supports persistent state storage with HMAC integrity.
type LoginHistory struct {
	// mu protects concurrent access to records.
	mu sync.Mutex

	// dataDir is the directory for persistent storage.
	dataDir string

	// records holds all login records.
	records []LoginRecord

	// hmacKey is the HMAC-SHA256 key for integrity verification.
	hmacKey []byte
}

// loginHistoryState is the JSON structure for persisting login history.
type loginHistoryState struct {
	Records []LoginRecord `json:"records"`
	SavedAt time.Time     `json:"saved_at"`
	Version string        `json:"version"`
}

// NewLoginHistory creates a new LoginHistory manager.
// It loads existing records from dataDir/login_history.json and verifies HMAC integrity.
func NewLoginHistory(dataDir string) (*LoginHistory, error) {
	lh := &LoginHistory{
		dataDir: dataDir,
		records: make([]LoginRecord, 0),
	}

	// Initialize HMAC key
	if err := lh.initHMACKey(); err != nil {
		return nil, fmt.Errorf("AC-9: failed to initialize HMAC key: %w", err)
	}

	// Load existing state
	if err := lh.loadState(); err != nil {
		// Log warning but continue with empty state — file may not exist yet
		// on first run, which is not an error condition.
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("AC-9: failed to load login history: %w", err)
		}
	}

	return lh, nil
}

// =============================================================================
// CORE OPERATIONS
// =============================================================================

// RecordLogin appends a login record, persists with HMAC, and prunes if over MaxLoginRecords.
func (lh *LoginHistory) RecordLogin(record LoginRecord) error {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	lh.records = append(lh.records, record)

	// Prune if over limit
	if len(lh.records) > MaxLoginRecords {
		lh.records = lh.records[len(lh.records)-MaxLoginRecords:]
	}

	return lh.saveStateLocked()
}

// GetPreviousLogin returns the most recent successful login BEFORE the latest successful login
// for the given userID. Returns nil if there is no previous successful login.
func (lh *LoginHistory) GetPreviousLogin(userID string) (*LoginRecord, error) {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	return lh.getPreviousLoginLocked(userID), nil
}

// getPreviousLoginLocked returns the previous successful login (caller must hold lock).
func (lh *LoginHistory) getPreviousLoginLocked(userID string) *LoginRecord {
	successCount := 0
	for i := len(lh.records) - 1; i >= 0; i-- {
		r := lh.records[i]
		if r.UserID == userID && r.Success {
			successCount++
			if successCount == 2 {
				copy := r
				return &copy
			}
		}
	}
	return nil
}

// GetFailedAttemptsSinceLastLogin returns the count of failed login attempts
// between the previous successful login and the current (most recent) successful login.
// This implements AC-9(1): "number of unsuccessful logon attempts since the
// last successful logon" -- where "last successful logon" is the previous one
// being reported to the user upon their current login.
func (lh *LoginHistory) GetFailedAttemptsSinceLastLogin(userID string) (int, error) {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	return lh.getFailedBetweenSuccessesLocked(userID), nil
}

// getFailedBetweenSuccessesLocked counts failed attempts between the two most recent
// successful logins (caller must hold lock).
func (lh *LoginHistory) getFailedBetweenSuccessesLocked(userID string) int {
	failedCount := 0
	successCount := 0

	for i := len(lh.records) - 1; i >= 0; i-- {
		r := lh.records[i]
		if r.UserID != userID {
			continue
		}
		if r.Success {
			successCount++
			if successCount == 1 {
				// Skip the current (most recent) success, start counting failures before it
				continue
			}
			if successCount == 2 {
				// Reached the previous success -- stop
				break
			}
		}
		if successCount >= 1 && !r.Success {
			failedCount++
		}
	}

	return failedCount
}

// FormatNotification returns a formatted AC-9 notification string for the given user.
// Example output:
//
//	"Last successful login: 2025-01-29 14:32:05 UTC via api_key\n3 failed login attempt(s) since your last successful login."
//
// Returns empty string if there is no previous login to report.
func (lh *LoginHistory) FormatNotification(userID string) (string, error) {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	prev := lh.getPreviousLoginLocked(userID)
	if prev == nil {
		return "", nil
	}

	failed := lh.getFailedBetweenSuccessesLocked(userID)

	msg := fmt.Sprintf("Last successful login: %s via %s",
		prev.LoginTime.Format("2006-01-02 15:04:05 UTC"),
		prev.AuthMethod,
	)

	if failed > 0 {
		msg += fmt.Sprintf("\n%d failed login attempt(s) since your last successful login.", failed)
	}

	return msg, nil
}

// =============================================================================
// PERSISTENCE
// =============================================================================

// initHMACKey initializes the HMAC key from disk or generates a new one.
func (lh *LoginHistory) initHMACKey() error {
	if lh.dataDir == "" {
		// In-memory only mode — generate ephemeral key
		key, err := generateSecureRandom(32)
		if err != nil {
			return fmt.Errorf("failed to generate ephemeral HMAC key: %w", err)
		}
		lh.hmacKey = key
		return nil
	}

	keyPath := filepath.Join(lh.dataDir, LoginHistoryFile+".key")

	// Try to load existing key
	keyData, err := os.ReadFile(keyPath)
	if err == nil && len(keyData) == 32 {
		lh.hmacKey = keyData
		return nil
	}

	// Generate new key
	key, err := generateSecureRandom(32)
	if err != nil {
		return fmt.Errorf("failed to generate HMAC key: %w", err)
	}
	lh.hmacKey = key

	// Save key using atomic write
	if err := os.MkdirAll(lh.dataDir, 0700); err != nil {
		return fmt.Errorf("failed to create data directory: %w", err)
	}

	if err := lh.atomicWriteFile(keyPath, key, 0600); err != nil {
		return fmt.Errorf("failed to save HMAC key: %w", err)
	}

	return nil
}

// loadState loads login history from disk and verifies HMAC integrity.
func (lh *LoginHistory) loadState() error {
	if lh.dataDir == "" {
		return nil
	}

	filePath := filepath.Join(lh.dataDir, LoginHistoryFile)
	payload, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}

	// SECURITY: Verify HMAC signature (last 32 bytes)
	if len(payload) < 32 {
		return fmt.Errorf("AC-9: login history file corrupted — too short for HMAC")
	}

	dataLen := len(payload) - 32
	data := payload[:dataLen]
	sig := payload[dataLen:]

	mac := hmac.New(sha256.New, lh.hmacKey)
	mac.Write(data)
	expectedSig := mac.Sum(nil)

	if !hmac.Equal(sig, expectedSig) {
		return fmt.Errorf("AC-9: login history HMAC verification failed — possible tampering")
	}

	var state loginHistoryState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("AC-9: failed to parse login history: %w", err)
	}

	lh.records = state.Records
	if lh.records == nil {
		lh.records = make([]LoginRecord, 0)
	}

	return nil
}

// saveStateLocked persists login history to disk with HMAC integrity (caller must hold lock).
func (lh *LoginHistory) saveStateLocked() error {
	if lh.dataDir == "" {
		return nil
	}

	if err := os.MkdirAll(lh.dataDir, 0700); err != nil {
		return fmt.Errorf("AC-9: failed to create data directory: %w", err)
	}

	state := loginHistoryState{
		Records: lh.records,
		SavedAt: time.Now(),
		Version: "1.0",
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("AC-9: failed to marshal login history: %w", err)
	}

	// SECURITY: Generate HMAC signature
	mac := hmac.New(sha256.New, lh.hmacKey)
	mac.Write(data)
	sig := mac.Sum(nil)

	// Append signature (last 32 bytes)
	payload := append(data, sig...)

	filePath := filepath.Join(lh.dataDir, LoginHistoryFile)
	if err := lh.atomicWriteFile(filePath, payload, 0600); err != nil {
		return fmt.Errorf("AC-9: failed to write login history: %w", err)
	}

	return nil
}

// atomicWriteFile writes data to a file atomically using the temp file + rename pattern.
// SECURITY (AU-9): Ensures crash consistency.
func (lh *LoginHistory) atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)

	tmpFile, err := os.CreateTemp(dir, ".login_history_*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()

	success := false
	defer func() {
		if !success {
			tmpFile.Close()
			os.Remove(tmpPath)
		}
	}()

	if err := tmpFile.Chmod(perm); err != nil {
		return fmt.Errorf("failed to set temp file permissions: %w", err)
	}

	n, err := tmpFile.Write(data)
	if err != nil {
		return fmt.Errorf("failed to write to temp file: %w", err)
	}
	if n != len(data) {
		return fmt.Errorf("short write: wrote %d of %d bytes", n, len(data))
	}

	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("failed to fsync temp file: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close temp file: %w", err)
	}

	// Fsync directory on non-Windows platforms
	if runtime.GOOS != "windows" {
		if d, err := os.Open(dir); err == nil {
			_ = d.Sync()
			d.Close()
		}
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("failed to rename temp file: %w", err)
	}

	success = true
	return nil
}

// Close zeros sensitive HMAC key material.
func (lh *LoginHistory) Close() {
	lh.mu.Lock()
	defer lh.mu.Unlock()
	if lh.hmacKey != nil {
		ZeroBytes(lh.hmacKey)
		lh.hmacKey = nil
	}
}
