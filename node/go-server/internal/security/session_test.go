// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"testing"
	"time"
)

func TestNewSessionManager_DefaultTimeout(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if sm == nil {
		t.Fatal("NewDefaultSessionManager returned nil")
	}
	if sm.GetTimeout() != DefaultSessionTimeout {
		t.Errorf("expected timeout %v, got %v", DefaultSessionTimeout, sm.GetTimeout())
	}
}

func TestNewSessionManager_CustomTimeout(t *testing.T) {	t.Parallel()

	timeout := 10 * time.Minute
	sm := NewSessionManager(timeout)
	if sm.GetTimeout() != timeout {
		t.Errorf("expected timeout %v, got %v", timeout, sm.GetTimeout())
	}
}

func TestNewSessionManager_ClampBelowMin(t *testing.T) {	t.Parallel()

	sm := NewSessionManager(1 * time.Second)
	if sm.GetTimeout() < MinSessionTimeout {
		t.Errorf("timeout %v below minimum %v", sm.GetTimeout(), MinSessionTimeout)
	}
}

func TestNewSessionManager_ClampAboveMax(t *testing.T) {	t.Parallel()

	sm := NewSessionManager(999 * time.Hour)
	if sm.GetTimeout() > MaxSessionTimeout {
		t.Errorf("timeout %v above maximum %v", sm.GetTimeout(), MaxSessionTimeout)
	}
}

func TestNewSessionManager_EnabledByDefault(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if !sm.IsEnabled() {
		t.Error("expected session manager to be enabled by default")
	}
}

func TestNewSessionManager_WarningBefore(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if sm.GetWarningBefore() != DefaultWarningBefore {
		t.Errorf("expected warning before %v, got %v", DefaultWarningBefore, sm.GetWarningBefore())
	}
}

func TestStartSession_Success(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	session, err := sm.StartSession()
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	defer sm.EndSession()
	if session == nil {
		t.Fatal("StartSession returned nil session")
	}
	if session.ID == "" {
		t.Error("session ID should not be empty")
	}
	if session.State != SessionActive {
		t.Errorf("expected SessionActive, got %v", session.State)
	}
}

func TestStartSession_IDHasPrefix(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	session, err := sm.StartSession()
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	defer sm.EndSession()
	if len(session.ID) < 5 || session.ID[:5] != "sess_" {
		t.Errorf("session ID should start with sess_, got %q", session.ID)
	}
}

func TestStartSession_UniqueIDs(t *testing.T) {	t.Parallel()

	ids := make(map[string]bool)
	for i := 0; i < 100; i++ {
		sm := NewDefaultSessionManager()
		session, err := sm.StartSession()
		if err != nil {
			t.Fatalf("StartSession failed on iteration %d: %v", i, err)
		}
		if ids[session.ID] {
			t.Fatalf("duplicate session ID: %s", session.ID)
		}
		ids[session.ID] = true
		sm.EndSession()
	}
}

func TestStartSession_DuplicateFails(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, err := sm.StartSession()
	if err != nil {
		t.Fatalf("first StartSession failed: %v", err)
	}
	defer sm.EndSession()
	_, err = sm.StartSession()
	if err == nil {
		t.Error("expected error when starting duplicate session")
	}
}

func TestStartSession_Disabled(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	sm.SetEnabled(false)
	_, err := sm.StartSession()
	if err == nil {
		t.Error("expected error when session management is disabled")
	}
}

func TestEndSession_Basic(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, err := sm.StartSession()
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	sm.EndSession()
	if sm.GetSession() != nil {
		t.Error("session should be nil after EndSession")
	}
}

func TestEndSession_Idempotent(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	sm.EndSession()
	sm.EndSession()
}

func TestSessionState_String(t *testing.T) {	t.Parallel()

	tests := []struct {
		state    SessionState
		expected string
	}{
		{SessionActive, "ACTIVE"},
		{SessionWarning, "WARNING"},
		{SessionLocked, "LOCKED"},
		{SessionExpired, "EXPIRED"},
	}
	for _, tc := range tests {
		if tc.state.String() != tc.expected {
			t.Errorf("expected %q, got %q", tc.expected, tc.state.String())
		}
	}
}

func TestSessionState_IsActive(t *testing.T) {	t.Parallel()

	if !SessionActive.IsActive() {
		t.Error("SessionActive.IsActive() should be true")
	}
	if !SessionWarning.IsActive() {
		t.Error("SessionWarning.IsActive() should be true")
	}
	if SessionLocked.IsActive() {
		t.Error("SessionLocked.IsActive() should be false")
	}
	if SessionExpired.IsActive() {
		t.Error("SessionExpired.IsActive() should be false")
	}
}

func TestSessionState_RequiresReauth(t *testing.T) {	t.Parallel()

	if SessionActive.RequiresReauth() {
		t.Error("SessionActive should not require reauth")
	}
	if !SessionExpired.RequiresReauth() {
		t.Error("SessionExpired should require reauth")
	}
}

func TestGetState_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if sm.GetState() != SessionExpired {
		t.Errorf("expected SessionExpired for no session, got %v", sm.GetState())
	}
}

func TestGetState_ActiveSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	if sm.GetState() != SessionActive {
		t.Errorf("expected SessionActive, got %v", sm.GetState())
	}
}

func TestIsExpired_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if !sm.IsExpired() {
		t.Error("expected expired when no session exists")
	}
}

func TestIsExpired_ActiveSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	if sm.IsExpired() {
		t.Error("active session should not be expired")
	}
}

func TestRequireReauth_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if !sm.RequireReauth() {
		t.Error("expected reauth required when no session")
	}
}

func TestRequireReauth_ActiveSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	if sm.RequireReauth() {
		t.Error("active session should not require reauth")
	}
}

func TestRefreshSession_Success(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()

	// Poll until clock has advanced past session start, then refresh.
	deadline := time.After(2 * time.Second)
	startTime := time.Now()
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for clock to advance")
		default:
			if time.Now().After(startTime) {
				goto clockAdvanced1
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
clockAdvanced1:

	err := sm.RefreshSession()
	if err != nil {
		t.Errorf("RefreshSession failed: %v", err)
	}
}

func TestRefreshSession_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	err := sm.RefreshSession()
	if err == nil {
		t.Error("expected error refreshing with no session")
	}
}

func TestRefreshSession_UpdatesLastActivity(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	session, _ := sm.StartSession()
	defer sm.EndSession()
	initialActivity := session.LastActivity

	// Poll until clock has advanced past the initial activity timestamp.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for clock to advance past initial activity")
		default:
			if time.Now().After(initialActivity) {
				goto clockAdvanced2
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
clockAdvanced2:

	_ = sm.RefreshSession()
	session.mu.RLock()
	updatedActivity := session.LastActivity
	session.mu.RUnlock()
	if !updatedActivity.After(initialActivity) {
		t.Error("LastActivity should be updated after refresh")
	}
}

func TestTimeRemaining_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if sm.TimeRemaining() != 0 {
		t.Error("expected 0 time remaining with no session")
	}
}

func TestTimeRemaining_ActiveSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	remaining := sm.TimeRemaining()
	if remaining <= 0 {
		t.Error("expected positive time remaining for active session")
	}
	if remaining > sm.GetTimeout() {
		t.Error("remaining time should not exceed timeout")
	}
}

func TestSetCallbacks_NoPanic(t *testing.T) {	t.Parallel()

	sm := NewSessionManager(MinSessionTimeout)
	_, _ = sm.StartSession()
	defer sm.EndSession()
	sm.SetCallbacks(func() {}, func() {})
}

func TestSetCallbacks_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	sm.SetCallbacks(func() {}, func() {})
}

func TestSetEnabled_Toggle(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	sm.SetEnabled(false)
	if sm.IsEnabled() {
		t.Error("expected disabled after SetEnabled(false)")
	}
	sm.SetEnabled(true)
	if !sm.IsEnabled() {
		t.Error("expected enabled after SetEnabled(true)")
	}
}

func TestSetUserID_Active(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	sm.SetUserID("test-user")
	session := sm.GetSession()
	session.mu.RLock()
	uid := session.UserID
	session.mu.RUnlock()
	if uid != "test-user" {
		t.Errorf("expected user ID test-user, got %q", uid)
	}
}

func TestSetUserID_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	sm.SetUserID("nobody")
}

func TestRotateSessionID_Success(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	session, _ := sm.StartSession()
	defer sm.EndSession()
	oldID := session.ID
	newID, err := sm.RotateSessionID("privilege-escalation")
	if err != nil {
		t.Fatalf("RotateSessionID failed: %v", err)
	}
	if newID == oldID {
		t.Error("new session ID should differ from old")
	}
	if newID == "" {
		t.Error("new session ID should not be empty")
	}
}

func TestRotateSessionID_NoSession(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, err := sm.RotateSessionID("test")
	if err == nil {
		t.Error("expected error rotating with no session")
	}
}

func TestDefaultSessionTimeout_Is15Minutes(t *testing.T) {	t.Parallel()

	expected := 15 * time.Minute
	if DefaultSessionTimeout != expected {
		t.Errorf("expected DefaultSessionTimeout %v, got %v", expected, DefaultSessionTimeout)
	}
}

func TestDefaultWarningBefore_Is2Minutes(t *testing.T) {	t.Parallel()

	expected := 2 * time.Minute
	if DefaultWarningBefore != expected {
		t.Errorf("expected DefaultWarningBefore %v, got %v", expected, DefaultWarningBefore)
	}
}

func TestMinSessionTimeout_Positive(t *testing.T) {	t.Parallel()

	if MinSessionTimeout <= 0 {
		t.Error("MinSessionTimeout must be positive")
	}
}

func TestMaxSessionTimeout_GreaterThanMin(t *testing.T) {	t.Parallel()

	if MaxSessionTimeout <= MinSessionTimeout {
		t.Error("MaxSessionTimeout must be greater than MinSessionTimeout")
	}
}

func TestAbsoluteSessionMaxDuration_Positive(t *testing.T) {	t.Parallel()

	if AbsoluteSessionMaxDuration <= 0 {
		t.Error("AbsoluteSessionMaxDuration must be positive")
	}
}

func TestGetSession_NilWhenNone(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	if sm.GetSession() != nil {
		t.Error("expected nil session when none started")
	}
}

func TestGetSession_NotNilWhenActive(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	defer sm.EndSession()
	if sm.GetSession() == nil {
		t.Error("expected non-nil session when active")
	}
}

func TestStartSession_AfterEnd(t *testing.T) {	t.Parallel()

	sm := NewDefaultSessionManager()
	_, _ = sm.StartSession()
	sm.EndSession()
	session, err := sm.StartSession()
	if err != nil {
		t.Fatalf("StartSession after EndSession failed: %v", err)
	}
	defer sm.EndSession()
	if session == nil {
		t.Fatal("expected non-nil session")
	}
}
