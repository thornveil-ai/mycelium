// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// TEMPLATE TYPE
// =============================================================================

// Template represents a conversation template with a pre-configured system prompt.
type Template struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Description  string    `json:"description,omitempty"`
	SystemPrompt string    `json:"system_prompt"`
	Tags         []string  `json:"tags,omitempty"`
	UserID       string    `json:"user_id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// =============================================================================
// TEMPLATE STORE
// =============================================================================

// TemplateStore handles template persistence with file-based JSON storage.
type TemplateStore struct {
	BaseDir string
	mu      sync.RWMutex
}

// NewTemplateStore creates a new template store with default directory.
func NewTemplateStore() (*TemplateStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "templates")
	return NewTemplateStoreWithDir(baseDir)
}

// NewTemplateStoreWithDir creates a template store with a custom directory.
func NewTemplateStoreWithDir(baseDir string) (*TemplateStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &TemplateStore{
		BaseDir: baseDir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// List returns all templates for a given user, sorted by title.
func (s *TemplateStore) List(userID string) ([]Template, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Template{}, nil
		}
		return nil, err
	}

	var templates []Template
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		tmpl, err := s.loadLocked(id)
		if err != nil {
			continue
		}

		if userID != "" && tmpl.UserID != userID {
			continue
		}

		templates = append(templates, *tmpl)
	}

	sort.Slice(templates, func(i, j int) bool {
		return strings.ToLower(templates[i].Title) < strings.ToLower(templates[j].Title)
	})

	return templates, nil
}

// Get retrieves a template by ID.
func (s *TemplateStore) Get(id string) (*Template, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.loadLocked(id)
}

// Create persists a new template.
func (s *TemplateStore) Create(tmpl *Template) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if tmpl.ID == "" {
		tmpl.ID = generateTemplateID()
	}

	if strings.TrimSpace(tmpl.Title) == "" {
		return &TemplateError{Message: "template title is required"}
	}

	if strings.TrimSpace(tmpl.SystemPrompt) == "" {
		return &TemplateError{Message: "template system_prompt is required"}
	}

	now := time.Now()
	tmpl.CreatedAt = now
	tmpl.UpdatedAt = now

	return s.saveLocked(tmpl)
}

// Update persists changes to an existing template.
func (s *TemplateStore) Update(tmpl *Template) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.loadLocked(tmpl.ID)
	if err != nil {
		return err
	}

	if strings.TrimSpace(tmpl.Title) == "" {
		return &TemplateError{Message: "template title is required"}
	}

	tmpl.CreatedAt = existing.CreatedAt
	tmpl.UpdatedAt = time.Now()

	return s.saveLocked(tmpl)
}

// Delete removes a template by ID.
func (s *TemplateStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrTemplateNotFound
		}
		return err
	}

	return nil
}

// Search finds templates matching a query string in title or tags.
func (s *TemplateStore) Search(userID, query string) ([]Template, error) {
	all, err := s.List(userID)
	if err != nil {
		return nil, err
	}

	if query == "" {
		return all, nil
	}

	queryLower := strings.ToLower(query)
	var results []Template

	for _, tmpl := range all {
		// Match title
		if strings.Contains(strings.ToLower(tmpl.Title), queryLower) {
			results = append(results, tmpl)
			continue
		}

		// Match description
		if strings.Contains(strings.ToLower(tmpl.Description), queryLower) {
			results = append(results, tmpl)
			continue
		}

		// Match tags
		for _, tag := range tmpl.Tags {
			if strings.Contains(strings.ToLower(tag), queryLower) {
				results = append(results, tmpl)
				break
			}
		}
	}

	return results, nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a template from disk (caller must hold lock).
func (s *TemplateStore) loadLocked(id string) (*Template, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrTemplateNotFound
		}
		return nil, err
	}

	var tmpl Template
	if err := json.Unmarshal(data, &tmpl); err != nil {
		return nil, err
	}

	return &tmpl, nil
}

// saveLocked writes a template to disk atomically (caller must hold lock).
func (s *TemplateStore) saveLocked(tmpl *Template) error {
	data, err := json.MarshalIndent(tmpl, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(tmpl.ID), data, 0600)
}

// filePath returns the file path for a template ID.
func (s *TemplateStore) filePath(id string) string {
	return filepath.Join(s.BaseDir, id+".json")
}

// generateTemplateID creates a unique template ID.
func generateTemplateID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("tmpl_%x", time.Now().UnixNano())
	}
	return "tmpl_" + hex.EncodeToString(bytes)
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrTemplateNotFound is returned when a template does not exist.
var ErrTemplateNotFound = &TemplateError{Message: "template not found"}

// TemplateError represents a template-related error.
type TemplateError struct {
	Message string
}

// Error implements the error interface.
func (e *TemplateError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *TemplateError) Is(target error) bool {
	t, ok := target.(*TemplateError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
