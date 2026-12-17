// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// ResetTokenExpiry is the lifetime of a password reset token.
const ResetTokenExpiry = 15 * time.Minute

// resetTokenEntry stores a single password reset token with its metadata.
type resetTokenEntry struct {
	UserID    string
	Email     string
	ExpiresAt time.Time
}

// ResetTokenStore is an in-memory store for password reset tokens.
// Tokens are cryptographically generated and expire after ResetTokenExpiry.
// A background goroutine periodically purges expired entries.
type ResetTokenStore struct {
	mu     sync.Mutex
	tokens map[string]*resetTokenEntry // token -> entry
	stop   chan struct{}
}

// NewResetTokenStore creates a new ResetTokenStore and starts a background
// cleanup goroutine that runs every minute.
func NewResetTokenStore() *ResetTokenStore {
	s := &ResetTokenStore{
		tokens: make(map[string]*resetTokenEntry),
		stop:   make(chan struct{}),
	}
	go s.cleanupLoop()
	return s
}

// CreateToken generates a cryptographically secure token for the given user
// and stores it with a ResetTokenExpiry lifetime. Returns the hex-encoded token.
func (s *ResetTokenStore) CreateToken(userID, email string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.tokens[token] = &resetTokenEntry{
		UserID:    userID,
		Email:     email,
		ExpiresAt: time.Now().Add(ResetTokenExpiry),
	}
	return token, nil
}

// ValidateToken checks whether a token exists and has not expired.
// On success it returns the associated user ID and email, then deletes
// the token so it cannot be reused.
func (s *ResetTokenStore) ValidateToken(token string) (userID, email string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.tokens[token]
	if !ok {
		return "", "", ErrResetTokenInvalid
	}

	if time.Now().After(entry.ExpiresAt) {
		delete(s.tokens, token)
		return "", "", ErrResetTokenExpired
	}

	userID = entry.UserID
	email = entry.Email
	delete(s.tokens, token)
	return userID, email, nil
}

// Stop terminates the background cleanup goroutine.
func (s *ResetTokenStore) Stop() {
	close(s.stop)
}

// cleanupLoop removes expired tokens every minute.
func (s *ResetTokenStore) cleanupLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.purgeExpired()
		case <-s.stop:
			return
		}
	}
}

// purgeExpired deletes all tokens whose expiry has passed.
func (s *ResetTokenStore) purgeExpired() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for token, entry := range s.tokens {
		if now.After(entry.ExpiresAt) {
			delete(s.tokens, token)
		}
	}
}
