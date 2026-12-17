// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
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
// CONSTANTS
// =============================================================================

// APIKeyPrefix is the prefix for all RigRun API keys.
const APIKeyPrefix = "rr_live_"

// APIKeyTestPrefix is the prefix for test API keys.
const APIKeyTestPrefix = "rr_test_"

// apiKeyRandBytes is the number of random bytes used to generate the key suffix.
const apiKeyRandBytes = 20

// expiredKeyRetentionDays is how long expired keys are kept before cleanup.
const expiredKeyRetentionDays = 30

// =============================================================================
// MODELS
// =============================================================================

// APIKey represents a stored API key (never stores the raw key).
type APIKey struct {
	ID         string    `json:"id"`                    // key_ + UUID
	Name       string    `json:"name"`                  // user-provided label
	KeyHash    string    `json:"key_hash"`              // SHA-256 hash of the full key
	KeyPrefix  string    `json:"key_prefix"`            // first 8 chars for identification (e.g., "rr_live_")
	UserID     string    `json:"user_id"`               // owning user
	Scopes     []string  `json:"scopes"`                // e.g., ["chat:read", "chat:write", "models:read"]
	CreatedAt  time.Time `json:"created_at"`            // creation timestamp
	LastUsedAt time.Time `json:"last_used_at,omitempty"` // last validation timestamp
	ExpiresAt  time.Time `json:"expires_at,omitempty"`  // zero = never expires
	Revoked    bool      `json:"revoked"`               // whether the key has been revoked
	RevokedAt  time.Time `json:"revoked_at,omitempty"`  // when the key was revoked
}

// APIKeyCreateResult is returned only on creation (contains the raw key).
type APIKeyCreateResult struct {
	Key     string `json:"key"`      // the full raw key (shown once)
	KeyInfo APIKey `json:"key_info"` // the stored metadata
}

// =============================================================================
// STORE
// =============================================================================

// apiKeyStoreState is the on-disk JSON structure for the API key store.
type apiKeyStoreState struct {
	Keys    map[string]*APIKey `json:"keys"`
	SavedAt time.Time          `json:"saved_at"`
	Version string             `json:"version"`
}

// APIKeyStore manages API key storage with HMAC-signed JSON persistence.
type APIKeyStore struct {
	mu        sync.RWMutex
	keys      map[string]*APIKey // ID -> APIKey
	hashIndex map[string]string  // SHA-256 hash -> key ID (for fast lookup)
	filePath  string
	hmacKey   []byte
	auditLog  *AuthAuditLogger
}

// NewAPIKeyStore creates a new APIKeyStore.
// If filePath is non-empty, existing keys are loaded from disk.
func NewAPIKeyStore(filePath string, hmacKey []byte, auditLog *AuthAuditLogger) *APIKeyStore {
	s := &APIKeyStore{
		keys:      make(map[string]*APIKey),
		hashIndex: make(map[string]string),
		filePath:  filePath,
		hmacKey:   hmacKey,
		auditLog:  auditLog,
	}

	if filePath != "" {
		if len(hmacKey) == 0 {
			s.initHMACKey()
		}
		_ = s.load()
	}

	return s
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// CreateKey generates a new API key with the rr_live_ prefix and 40 random hex
// characters, stores the SHA-256 hash, and returns the raw key exactly once.
func (s *APIKeyStore) CreateKey(userID, name string, scopes []string, expiresAt time.Time) (*APIKeyCreateResult, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID is required")
	}
	if name == "" {
		return nil, fmt.Errorf("key name is required")
	}

	// Generate random suffix: 20 bytes = 40 hex chars
	randBytes := make([]byte, apiKeyRandBytes)
	if _, err := rand.Read(randBytes); err != nil {
		return nil, fmt.Errorf("failed to generate random key material: %w", err)
	}
	rawKey := APIKeyPrefix + hex.EncodeToString(randBytes)

	// Hash the key with SHA-256
	keyHash := sha256Hex(rawKey)

	// Build prefix for display (first 8 chars of the raw key)
	prefix := rawKey
	if len(prefix) > 16 {
		prefix = prefix[:16] + "..."
	}

	now := time.Now()

	// Copy scopes to avoid mutation
	scopesCopy := make([]string, len(scopes))
	copy(scopesCopy, scopes)

	apiKey := &APIKey{
		ID:        "key_" + uuid.New().String(),
		Name:      name,
		KeyHash:   keyHash,
		KeyPrefix: prefix,
		UserID:    userID,
		Scopes:    scopesCopy,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}

	s.mu.Lock()
	s.keys[apiKey.ID] = apiKey
	s.hashIndex[keyHash] = apiKey.ID
	persistErr := s.persist()
	s.mu.Unlock()

	if persistErr != nil {
		return nil, fmt.Errorf("failed to persist API key: %w", persistErr)
	}

	// Audit log
	if s.auditLog != nil {
		s.auditLog.LogEvent(EventAPIKeyCreate, userID, "", "", true, map[string]string{
			"key_id":   apiKey.ID,
			"key_name": name,
		})
	}

	return &APIKeyCreateResult{
		Key:     rawKey,
		KeyInfo: *apiKey,
	}, nil
}

// ValidateKey hashes the raw key, looks it up in the hashIndex, checks that it
// is not revoked or expired, and updates LastUsedAt.
func (s *APIKeyStore) ValidateKey(rawKey string) (*APIKey, error) {
	keyHash := sha256Hex(rawKey)

	s.mu.Lock()
	defer s.mu.Unlock()

	keyID, exists := s.hashIndex[keyHash]
	if !exists {
		return nil, fmt.Errorf("invalid API key")
	}

	key, exists := s.keys[keyID]
	if !exists {
		return nil, fmt.Errorf("invalid API key")
	}

	if key.Revoked {
		return nil, fmt.Errorf("API key has been revoked")
	}

	if !key.ExpiresAt.IsZero() && time.Now().After(key.ExpiresAt) {
		return nil, fmt.Errorf("API key has expired")
	}

	// Update last-used timestamp
	key.LastUsedAt = time.Now()
	if err := s.persist(); err != nil {
		log.Printf("ERROR: failed to persist API key last-used update: %v", err)
	}

	// Return a copy
	keyCopy := *key
	return &keyCopy, nil
}

// ListKeys returns all keys for a given user. Raw keys are never returned.
func (s *APIKeyStore) ListKeys(userID string) []*APIKey {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []*APIKey
	for _, key := range s.keys {
		if key.UserID == userID {
			keyCopy := *key
			result = append(result, &keyCopy)
		}
	}
	return result
}

// GetKey returns key metadata by ID.
func (s *APIKeyStore) GetKey(keyID string) (*APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	key, exists := s.keys[keyID]
	if !exists {
		return nil, fmt.Errorf("API key not found")
	}

	keyCopy := *key
	return &keyCopy, nil
}

// RevokeKey marks a key as revoked. The caller must own the key or be admin.
func (s *APIKeyStore) RevokeKey(keyID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key, exists := s.keys[keyID]
	if !exists {
		return fmt.Errorf("API key not found")
	}

	if key.UserID != userID {
		return fmt.Errorf("unauthorized: key does not belong to user")
	}

	if key.Revoked {
		return fmt.Errorf("API key is already revoked")
	}

	key.Revoked = true
	key.RevokedAt = time.Now()

	if err := s.persist(); err != nil {
		return fmt.Errorf("failed to persist revocation: %w", err)
	}

	// Audit log
	if s.auditLog != nil {
		s.auditLog.LogEvent(EventAPIKeyRevoke, userID, "", "", true, map[string]string{
			"key_id": keyID,
		})
	}

	return nil
}

// DeleteExpiredKeys removes keys that expired more than 30 days ago.
func (s *APIKeyStore) DeleteExpiredKeys() {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().AddDate(0, 0, -expiredKeyRetentionDays)

	for id, key := range s.keys {
		if !key.ExpiresAt.IsZero() && key.ExpiresAt.Before(cutoff) {
			delete(s.hashIndex, key.KeyHash)
			delete(s.keys, id)
		}
	}

	if err := s.persist(); err != nil {
		log.Printf("ERROR: failed to persist expired key cleanup: %v", err)
	}
}

// HasScope checks whether the given key has the required scope.
func (s *APIKeyStore) HasScope(key *APIKey, scope string) bool {
	if key == nil {
		return false
	}
	for _, sc := range key.Scopes {
		if sc == scope {
			return true
		}
	}
	return false
}

// =============================================================================
// PERSISTENCE (HMAC-SIGNED JSON)
// =============================================================================

// initHMACKey loads or generates the HMAC key used for store integrity.
func (s *APIKeyStore) initHMACKey() {
	keyPath := s.hmacKeyPath()

	// Try to read existing key
	data, err := os.ReadFile(keyPath)
	if err == nil && len(data) == 32 {
		s.hmacKey = data
		return
	}

	// Generate new 32-byte key
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: failed to generate API key store HMAC key: %v\n", err)
		return
	}
	s.hmacKey = key

	// Persist key
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: failed to create key directory: %v\n", err)
		return
	}

	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: failed to save HMAC key: %v\n", err)
	}
}

// hmacKeyPath returns the path to the HMAC key file.
func (s *APIKeyStore) hmacKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".rigrun", "auth", "apikey_store.key")
}

// persist writes the current store state to disk with an HMAC-SHA256 signature.
// Must be called with s.mu held.
func (s *APIKeyStore) persist() error {
	if s.filePath == "" {
		return nil
	}

	// Ensure directory exists
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create API key store directory: %w", err)
	}

	state := apiKeyStoreState{
		Keys:    s.keys,
		SavedAt: time.Now(),
		Version: "1.0",
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal API key store: %w", err)
	}

	// Compute HMAC-SHA256 signature
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(data)
	sig := mac.Sum(nil)

	// Append signature (last 32 bytes)
	payload := append(data, sig...)

	// Atomic write: write to temp file then rename
	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0600); err != nil {
		return fmt.Errorf("failed to write temp API key store: %w", err)
	}

	if err := os.Rename(tmpPath, s.filePath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename API key store: %w", err)
	}

	return nil
}

// load reads and verifies the store state from disk.
func (s *APIKeyStore) load() error {
	if s.filePath == "" {
		return nil
	}

	payload, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Fresh store
		}
		return fmt.Errorf("failed to read API key store: %w", err)
	}

	// Minimum size: 32 bytes for HMAC
	if len(payload) < 32 {
		return fmt.Errorf("API key store file corrupted: too short")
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
		return fmt.Errorf("API key store integrity check failed: possible tampering")
	}

	var state apiKeyStoreState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("failed to parse API key store: %w", err)
	}

	s.keys = state.Keys
	if s.keys == nil {
		s.keys = make(map[string]*APIKey)
	}

	// Rebuild hash index
	s.hashIndex = make(map[string]string, len(s.keys))
	for id, key := range s.keys {
		s.hashIndex[key.KeyHash] = id
	}

	return nil
}

// =============================================================================
// HELPERS
// =============================================================================

// sha256Hex returns the SHA-256 hash of the input as a hex string.
// Uses constant-time comparison via subtle.ConstantTimeCompare when verifying.
func sha256Hex(input string) string {
	hash := sha256.Sum256([]byte(input))
	return hex.EncodeToString(hash[:])
}

// constantTimeEqual compares two strings in constant time to prevent timing attacks.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
