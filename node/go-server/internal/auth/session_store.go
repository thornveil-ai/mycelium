// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Session timeout constants matching the values from internal/security/timeouts.go.
// Defined locally to avoid a circular import with the config package (being created separately).
const (
	sessionInactivityTimeout = 15 * time.Minute
	sessionMaxDuration       = 24 * time.Hour
	sessionCleanupInterval   = 10 * time.Minute
	sessionCleanupMaxAge     = 48 * time.Hour
)

// SessionStatus represents the lifecycle state of a session.
type SessionStatus string

const (
	// SessionStatusActive indicates the session is valid and in use.
	SessionStatusActive SessionStatus = "active"
	// SessionStatusTerminated indicates the session was explicitly ended.
	SessionStatusTerminated SessionStatus = "terminated"
	// SessionStatusExpired indicates the session expired due to time limits.
	SessionStatusExpired SessionStatus = "expired"
)

// Session represents a single authenticated device session.
type Session struct {
	ID               string            `json:"id"`
	UserID           string            `json:"user_id"`
	DeviceID         string            `json:"device_id"`
	DeviceName       string            `json:"device_name"`
	UserAgent        string            `json:"user_agent"`
	IPAddress        string            `json:"ip_address"`
	CreatedAt        time.Time         `json:"created_at"`
	LastActive       time.Time         `json:"last_active"`
	ExpiresAt        time.Time         `json:"expires_at"`
	Status           SessionStatus     `json:"status"`
	RefreshTokenHash string            `json:"refresh_token_hash,omitempty"`
}

// persistedData is the on-disk format for session persistence with HMAC integrity.
type persistedData struct {
	Sessions map[string]*Session `json:"sessions"`
	HMAC     string              `json:"hmac"`
}

// SessionStore provides thread-safe multi-device session tracking.
type SessionStore struct {
	mu           sync.RWMutex
	sessions     map[string]*Session  // keyed by session ID
	userSessions map[string][]string  // userID -> session IDs
	persistPath  string
	hmacKey      []byte
	done         chan struct{}
	wg           sync.WaitGroup
}

// NewSessionStore creates a new SessionStore. If persistPath is non-empty, it loads
// existing sessions from an HMAC-signed JSON file and starts a background cleanup goroutine.
func NewSessionStore(persistPath string) (*SessionStore, error) {
	store := &SessionStore{
		sessions:     make(map[string]*Session),
		userSessions: make(map[string][]string),
		persistPath:  persistPath,
		done:         make(chan struct{}),
	}

	// Load or generate HMAC key for integrity verification.
	if persistPath != "" {
		key, err := loadOrGenerateHMACKey(filepath.Join(filepath.Dir(persistPath), "session_hmac.key"))
		if err != nil {
			return nil, fmt.Errorf("failed to initialize HMAC key: %w", err)
		}
		store.hmacKey = key
	} else {
		store.hmacKey = make([]byte, 32)
		if _, err := rand.Read(store.hmacKey); err != nil {
			return nil, fmt.Errorf("failed to generate HMAC key: %w", err)
		}
	}

	// Load persisted sessions if file exists.
	if persistPath != "" {
		if err := store.load(); err != nil {
			// Non-fatal: log and start fresh.
			fmt.Fprintf(os.Stderr, "[SESSION_STORE] failed to load persisted sessions: %v\n", err)
		}
	}

	// Start background cleanup goroutine.
	store.wg.Add(1)
	go func() {
		defer store.wg.Done()
		store.cleanupLoop()
	}()

	return store, nil
}

// CreateSession creates a new multi-device session for the given user.
func (s *SessionStore) CreateSession(userID, deviceID, deviceName, userAgent, ipAddress string) (*Session, error) {
	id, err := generateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate session ID: %w", err)
	}

	now := time.Now()
	session := &Session{
		ID:         id,
		UserID:     userID,
		DeviceID:   deviceID,
		DeviceName: deviceName,
		UserAgent:  userAgent,
		IPAddress:  ipAddress,
		CreatedAt:  now,
		LastActive: now,
		ExpiresAt:  now.Add(sessionMaxDuration),
		Status:     SessionStatusActive,
	}

	s.mu.Lock()
	s.sessions[id] = session
	s.userSessions[userID] = append(s.userSessions[userID], id)
	s.mu.Unlock()

	return session, nil
}

// GetSession returns a copy of the session with the given ID, or an error if not found.
// The returned pointer is safe to use without holding the store's lock.
func (s *SessionStore) GetSession(sessionID string) (*Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	cp := *sess
	return &cp, nil
}

// GetUserSessions returns copies of all active sessions for the given user.
// The returned pointers are safe to use without holding the store's lock.
func (s *SessionStore) GetUserSessions(userID string) []*Session {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := s.userSessions[userID]
	var result []*Session
	for _, id := range ids {
		if sess, ok := s.sessions[id]; ok {
			if sess.Status == SessionStatusActive {
				cp := *sess
				result = append(result, &cp)
			}
		}
	}
	return result
}

// RefreshSession updates the LastActive timestamp for the given session.
func (s *SessionStore) RefreshSession(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sess, ok := s.sessions[sessionID]; ok {
		sess.LastActive = time.Now()
	}
}

// TerminateSession marks the given session as terminated.
func (s *SessionStore) TerminateSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	sess.Status = SessionStatusTerminated
	return nil
}

// TerminateAllUserSessions terminates all sessions for a user except the one
// identified by exceptSessionID. Returns the count of terminated sessions.
func (s *SessionStore) TerminateAllUserSessions(userID, exceptSessionID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := s.userSessions[userID]
	count := 0
	for _, id := range ids {
		if id == exceptSessionID {
			continue
		}
		if sess, ok := s.sessions[id]; ok {
			if sess.Status == SessionStatusActive {
				sess.Status = SessionStatusTerminated
				count++
			}
		}
	}
	return count, nil
}

// ListActiveUserIDs returns the user IDs that have at least one active session.
func (s *SessionStore) ListActiveUserIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var userIDs []string
	for uid, ids := range s.userSessions {
		for _, id := range ids {
			if sess, ok := s.sessions[id]; ok && sess.Status == SessionStatusActive {
				userIDs = append(userIDs, uid)
				break
			}
		}
	}
	return userIDs
}

// IsSessionValid returns true if the session exists, is active, has not expired,
// and is within the inactivity timeout window.
func (s *SessionStore) IsSessionValid(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sess, ok := s.sessions[sessionID]
	if !ok {
		return false
	}

	if sess.Status != SessionStatusActive {
		return false
	}

	now := time.Now()

	// Check absolute expiry.
	if now.After(sess.ExpiresAt) {
		return false
	}

	// Check inactivity timeout.
	if now.Sub(sess.LastActive) > sessionInactivityTimeout {
		return false
	}

	return true
}

// Close stops the cleanup goroutine and performs a final persist.
// ListAllSessions returns all active sessions across all users.
// Used by admin endpoints for session oversight.
func (s *SessionStore) ListAllSessions() []*Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		if sess.Status == SessionStatusActive {
			cp := *sess
			result = append(result, &cp)
		}
	}
	return result
}

func (s *SessionStore) Close() error {
	close(s.done)
	s.wg.Wait()
	return s.persist()
}

// cleanupLoop runs periodic cleanup of expired sessions.
func (s *SessionStore) cleanupLoop() {
	ticker := time.NewTicker(sessionCleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.cleanup()
		}
	}
}

// cleanup removes sessions that have been expired or terminated for longer than 48 hours.
func (s *SessionStore) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-sessionCleanupMaxAge)

	for id, sess := range s.sessions {
		remove := false

		switch sess.Status {
		case SessionStatusTerminated:
			// Remove terminated sessions older than cutoff.
			if sess.LastActive.Before(cutoff) {
				remove = true
			}
		case SessionStatusExpired:
			// Remove expired sessions older than cutoff.
			if sess.ExpiresAt.Before(cutoff) {
				remove = true
			}
		case SessionStatusActive:
			// Mark as expired if past absolute expiry or inactivity timeout.
			if now.After(sess.ExpiresAt) || now.Sub(sess.LastActive) > sessionInactivityTimeout {
				sess.Status = SessionStatusExpired
			}
		}

		if remove {
			delete(s.sessions, id)
			s.removeFromUserSessions(sess.UserID, id)
		}
	}
}

// removeFromUserSessions removes a session ID from the userSessions index.
// Caller must hold the write lock.
func (s *SessionStore) removeFromUserSessions(userID, sessionID string) {
	ids := s.userSessions[userID]
	for i, id := range ids {
		if id == sessionID {
			s.userSessions[userID] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(s.userSessions[userID]) == 0 {
		delete(s.userSessions, userID)
	}
}

// persist writes all sessions to disk as HMAC-signed JSON using atomic write.
func (s *SessionStore) persist() error {
	if s.persistPath == "" {
		return nil
	}

	// Snapshot sessions under lock to avoid concurrent map read/write.
	s.mu.RLock()
	snapshot := make(map[string]*Session, len(s.sessions))
	for k, v := range s.sessions {
		cp := *v // shallow copy — all fields are value types or immutable
		snapshot[k] = &cp
	}
	s.mu.RUnlock()

	data := persistedData{
		Sessions: snapshot,
	}

	payload, err := json.Marshal(data.Sessions)
	if err != nil {
		return fmt.Errorf("failed to marshal sessions: %w", err)
	}

	// Compute HMAC over the sessions payload.
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payload)
	data.HMAC = hex.EncodeToString(mac.Sum(nil))

	fullPayload, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal persisted data: %w", err)
	}

	// Atomic write: write to temp file then rename.
	dir := filepath.Dir(s.persistPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create persist directory: %w", err)
	}

	tmpPath := s.persistPath + ".tmp"
	if err := os.WriteFile(tmpPath, fullPayload, 0600); err != nil {
		return fmt.Errorf("failed to write temp persist file: %w", err)
	}

	if err := os.Rename(tmpPath, s.persistPath); err != nil {
		return fmt.Errorf("failed to rename persist file: %w", err)
	}

	return nil
}

// load reads sessions from the HMAC-signed JSON persist file.
func (s *SessionStore) load() error {
	raw, err := os.ReadFile(s.persistPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // No file to load; start fresh.
		}
		return fmt.Errorf("failed to read persist file: %w", err)
	}

	var data persistedData
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("failed to unmarshal persist file: %w", err)
	}

	// Verify HMAC integrity.
	payload, err := json.Marshal(data.Sessions)
	if err != nil {
		return fmt.Errorf("failed to re-marshal sessions for HMAC check: %w", err)
	}

	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payload)
	expectedMAC := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(data.HMAC), []byte(expectedMAC)) {
		return fmt.Errorf("HMAC verification failed: persist file may be tampered")
	}

	// Rebuild indexes.
	s.sessions = data.Sessions
	if s.sessions == nil {
		s.sessions = make(map[string]*Session)
	}
	s.userSessions = make(map[string][]string)
	for id, sess := range s.sessions {
		s.userSessions[sess.UserID] = append(s.userSessions[sess.UserID], id)
	}

	return nil
}

// loadOrGenerateHMACKey loads an HMAC key from disk, or generates and persists a new one.
// The key file is stored with 0600 permissions (owner-only).
func loadOrGenerateHMACKey(keyPath string) ([]byte, error) {
	if data, err := os.ReadFile(keyPath); err == nil && len(data) == 32 {
		return data, nil
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("crypto/rand failed: %w", err)
	}

	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create key directory: %w", err)
	}
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		return nil, fmt.Errorf("failed to persist HMAC key: %w", err)
	}

	return key, nil
}

// generateSessionID produces a session ID with the format "sess_" + 16 random hex bytes (32 chars).
func generateSessionID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("crypto/rand failed: %w", err)
	}
	return "sess_" + hex.EncodeToString(bytes), nil
}
