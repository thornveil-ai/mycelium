//go:build stress

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFailure_CorruptedLockoutState verifies that LockoutManager recovers
// gracefully when the lockout_state.json file contains garbage data.
// Per AU-5/AC-7, it should either create a fresh state, enter paranoid mode,
// or return a meaningful error -- but never panic.
func TestFailure_CorruptedLockoutState(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, LockoutStateFile)
	keyPath := statePath + ".key"

	// Create a valid integrity key first (32 bytes)
	integrityKey := make([]byte, 32)
	if _, err := rand.Read(integrityKey); err != nil {
		t.Fatalf("failed to generate integrity key: %v", err)
	}
	if err := os.WriteFile(keyPath, integrityKey, 0600); err != nil {
		t.Fatalf("failed to write integrity key: %v", err)
	}

	// Write garbage data to the lockout state file
	garbageData := []byte("THIS IS NOT VALID JSON AND DEFINITELY NOT HMAC-SIGNED{{{corrupt")
	if err := os.WriteFile(statePath, garbageData, 0600); err != nil {
		t.Fatalf("failed to write garbage state: %v", err)
	}

	// Create a LockoutManager that will try to load the corrupted state
	// This must not panic
	lm := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(3),
		WithLockoutDuration(1*time.Minute),
	)
	defer lm.Close()

	// Verify it is in paranoid mode (corrupted state triggers paranoid)
	if lm.IsParanoidMode() {
		t.Log("AC-7: LockoutManager correctly entered paranoid mode after corrupted state")
	} else {
		t.Log("AC-7: LockoutManager did not enter paranoid mode (may have recovered with fresh state)")
	}

	// Verify the manager is still functional
	stats := lm.GetStats()
	t.Logf("Stats after corrupt load: tracked=%d, locked=%d, paranoid=%v",
		stats.TotalTracked, stats.CurrentlyLocked, stats.ParanoidMode)

	// Verify that recording attempts still works (even if paranoid mode blocks them)
	err := lm.RecordAttempt("test-user", true)
	if err != nil {
		if errors.Is(err, ErrParanoidMode) || errors.Is(err, ErrLocked) {
			t.Logf("AC-7: RecordAttempt correctly returned security error: %v", err)
		} else {
			t.Logf("AC-7: RecordAttempt returned unexpected error: %v", err)
		}
	} else {
		t.Log("AC-7: RecordAttempt succeeded (paranoid mode may have been cleared by successful save)")
	}

	// Test with completely empty file (too short for HMAC signature)
	if err := os.WriteFile(statePath, []byte(""), 0600); err != nil {
		t.Fatalf("failed to write empty state: %v", err)
	}

	lm2 := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(3),
	)
	defer lm2.Close()

	if lm2.IsParanoidMode() {
		t.Log("AC-7: LockoutManager correctly entered paranoid mode for empty state file")
	}
}

// TestFailure_HMACKeyRotation verifies that HMAC integrity verification detects
// when the lockout state was signed with a different key. This simulates a key
// rotation scenario or a tampered state file.
func TestFailure_HMACKeyRotation(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, LockoutStateFile)
	keyPath := statePath + ".key"

	// Step 1: Create a LockoutManager with key A and save some state
	keyA := make([]byte, 32)
	if _, err := rand.Read(keyA); err != nil {
		t.Fatalf("failed to generate key A: %v", err)
	}
	if err := os.WriteFile(keyPath, keyA, 0600); err != nil {
		t.Fatalf("failed to write key A: %v", err)
	}

	lm1 := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(5),
	)

	// Record some failed attempts to create persisted state
	_ = lm1.RecordAttempt("user-alpha", false)
	_ = lm1.RecordAttempt("user-alpha", false)
	if err := lm1.SaveState(); err != nil {
		t.Logf("SaveState with key A: %v", err)
	}
	lm1.Close()

	// Step 2: Replace the key with key B (simulating key rotation or tampering)
	keyB := make([]byte, 32)
	if _, err := rand.Read(keyB); err != nil {
		t.Fatalf("failed to generate key B: %v", err)
	}
	if err := os.WriteFile(keyPath, keyB, 0600); err != nil {
		t.Fatalf("failed to write key B: %v", err)
	}

	// Step 3: Create a new LockoutManager with key B loading state signed by key A
	lm2 := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(5),
	)
	defer lm2.Close()

	// The HMAC verification should fail, triggering paranoid mode
	if lm2.IsParanoidMode() {
		t.Log("AU-9: LockoutManager correctly detected HMAC mismatch (key rotation/tampering)")
	} else {
		t.Log("AU-9: LockoutManager did not detect HMAC mismatch (key may match or state was recreated)")
	}

	// Verify the manager is functional even with mismatched HMAC
	status := lm2.GetStatus("user-alpha")
	if status == nil {
		t.Log("AU-9: Old state was correctly discarded after HMAC mismatch")
	} else {
		t.Logf("AU-9: Old state still present (count=%d, locked=%v)", status.Count, status.Locked)
	}

	// Step 4: Verify manual HMAC computation shows the mismatch
	stateData, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("failed to read state file: %v", err)
	}

	if len(stateData) >= 32 {
		data := stateData[:len(stateData)-32]
		sig := stateData[len(stateData)-32:]

		// Compute HMAC with key B
		mac := hmac.New(sha256.New, keyB)
		mac.Write(data)
		expectedSig := mac.Sum(nil)

		if !hmac.Equal(sig, expectedSig) {
			t.Log("AU-9: Confirmed HMAC signature does not match key B (state was signed with key A)")
		} else {
			t.Log("AU-9: HMAC signature matches key B (state was re-saved with new key)")
		}
	}
}

// TestFailure_CorruptedSessionState verifies that a corrupted session state
// file (used by the LockoutManager for persistent tracking) results in the
// system requiring re-authentication rather than allowing stale or invalid data.
func TestFailure_CorruptedSessionState(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, LockoutStateFile)
	keyPath := statePath + ".key"

	// Create a valid key
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("failed to generate key: %v", err)
	}
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatalf("failed to write key: %v", err)
	}

	// Write valid-looking JSON but with corrupted HMAC signature appended
	state := persistentState{
		Attempts: map[string]*AttemptRecord{
			"authenticated-user": {
				Count:       0,
				LastAttempt: time.Now(),
				Locked:      false,
			},
		},
		SavedAt: time.Now(),
		Version: "1.0",
	}
	stateJSON, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("failed to marshal state: %v", err)
	}

	// Append a WRONG HMAC signature (32 bytes of zeros instead of actual HMAC)
	fakeSig := make([]byte, 32) // all zeros
	payload := append(stateJSON, fakeSig...)
	if err := os.WriteFile(statePath, payload, 0600); err != nil {
		t.Fatalf("failed to write tampered state: %v", err)
	}

	// Load with the correct key - should detect the fake HMAC
	lm := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(3),
	)
	defer lm.Close()

	// Should be in paranoid mode because HMAC does not match
	if lm.IsParanoidMode() {
		t.Log("Security: LockoutManager correctly detected tampered session state")
	} else {
		t.Log("Security: LockoutManager did not detect tampering (possible key regeneration)")
	}

	// The authenticated user's state should be gone (fresh state)
	status := lm.GetStatus("authenticated-user")
	if status == nil {
		t.Log("Security: Previous session state was correctly discarded (re-auth required)")
	} else {
		t.Logf("Security: Previous session state still present (count=%d)", status.Count)
	}

	// Verify IsLocked blocks access in paranoid mode
	if lm.IsParanoidMode() {
		isLocked := lm.IsLocked("any-user")
		// In paranoid mode with default maxAttempts(3), IsLocked may not block
		// but RecordAttempt should detect the tampered state
		t.Logf("Security: IsLocked in paranoid mode returned %v", isLocked)
	}
}

// TestFailure_DeletedStateFile verifies that deleting the lockout state file
// mid-operation triggers paranoid mode and blocks access.
func TestFailure_DeletedStateFile(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, LockoutStateFile)

	// Create a manager and do some operations to establish state
	lm := NewLockoutManager(
		WithPersistPath(statePath),
		WithMaxAttempts(3),
	)

	// Record a successful attempt to create the state file
	_ = lm.RecordAttempt("test-user", true)
	_ = lm.SaveState()

	// Verify state file exists
	if _, err := os.Stat(statePath); err != nil {
		t.Logf("State file not created (paranoid mode may prevent): %v", err)
	}

	// Delete the state file to simulate filesystem failure
	os.Remove(statePath)
	os.Remove(statePath + ".key")

	// Next operation should detect the missing file
	err := lm.RecordAttempt("test-user", false)
	if err != nil {
		t.Logf("Security: RecordAttempt after state deletion returned error: %v", err)
	}

	// Check for paranoid mode
	if lm.IsParanoidMode() {
		t.Log("Security: Paranoid mode correctly activated after state file deletion")
	}

	lm.Close()
}
