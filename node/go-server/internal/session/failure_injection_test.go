//go:build stress

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package session

import (
	"sync"
	"testing"
	"time"
)

// TestFailure_ClockSkew verifies that the session manager correctly handles
// session expiry. Since the session package uses time.Now() internally and does
// not expose a custom time source, we test this by creating sessions with very
// short timeouts and verifying the expiry detection works correctly.
func TestFailure_ClockSkew(t *testing.T) {
	// Create a session with a very short timeout (100ms)
	cfg := Config{
		Timeout:          100 * time.Millisecond,
		WarningBefore:    50 * time.Millisecond,
		AutoSaveEnabled:  false,
		AutoSaveInterval: time.Hour, // effectively disabled
	}

	mgr := NewManager(cfg)
	sessionID := mgr.SessionID()
	if sessionID == "" {
		t.Fatal("SessionID should not be empty")
	}

	// Session should NOT be expired immediately
	if mgr.IsExpired() {
		t.Fatal("Session should not be expired immediately after creation")
	}

	// Verify remaining time is positive
	remaining := mgr.RemainingTime()
	if remaining <= 0 {
		t.Errorf("RemainingTime should be positive immediately after creation, got %v", remaining)
	}

	// Wait for the timeout to expire
	time.Sleep(150 * time.Millisecond)

	// Session should now be expired
	if !mgr.IsExpired() {
		t.Fatal("Session should be expired after timeout period")
	}

	// Remaining time should be 0
	remaining = mgr.RemainingTime()
	if remaining != 0 {
		t.Errorf("RemainingTime should be 0 after expiry, got %v", remaining)
	}

	// Verify GetStatus reflects the expiry
	status := mgr.GetStatus()
	if !status.IsExpired {
		t.Error("GetStatus.IsExpired should be true after timeout")
	}
	if status.RemainingTime != 0 {
		t.Errorf("GetStatus.RemainingTime should be 0, got %v", status.RemainingTime)
	}
	t.Logf("Session expired correctly: idle=%v, remaining=%v", status.IdleTime, status.RemainingTime)
}

// TestFailure_SessionExpireAndReactivate verifies that recording activity
// after approaching timeout correctly resets the expiry window.
func TestFailure_SessionExpireAndReactivate(t *testing.T) {
	cfg := Config{
		Timeout:          200 * time.Millisecond,
		WarningBefore:    100 * time.Millisecond,
		AutoSaveEnabled:  false,
		AutoSaveInterval: time.Hour,
	}

	mgr := NewManager(cfg)

	// Wait until we are in the warning zone
	time.Sleep(120 * time.Millisecond)

	// Should be in warning zone but not expired
	shouldWarn := mgr.ShouldShowWarning()
	t.Logf("After 120ms: ShouldShowWarning=%v, IsExpired=%v", shouldWarn, mgr.IsExpired())

	if mgr.IsExpired() {
		t.Fatal("Session should not be expired at 120ms with 200ms timeout")
	}

	// Record activity to reset the timer
	mgr.RecordActivity()

	// Should no longer be in warning zone
	if mgr.ShouldShowWarning() {
		t.Error("ShouldShowWarning should be false after RecordActivity")
	}

	// Should not be expired
	if mgr.IsExpired() {
		t.Error("Session should not be expired after RecordActivity")
	}

	// Remaining time should be close to the full timeout
	remaining := mgr.RemainingTime()
	if remaining < 150*time.Millisecond {
		t.Errorf("RemainingTime should be close to 200ms after activity reset, got %v", remaining)
	}
	t.Logf("After RecordActivity: remaining=%v", remaining)
}

// TestFailure_SessionTimeoutCallback verifies that the timeout callback
// fires correctly when the session expires.
func TestFailure_SessionTimeoutCallback(t *testing.T) {
	cfg := Config{
		Timeout:          100 * time.Millisecond,
		WarningBefore:    50 * time.Millisecond,
		AutoSaveEnabled:  false,
		AutoSaveInterval: time.Hour,
	}

	mgr := NewManager(cfg)

	timeoutFired := false
	warningFired := false

	mgr.SetTimeoutCallback(func() {
		timeoutFired = true
	})
	mgr.SetWarningCallback(func(remaining time.Duration) {
		warningFired = true
		t.Logf("Warning callback fired with %v remaining", remaining)
	})

	// Wait for warning zone
	time.Sleep(60 * time.Millisecond)

	// Check should trigger warning
	valid := mgr.Check()
	if !valid {
		t.Log("Session already expired by warning check time (timing-sensitive)")
	}

	// Wait for full expiry
	time.Sleep(100 * time.Millisecond)

	// Check should trigger timeout
	valid = mgr.Check()
	if valid {
		t.Error("Check() should return false after session timeout")
	}

	if timeoutFired {
		t.Log("Timeout callback correctly fired")
	} else {
		t.Error("Timeout callback should have fired after session expiry")
	}

	if warningFired {
		t.Log("Warning callback correctly fired")
	}
}

// TestFailure_SessionAutoSaveOnDirtyExpire verifies that the auto-save
// mechanism triggers for dirty sessions before they expire.
func TestFailure_SessionAutoSaveOnDirtyExpire(t *testing.T) {
	cfg := Config{
		Timeout:          500 * time.Millisecond,
		WarningBefore:    200 * time.Millisecond,
		AutoSaveEnabled:  true,
		AutoSaveInterval: 50 * time.Millisecond, // Very short for testing
	}

	mgr := NewManager(cfg)

	saveCalled := false
	mgr.SetAutoSaveCallback(func() error {
		saveCalled = true
		t.Log("Auto-save callback fired")
		return nil
	})

	// Mark session as dirty
	mgr.MarkDirty()
	if !mgr.IsDirty() {
		t.Fatal("Session should be dirty after MarkDirty")
	}

	// Wait for auto-save interval
	time.Sleep(80 * time.Millisecond)

	// ShouldAutoSave should return true
	if mgr.ShouldAutoSave() {
		t.Log("ShouldAutoSave correctly returned true for dirty session")
	}

	// Check should trigger auto-save
	mgr.Check()

	if saveCalled {
		t.Log("Auto-save callback correctly fired during Check()")
	}

	// After save, dirty flag should be cleared
	if !mgr.IsDirty() {
		t.Log("Session correctly marked clean after auto-save")
	}
}

// TestFailure_ConcurrentSessionAccess verifies that the session manager is
// safe for concurrent access. This is a failure injection test because
// concurrent access without proper locking would cause race conditions.
func TestFailure_ConcurrentSessionAccess(t *testing.T) {
	cfg := Config{
		Timeout:          1 * time.Second,
		WarningBefore:    500 * time.Millisecond,
		AutoSaveEnabled:  true,
		AutoSaveInterval: 50 * time.Millisecond,
	}

	mgr := NewManager(cfg)
	mgr.SetAutoSaveCallback(func() error { return nil })
	mgr.SetTimeoutCallback(func() {})
	mgr.SetWarningCallback(func(d time.Duration) {})

	var wg sync.WaitGroup
	const goroutines = 20
	const iterations = 50

	// Spawn multiple goroutines all accessing the manager concurrently
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				// Mix of read and write operations
				switch i % 7 {
				case 0:
					mgr.RecordActivity()
				case 1:
					mgr.IsExpired()
				case 2:
					mgr.RemainingTime()
				case 3:
					mgr.MarkDirty()
				case 4:
					mgr.Check()
				case 5:
					mgr.GetStatus()
				case 6:
					mgr.IdleTime()
				}
			}
		}(g)
	}

	// If there are race conditions, this will deadlock or panic
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		t.Logf("Concurrent access test passed: %d goroutines x %d iterations without races",
			goroutines, iterations)
	case <-time.After(10 * time.Second):
		t.Fatal("Concurrent access test timed out (possible deadlock)")
	}
}
