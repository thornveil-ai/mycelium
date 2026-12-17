// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testAPIKeyStore creates a temporary APIKeyStore for testing.
func testAPIKeyStore(t *testing.T) (*APIKeyStore, string) {
	t.Helper()
	dir := t.TempDir()
	storePath := filepath.Join(dir, "apikeys.json")
	hmacKey := []byte("test-hmac-key-32-bytes-long!!!!!")
	logger := NewAuthAuditLogger(log.New(os.Stderr, "", 0))
	store := NewAPIKeyStore(storePath, hmacKey, logger)
	return store, storePath
}

func TestCreateKey(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "My Test Key", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Key must start with "rr_live_"
	if !strings.HasPrefix(result.Key, APIKeyPrefix) {
		t.Errorf("key should start with %q, got prefix: %q", APIKeyPrefix, result.Key[:8])
	}

	// Key must be at least 40 chars total (8 prefix + 40 hex = 48)
	if len(result.Key) < 40 {
		t.Errorf("key should be at least 40 chars, got %d", len(result.Key))
	}

	// SHA-256 hash must be stored (64 hex chars)
	if len(result.KeyInfo.KeyHash) != 64 {
		t.Errorf("key hash should be 64 hex chars, got %d", len(result.KeyInfo.KeyHash))
	}

	// Raw key must not equal the hash
	if result.Key == result.KeyInfo.KeyHash {
		t.Error("raw key should not equal stored hash")
	}

	// ID must have key_ prefix
	if !strings.HasPrefix(result.KeyInfo.ID, "key_") {
		t.Errorf("key ID should start with 'key_', got: %s", result.KeyInfo.ID)
	}
}

func TestCreateKeyScopes(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	scopes := []string{"chat:read", "chat:write", "models:read"}
	result, err := store.CreateKey("user_123", "Scoped Key", scopes, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	if len(result.KeyInfo.Scopes) != 3 {
		t.Fatalf("expected 3 scopes, got %d", len(result.KeyInfo.Scopes))
	}

	for i, expected := range scopes {
		if result.KeyInfo.Scopes[i] != expected {
			t.Errorf("scope %d: expected %q, got %q", i, expected, result.KeyInfo.Scopes[i])
		}
	}
}

func TestValidateKey(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "Valid Key", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Validate the key
	key, err := store.ValidateKey(result.Key)
	if err != nil {
		t.Fatalf("ValidateKey failed: %v", err)
	}

	if key.ID != result.KeyInfo.ID {
		t.Errorf("validated key ID mismatch: got %s, want %s", key.ID, result.KeyInfo.ID)
	}

	if key.UserID != "user_123" {
		t.Errorf("validated key UserID mismatch: got %s, want user_123", key.UserID)
	}

	if key.LastUsedAt.IsZero() {
		t.Error("LastUsedAt should be updated after validation")
	}
}

func TestValidateKeyRevoked(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "Revoke Me", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Revoke the key
	if err := store.RevokeKey(result.KeyInfo.ID, "user_123"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}

	// Try to validate -- should fail
	_, err = store.ValidateKey(result.Key)
	if err == nil {
		t.Fatal("ValidateKey should fail for revoked key")
	}
	if !strings.Contains(err.Error(), "revoked") {
		t.Errorf("error should mention 'revoked', got: %v", err)
	}
}

func TestValidateKeyExpired(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	// Create a key that already expired
	expiredAt := time.Now().Add(-1 * time.Hour)
	result, err := store.CreateKey("user_123", "Expired Key", []string{"chat:read"}, expiredAt)
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Try to validate -- should fail
	_, err = store.ValidateKey(result.Key)
	if err == nil {
		t.Fatal("ValidateKey should fail for expired key")
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Errorf("error should mention 'expired', got: %v", err)
	}
}

func TestRevokeKey(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "To Revoke", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Revoke the key
	if err := store.RevokeKey(result.KeyInfo.ID, "user_123"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}

	// Verify metadata updated
	key, err := store.GetKey(result.KeyInfo.ID)
	if err != nil {
		t.Fatalf("GetKey failed: %v", err)
	}

	if !key.Revoked {
		t.Error("key should be marked as revoked")
	}
	if key.RevokedAt.IsZero() {
		t.Error("RevokedAt should be set")
	}

	// Validation should fail
	_, err = store.ValidateKey(result.Key)
	if err == nil {
		t.Fatal("ValidateKey should fail after revocation")
	}
}

func TestRevokeKeyUnauthorized(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "Other User Key", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Try to revoke from different user
	err = store.RevokeKey(result.KeyInfo.ID, "user_456")
	if err == nil {
		t.Fatal("RevokeKey should fail for non-owner")
	}
	if !strings.Contains(err.Error(), "unauthorized") {
		t.Errorf("error should mention 'unauthorized', got: %v", err)
	}
}

func TestListKeys(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	// Create keys for two different users
	_, err := store.CreateKey("user_A", "Key A1", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey A1 failed: %v", err)
	}
	_, err = store.CreateKey("user_A", "Key A2", []string{"chat:write"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey A2 failed: %v", err)
	}
	_, err = store.CreateKey("user_B", "Key B1", []string{"models:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey B1 failed: %v", err)
	}

	// List for user_A
	keysA := store.ListKeys("user_A")
	if len(keysA) != 2 {
		t.Fatalf("expected 2 keys for user_A, got %d", len(keysA))
	}

	// List for user_B
	keysB := store.ListKeys("user_B")
	if len(keysB) != 1 {
		t.Fatalf("expected 1 key for user_B, got %d", len(keysB))
	}

	// List for nonexistent user
	keysC := store.ListKeys("user_C")
	if len(keysC) != 0 {
		t.Fatalf("expected 0 keys for user_C, got %d", len(keysC))
	}
}

func TestKeyPrefixStored(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "Prefix Key", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Prefix should be stored and start with rr_live_
	if !strings.HasPrefix(result.KeyInfo.KeyPrefix, "rr_live_") {
		t.Errorf("stored prefix should start with rr_live_, got: %s", result.KeyInfo.KeyPrefix)
	}

	// Prefix should be a truncated version of the key (not the full key)
	if result.KeyInfo.KeyPrefix == result.Key {
		t.Error("stored prefix should not be the full key")
	}

	// Prefix should end with "..." to indicate truncation
	if !strings.HasSuffix(result.KeyInfo.KeyPrefix, "...") {
		t.Errorf("stored prefix should end with '...', got: %s", result.KeyInfo.KeyPrefix)
	}
}

func TestHasScope(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	result, err := store.CreateKey("user_123", "Scoped Key", []string{"chat:read", "chat:write"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	key, err := store.ValidateKey(result.Key)
	if err != nil {
		t.Fatalf("ValidateKey failed: %v", err)
	}

	// Check scopes
	if !store.HasScope(key, "chat:read") {
		t.Error("HasScope should return true for chat:read")
	}
	if !store.HasScope(key, "chat:write") {
		t.Error("HasScope should return true for chat:write")
	}
	if store.HasScope(key, "models:read") {
		t.Error("HasScope should return false for models:read")
	}
	if store.HasScope(nil, "chat:read") {
		t.Error("HasScope should return false for nil key")
	}
}

func TestPersistence(t *testing.T) {	t.Parallel()

	dir := t.TempDir()
	storePath := filepath.Join(dir, "apikeys.json")
	hmacKey := []byte("test-hmac-key-32-bytes-long!!!!!")

	// Create store and add a key
	store1 := NewAPIKeyStore(storePath, hmacKey, nil)
	result, err := store1.CreateKey("user_123", "Persist Key", []string{"chat:read"}, time.Time{})
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Create a new store instance from the same file
	store2 := NewAPIKeyStore(storePath, hmacKey, nil)

	// Validate the key from the new store
	key, err := store2.ValidateKey(result.Key)
	if err != nil {
		t.Fatalf("ValidateKey on reloaded store failed: %v", err)
	}

	if key.Name != "Persist Key" {
		t.Errorf("reloaded key name mismatch: got %s, want 'Persist Key'", key.Name)
	}

	if key.UserID != "user_123" {
		t.Errorf("reloaded key UserID mismatch: got %s, want user_123", key.UserID)
	}
}

func TestDeleteExpiredKeys(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	// Create a key that expired 31 days ago
	longExpired := time.Now().AddDate(0, 0, -31)
	result, err := store.CreateKey("user_123", "Old Expired", []string{"chat:read"}, longExpired)
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Create a key that expired 1 day ago (within retention)
	recentExpired := time.Now().Add(-24 * time.Hour)
	_, err = store.CreateKey("user_123", "Recent Expired", []string{"chat:read"}, recentExpired)
	if err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	// Run cleanup
	store.DeleteExpiredKeys()

	// Old expired key should be gone
	_, err = store.GetKey(result.KeyInfo.ID)
	if err == nil {
		t.Error("old expired key should have been deleted")
	}

	// Recent expired key should still exist
	keys := store.ListKeys("user_123")
	if len(keys) != 1 {
		t.Fatalf("expected 1 remaining key, got %d", len(keys))
	}
	if keys[0].Name != "Recent Expired" {
		t.Errorf("remaining key should be 'Recent Expired', got: %s", keys[0].Name)
	}
}

func TestValidateKeyInvalid(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	// Try to validate a nonexistent key
	_, err := store.ValidateKey("rr_live_doesnotexist1234567890abcdef1234")
	if err == nil {
		t.Fatal("ValidateKey should fail for nonexistent key")
	}
}

func TestCreateKeyValidation(t *testing.T) {	t.Parallel()

	store, _ := testAPIKeyStore(t)

	// Empty user ID
	_, err := store.CreateKey("", "Test", []string{}, time.Time{})
	if err == nil {
		t.Error("CreateKey should fail with empty user ID")
	}

	// Empty name
	_, err = store.CreateKey("user_123", "", []string{}, time.Time{})
	if err == nil {
		t.Error("CreateKey should fail with empty name")
	}
}
