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
// FOLDER TYPE
// =============================================================================

// MaxFolderNestingDepth is the maximum allowed nesting depth for folders.
const MaxFolderNestingDepth = 3

// Folder represents a folder for organizing conversations.
type Folder struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	ParentID  string    `json:"parent_id,omitempty"`
	Color     string    `json:"color,omitempty"`
	UserID    string    `json:"user_id"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// FolderTree represents a folder with its children for tree rendering.
type FolderTree struct {
	Folder
	Children []FolderTree `json:"children,omitempty"`
}

// =============================================================================
// FOLDER STORE
// =============================================================================

// FolderStore handles folder persistence with file-based JSON storage.
type FolderStore struct {
	BaseDir string
	mu      sync.RWMutex
}

// NewFolderStore creates a new folder store with default directory.
func NewFolderStore() (*FolderStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "folders")
	return NewFolderStoreWithDir(baseDir)
}

// NewFolderStoreWithDir creates a folder store with a custom directory.
func NewFolderStoreWithDir(baseDir string) (*FolderStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &FolderStore{
		BaseDir: baseDir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// List returns all folders for a given user, sorted by SortOrder.
func (s *FolderStore) List(userID string) ([]Folder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.listLocked(userID)
}

// listLocked returns folders without acquiring lock (caller must hold lock).
func (s *FolderStore) listLocked(userID string) ([]Folder, error) {
	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Folder{}, nil
		}
		return nil, err
	}

	var folders []Folder
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		folder, err := s.loadLocked(id)
		if err != nil {
			continue // Skip corrupted files
		}

		if userID != "" && folder.UserID != userID {
			continue
		}

		folders = append(folders, *folder)
	}

	sort.Slice(folders, func(i, j int) bool {
		if folders[i].SortOrder != folders[j].SortOrder {
			return folders[i].SortOrder < folders[j].SortOrder
		}
		return folders[i].Name < folders[j].Name
	})

	return folders, nil
}

// ListTree returns folders organized as a tree structure for a given user.
func (s *FolderStore) ListTree(userID string) ([]FolderTree, error) {
	folders, err := s.List(userID)
	if err != nil {
		return nil, err
	}
	return buildFolderTree(folders, ""), nil
}

// buildFolderTree recursively builds a tree from a flat list.
func buildFolderTree(folders []Folder, parentID string) []FolderTree {
	var tree []FolderTree
	for _, f := range folders {
		if f.ParentID == parentID {
			node := FolderTree{
				Folder:   f,
				Children: buildFolderTree(folders, f.ID),
			}
			tree = append(tree, node)
		}
	}
	return tree
}

// Get retrieves a folder by ID.
func (s *FolderStore) Get(id string) (*Folder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.loadLocked(id)
}

// Create persists a new folder.
func (s *FolderStore) Create(folder *Folder) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Generate ID if not set
	if folder.ID == "" {
		folder.ID = generateFolderID()
	}

	// Validate name
	if strings.TrimSpace(folder.Name) == "" {
		return &FolderError{Message: "folder name is required"}
	}

	// Validate nesting depth
	if folder.ParentID != "" {
		depth, err := s.nestingDepthLocked(folder.ParentID)
		if err != nil {
			return fmt.Errorf("failed to check nesting depth: %w", err)
		}
		if depth+1 > MaxFolderNestingDepth {
			return &FolderError{Message: fmt.Sprintf("maximum folder nesting depth of %d exceeded", MaxFolderNestingDepth)}
		}

		// Verify parent exists (already loaded above in nestingDepthLocked)
	}

	now := time.Now()
	folder.CreatedAt = now
	folder.UpdatedAt = now

	return s.saveLocked(folder)
}

// Update persists changes to an existing folder.
func (s *FolderStore) Update(folder *Folder) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Verify folder exists
	existing, err := s.loadLocked(folder.ID)
	if err != nil {
		return err
	}

	// Validate name
	if strings.TrimSpace(folder.Name) == "" {
		return &FolderError{Message: "folder name is required"}
	}

	// Validate nesting depth if parent changed
	if folder.ParentID != existing.ParentID && folder.ParentID != "" {
		// Prevent circular reference
		if folder.ParentID == folder.ID {
			return &FolderError{Message: "folder cannot be its own parent"}
		}

		// Check if new parent is a descendant of this folder
		if s.isDescendantLocked(folder.ParentID, folder.ID) {
			return &FolderError{Message: "circular folder reference detected"}
		}

		depth, err := s.nestingDepthLocked(folder.ParentID)
		if err != nil {
			return fmt.Errorf("failed to check nesting depth: %w", err)
		}
		if depth+1 > MaxFolderNestingDepth {
			return &FolderError{Message: fmt.Sprintf("maximum folder nesting depth of %d exceeded", MaxFolderNestingDepth)}
		}
	}

	folder.CreatedAt = existing.CreatedAt
	folder.UpdatedAt = time.Now()

	return s.saveLocked(folder)
}

// Delete removes a folder by ID. Returns an error if the folder contains
// conversations (unless a conversation store is provided for checking).
// Use HasConversations to check before calling this.
func (s *FolderStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Verify folder exists
	if _, err := s.loadLocked(id); err != nil {
		return err
	}

	// Check if folder has child folders
	folders, err := s.listLocked("")
	if err != nil {
		return err
	}
	for _, f := range folders {
		if f.ParentID == id {
			return &FolderError{Message: "cannot delete folder that contains sub-folders"}
		}
	}

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrFolderNotFound
		}
		return err
	}

	return nil
}

// Reorder updates the sort order of folders based on the provided ID order.
func (s *FolderStore) Reorder(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, id := range ids {
		folder, err := s.loadLocked(id)
		if err != nil {
			return fmt.Errorf("folder %s not found: %w", id, err)
		}
		folder.SortOrder = i
		folder.UpdatedAt = time.Now()
		if err := s.saveLocked(folder); err != nil {
			return err
		}
	}

	return nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a folder from disk (caller must hold lock).
func (s *FolderStore) loadLocked(id string) (*Folder, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFolderNotFound
		}
		return nil, err
	}

	var folder Folder
	if err := json.Unmarshal(data, &folder); err != nil {
		return nil, err
	}

	return &folder, nil
}

// saveLocked writes a folder to disk atomically (caller must hold lock).
func (s *FolderStore) saveLocked(folder *Folder) error {
	data, err := json.MarshalIndent(folder, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(folder.ID), data, 0600)
}

// nestingDepthLocked calculates the nesting depth of a folder (caller must hold lock).
// Root folders have depth 0, their children depth 1, etc.
func (s *FolderStore) nestingDepthLocked(id string) (int, error) {
	depth := 0
	currentID := id

	for currentID != "" {
		folder, err := s.loadLocked(currentID)
		if err != nil {
			return 0, err
		}
		depth++
		currentID = folder.ParentID

		// Safety check for circular references
		if depth > MaxFolderNestingDepth+1 {
			return depth, nil
		}
	}

	return depth, nil
}

// isDescendantLocked checks if candidateID is a descendant of ancestorID.
func (s *FolderStore) isDescendantLocked(candidateID, ancestorID string) bool {
	currentID := candidateID
	visited := make(map[string]bool)

	for currentID != "" {
		if currentID == ancestorID {
			return true
		}
		if visited[currentID] {
			return false // Circular reference detected
		}
		visited[currentID] = true

		folder, err := s.loadLocked(currentID)
		if err != nil {
			return false
		}
		currentID = folder.ParentID
	}

	return false
}

// filePath returns the file path for a folder ID.
func (s *FolderStore) filePath(id string) string {
	return filepath.Join(s.BaseDir, id+".json")
}

// generateFolderID creates a unique folder ID.
func generateFolderID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("folder_%x", time.Now().UnixNano())
	}
	return "folder_" + hex.EncodeToString(bytes)
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrFolderNotFound is returned when a folder does not exist.
var ErrFolderNotFound = &FolderError{Message: "folder not found"}

// ErrFolderNotEmpty is returned when attempting to delete a non-empty folder.
var ErrFolderNotEmpty = &FolderError{Message: "folder is not empty"}

// FolderError represents a folder-related error.
type FolderError struct {
	Message string
}

// Error implements the error interface.
func (e *FolderError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *FolderError) Is(target error) bool {
	t, ok := target.(*FolderError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
