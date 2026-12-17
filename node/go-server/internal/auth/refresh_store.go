// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"sync"
	"time"
)

// RefreshTokenStore manages refresh tokens with rotation and compromise detection.
// Implements token reuse detection to identify potential token theft.
type RefreshTokenStore struct {
	mu     sync.RWMutex
	tokens map[string]*RefreshTokenEntry // hash -> entry
}

// RefreshTokenEntry represents a stored refresh token.
type RefreshTokenEntry struct {
	UserID    string
	Hash      string
	Used      bool
	ExpiresAt time.Time
	CreatedAt time.Time
}

// NewRefreshTokenStore creates a new RefreshTokenStore.
func NewRefreshTokenStore() *RefreshTokenStore {
	return &RefreshTokenStore{
		tokens: make(map[string]*RefreshTokenEntry),
	}
}

// Store adds a new refresh token to the store.
// The tokenHash should be a SHA-256 hash of the actual refresh token.
// The expiry duration is added to the current time to calculate ExpiresAt.
func (s *RefreshTokenStore) Store(userID string, tokenHash string, expiry time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	s.tokens[tokenHash] = &RefreshTokenEntry{
		UserID:    userID,
		Hash:      tokenHash,
		Used:      false,
		ExpiresAt: now.Add(expiry),
		CreatedAt: now,
	}
}

// Validate checks if a refresh token exists and is valid.
// Returns the token entry if valid, or an error if:
//   - Token not found (ErrRefreshTokenNotFound)
//   - Token has expired (ErrRefreshTokenExpired)
//   - Token was already used (ErrRefreshTokenReused) - indicates compromise
func (s *RefreshTokenStore) Validate(tokenHash string) (*RefreshTokenEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, exists := s.tokens[tokenHash]
	if !exists {
		return nil, ErrRefreshTokenNotFound
	}

	// Check if token has expired
	if time.Now().After(entry.ExpiresAt) {
		return nil, ErrRefreshTokenExpired
	}

	// Check if token was already used (reuse detection)
	if entry.Used {
		// This indicates a potential compromise - the token was used twice
		return nil, ErrRefreshTokenReused
	}

	return entry, nil
}

// MarkUsed marks a refresh token as used.
// This is part of the token rotation mechanism - each refresh token can only
// be used once. Attempting to reuse a token will trigger compromise detection.
func (s *RefreshTokenStore) MarkUsed(tokenHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if entry, exists := s.tokens[tokenHash]; exists {
		entry.Used = true
	}
}

// RevokeAllForUser removes all refresh tokens for a specific user.
// This is used when:
//   - User logs out
//   - Token reuse is detected (compromise)
//   - Password is changed
//   - Account is disabled
func (s *RefreshTokenStore) RevokeAllForUser(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for hash, entry := range s.tokens {
		if entry.UserID == userID {
			delete(s.tokens, hash)
		}
	}
}

// Cleanup removes expired tokens from the store.
// This should be called periodically to prevent memory growth.
func (s *RefreshTokenStore) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for hash, entry := range s.tokens {
		if now.After(entry.ExpiresAt) {
			delete(s.tokens, hash)
		}
	}
}
