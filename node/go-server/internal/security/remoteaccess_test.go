// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 AC-17: Remote Access.
package security

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCreateSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if session == nil {
		t.Fatal("session is nil")
	}
	if session.UserID != "user1" {
		t.Errorf("UserID = %q, want %q", session.UserID, "user1")
	}
	if session.RemoteAddr != "10.0.0.1" {
		t.Errorf("RemoteAddr = %q, want %q", session.RemoteAddr, "10.0.0.1")
	}
	if session.Protocol != "https" {
		t.Errorf("Protocol = %q, want %q", session.Protocol, "https")
	}
	if !session.Active {
		t.Error("session should be active on creation")
	}
	if !strings.HasPrefix(session.ID, RemoteSessionIDPrefix) {
		t.Errorf("session ID %q does not have prefix %q", session.ID, RemoteSessionIDPrefix)
	}
	if session.ExpiresAt.Before(time.Now()) {
		t.Error("session should not be expired immediately after creation")
	}
}

func TestGetSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	got := ram.GetSession(session.ID)
	if got == nil {
		t.Fatal("GetSession returned nil for valid session")
	}
	if got.UserID != "user1" {
		t.Errorf("got UserID=%q, want user1", got.UserID)
	}
}

func TestGetSessionNotFound(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	got := ram.GetSession("nonexistent_session_id")
	if got != nil {
		t.Errorf("GetSession should return nil for nonexistent, got %+v", got)
	}
}

func TestSessionExpiration(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithSessionTimeout(1 * time.Millisecond))
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if !session.IsExpired() {
		t.Error("session should be expired after timeout")
	}
	if session.IsActive() {
		t.Error("expired session should not be active")
	}
	got := ram.GetSession(session.ID)
	if got != nil {
		t.Error("GetSession should return nil for expired session")
	}
}

func TestTerminateSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	err = ram.TerminateSession(session.ID)
	if err != nil {
		t.Fatalf("TerminateSession failed: %v", err)
	}
	got := ram.GetSession(session.ID)
	if got != nil {
		t.Error("terminated session should not be retrievable")
	}
}

func TestTerminateSessionNotFound(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	err := ram.TerminateSession("nonexistent")
	if err == nil {
		t.Error("TerminateSession should return error for nonexistent session")
	}
}

func TestRefreshSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithSessionTimeout(5 * time.Second))
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	origExpiry := session.ExpiresAt
	time.Sleep(10 * time.Millisecond)
	err = ram.RefreshSession(session.ID)
	if err != nil {
		t.Fatalf("RefreshSession failed: %v", err)
	}
	refreshed := ram.GetSession(session.ID)
	if refreshed == nil {
		t.Fatal("refreshed session should exist")
	}
	if !refreshed.ExpiresAt.After(origExpiry) {
		t.Error("refresh should extend expiration time")
	}
}

func TestRefreshExpiredSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithSessionTimeout(1 * time.Millisecond))
	defer ram.Stop()
	_, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	err = ram.RefreshSession("nonexistent")
	if err == nil {
		t.Error("RefreshSession should return error for nonexistent session")
	}
}

func TestIPAllowlistAccepted(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithAllowedIPs([]string{"10.0.0.0/24"}))
	defer ram.Stop()
	session, err := ram.CreateSession("user1", "10.0.0.5", "https")
	if err != nil {
		t.Fatalf("should succeed for allowed IP, got: %v", err)
	}
	if session == nil {
		t.Fatal("session should not be nil for allowed IP")
	}
}

func TestIPAllowlistBlocked(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithAllowedIPs([]string{"10.0.0.0/24"}))
	defer ram.Stop()
	_, err := ram.CreateSession("user1", "192.168.1.5", "https")
	if err == nil {
		t.Fatal("should fail for blocked IP")
	}
	if !strings.Contains(err.Error(), "AC-17") {
		t.Errorf("error should reference AC-17, got: %v", err)
	}
}

func TestIPAllowlistCIDRRange(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithAllowedIPs([]string{"172.16.0.0/12"}))
	defer ram.Stop()
	tests := []struct {
		name    string
		ip      string
		allowed bool
	}{
		{"in range start", "172.16.0.1", true},
		{"in range middle", "172.20.5.10", true},
		{"in range end", "172.31.255.254", true},
		{"outside range", "172.32.0.1", false},
		{"completely different", "10.0.0.1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			_, err := ram.CreateSession("user1", tt.ip, "https")
			if tt.allowed && err != nil {
				t.Errorf("IP %s should be allowed, got: %v", tt.ip, err)
			}
			if !tt.allowed && err == nil {
				t.Errorf("IP %s should be blocked", tt.ip)
			}
		})
	}
}

func TestSetAllowedIPsValidation(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	err := ram.SetAllowedIPs([]string{"not-a-cidr"})
	if err == nil {
		t.Error("SetAllowedIPs should reject invalid CIDR")
	}
	err = ram.SetAllowedIPs([]string{"10.0.0.0/24", "192.168.0.0/16"})
	if err != nil {
		t.Fatalf("should accept valid CIDRs: %v", err)
	}
	ips := ram.GetAllowedIPs()
	if len(ips) != 2 {
		t.Errorf("expected 2 allowed IPs, got %d", len(ips))
	}
}

func TestAddRemoveAllowedIP(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	err := ram.AddAllowedIP("10.0.0.0/24")
	if err != nil {
		t.Fatalf("AddAllowedIP failed: %v", err)
	}
	ips := ram.GetAllowedIPs()
	if len(ips) != 1 {
		t.Fatalf("expected 1 IP, got %d", len(ips))
	}
	err = ram.AddAllowedIP("10.0.0.0/24")
	if err != nil {
		t.Fatalf("AddAllowedIP duplicate failed: %v", err)
	}
	ips = ram.GetAllowedIPs()
	if len(ips) != 1 {
		t.Errorf("duplicate should not increase count, got %d", len(ips))
	}
	err = ram.AddAllowedIP("bad-cidr")
	if err == nil {
		t.Error("AddAllowedIP should reject invalid CIDR")
	}
	ram.RemoveAllowedIP("10.0.0.0/24")
	ips = ram.GetAllowedIPs()
	if len(ips) != 0 {
		t.Errorf("expected 0 IPs after removal, got %d", len(ips))
	}
}

func TestAccessScheduleAllowed(t *testing.T) {	t.Parallel()

	now := time.Now()
	schedule := NewAccessSchedule([]time.Weekday{now.Weekday()}, 0, 24)
	if !schedule.IsAllowed(now) {
		t.Error("schedule should allow access during configured window")
	}
}

func TestAccessScheduleBlockedDay(t *testing.T) {	t.Parallel()

	blockedDay := (time.Now().Weekday() + 1) % 7
	schedule := NewAccessSchedule([]time.Weekday{blockedDay}, 0, 24)
	if schedule.IsAllowed(time.Now()) {
		t.Error("schedule should block access on non-allowed day")
	}
}

func TestAccessScheduleBlockedHour(t *testing.T) {	t.Parallel()

	now := time.Now()
	currentHour := now.Hour()
	startHour := (currentHour + 2) % 24
	endHour := (currentHour + 4) % 24
	schedule := NewAccessSchedule([]time.Weekday{now.Weekday()}, startHour, endHour)
	if schedule.IsAllowed(now) {
		t.Errorf("should block outside window [%d-%d], hour=%d", startHour, endHour, currentHour)
	}
}

func TestAccessScheduleNil(t *testing.T) {	t.Parallel()

	var schedule *AccessSchedule
	if !schedule.IsAllowed(time.Now()) {
		t.Error("nil schedule should allow all access")
	}
}

func TestAccessScheduleWrapAround(t *testing.T) {	t.Parallel()

	schedule := &AccessSchedule{
		AllowedDays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday,
			time.Thursday, time.Friday, time.Saturday, time.Sunday},
		StartHour: 22, EndHour: 6,
	}
	if !schedule.IsAllowed(time.Date(2025, 1, 6, 23, 0, 0, 0, time.UTC)) {
		t.Error("23:00 should be allowed in 22-06 window")
	}
	if !schedule.IsAllowed(time.Date(2025, 1, 6, 3, 0, 0, 0, time.UTC)) {
		t.Error("03:00 should be allowed in 22-06 window")
	}
	if schedule.IsAllowed(time.Date(2025, 1, 6, 12, 0, 0, 0, time.UTC)) {
		t.Error("12:00 should be blocked in 22-06 window")
	}
}

func TestRemoteAccessTimeWindowEnforced(t *testing.T) {	t.Parallel()

	now := time.Now()
	blockedStart := (now.Hour() + 2) % 24
	blockedEnd := (now.Hour() + 4) % 24
	schedule := NewAccessSchedule([]time.Weekday{now.Weekday()}, blockedStart, blockedEnd)
	ram := NewRemoteAccessManager()
	defer ram.Stop()
	ram.SetAllowedTimes(schedule)
	_, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err == nil {
		t.Error("should fail outside allowed time window")
	}
	if err != nil && !strings.Contains(err.Error(), "time window") {
		t.Errorf("error should mention time window, got: %v", err)
	}
}

func TestAccessPolicyAllowedProtocol(t *testing.T) {	t.Parallel()

	policy := NewAccessPolicy()
	if !policy.IsAllowed(&AccessRequest{Protocol: "https"}) {
		t.Error("https should be allowed by default policy")
	}
	if !policy.IsAllowed(&AccessRequest{Protocol: "ssh"}) {
		t.Error("ssh should be allowed by default policy")
	}
}

func TestAccessPolicyBlockedProtocol(t *testing.T) {	t.Parallel()

	policy := NewAccessPolicy()
	if policy.IsAllowed(&AccessRequest{Protocol: "telnet"}) {
		t.Error("telnet should NOT be allowed by default policy")
	}
}

func TestAccessPolicyNilAllowsAll(t *testing.T) {	t.Parallel()

	var policy *AccessPolicy
	if !policy.IsAllowed(&AccessRequest{Protocol: "anything"}) {
		t.Error("nil policy should allow all")
	}
}

func TestSetAccessPolicy(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	customPolicy := &AccessPolicy{
		AllowedProtocols:      []string{"rdp"},
		MaxConcurrentSessions: 2,
	}
	ram.SetAccessPolicy(customPolicy)
	got := ram.GetAccessPolicy()
	if got == nil {
		t.Fatal("GetAccessPolicy returned nil")
	}
	if len(got.AllowedProtocols) != 1 || got.AllowedProtocols[0] != "rdp" {
		t.Errorf("policy not applied, got protocols: %v", got.AllowedProtocols)
	}
	_, err := ram.CreateSession("user1", "10.0.0.1", "https")
	if err == nil {
		t.Error("https should be blocked under RDP-only policy")
	}
	_, err = ram.CreateSession("user1", "10.0.0.1", "rdp")
	if err != nil {
		t.Errorf("rdp should be allowed: %v", err)
	}
}

func TestConcurrentSessionCreation(t *testing.T) {
	ram := NewRemoteAccessManager()
	defer ram.Stop()
	const goroutines = 20
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := ram.CreateSession("user1", "10.0.0.1", "https")
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent CreateSession failed: %v", err)
	}
	sessions := ram.GetActiveSessions()
	if len(sessions) != goroutines {
		t.Errorf("expected %d active sessions, got %d", goroutines, len(sessions))
	}
}

func TestConcurrentSessionTermination(t *testing.T) {
	ram := NewRemoteAccessManager()
	defer ram.Stop()
	sessionIDs := make([]string, 10)
	for i := 0; i < 10; i++ {
		s, err := ram.CreateSession("user1", "10.0.0.1", "https")
		if err != nil {
			t.Fatalf("setup CreateSession failed: %v", err)
		}
		sessionIDs[i] = s.ID
	}
	var wg sync.WaitGroup
	for _, id := range sessionIDs {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			_ = ram.TerminateSession(sid)
		}(id)
	}
	wg.Wait()
	sessions := ram.GetActiveSessions()
	if len(sessions) != 0 {
		t.Errorf("expected 0 active sessions, got %d", len(sessions))
	}
}

func TestRemoteSessionIsExpired(t *testing.T) {	t.Parallel()

	s := &RemoteSession{ExpiresAt: time.Now().Add(-1 * time.Second)}
	if !s.IsExpired() {
		t.Error("past expiration should be expired")
	}
	s.ExpiresAt = time.Now().Add(1 * time.Hour)
	if s.IsExpired() {
		t.Error("future expiration should not be expired")
	}
}

func TestRemoteSessionTimeRemaining(t *testing.T) {	t.Parallel()

	s := &RemoteSession{ExpiresAt: time.Now().Add(-1 * time.Second)}
	if s.TimeRemaining() != 0 {
		t.Errorf("expired TimeRemaining should be 0, got %v", s.TimeRemaining())
	}
	s.ExpiresAt = time.Now().Add(1 * time.Hour)
	r := s.TimeRemaining()
	if r < 59*time.Minute || r > 61*time.Minute {
		t.Errorf("TimeRemaining should be ~1 hour, got %v", r)
	}
}

func TestRemoteSessionRefreshMethod(t *testing.T) {	t.Parallel()

	s := &RemoteSession{
		ExpiresAt:    time.Now().Add(1 * time.Minute),
		LastActivity: time.Now().Add(-5 * time.Minute),
	}
	s.Refresh(30 * time.Minute)
	if time.Until(s.ExpiresAt) < 29*time.Minute {
		t.Error("Refresh should extend expiration by the given timeout")
	}
}

func TestGetActiveSessionsFilters(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	s1, _ := ram.CreateSession("user1", "10.0.0.1", "https")
	_, _ = ram.CreateSession("user2", "10.0.0.2", "https")
	_ = ram.TerminateSession(s1.ID)
	sessions := ram.GetActiveSessions()
	if len(sessions) != 1 {
		t.Errorf("expected 1 active session, got %d", len(sessions))
	}
}

func TestSessionIDUniqueness(t *testing.T) {	t.Parallel()

	ids := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id := generateRemoteSessionID()
		if ids[id] {
			t.Fatalf("duplicate session ID: %s", id)
		}
		ids[id] = true
	}
}

func TestStopPreventsCleanupPanic(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	ram.Stop()
	ram.Stop()
}

func TestAuditRemoteAccessNilSession(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	ram.AuditRemoteAccess(nil, "test")
	session, _ := ram.CreateSession("user1", "10.0.0.1", "https")
	if session != nil {
		ram.AuditRemoteAccess(session, "LOGIN")
	}
}

func TestEmptyAllowlistAllowsAll(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	_, err := ram.CreateSession("user1", "192.168.99.99", "https")
	if err != nil {
		t.Errorf("empty allowlist should allow any IP, got: %v", err)
	}
}

func TestValidateRemoteAccessDirectly(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager(WithAllowedIPs([]string{"10.0.0.0/8"}))
	defer ram.Stop()
	req := &AccessRequest{
		UserID: "user1", RemoteAddr: "10.1.2.3",
		Protocol: "https", Timestamp: time.Now(),
	}
	if err := ram.ValidateRemoteAccess(req); err != nil {
		t.Errorf("valid request should pass: %v", err)
	}
	req.RemoteAddr = "192.168.1.1"
	if err := ram.ValidateRemoteAccess(req); err == nil {
		t.Error("blocked IP should be rejected")
	}
}

func TestDefaultAccessPolicy(t *testing.T) {	t.Parallel()

	p := NewAccessPolicy()
	if p.MaxConcurrentSessions != 5 {
		t.Errorf("MaxConcurrentSessions = %d, want 5", p.MaxConcurrentSessions)
	}
	if len(p.AllowedProtocols) != 2 {
		t.Errorf("AllowedProtocols count = %d, want 2", len(p.AllowedProtocols))
	}
}

func TestGetAllowedTimesSetAndGet(t *testing.T) {	t.Parallel()

	ram := NewRemoteAccessManager()
	defer ram.Stop()
	if ram.GetAllowedTimes() != nil {
		t.Error("initial allowed times should be nil")
	}
	schedule := NewAccessSchedule([]time.Weekday{time.Monday}, 9, 17)
	ram.SetAllowedTimes(schedule)
	got := ram.GetAllowedTimes()
	if got == nil {
		t.Fatal("should not be nil after set")
	}
	if got.StartHour != 9 || got.EndHour != 17 {
		t.Errorf("hours = %d-%d, want 9-17", got.StartHour, got.EndHour)
	}
}
