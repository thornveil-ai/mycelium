// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestStore(t *testing.T) *SessionStore {
	t.Helper()
	store, err := NewSessionStore("")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestCreateSession(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "device1", "MacBook Pro", "Mozilla/5.0", "10.0.0.1")
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(sess.ID, "sess_"), "session ID should have sess_ prefix")
	assert.Len(t, sess.ID, 5+32, "session ID should be sess_ + 32 hex chars")
	assert.Equal(t, "user1", sess.UserID)
	assert.Equal(t, "device1", sess.DeviceID)
	assert.Equal(t, "MacBook Pro", sess.DeviceName)
	assert.Equal(t, "Mozilla/5.0", sess.UserAgent)
	assert.Equal(t, "10.0.0.1", sess.IPAddress)
	assert.Equal(t, SessionStatusActive, sess.Status)
	assert.False(t, sess.CreatedAt.IsZero())
	assert.False(t, sess.LastActive.IsZero())
	assert.False(t, sess.ExpiresAt.IsZero())
	assert.True(t, sess.ExpiresAt.After(sess.CreatedAt))
}

func TestGetSession(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	// Not found case.
	_, err := store.GetSession("sess_nonexistent")
	assert.Error(t, err)

	// Found case.
	created, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	fetched, err := store.GetSession(created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, fetched.ID)
	assert.Equal(t, created.UserID, fetched.UserID)
}

func TestGetUserSessions(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	// Create sessions for two users.
	_, err := store.CreateSession("user1", "d1", "Device A", "UA", "10.0.0.1")
	require.NoError(t, err)
	_, err = store.CreateSession("user1", "d2", "Device B", "UA", "10.0.0.2")
	require.NoError(t, err)
	_, err = store.CreateSession("user2", "d3", "Device C", "UA", "10.0.0.3")
	require.NoError(t, err)

	user1Sessions := store.GetUserSessions("user1")
	assert.Len(t, user1Sessions, 2)

	user2Sessions := store.GetUserSessions("user2")
	assert.Len(t, user2Sessions, 1)

	user3Sessions := store.GetUserSessions("user3")
	assert.Empty(t, user3Sessions)
}

func TestRefreshSession(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	originalLastActive := sess.LastActive
	time.Sleep(10 * time.Millisecond)

	store.RefreshSession(sess.ID)

	refreshed, err := store.GetSession(sess.ID)
	require.NoError(t, err)
	assert.True(t, refreshed.LastActive.After(originalLastActive), "LastActive should be updated")
}

func TestTerminateSession(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, SessionStatusActive, sess.Status)

	err = store.TerminateSession(sess.ID)
	require.NoError(t, err)

	terminated, err := store.GetSession(sess.ID)
	require.NoError(t, err)
	assert.Equal(t, SessionStatusTerminated, terminated.Status)

	// Terminating a non-existent session should error.
	err = store.TerminateSession("sess_nonexistent")
	assert.Error(t, err)
}

func TestTerminateAllUserSessions(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	s1, err := store.CreateSession("user1", "d1", "Device A", "UA", "10.0.0.1")
	require.NoError(t, err)
	s2, err := store.CreateSession("user1", "d2", "Device B", "UA", "10.0.0.2")
	require.NoError(t, err)
	s3, err := store.CreateSession("user1", "d3", "Device C", "UA", "10.0.0.3")
	require.NoError(t, err)

	// Terminate all except s2 (the "current" session).
	count, err := store.TerminateAllUserSessions("user1", s2.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// s1 and s3 should be terminated, s2 should still be active.
	sess1, _ := store.GetSession(s1.ID)
	assert.Equal(t, SessionStatusTerminated, sess1.Status)

	sess2, _ := store.GetSession(s2.ID)
	assert.Equal(t, SessionStatusActive, sess2.Status)

	sess3, _ := store.GetSession(s3.ID)
	assert.Equal(t, SessionStatusTerminated, sess3.Status)
}

func TestIsSessionValid_Active(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	assert.True(t, store.IsSessionValid(sess.ID))
}

func TestIsSessionValid_Terminated(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	err = store.TerminateSession(sess.ID)
	require.NoError(t, err)

	assert.False(t, store.IsSessionValid(sess.ID))
}

func TestIsSessionValid_Expired(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	// Manually set ExpiresAt to the past to simulate expiry.
	store.mu.Lock()
	sess.ExpiresAt = time.Now().Add(-1 * time.Hour)
	store.mu.Unlock()

	assert.False(t, store.IsSessionValid(sess.ID))
}

func TestIsSessionValid_InactivityTimeout(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	// Manually set LastActive to beyond the inactivity timeout.
	store.mu.Lock()
	sess.LastActive = time.Now().Add(-sessionInactivityTimeout - time.Minute)
	store.mu.Unlock()

	assert.False(t, store.IsSessionValid(sess.ID))
}

func TestSessionCleanup(t *testing.T) {	t.Parallel()

	store := newTestStore(t)

	// Create a session and mark it as expired with old timestamps.
	sess, err := store.CreateSession("user1", "d1", "Device", "UA", "127.0.0.1")
	require.NoError(t, err)

	store.mu.Lock()
	sess.Status = SessionStatusExpired
	sess.ExpiresAt = time.Now().Add(-sessionCleanupMaxAge - time.Hour)
	store.mu.Unlock()

	// Run cleanup.
	store.cleanup()

	// Session should have been removed.
	_, err = store.GetSession(sess.ID)
	assert.Error(t, err, "expired session should be cleaned up")

	// User session index should also be cleaned.
	sessions := store.GetUserSessions("user1")
	assert.Empty(t, sessions)
}
