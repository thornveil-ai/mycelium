// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
// PROJECT TYPES
// =============================================================================

// Project represents a workspace for organizing conversations with custom
// instructions, classification floors, and per-project settings.
type Project struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Description         string          `json:"description,omitempty"`
	Icon                string          `json:"icon,omitempty"`
	Color               string          `json:"color,omitempty"`
	ClassificationFloor string          `json:"classification_floor"`
	CustomInstructions  string          `json:"custom_instructions,omitempty"`
	SystemPromptPrefix  string          `json:"system_prompt_prefix,omitempty"`
	Settings            ProjectSettings `json:"settings"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	ArchivedAt          *time.Time      `json:"archived_at,omitempty"`
}

// ProjectSettings holds per-project model and inference configuration overrides.
type ProjectSettings struct {
	DefaultModel    string `json:"default_model,omitempty"`
	ThinkingEnabled *bool  `json:"thinking_enabled,omitempty"`
	ToolsEnabled    *bool  `json:"tools_enabled,omitempty"`
	MaxTokens       *int   `json:"max_tokens,omitempty"`
}

// =============================================================================
// PROJECT STORE
// =============================================================================

// ProjectStore handles project persistence with file-based JSON storage.
// Each project is stored as {baseDir}/projects/{id}.json.
type ProjectStore struct {
	baseDir string
	mu      sync.RWMutex
}

// NewProjectStore creates a new project store with default directory (~/.rigrun/projects/).
func NewProjectStore() (*ProjectStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "projects")
	return NewProjectStoreWithDir(baseDir)
}

// NewProjectStoreWithDir creates a project store with a custom directory.
func NewProjectStoreWithDir(baseDir string) (*ProjectStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &ProjectStore{
		baseDir: baseDir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// Create persists a new project. If the ID is empty, a new one is generated.
func (s *ProjectStore) Create(project *Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Generate ID if not set
	if project.ID == "" {
		project.ID = generateProjectID()
	}

	// IL5 SECURITY: Validate ID to prevent path traversal
	if err := validateProjectID(project.ID); err != nil {
		return err
	}

	// Validate name
	if strings.TrimSpace(project.Name) == "" {
		return &ProjectError{Message: "project name is required"}
	}

	// Validate classification floor
	if project.ClassificationFloor == "" {
		project.ClassificationFloor = "unclassified"
	}
	if !validClassificationFloors[project.ClassificationFloor] {
		return &ProjectError{Message: fmt.Sprintf("invalid classification floor: %s", project.ClassificationFloor)}
	}

	// Check for duplicate ID on disk
	if _, err := s.loadLocked(project.ID); err == nil {
		return &ProjectError{Message: fmt.Sprintf("project with id '%s' already exists", project.ID)}
	}

	now := time.Now()
	project.CreatedAt = now
	project.UpdatedAt = now

	return s.saveLocked(project)
}

// Get retrieves a project by ID.
func (s *ProjectStore) Get(id string) (*Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := validateProjectID(id); err != nil {
		return nil, err
	}

	return s.loadLocked(id)
}

// Update persists changes to an existing project.
func (s *ProjectStore) Update(project *Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(project.ID); err != nil {
		return err
	}

	// Verify project exists
	existing, err := s.loadLocked(project.ID)
	if err != nil {
		return err
	}

	// Validate name
	if strings.TrimSpace(project.Name) == "" {
		return &ProjectError{Message: "project name is required"}
	}

	// Validate classification floor
	if project.ClassificationFloor == "" {
		project.ClassificationFloor = "unclassified"
	}
	if !validClassificationFloors[project.ClassificationFloor] {
		return &ProjectError{Message: fmt.Sprintf("invalid classification floor: %s", project.ClassificationFloor)}
	}

	// Preserve original timestamps
	project.CreatedAt = existing.CreatedAt
	project.UpdatedAt = time.Now()

	// Preserve archived state unless explicitly changed
	if project.ArchivedAt == nil && existing.ArchivedAt != nil {
		// If the update doesn't explicitly set ArchivedAt, keep the existing value.
		// Callers who want to unarchive should use Unarchive().
	}

	return s.saveLocked(project)
}

// Delete permanently removes a project by ID.
func (s *ProjectStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(id); err != nil {
		return err
	}

	// Verify project exists
	if _, err := s.loadLocked(id); err != nil {
		return err
	}

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrProjectNotFound
		}
		return err
	}

	// Also remove the project's documents directory if it exists
	docsDir := filepath.Join(s.baseDir, id)
	if info, err := os.Stat(docsDir); err == nil && info.IsDir() {
		os.RemoveAll(docsDir)
	}

	return nil
}

// List returns all non-archived projects, sorted by name.
func (s *ProjectStore) List() ([]Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.listLocked(false)
}

// ListAll returns all projects including archived, sorted by name.
func (s *ProjectStore) ListAll() ([]Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.listLocked(true)
}

// listLocked returns projects without acquiring lock (caller must hold lock).
func (s *ProjectStore) listLocked(includeArchived bool) ([]Project, error) {
	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Project{}, nil
		}
		return nil, err
	}

	var projects []Project
	for _, entry := range entries {
		// Only read .json files at the top level (skip directories like {id}/ for docs)
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		project, err := s.loadLocked(id)
		if err != nil {
			continue // Skip corrupted files
		}

		// Filter out archived projects unless requested
		if !includeArchived && project.ArchivedAt != nil {
			continue
		}

		projects = append(projects, *project)
	}

	sort.Slice(projects, func(i, j int) bool {
		return projects[i].Name < projects[j].Name
	})

	return projects, nil
}

// Archive marks a project as archived by setting ArchivedAt.
func (s *ProjectStore) Archive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(id); err != nil {
		return err
	}

	project, err := s.loadLocked(id)
	if err != nil {
		return err
	}

	if project.ArchivedAt != nil {
		return &ProjectError{Message: "project is already archived"}
	}

	now := time.Now()
	project.ArchivedAt = &now
	project.UpdatedAt = now

	return s.saveLocked(project)
}

// Unarchive removes the archived status from a project.
func (s *ProjectStore) Unarchive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(id); err != nil {
		return err
	}

	project, err := s.loadLocked(id)
	if err != nil {
		return err
	}

	if project.ArchivedAt == nil {
		return &ProjectError{Message: "project is not archived"}
	}

	project.ArchivedAt = nil
	project.UpdatedAt = time.Now()

	return s.saveLocked(project)
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a project from disk (caller must hold lock).
func (s *ProjectStore) loadLocked(id string) (*Project, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrProjectNotFound
		}
		return nil, err
	}

	var project Project
	if err := json.Unmarshal(data, &project); err != nil {
		return nil, err
	}

	return &project, nil
}

// saveLocked writes a project to disk atomically (caller must hold lock).
func (s *ProjectStore) saveLocked(project *Project) error {
	data, err := json.MarshalIndent(project, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(project.ID), data, 0600)
}

// filePath returns the file path for a project ID.
func (s *ProjectStore) filePath(id string) string {
	return filepath.Join(s.baseDir, id+".json")
}

// BaseDir returns the base directory for this store. Used by ProjectDocumentStore
// to locate project-specific subdirectories.
func (s *ProjectStore) BaseDir() string {
	return s.baseDir
}

// generateProjectID creates a unique project ID with "proj_" prefix.
func generateProjectID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("proj_%x", time.Now().UnixNano())
	}
	return "proj_" + hex.EncodeToString(bytes)
}

// validateProjectID checks that an ID is safe and does not contain path traversal.
// IL5 SECURITY: Prevents directory traversal attacks via crafted IDs.
func validateProjectID(id string) error {
	if id == "" {
		return &ProjectError{Message: "project ID is required"}
	}
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		return &ProjectError{Message: "invalid project ID: path traversal detected"}
	}
	if strings.Contains(id, "\x00") {
		return &ProjectError{Message: "invalid project ID: null byte detected"}
	}
	return nil
}

// validClassificationFloors defines the set of allowed classification floor values.
var validClassificationFloors = map[string]bool{
	"unclassified": true,
	"cui":          true,
	"confidential": true,
	"secret":       true,
	"top_secret":   true,
}

// ClassificationLevel returns the numeric level for a classification string.
// Higher numbers mean higher classification. Used for floor enforcement.
func ClassificationLevel(classification string) int {
	switch strings.ToLower(classification) {
	case "unclassified":
		return 0
	case "cui", "fouo":
		return 1
	case "confidential":
		return 2
	case "secret":
		return 3
	case "top_secret":
		return 4
	default:
		return -1 // unknown
	}
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrProjectNotFound is returned when a project does not exist.
var ErrProjectNotFound = &ProjectError{Message: "project not found"}

// ProjectError represents a project-related error.
type ProjectError struct {
	Message string
}

// Error implements the error interface.
func (e *ProjectError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *ProjectError) Is(target error) bool {
	t, ok := target.(*ProjectError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}

// IsProjectNotFound checks if the error is a project-not-found error.
func IsProjectNotFound(err error) bool {
	return errors.Is(err, ErrProjectNotFound)
}
