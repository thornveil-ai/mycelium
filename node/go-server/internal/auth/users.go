// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"sync"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// User represents an authenticated user in the system.
type User struct {
	ID             string
	Username       string
	PasswordHash   string // bcrypt hash
	Role           string // "admin", "user"
	Scope          string // space-separated scopes (e.g., "read write admin")
	Classification string // "UNCLASSIFIED", "CUI", "SECRET", etc.
	RateLimitTier  string // "admin", "jwt_user", "api_key", "anonymous"
	MFASecret      string // TOTP secret (base32)
	MFAEnabled     bool
}

// UserStore manages user accounts. In-memory for now, will migrate to SQLite later.
// Thread-safe with read-write mutex for concurrent access.
type UserStore struct {
	mu      sync.RWMutex
	users   map[string]*User // username -> user
	idIndex map[string]*User // userID -> user (O(1) lookup by ID)
}

// NewUserStore creates a new in-memory user store.
func NewUserStore() *UserStore {
	return &UserStore{
		users:   make(map[string]*User),
		idIndex: make(map[string]*User),
	}
}

// CreateUser creates a new user with the given credentials and role.
// The password is hashed using bcrypt before storage.
// Returns ErrUserAlreadyExists if the username is already taken.
func (s *UserStore) CreateUser(username, password, role string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if user already exists
	if _, exists := s.users[username]; exists {
		return nil, ErrUserAlreadyExists
	}

	// Hash the password with bcrypt (cost 12 for IL5 security)
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return nil, err
	}

	// Determine scope and classification based on role
	scope := "read write"
	classification := "UNCLASSIFIED"
	rateLimitTier := "jwt_user"

	if role == "admin" {
		scope = "read write admin"
		rateLimitTier = "admin"
	}

	// Create the user
	user := &User{
		ID:             uuid.New().String(),
		Username:       username,
		PasswordHash:   string(passwordHash),
		Role:           role,
		Scope:          scope,
		Classification: classification,
		RateLimitTier:  rateLimitTier,
		MFAEnabled:     false,
	}

	s.users[username] = user
	s.idIndex[user.ID] = user
	return user, nil
}

// Authenticate verifies a username and password.
// Returns the user if authentication succeeds, or ErrInvalidCredentials if it fails.
// Uses constant-time comparison via bcrypt to prevent timing attacks.
func (s *UserStore) Authenticate(username, password string) (*User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	user, exists := s.users[username]
	if !exists {
		// Return the same error as invalid password to prevent username enumeration
		return nil, ErrInvalidCredentials
	}

	// Compare password hash using bcrypt (constant-time comparison)
	err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password))
	if err != nil {
		return nil, ErrInvalidCredentials
	}

	return user, nil
}

// GetByID retrieves a user by their ID using an O(1) indexed lookup.
// Returns ErrUserNotFound if the user does not exist.
func (s *UserStore) GetByID(userID string) (*User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	user, exists := s.idIndex[userID]
	if !exists {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// GetByUsername retrieves a user by their username.
// Returns ErrUserNotFound if the user does not exist.
func (s *UserStore) GetByUsername(username string) (*User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	user, exists := s.users[username]
	if !exists {
		return nil, ErrUserNotFound
	}

	return user, nil
}
