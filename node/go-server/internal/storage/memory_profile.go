// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// MEMORY PROFILE TYPE
// =============================================================================

// MemoryProfile stores structured user context in named sections that get
// injected into the AI system prompt (similar to Claude.ai's memory system).
type MemoryProfile struct {
	UserID      string            `json:"user_id"`
	Sections    map[string]string `json:"sections"`
	LastUpdated time.Time         `json:"last_updated"`
}

// defaultSections defines the section keys created on first access.
var defaultSections = map[string]string{
	"work_context":        "", // "What do you do for work?"
	"personal_context":    "", // "What are your interests and hobbies?"
	"top_of_mind":         "", // "What are you working on right now?"
	"communication_style": "", // "How should the AI communicate with you?"
}

// =============================================================================
// MEMORY PROFILE STORE
// =============================================================================

// MemoryProfileStore handles memory profile persistence with file-based JSON storage.
type MemoryProfileStore struct {
	BaseDir string
	mu      sync.RWMutex
}

// NewMemoryProfileStore creates a new memory profile store with default directory.
func NewMemoryProfileStore() (*MemoryProfileStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "memory_profiles")
	return NewMemoryProfileStoreWithDir(baseDir)
}

// NewMemoryProfileStoreWithDir creates a memory profile store with a custom directory.
func NewMemoryProfileStoreWithDir(baseDir string) (*MemoryProfileStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &MemoryProfileStore{
		BaseDir: baseDir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// Get retrieves a memory profile for the given user. If no profile exists,
// a new one with default empty sections is created and returned.
func (s *MemoryProfileStore) Get(userID string) (*MemoryProfile, error) {
	s.mu.RLock()
	profile, err := s.loadLocked(userID)
	s.mu.RUnlock()

	if err == nil {
		return profile, nil
	}

	if err != ErrMemoryProfileNotFound {
		return nil, err
	}

	// Profile doesn't exist — create default
	s.mu.Lock()
	defer s.mu.Unlock()

	// Double-check after acquiring write lock
	profile, err = s.loadLocked(userID)
	if err == nil {
		return profile, nil
	}

	profile = &MemoryProfile{
		UserID:      userID,
		Sections:    make(map[string]string, len(defaultSections)),
		LastUpdated: time.Now(),
	}
	for k, v := range defaultSections {
		profile.Sections[k] = v
	}

	if err := s.saveLocked(profile); err != nil {
		return nil, err
	}

	return profile, nil
}

// Update merges the provided sections into the user's existing profile.
// Existing section keys not present in the update are preserved.
func (s *MemoryProfileStore) Update(userID string, sections map[string]string) (*MemoryProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	profile, err := s.loadLocked(userID)
	if err != nil {
		if err != ErrMemoryProfileNotFound {
			return nil, err
		}

		// Create default profile first
		profile = &MemoryProfile{
			UserID:   userID,
			Sections: make(map[string]string, len(defaultSections)),
		}
		for k, v := range defaultSections {
			profile.Sections[k] = v
		}
	}

	// Merge incoming sections
	for k, v := range sections {
		profile.Sections[k] = v
	}

	profile.LastUpdated = time.Now()

	if err := s.saveLocked(profile); err != nil {
		return nil, err
	}

	return profile, nil
}

// Reset deletes the user's profile file. The next call to Get will create
// a fresh profile with default empty sections.
func (s *MemoryProfileStore) Reset(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	filePath := s.filePath(userID)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return nil // Already gone — idempotent
		}
		return err
	}

	return nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a memory profile from disk (caller must hold lock).
func (s *MemoryProfileStore) loadLocked(userID string) (*MemoryProfile, error) {
	filePath := s.filePath(userID)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrMemoryProfileNotFound
		}
		return nil, err
	}

	var profile MemoryProfile
	if err := json.Unmarshal(data, &profile); err != nil {
		return nil, err
	}

	return &profile, nil
}

// saveLocked writes a memory profile to disk atomically (caller must hold lock).
func (s *MemoryProfileStore) saveLocked(profile *MemoryProfile) error {
	data, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(profile.UserID), data, 0600)
}

// filePath returns the file path for a user's memory profile.
func (s *MemoryProfileStore) filePath(userID string) string {
	return filepath.Join(s.BaseDir, userID+".json")
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrMemoryProfileNotFound is returned when a memory profile does not exist.
var ErrMemoryProfileNotFound = &MemoryProfileError{Message: "memory profile not found"}

// MemoryProfileError represents a memory-profile-related error.
type MemoryProfileError struct {
	Message string
}

// Error implements the error interface.
func (e *MemoryProfileError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *MemoryProfileError) Is(target error) bool {
	t, ok := target.(*MemoryProfileError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
