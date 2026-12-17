// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// STORE TESTS
// =============================================================================

func TestFileMetadataStore_SaveAndGet(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(filepath.Join(dir, "meta"))
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	meta := &FileMetadata{
		ID:               "file_abc123def456",
		Filename:         "sanitized.png",
		OriginalFilename: "My Photo.png",
		MimeType:         "image/png",
		SizeBytes:        12345,
		OriginalSize:     12345,
		UserID:           "user_001",
		CreatedAt:        time.Now().Truncate(time.Second),
		Status:           FileStatusReady,
	}

	// Save
	if err := store.Save(meta); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Get
	got, err := store.Get(meta.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.ID != meta.ID {
		t.Errorf("ID mismatch: got %s, want %s", got.ID, meta.ID)
	}
	if got.Filename != meta.Filename {
		t.Errorf("Filename mismatch: got %s, want %s", got.Filename, meta.Filename)
	}
	if got.OriginalFilename != meta.OriginalFilename {
		t.Errorf("OriginalFilename mismatch: got %s, want %s", got.OriginalFilename, meta.OriginalFilename)
	}
	if got.MimeType != meta.MimeType {
		t.Errorf("MimeType mismatch: got %s, want %s", got.MimeType, meta.MimeType)
	}
	if got.SizeBytes != meta.SizeBytes {
		t.Errorf("SizeBytes mismatch: got %d, want %d", got.SizeBytes, meta.SizeBytes)
	}
	if got.UserID != meta.UserID {
		t.Errorf("UserID mismatch: got %s, want %s", got.UserID, meta.UserID)
	}
	if got.Status != FileStatusReady {
		t.Errorf("Status mismatch: got %s, want %s", got.Status, FileStatusReady)
	}
}

func TestFileMetadataStore_GetNotFound(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(dir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	_, err = store.Get("file_nonexistent")
	if err == nil {
		t.Fatal("expected error for non-existent file")
	}
	if !isFileNotFound(err) {
		t.Errorf("expected ErrFileNotFound, got: %v", err)
	}
}

func TestFileMetadataStore_List(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(dir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	// Save files for two users
	for i, uid := range []string{"user_a", "user_a", "user_b"} {
		meta := &FileMetadata{
			ID:        GenerateFileID(),
			Filename:  "file.txt",
			MimeType:  "text/plain",
			SizeBytes: int64(i * 100),
			UserID:    uid,
			CreatedAt: time.Now(),
			Status:    FileStatusReady,
		}
		if err := store.Save(meta); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	// List all for user_a
	files, err := store.List("user_a")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(files) != 2 {
		t.Errorf("expected 2 files for user_a, got %d", len(files))
	}

	// List all for user_b
	files, err = store.List("user_b")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(files) != 1 {
		t.Errorf("expected 1 file for user_b, got %d", len(files))
	}

	// List all (empty userID)
	files, err = store.List("")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(files) != 3 {
		t.Errorf("expected 3 total files, got %d", len(files))
	}
}

func TestFileMetadataStore_Delete(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(dir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	meta := &FileMetadata{
		ID:        "file_todelete",
		Filename:  "delete_me.txt",
		MimeType:  "text/plain",
		SizeBytes: 42,
		UserID:    "user_001",
		CreatedAt: time.Now(),
		Status:    FileStatusReady,
	}

	if err := store.Save(meta); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Delete
	if err := store.Delete(meta.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// Verify gone
	_, err = store.Get(meta.ID)
	if !isFileNotFound(err) {
		t.Errorf("expected ErrFileNotFound after delete, got: %v", err)
	}

	// Delete again should return not found
	err = store.Delete(meta.ID)
	if !isFileNotFound(err) {
		t.Errorf("expected ErrFileNotFound on double delete, got: %v", err)
	}
}

func TestFileMetadataStore_GetStorageUsed(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(dir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	files := []struct {
		userID string
		size   int64
	}{
		{"user_a", 1000},
		{"user_a", 2000},
		{"user_b", 500},
	}

	for _, f := range files {
		meta := &FileMetadata{
			ID:        GenerateFileID(),
			Filename:  "f.txt",
			MimeType:  "text/plain",
			SizeBytes: f.size,
			UserID:    f.userID,
			CreatedAt: time.Now(),
			Status:    FileStatusReady,
		}
		if err := store.Save(meta); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	used := store.GetStorageUsed("user_a")
	if used != 3000 {
		t.Errorf("expected 3000 bytes for user_a, got %d", used)
	}

	used = store.GetStorageUsed("user_b")
	if used != 500 {
		t.Errorf("expected 500 bytes for user_b, got %d", used)
	}
}

func TestFileMetadataStore_SaveRequiresID(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetadataStore(dir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	meta := &FileMetadata{
		Filename: "no_id.txt",
	}
	err = store.Save(meta)
	if err == nil {
		t.Fatal("expected error when saving without ID")
	}
}

func TestFileMetadataStore_PersistsToDisk(t *testing.T) {
	dir := t.TempDir()
	metaDir := filepath.Join(dir, "meta")

	store, err := NewFileMetadataStore(metaDir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	meta := &FileMetadata{
		ID:        "file_persist",
		Filename:  "persist.txt",
		MimeType:  "text/plain",
		SizeBytes: 99,
		UserID:    "user_001",
		CreatedAt: time.Now(),
		Status:    FileStatusReady,
	}

	if err := store.Save(meta); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Verify file exists on disk
	fp := filepath.Join(metaDir, "file_persist.json")
	if _, err := os.Stat(fp); os.IsNotExist(err) {
		t.Error("expected metadata file on disk")
	}
}

func TestGenerateFileID(t *testing.T) {
	id := GenerateFileID()
	if !strings.HasPrefix(id, "file_") {
		t.Errorf("expected file_ prefix, got: %s", id)
	}
	// "file_" (5) + 16 hex chars = 21
	if len(id) != 21 {
		t.Errorf("expected length 21, got %d: %s", len(id), id)
	}

	// Ensure uniqueness
	id2 := GenerateFileID()
	if id == id2 {
		t.Error("expected unique IDs")
	}
}

// isFileNotFound checks if error is ErrFileNotFound.
func isFileNotFound(err error) bool {
	if err == nil {
		return false
	}
	fe, ok := err.(*FileError)
	if !ok {
		return false
	}
	return fe.Message == ErrFileNotFound.Message
}
