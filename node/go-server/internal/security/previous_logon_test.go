// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecordAndRetrieveLogin(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	base := time.Now().Add(-3 * time.Hour)

	// Record 3 successful logins
	for i := 0; i < 3; i++ {
		err := lh.RecordLogin(LoginRecord{
			UserID:     "user1",
			LoginTime:  base.Add(time.Duration(i) * time.Hour),
			Source:     "127.0.0.1",
			AuthMethod: "api_key",
			Success:    true,
		})
		if err != nil {
			t.Fatalf("RecordLogin %d: %v", i, err)
		}
	}

	// GetPreviousLogin should return the second-most-recent (index 1)
	prev, err := lh.GetPreviousLogin("user1")
	if err != nil {
		t.Fatalf("GetPreviousLogin: %v", err)
	}
	if prev == nil {
		t.Fatal("GetPreviousLogin returned nil, expected second-most-recent login")
	}

	expected := base.Add(1 * time.Hour)
	if !prev.LoginTime.Equal(expected) {
		t.Errorf("GetPreviousLogin time = %v, want %v", prev.LoginTime, expected)
	}
}

func TestGetPreviousLoginSkipsCurrent(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	// Record only one login
	err = lh.RecordLogin(LoginRecord{
		UserID:     "user1",
		LoginTime:  time.Now(),
		Source:     "127.0.0.1",
		AuthMethod: "api_key",
		Success:    true,
	})
	if err != nil {
		t.Fatalf("RecordLogin: %v", err)
	}

	// GetPreviousLogin should return nil (no previous)
	prev, err := lh.GetPreviousLogin("user1")
	if err != nil {
		t.Fatalf("GetPreviousLogin: %v", err)
	}
	if prev != nil {
		t.Errorf("GetPreviousLogin = %v, want nil (only one login exists)", prev)
	}
}

func TestGetFailedAttemptsSinceLastLogin(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	base := time.Now().Add(-6 * time.Hour)

	// Success #1
	lh.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: base, Source: "127.0.0.1",
		AuthMethod: "api_key", Success: true,
	})

	// 3 failures between success #1 and success #2
	for i := 1; i <= 3; i++ {
		lh.RecordLogin(LoginRecord{
			UserID: "user1", LoginTime: base.Add(time.Duration(i) * time.Hour), Source: "127.0.0.1",
			AuthMethod: "api_key", Success: false,
		})
	}

	// Success #2 (most recent success)
	lh.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: base.Add(4 * time.Hour), Source: "127.0.0.1",
		AuthMethod: "api_key", Success: true,
	})

	// Failed attempts between success #1 and success #2 should be 3
	count, err := lh.GetFailedAttemptsSinceLastLogin("user1")
	if err != nil {
		t.Fatalf("GetFailedAttemptsSinceLastLogin: %v", err)
	}
	if count != 3 {
		t.Errorf("failed count between successes = %d, want 3", count)
	}

	// Now add 2 more failures and a success #3
	for i := 5; i <= 6; i++ {
		lh.RecordLogin(LoginRecord{
			UserID: "user1", LoginTime: base.Add(time.Duration(i) * time.Hour), Source: "10.0.0.1",
			AuthMethod: "api_key", Success: false,
		})
	}
	lh.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: base.Add(7 * time.Hour), Source: "127.0.0.1",
		AuthMethod: "api_key", Success: true,
	})

	// Now failures between success #2 and success #3 should be 2
	count, err = lh.GetFailedAttemptsSinceLastLogin("user1")
	if err != nil {
		t.Fatalf("GetFailedAttemptsSinceLastLogin: %v", err)
	}
	if count != 2 {
		t.Errorf("failed count = %d, want 2", count)
	}
}

func TestFormatNotification(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	base := time.Date(2025, 1, 29, 14, 32, 5, 0, time.UTC)

	// Record two successful logins with 3 failures between them
	lh.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: base, Source: "127.0.0.1",
		AuthMethod: "api_key", Success: true,
	})

	for i := 1; i <= 3; i++ {
		lh.RecordLogin(LoginRecord{
			UserID: "user1", LoginTime: base.Add(time.Duration(i) * time.Hour), Source: "10.0.0.1",
			AuthMethod: "api_key", Success: false,
		})
	}

	lh.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: base.Add(4 * time.Hour), Source: "127.0.0.1",
		AuthMethod: "api_key", Success: true,
	})

	msg, err := lh.FormatNotification("user1")
	if err != nil {
		t.Fatalf("FormatNotification: %v", err)
	}

	if !strings.Contains(msg, "2025-01-29 14:32:05 UTC") {
		t.Errorf("notification missing timestamp, got: %s", msg)
	}
	if !strings.Contains(msg, "via api_key") {
		t.Errorf("notification missing auth method, got: %s", msg)
	}
	if !strings.Contains(msg, "3 failed login attempt(s)") {
		t.Errorf("notification missing failed count, got: %s", msg)
	}
}

func TestFormatNotificationNoHistory(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	msg, err := lh.FormatNotification("user1")
	if err != nil {
		t.Fatalf("FormatNotification: %v", err)
	}
	if msg != "" {
		t.Errorf("expected empty string for no history, got: %q", msg)
	}
}

func TestLoginHistoryPruning(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	base := time.Now().Add(-2000 * time.Hour)

	// Record 1050 entries
	for i := 0; i < 1050; i++ {
		err := lh.RecordLogin(LoginRecord{
			UserID:     "user1",
			LoginTime:  base.Add(time.Duration(i) * time.Hour),
			Source:     "127.0.0.1",
			AuthMethod: "api_key",
			Success:    true,
		})
		if err != nil {
			t.Fatalf("RecordLogin %d: %v", i, err)
		}
	}

	lh.mu.Lock()
	count := len(lh.records)
	lh.mu.Unlock()

	if count != MaxLoginRecords {
		t.Errorf("record count = %d, want %d after pruning", count, MaxLoginRecords)
	}

	// Verify the oldest records were pruned (first 50 removed)
	lh.mu.Lock()
	firstTime := lh.records[0].LoginTime
	lh.mu.Unlock()

	expectedFirst := base.Add(50 * time.Hour)
	if !firstTime.Equal(expectedFirst) {
		t.Errorf("first record time = %v, want %v (oldest should be pruned)", firstTime, expectedFirst)
	}
}

func TestLoginHistoryPersistence(t *testing.T) {	t.Parallel()

	dir := t.TempDir()

	// Create and populate
	lh1, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}

	loginTime := time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)
	lh1.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: loginTime, Source: "10.0.0.1",
		AuthMethod: "certificate", Success: true,
	})
	lh1.RecordLogin(LoginRecord{
		UserID: "user1", LoginTime: loginTime.Add(time.Hour), Source: "10.0.0.2",
		AuthMethod: "api_key", Success: true,
	})
	lh1.Close()

	// Reload from disk
	lh2, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory reload: %v", err)
	}
	defer lh2.Close()

	prev, err := lh2.GetPreviousLogin("user1")
	if err != nil {
		t.Fatalf("GetPreviousLogin after reload: %v", err)
	}
	if prev == nil {
		t.Fatal("GetPreviousLogin returned nil after reload")
	}
	if !prev.LoginTime.Equal(loginTime) {
		t.Errorf("persisted login time = %v, want %v", prev.LoginTime, loginTime)
	}
}

func TestConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	lh, err := NewLoginHistory(dir)
	if err != nil {
		t.Fatalf("NewLoginHistory: %v", err)
	}
	defer lh.Close()

	var wg sync.WaitGroup
	goroutines := 10
	recordsPerGoroutine := 20

	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(gID int) {
			defer wg.Done()
			for i := 0; i < recordsPerGoroutine; i++ {
				err := lh.RecordLogin(LoginRecord{
					UserID:     "user1",
					LoginTime:  time.Now(),
					Source:     "127.0.0.1",
					AuthMethod: "api_key",
					Success:    i%3 != 0, // mix of success/failure
				})
				if err != nil {
					t.Errorf("goroutine %d, record %d: %v", gID, i, err)
				}
			}
		}(g)
	}

	wg.Wait()

	lh.mu.Lock()
	count := len(lh.records)
	lh.mu.Unlock()

	expected := goroutines * recordsPerGoroutine
	if count != expected {
		t.Errorf("total records = %d, want %d", count, expected)
	}
}
