// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package session provides session management with DoD compliance timeout.
package session

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// =============================================================================
// CONFIG TESTS
// =============================================================================

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Timeout != 15*time.Minute {
		t.Errorf("Default Timeout = %v, want 15m", cfg.Timeout)
	}
	if cfg.WarningBefore != 2*time.Minute {
		t.Errorf("Default WarningBefore = %v, want 2m", cfg.WarningBefore)
	}
	if !cfg.AutoSaveEnabled {
		t.Error("Default AutoSaveEnabled should be true")
	}
	if cfg.AutoSaveInterval != 30*time.Second {
		t.Errorf("Default AutoSaveInterval = %v, want 30s", cfg.AutoSaveInterval)
	}
}

// =============================================================================
// MANAGER CREATION TESTS
// =============================================================================

func TestNewManager(t *testing.T) {
	cfg := DefaultConfig()
	m := NewManager(cfg)

	if m == nil {
		t.Fatal("NewManager returned nil")
	}

	// Check session ID format
	if !strings.HasPrefix(m.SessionID(), "sess_") {
		t.Errorf("SessionID should start with 'sess_', got %q", m.SessionID())
	}

	// Check times are set
	if m.StartTime().IsZero() {
		t.Error("StartTime should not be zero")
	}
}

// =============================================================================
// SESSION STATE TESTS
// =============================================================================

func TestManager_SessionID(t *testing.T) {
	m := NewManager(DefaultConfig())
	id1 := m.SessionID()
	id2 := m.SessionID()

	if id1 != id2 {
		t.Error("SessionID should be consistent")
	}
	if id1 == "" {
		t.Error("SessionID should not be empty")
	}
}

func TestManager_Duration(t *testing.T) {
	m := NewManager(DefaultConfig())

	// Poll until duration is measurable (non-zero).
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for non-zero duration")
		default:
			if d := m.Duration(); d > 0 {
				return // pass
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
}

func TestManager_IdleTime(t *testing.T) {
	m := NewManager(DefaultConfig())

	// Poll until idle time is measurable.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for non-zero idle time")
		default:
			if idle := m.IdleTime(); idle > 0 {
				goto idleMeasured
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
idleMeasured:

	// Record activity and check idle resets
	m.RecordActivity()
	idle := m.IdleTime()
	if idle > 5*time.Millisecond {
		t.Errorf("IdleTime should be near zero after RecordActivity, got %v", idle)
	}
}

func TestManager_RemainingTime(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 100 * time.Millisecond
	m := NewManager(cfg)

	remaining := m.RemainingTime()
	if remaining > 100*time.Millisecond || remaining < 90*time.Millisecond {
		t.Errorf("RemainingTime should be close to timeout, got %v", remaining)
	}

	// Poll until remaining time reaches 0.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for RemainingTime to reach 0")
		default:
			if m.RemainingTime() == 0 {
				return // pass
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// =============================================================================
// ACTIVITY TRACKING TESTS
// =============================================================================

func TestManager_RecordActivity(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 50 * time.Millisecond
	cfg.WarningBefore = 20 * time.Millisecond
	m := NewManager(cfg)

	// Poll until we enter warning zone (idle >= 30ms with 50ms timeout, 20ms warning).
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for warning zone")
		default:
			if m.RemainingTime() <= 20*time.Millisecond && m.RemainingTime() > 0 {
				goto inWarningZone
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
inWarningZone:

	// Record activity should reset idle time
	m.RecordActivity()

	remaining := m.RemainingTime()
	if remaining < 40*time.Millisecond {
		t.Errorf("RemainingTime should be near timeout after RecordActivity, got %v", remaining)
	}
}

func TestManager_DirtyState(t *testing.T) {
	m := NewManager(DefaultConfig())

	if m.IsDirty() {
		t.Error("New session should not be dirty")
	}

	m.MarkDirty()
	if !m.IsDirty() {
		t.Error("Session should be dirty after MarkDirty")
	}

	m.MarkClean()
	if m.IsDirty() {
		t.Error("Session should not be dirty after MarkClean")
	}
}

// =============================================================================
// TIMEOUT TESTS
// =============================================================================

func TestManager_IsExpired(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 50 * time.Millisecond
	m := NewManager(cfg)

	if m.IsExpired() {
		t.Error("New session should not be expired")
	}

	// Poll until expired.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for session to expire")
		default:
			if m.IsExpired() {
				return // pass
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestManager_ShouldShowWarning(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 100 * time.Millisecond
	cfg.WarningBefore = 30 * time.Millisecond
	m := NewManager(cfg)

	// Should not show warning initially
	if m.ShouldShowWarning() {
		t.Error("Should not show warning initially")
	}

	// Poll until warning threshold is crossed (remaining <= 30ms).
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for warning threshold")
		default:
			if m.ShouldShowWarning() {
				goto warningShown
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
warningShown:

	// Calling again should return false (already shown)
	m.mu.Lock()
	m.warningShown = true
	m.mu.Unlock()

	if m.ShouldShowWarning() {
		t.Error("Should not show warning again after already shown")
	}
}

func TestManager_ShouldAutoSave(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoSaveEnabled = true
	cfg.AutoSaveInterval = 20 * time.Millisecond
	m := NewManager(cfg)

	// Not dirty - should not save
	if m.ShouldAutoSave() {
		t.Error("Should not auto-save when not dirty")
	}

	// Mark dirty
	m.MarkDirty()

	// Poll until auto-save interval has elapsed.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for ShouldAutoSave")
		default:
			if m.ShouldAutoSave() {
				return // pass
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// =============================================================================
// CALLBACK TESTS
// =============================================================================

func TestManager_TimeoutCallback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 30 * time.Millisecond
	m := NewManager(cfg)

	called := false
	m.SetTimeoutCallback(func() {
		called = true
	})

	// Poll until session expires, then Check() to trigger callback.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for session timeout")
		default:
			m.Check()
			if called {
				return // pass
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestManager_WarningCallback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 50 * time.Millisecond
	cfg.WarningBefore = 20 * time.Millisecond
	m := NewManager(cfg)

	called := false
	var remainingTime time.Duration
	m.SetWarningCallback(func(remaining time.Duration) {
		called = true
		remainingTime = remaining
	})

	// Poll + Check() until warning callback fires.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for warning callback")
		default:
			m.Check()
			if called {
				goto callbackFired
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
callbackFired:

	if remainingTime <= 0 {
		t.Error("Remaining time should be positive")
	}
}

func TestManager_AutoSaveCallback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoSaveEnabled = true
	cfg.AutoSaveInterval = 20 * time.Millisecond
	m := NewManager(cfg)

	called := false
	m.SetAutoSaveCallback(func() error {
		called = true
		return nil
	})

	m.MarkDirty()

	// Poll + Check() until auto-save callback fires.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for auto-save callback")
		default:
			m.Check()
			if called {
				goto autoSaveFired
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
autoSaveFired:

	// Should be marked clean after successful save
	if m.IsDirty() {
		t.Error("Session should be clean after successful auto-save")
	}
}

// =============================================================================
// CONFIGURATION TESTS
// =============================================================================

func TestManager_SetTimeout(t *testing.T) {
	m := NewManager(DefaultConfig())

	m.SetTimeout(5 * time.Minute)

	// Verify by checking remaining time
	remaining := m.RemainingTime()
	if remaining > 5*time.Minute {
		t.Errorf("RemainingTime should be <= 5m after SetTimeout, got %v", remaining)
	}
}

func TestManager_SetWarningTime(t *testing.T) {
	m := NewManager(DefaultConfig())
	m.SetWarningTime(1 * time.Minute)
	// Just verify no panic - internal state
}

func TestManager_SetAutoSaveEnabled(t *testing.T) {
	m := NewManager(DefaultConfig())

	m.SetAutoSaveEnabled(false)
	m.MarkDirty()

	if m.ShouldAutoSave() {
		t.Error("Should not auto-save when disabled")
	}
}

func TestManager_SetAutoSaveInterval(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoSaveInterval = 1 * time.Hour
	m := NewManager(cfg)

	m.SetAutoSaveInterval(10 * time.Millisecond)
	m.MarkDirty()

	// Poll until ShouldAutoSave returns true.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for ShouldAutoSave after interval change")
		default:
			if m.ShouldAutoSave() {
				return // pass
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
}

// =============================================================================
// STATUS TESTS
// =============================================================================

func TestManager_GetStatus(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 100 * time.Millisecond
	m := NewManager(cfg)

	m.MarkDirty()

	// Poll until we get measurable duration/idle.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for measurable status")
		default:
			status := m.GetStatus()
			if status.Duration > 0 && status.IdleTime > 0 {
				// Verify all status fields.
				if status.SessionID == "" {
					t.Error("Status.SessionID should not be empty")
				}
				if status.RemainingTime <= 0 || status.RemainingTime > 100*time.Millisecond {
					t.Error("Status.RemainingTime should be reasonable")
				}
				if !status.IsDirty {
					t.Error("Status.IsDirty should be true")
				}
				if status.IsExpired {
					t.Error("Status.IsExpired should be false")
				}
				return // pass
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
}

// =============================================================================
// FORMAT TESTS
// =============================================================================

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		input time.Duration
		want  string
	}{
		{30 * time.Second, "30s"},
		{90 * time.Second, "1m 30s"},
		{5 * time.Minute, "5m"},
		{5*time.Minute + 30*time.Second, "5m 30s"},
	}

	for _, tc := range tests {
		got := FormatDuration(tc.input)
		if got != tc.want {
			t.Errorf("FormatDuration(%v) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// =============================================================================
// CONCURRENCY TESTS
// =============================================================================

func TestManager_ConcurrentAccess(t *testing.T) {
	m := NewManager(DefaultConfig())

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = m.SessionID()
				_ = m.Duration()
				_ = m.IdleTime()
				_ = m.RemainingTime()
				_ = m.IsExpired()
				_ = m.IsDirty()
				m.RecordActivity()
				m.MarkDirty()
				m.MarkClean()
			}
		}()
	}
	wg.Wait()
}

// =============================================================================
// CHECK INTEGRATION TEST
// =============================================================================

func TestManager_Check_Integration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Timeout = 100 * time.Millisecond
	cfg.WarningBefore = 30 * time.Millisecond
	cfg.AutoSaveEnabled = true
	cfg.AutoSaveInterval = 20 * time.Millisecond
	m := NewManager(cfg)

	warningCalled := false
	timeoutCalled := false
	autoSaveCalled := false

	m.SetWarningCallback(func(remaining time.Duration) {
		warningCalled = true
	})
	m.SetTimeoutCallback(func() {
		timeoutCalled = true
	})
	m.SetAutoSaveCallback(func() error {
		autoSaveCalled = true
		return nil
	})

	// Initial check - nothing should trigger
	result := m.Check()
	if !result {
		t.Error("Check should return true initially")
	}

	// Mark dirty and poll until auto-save fires.
	m.MarkDirty()
	dl := time.After(2 * time.Second)
	for !autoSaveCalled {
		select {
		case <-dl:
			t.Fatal("timed out waiting for auto-save callback")
		default:
			m.Check()
			time.Sleep(5 * time.Millisecond)
		}
	}

	// Poll until warning fires.
	dl = time.After(2 * time.Second)
	for !warningCalled {
		select {
		case <-dl:
			t.Fatal("timed out waiting for warning callback")
		default:
			m.Check()
			time.Sleep(5 * time.Millisecond)
		}
	}

	// Poll until timeout fires.
	dl = time.After(2 * time.Second)
	for !timeoutCalled {
		select {
		case <-dl:
			t.Fatal("timed out waiting for timeout callback")
		default:
			result = m.Check()
			time.Sleep(5 * time.Millisecond)
		}
	}
	if result {
		t.Error("Check should return false after timeout")
	}
}
