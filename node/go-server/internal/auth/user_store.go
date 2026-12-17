// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// =============================================================================
// ENHANCED USER MODEL
// =============================================================================

// PersistableUser extends the base User model with password history, lockout
// tracking, and additional metadata required for the password service.
type PersistableUser struct {
	// ID is the unique user identifier with "user_" prefix.
	ID string `json:"id"`

	// Email is the user's email address (unique).
	Email string `json:"email"`

	// PasswordHash is the bcrypt hash of the current password.
	PasswordHash string `json:"password_hash"`

	// Role is the user's role (e.g. "admin", "user").
	Role string `json:"role"`

	// Permissions is a list of granted permission strings.
	Permissions []string `json:"permissions,omitempty"`

	// MFAEnabled indicates whether multi-factor authentication is active.
	MFAEnabled bool `json:"mfa_enabled"`

	// CreatedAt is the timestamp when the user was created.
	CreatedAt time.Time `json:"created_at"`

	// UpdatedAt is the timestamp of the last profile modification.
	UpdatedAt time.Time `json:"updated_at"`

	// LastLoginAt is the timestamp of the last successful login.
	LastLoginAt time.Time `json:"last_login_at,omitempty"`

	// PasswordHistory stores SHA-256 hex hashes of previous passwords.
	// Capped at PasswordHistorySize entries.
	PasswordHistory []string `json:"password_history,omitempty"`

	// FailedLoginCount tracks consecutive failed login attempts.
	FailedLoginCount int `json:"failed_login_count"`

	// LockedUntil is the timestamp when the current lockout expires.
	// Nil means the account is not locked.
	LockedUntil *time.Time `json:"locked_until,omitempty"`

	// Disabled indicates the account has been administratively disabled.
	Disabled bool `json:"disabled"`
}

// =============================================================================
// PERSISTABLE USER STORE
// =============================================================================

// persistableStoreState is the on-disk JSON structure for the user store.
type persistableStoreState struct {
	Users   map[string]*PersistableUser `json:"users"`
	SavedAt time.Time                   `json:"saved_at"`
	Version string                      `json:"version"`
}

// PersistableUserStore is an in-memory user store with HMAC-signed JSON
// persistence. It is thread-safe and designed for the password service.
type PersistableUserStore struct {
	mu          sync.RWMutex
	users       map[string]*PersistableUser // keyed by ID
	emailIndex  map[string]string           // email -> ID
	persistPath string
	hmacKey     []byte
}

// NewPersistableUserStore creates a new PersistableUserStore.
// If persistPath is non-empty, existing state is loaded from disk.
func NewPersistableUserStore(persistPath string) (*PersistableUserStore, error) {
	s := &PersistableUserStore{
		users:       make(map[string]*PersistableUser),
		emailIndex:  make(map[string]string),
		persistPath: persistPath,
	}

	if persistPath != "" {
		if err := s.initHMACKey(); err != nil {
			return nil, fmt.Errorf("user store initialization failed: %w", err)
		}
		_ = s.load()
	}

	return s, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// CreateUser creates a new user after validating the password policy.
// Returns ErrUserAlreadyExists if the email is taken.
func (s *PersistableUserStore) CreateUser(email, password, role string) (*PersistableUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check for duplicate email
	if _, exists := s.emailIndex[email]; exists {
		return nil, ErrUserAlreadyExists
	}

	// Validate password policy (no previous hashes for new user)
	validation := ValidatePasswordPolicy(password, email, nil)
	if !validation.Valid {
		return nil, fmt.Errorf("password policy violation: %v", validation.Errors)
	}

	// Hash the password
	hash, err := HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	now := time.Now()
	user := &PersistableUser{
		ID:              "user_" + uuid.New().String(),
		Email:           email,
		PasswordHash:    hash,
		Role:            role,
		Permissions:     defaultPermissionsForRole(role),
		MFAEnabled:      false,
		CreatedAt:       now,
		UpdatedAt:       now,
		PasswordHistory: []string{HashPasswordSHA256(password)},
	}

	s.users[user.ID] = user
	s.emailIndex[email] = user.ID

	if err := s.persist(); err != nil {
		return nil, fmt.Errorf("failed to persist new user: %w", err)
	}
	return user, nil
}

// GetByID retrieves a user by their ID.
// Returns ErrUserNotFound if no user exists with the given ID.
func (s *PersistableUserStore) GetByID(id string) (*PersistableUser, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	user, exists := s.users[id]
	if !exists {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// GetByEmail retrieves a user by their email address.
// Returns ErrUserNotFound if no user exists with the given email.
func (s *PersistableUserStore) GetByEmail(email string) (*PersistableUser, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, exists := s.emailIndex[email]
	if !exists {
		return nil, ErrUserNotFound
	}

	user, exists := s.users[id]
	if !exists {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// UpdatePassword verifies the old password and sets a new one, adding the old
// password's SHA-256 hash to the history (capped at PasswordHistorySize).
func (s *PersistableUserStore) UpdatePassword(userID, oldPassword, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	user, exists := s.users[userID]
	if !exists {
		return ErrUserNotFound
	}

	// Verify current password
	if !VerifyPassword(oldPassword, user.PasswordHash) {
		return ErrInvalidCredentials
	}

	// Validate new password against policy and history
	validation := ValidatePasswordPolicy(newPassword, user.Email, user.PasswordHistory)
	if !validation.Valid {
		return fmt.Errorf("password policy violation: %v", validation.Errors)
	}

	// Hash new password
	hash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	// Add current password hash to history
	oldPwdSHA := HashPasswordSHA256(oldPassword)
	user.PasswordHistory = append(user.PasswordHistory, oldPwdSHA)

	// Cap history at PasswordHistorySize
	if len(user.PasswordHistory) > PasswordHistorySize {
		user.PasswordHistory = user.PasswordHistory[len(user.PasswordHistory)-PasswordHistorySize:]
	}

	user.PasswordHash = hash
	user.UpdatedAt = time.Now()

	if err := s.persist(); err != nil {
		return fmt.Errorf("failed to persist password update: %w", err)
	}
	return nil
}


// ResetPassword sets a new password without requiring the old one.
// Used exclusively by the password reset flow after token validation.
func (s *PersistableUserStore) ResetPassword(userID, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	user, exists := s.users[userID]
	if !exists {
		return ErrUserNotFound
	}

	validation := ValidatePasswordPolicy(newPassword, user.Email, user.PasswordHistory)
	if !validation.Valid {
		return fmt.Errorf("password policy violation: %v", validation.Errors)
	}

	hash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	user.PasswordHash = hash
	user.UpdatedAt = time.Now()

	user.PasswordHistory = append(user.PasswordHistory, HashPasswordSHA256(newPassword))
	if len(user.PasswordHistory) > PasswordHistorySize {
		user.PasswordHistory = user.PasswordHistory[len(user.PasswordHistory)-PasswordHistorySize:]
	}

	if err := s.persist(); err != nil {
		return fmt.Errorf("failed to persist password reset: %w", err)
	}
	return nil
}
// SetLastLogin updates the last login timestamp for a user.
func (s *PersistableUserStore) SetLastLogin(userID string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if user, exists := s.users[userID]; exists {
		user.LastLoginAt = at
		if err := s.persist(); err != nil {
			log.Printf("ERROR: failed to persist last login update for user %s: %v", userID, err)
		}
	}
}

// ListUsers returns a slice of all users in the store.
func (s *PersistableUserStore) ListUsers() []*PersistableUser {
	s.mu.RLock()
	defer s.mu.RUnlock()

	users := make([]*PersistableUser, 0, len(s.users))
	for _, u := range s.users {
		users = append(users, u)
	}
	return users
}

// UpdateUser applies a caller-supplied mutation function to a user while holding
// the store lock, then persists the change. This avoids external code reaching
// into the store's internal mutex and map directly.
func (s *PersistableUserStore) UpdateUser(userID string, mutate func(user *PersistableUser)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	user, exists := s.users[userID]
	if !exists {
		return ErrUserNotFound
	}

	mutate(user)

	if err := s.persist(); err != nil {
		return fmt.Errorf("failed to persist user update: %w", err)
	}
	return nil
}

// DisableUser marks a user as disabled.
func (s *PersistableUserStore) DisableUser(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	user, exists := s.users[userID]
	if !exists {
		return ErrUserNotFound
	}

	user.Disabled = true
	user.UpdatedAt = time.Now()

	if err := s.persist(); err != nil {
		return fmt.Errorf("failed to persist user disable: %w", err)
	}
	return nil
}

// =============================================================================
// PERSISTENCE (HMAC-SIGNED JSON)
// =============================================================================

// initHMACKey loads or generates the HMAC key used for store integrity.
func (s *PersistableUserStore) initHMACKey() error {
	keyPath := s.hmacKeyPath()

	// Try to read existing key
	data, err := os.ReadFile(keyPath)
	if err == nil && len(data) == 32 {
		s.hmacKey = data
		return nil
	}

	// Generate new 32-byte key
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return fmt.Errorf("failed to generate HMAC key: %w", err)
	}
	s.hmacKey = key

	// Persist key
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create key directory: %w", err)
	}

	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		return fmt.Errorf("failed to save HMAC key: %w", err)
	}
	return nil
}

// hmacKeyPath returns the path to the HMAC key file.
func (s *PersistableUserStore) hmacKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".rigrun", "auth", "user_store.key")
}

// persist writes the current store state to disk with an HMAC-SHA256 signature.
func (s *PersistableUserStore) persist() error {
	if s.persistPath == "" {
		return nil
	}

	// Ensure directory exists
	dir := filepath.Dir(s.persistPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create user store directory: %w", err)
	}

	state := persistableStoreState{
		Users:   s.users,
		SavedAt: time.Now(),
		Version: "1.0",
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal user store: %w", err)
	}

	// Compute HMAC-SHA256 signature
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(data)
	sig := mac.Sum(nil)

	// Append signature (last 32 bytes)
	payload := append(data, sig...)

	// Atomic write: write to temp file then rename
	tmpPath := s.persistPath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0600); err != nil {
		return fmt.Errorf("failed to write temp user store: %w", err)
	}

	if err := os.Rename(tmpPath, s.persistPath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename user store: %w", err)
	}

	return nil
}

// load reads and verifies the store state from disk.
func (s *PersistableUserStore) load() error {
	if s.persistPath == "" {
		return nil
	}

	payload, err := os.ReadFile(s.persistPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Fresh store
		}
		return fmt.Errorf("failed to read user store: %w", err)
	}

	// Minimum size: 32 bytes for HMAC
	if len(payload) < 32 {
		return fmt.Errorf("user store file corrupted: too short")
	}

	// Split data and signature
	dataLen := len(payload) - 32
	data := payload[:dataLen]
	sig := payload[dataLen:]

	// Verify HMAC
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(data)
	expectedSig := mac.Sum(nil)

	if !hmac.Equal(sig, expectedSig) {
		return fmt.Errorf("user store integrity check failed: possible tampering")
	}

	var state persistableStoreState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("failed to parse user store: %w", err)
	}

	s.users = state.Users
	if s.users == nil {
		s.users = make(map[string]*PersistableUser)
	}

	// Rebuild email index
	s.emailIndex = make(map[string]string, len(s.users))
	for id, user := range s.users {
		s.emailIndex[user.Email] = id
	}

	return nil
}

// =============================================================================
// HELPERS
// =============================================================================

// defaultPermissionsForRole returns default permissions for a given role.
func defaultPermissionsForRole(role string) []string {
	switch role {
	case "admin":
		return []string{"read", "write", "admin", "manage_users"}
	case "user":
		return []string{"read", "write"}
	default:
		return []string{"read"}
	}
}
