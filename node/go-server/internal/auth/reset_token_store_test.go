// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"testing"
	"time"
)

func TestResetTokenStore_CreateAndValidate(t *testing.T) {	t.Parallel()

	store := NewResetTokenStore()
	defer store.Stop()

	token, err := store.CreateToken("user_123", "alice@example.com")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("expected 64-char hex token, got %d chars", len(token))
	}

	userID, email, err := store.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken: %v", err)
	}
	if userID != "user_123" {
		t.Errorf("userID = %q, want %q", userID, "user_123")
	}
	if email != "alice@example.com" {
		t.Errorf("email = %q, want %q", email, "alice@example.com")
	}
}

func TestResetTokenStore_SingleUse(t *testing.T) {	t.Parallel()

	store := NewResetTokenStore()
	defer store.Stop()

	token, _ := store.CreateToken("user_123", "alice@example.com")

	_, _, err := store.ValidateToken(token)
	if err != nil {
		t.Fatalf("first ValidateToken: %v", err)
	}

	_, _, err = store.ValidateToken(token)
	if err != ErrResetTokenInvalid {
		t.Errorf("second ValidateToken err = %v, want ErrResetTokenInvalid", err)
	}
}

func TestResetTokenStore_InvalidToken(t *testing.T) {	t.Parallel()

	store := NewResetTokenStore()
	defer store.Stop()

	_, _, err := store.ValidateToken("nonexistent")
	if err != ErrResetTokenInvalid {
		t.Errorf("err = %v, want ErrResetTokenInvalid", err)
	}
}

func TestResetTokenStore_Expired(t *testing.T) {	t.Parallel()

	store := NewResetTokenStore()
	defer store.Stop()

	token, _ := store.CreateToken("user_123", "alice@example.com")

	store.mu.Lock()
	store.tokens[token].ExpiresAt = time.Now().Add(-1 * time.Second)
	store.mu.Unlock()

	_, _, err := store.ValidateToken(token)
	if err != ErrResetTokenExpired {
		t.Errorf("err = %v, want ErrResetTokenExpired", err)
	}
}

func TestResetTokenStore_PurgeExpired(t *testing.T) {	t.Parallel()

	store := NewResetTokenStore()
	defer store.Stop()

	token, _ := store.CreateToken("user_123", "alice@example.com")

	store.mu.Lock()
	store.tokens[token].ExpiresAt = time.Now().Add(-1 * time.Second)
	store.mu.Unlock()

	store.purgeExpired()

	store.mu.Lock()
	remaining := len(store.tokens)
	store.mu.Unlock()

	if remaining != 0 {
		t.Errorf("purgeExpired left %d tokens, want 0", remaining)
	}
}
