// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTestShareStore(t *testing.T) *ShareStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shares")
	store, err := NewShareStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create share store: %v", err)
	}
	return store
}

func TestShareStore_CreateAndGet(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
		Permissions:    "view_only",
	}

	if err := store.Create(share, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if share.ID == "" {
		t.Fatal("expected share ID to be set")
	}
	if len(share.ID) != 32 {
		t.Errorf("expected 32-char hex ID, got %d chars", len(share.ID))
	}

	got, err := store.Get(share.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.ConversationID != "conv_123" {
		t.Errorf("expected conversation_id 'conv_123', got '%s'", got.ConversationID)
	}
	if got.Permissions != "view_only" {
		t.Errorf("expected permissions 'view_only', got '%s'", got.Permissions)
	}
	if got.AccessCount != 0 {
		t.Errorf("expected access_count 0, got %d", got.AccessCount)
	}
}

func TestShareStore_CreateWithPassword(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
	}

	if err := store.Create(share, "secret123"); err != nil {
		t.Fatalf("Create with password failed: %v", err)
	}

	got, err := store.Get(share.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.PasswordHash == "" {
		t.Fatal("expected password hash to be set")
	}
	if got.PasswordHash == "secret123" {
		t.Fatal("password should be hashed, not stored in plain text")
	}
}

func TestShareStore_VerifyPassword(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
	}

	if err := store.Create(share, "correctpassword"); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	got, err := store.Get(share.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	// Correct password
	if !store.VerifyPassword(got, "correctpassword") {
		t.Error("expected correct password to verify")
	}

	// Wrong password
	if store.VerifyPassword(got, "wrongpassword") {
		t.Error("expected wrong password to fail verification")
	}

	// Empty password when password is required
	if store.VerifyPassword(got, "") {
		t.Error("expected empty password to fail when password is set")
	}
}

func TestShareStore_VerifyPasswordNoPasswordSet(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
	}

	if err := store.Create(share, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	got, err := store.Get(share.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	// No password set - should always pass
	if !store.VerifyPassword(got, "") {
		t.Error("expected verification to pass when no password is set")
	}
	if !store.VerifyPassword(got, "anything") {
		t.Error("expected verification to pass when no password is set")
	}
}

func TestShareStore_Expiry(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	// Not expired
	future := time.Now().Add(24 * time.Hour)
	shareValid := &Share{
		ConversationID: "conv_1",
		UserID:         "user1",
		ExpiresAt:      &future,
	}
	if err := store.Create(shareValid, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if store.IsExpired(shareValid) {
		t.Error("expected share to not be expired")
	}

	// Expired
	past := time.Now().Add(-24 * time.Hour)
	shareExpired := &Share{
		ConversationID: "conv_2",
		UserID:         "user1",
		ExpiresAt:      &past,
	}
	if err := store.Create(shareExpired, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if !store.IsExpired(shareExpired) {
		t.Error("expected share to be expired")
	}

	// No expiry
	shareNoExpiry := &Share{
		ConversationID: "conv_3",
		UserID:         "user1",
	}
	if err := store.Create(shareNoExpiry, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if store.IsExpired(shareNoExpiry) {
		t.Error("expected share with no expiry to not be expired")
	}
}

func TestShareStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
	}
	if err := store.Create(share, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete(share.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get(share.ID)
	if !errors.Is(err, ErrShareNotFound) {
		t.Errorf("expected ErrShareNotFound, got %v", err)
	}
}

func TestShareStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	err := store.Delete("nonexistent")
	if !errors.Is(err, ErrShareNotFound) {
		t.Errorf("expected ErrShareNotFound, got %v", err)
	}
}

func TestShareStore_IncrementAccess(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_123",
		UserID:         "user1",
	}
	if err := store.Create(share, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := store.IncrementAccess(share.ID); err != nil {
			t.Fatalf("IncrementAccess failed: %v", err)
		}
	}

	got, err := store.Get(share.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.AccessCount != 3 {
		t.Errorf("expected access_count 3, got %d", got.AccessCount)
	}
}

func TestShareStore_GetByConversationID(t *testing.T) {	t.Parallel()

	store := newTestShareStore(t)

	share := &Share{
		ConversationID: "conv_target",
		UserID:         "user1",
	}
	if err := store.Create(share, ""); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// Create another share for a different conversation
	other := &Share{
		ConversationID: "conv_other",
		UserID:         "user1",
	}
	if err := store.Create(other, ""); err != nil {
		t.Fatalf("Create other failed: %v", err)
	}

	got, err := store.GetByConversationID("conv_target")
	if err != nil {
		t.Fatalf("GetByConversationID failed: %v", err)
	}

	if got.ID != share.ID {
		t.Errorf("expected share ID '%s', got '%s'", share.ID, got.ID)
	}

	// Not found
	_, err = store.GetByConversationID("nonexistent")
	if !errors.Is(err, ErrShareNotFound) {
		t.Errorf("expected ErrShareNotFound, got %v", err)
	}
}
