// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//go:build stress

package session_test

import (
	"sync"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/session"
)

// TestStress_ConcurrentSessionCreation creates 500 sessions concurrently via
// goroutines and verifies that all are created with unique IDs and can be
// cleaned up without error.
func TestStress_ConcurrentSessionCreation(t *testing.T) {
	const numSessions = 500

	cfg := session.Config{
		Timeout:          15 * time.Minute,
		WarningBefore:    2 * time.Minute,
		AutoSaveEnabled:  false,
		AutoSaveInterval: 30 * time.Second,
	}

	var (
		mu       sync.Mutex
		sessions []*session.Manager
		ids      = make(map[string]bool, numSessions)
		wg       sync.WaitGroup
	)

	wg.Add(numSessions)
	for i := 0; i < numSessions; i++ {
		go func() {
			defer wg.Done()

			mgr := session.NewManager(cfg)
			mgr.RecordActivity()

			sid := mgr.SessionID()

			mu.Lock()
			sessions = append(sessions, mgr)
			ids[sid] = true
			mu.Unlock()
		}()
	}

	wg.Wait()

	// Verify all sessions were created
	if len(sessions) != numSessions {
		t.Errorf("expected %d sessions, got %d", numSessions, len(sessions))
	}

	// Verify all session IDs are unique
	if len(ids) != numSessions {
		t.Errorf("expected %d unique session IDs, got %d (duplicates detected)", numSessions, len(ids))
	}

	// Verify all sessions are valid (not expired)
	for i, mgr := range sessions {
		if mgr.IsExpired() {
			t.Errorf("session %d is unexpectedly expired", i)
		}
		status := mgr.GetStatus()
		if status.IsExpired {
			t.Errorf("session %d status reports expired", i)
		}
	}

	// Cleanup: sessions are garbage collected when references are dropped.
	// Verify we can read status from all sessions (no panics or races).
	for _, mgr := range sessions {
		_ = mgr.GetStatus()
	}
}
