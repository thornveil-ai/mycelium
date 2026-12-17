// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package files provides file metadata persistence and validation.
package files

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// FILE METADATA TYPE
// =============================================================================

// FileStatus represents the current state of a file.
type FileStatus string

const (
	// FileStatusUploading means the file is still being uploaded.
	FileStatusUploading FileStatus = "uploading"
	// FileStatusReady means the file is ready for use.
	FileStatusReady FileStatus = "ready"
	// FileStatusFailed means the file upload or processing failed.
	FileStatusFailed FileStatus = "failed"
)

// FileMetadata holds all metadata for an uploaded file.
type FileMetadata struct {
	ID               string     `json:"id"`
	Filename         string     `json:"filename"`
	OriginalFilename string     `json:"original_filename"`
	MimeType         string     `json:"mime_type"`
	SizeBytes        int64      `json:"size_bytes"`
	OriginalSize     int64      `json:"original_size"`
	Purpose          string     `json:"purpose,omitempty"`
	URL              string     `json:"url,omitempty"`
	ThumbnailURL     string     `json:"thumbnail_url,omitempty"`
	Width            int        `json:"width,omitempty"`
	Height           int        `json:"height,omitempty"`
	UserID           string     `json:"user_id"`
	CreatedAt        time.Time  `json:"created_at"`
	Status           FileStatus `json:"status"`
}

// =============================================================================
// FILE METADATA STORE
// =============================================================================

// FileMetadataStore handles file metadata persistence with file-based JSON storage.
type FileMetadataStore struct {
	baseDir string
	mu      sync.RWMutex
}

// NewFileMetadataStore creates a new file metadata store at the given directory.
func NewFileMetadataStore(dir string) (*FileMetadataStore, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create metadata directory: %w", err)
	}

	return &FileMetadataStore{
		baseDir: dir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// Save persists file metadata to disk atomically.
func (s *FileMetadataStore) Save(meta *FileMetadata) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if meta.ID == "" {
		return &FileError{Message: "file ID is required"}
	}

	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	return util.AtomicWriteFile(s.filePath(meta.ID), data, 0644)
}

// Get retrieves file metadata by ID.
func (s *FileMetadataStore) Get(id string) (*FileMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.loadLocked(id)
}

// List returns all file metadata for a given user.
func (s *FileMetadataStore) List(userID string) ([]FileMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []FileMetadata{}, nil
		}
		return nil, err
	}

	var files []FileMetadata
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		meta, err := s.loadLocked(id)
		if err != nil {
			continue // Skip corrupted files
		}

		if userID != "" && meta.UserID != userID {
			continue
		}

		files = append(files, *meta)
	}

	return files, nil
}

// Delete removes file metadata by ID.
func (s *FileMetadataStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrFileNotFound
		}
		return err
	}

	return nil
}

// GetStorageUsed returns the total bytes stored for a given user.
func (s *FileMetadataStore) GetStorageUsed(userID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		return 0
	}

	var total int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		meta, err := s.loadLocked(id)
		if err != nil {
			continue
		}

		if userID != "" && meta.UserID != userID {
			continue
		}

		total += meta.SizeBytes
	}

	return total
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads metadata from disk (caller must hold lock).
func (s *FileMetadataStore) loadLocked(id string) (*FileMetadata, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileNotFound
		}
		return nil, err
	}

	var meta FileMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}

	return &meta, nil
}

// filePath returns the file path for a metadata ID.
func (s *FileMetadataStore) filePath(id string) string {
	return filepath.Join(s.baseDir, id+".json")
}

// GenerateFileID creates a unique file ID with "file_" prefix + 16 hex chars.
func GenerateFileID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback to time-based ID if crypto/rand fails (extremely unlikely)
		return "file_" + hex.EncodeToString([]byte(fmt.Sprintf("%016x", time.Now().UnixNano())))
	}
	return "file_" + hex.EncodeToString(b)
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrFileNotFound is returned when a file does not exist.
var ErrFileNotFound = &FileError{Message: "file not found"}

// FileError represents a file-related error.
type FileError struct {
	Message string
}

// Error implements the error interface.
func (e *FileError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *FileError) Is(target error) bool {
	t, ok := target.(*FileError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
