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
// PROJECT DOCUMENT TYPES
// =============================================================================

// MaxDocumentContentSize is the maximum size for a single document's content (512KB).
const MaxDocumentContentSize = 512 * 1024

// MaxInjectionSize is the maximum total size of document content injected
// into a conversation context (64KB). Documents exceeding this are summarized.
const MaxInjectionSize = 64 * 1024

// ProjectDocument represents a context document attached to a project.
// Documents are injected into conversation context for all conversations
// belonging to the project.
type ProjectDocument struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Name        string    `json:"name"`
	Content     string    `json:"content"`
	ContentType string    `json:"content_type"` // "text", "markdown", "code"
	SizeBytes   int64     `json:"size_bytes"`
	IsEmbedded  bool      `json:"is_embedded"` // whether vectorized
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// validDocumentContentTypes defines the set of allowed content types.
var validDocumentContentTypes = map[string]bool{
	"text":     true,
	"markdown": true,
	"code":     true,
}

// =============================================================================
// PROJECT DOCUMENT STORE
// =============================================================================

// ProjectDocumentStore handles project document persistence with file-based
// JSON storage. Documents are stored at {baseDir}/{projectID}/documents/{docID}.json.
type ProjectDocumentStore struct {
	baseDir string
	mu      sync.RWMutex
}

// NewProjectDocumentStore creates a new project document store.
// The baseDir should be the same as the ProjectStore's baseDir (typically ~/.rigrun/projects/).
func NewProjectDocumentStore(baseDir string) (*ProjectDocumentStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &ProjectDocumentStore{
		baseDir: baseDir,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// Create persists a new document for a project.
func (s *ProjectDocumentStore) Create(doc *ProjectDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Validate project ID
	if err := validateProjectID(doc.ProjectID); err != nil {
		return err
	}

	// Generate ID if not set
	if doc.ID == "" {
		doc.ID = generateDocumentID()
	}

	// IL5 SECURITY: Validate document ID to prevent path traversal
	if err := validateDocumentID(doc.ID); err != nil {
		return err
	}

	// Validate name
	if strings.TrimSpace(doc.Name) == "" {
		return &ProjectDocumentError{Message: "document name is required"}
	}

	// Validate content type
	if doc.ContentType == "" {
		doc.ContentType = "text"
	}
	if !validDocumentContentTypes[doc.ContentType] {
		return &ProjectDocumentError{Message: fmt.Sprintf("invalid content type: %s (must be text, markdown, or code)", doc.ContentType)}
	}

	// Validate content size
	if int64(len(doc.Content)) > MaxDocumentContentSize {
		return &ProjectDocumentError{Message: fmt.Sprintf("document content exceeds maximum size of %d bytes", MaxDocumentContentSize)}
	}

	// Set size
	doc.SizeBytes = int64(len(doc.Content))

	// Ensure documents directory exists
	docsDir := s.docsDir(doc.ProjectID)
	if err := os.MkdirAll(docsDir, 0700); err != nil {
		return fmt.Errorf("failed to create documents directory: %w", err)
	}

	now := time.Now()
	doc.CreatedAt = now
	doc.UpdatedAt = now

	return s.saveLocked(doc)
}

// Get retrieves a document by project ID and document ID.
func (s *ProjectDocumentStore) Get(projectID, docID string) (*ProjectDocument, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := validateProjectID(projectID); err != nil {
		return nil, err
	}
	if err := validateDocumentID(docID); err != nil {
		return nil, err
	}

	return s.loadLocked(projectID, docID)
}

// Update persists changes to an existing document.
func (s *ProjectDocumentStore) Update(doc *ProjectDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(doc.ProjectID); err != nil {
		return err
	}
	if err := validateDocumentID(doc.ID); err != nil {
		return err
	}

	// Verify document exists
	existing, err := s.loadLocked(doc.ProjectID, doc.ID)
	if err != nil {
		return err
	}

	// Validate name
	if strings.TrimSpace(doc.Name) == "" {
		return &ProjectDocumentError{Message: "document name is required"}
	}

	// Validate content type
	if doc.ContentType == "" {
		doc.ContentType = "text"
	}
	if !validDocumentContentTypes[doc.ContentType] {
		return &ProjectDocumentError{Message: fmt.Sprintf("invalid content type: %s", doc.ContentType)}
	}

	// Validate content size
	if int64(len(doc.Content)) > MaxDocumentContentSize {
		return &ProjectDocumentError{Message: fmt.Sprintf("document content exceeds maximum size of %d bytes", MaxDocumentContentSize)}
	}

	// Update computed fields
	doc.SizeBytes = int64(len(doc.Content))
	doc.CreatedAt = existing.CreatedAt
	doc.UpdatedAt = time.Now()

	return s.saveLocked(doc)
}

// Delete removes a document by project ID and document ID.
func (s *ProjectDocumentStore) Delete(projectID, docID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateProjectID(projectID); err != nil {
		return err
	}
	if err := validateDocumentID(docID); err != nil {
		return err
	}

	filePath := s.filePath(projectID, docID)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrProjectDocumentNotFound
		}
		return err
	}

	return nil
}

// ListByProject returns all documents for a given project, sorted by name.
func (s *ProjectDocumentStore) ListByProject(projectID string) ([]ProjectDocument, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := validateProjectID(projectID); err != nil {
		return nil, err
	}

	docsDir := s.docsDir(projectID)
	entries, err := os.ReadDir(docsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ProjectDocument{}, nil
		}
		return nil, err
	}

	var docs []ProjectDocument
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		docID := strings.TrimSuffix(entry.Name(), ".json")
		doc, err := s.loadLocked(projectID, docID)
		if err != nil {
			continue // Skip corrupted files
		}

		docs = append(docs, *doc)
	}

	sort.Slice(docs, func(i, j int) bool {
		return docs[i].Name < docs[j].Name
	})

	return docs, nil
}

// GetContentForInjection returns concatenated document content for injection
// into conversation context. If total content exceeds MaxInjectionSize, documents
// are truncated with an indicator.
func (s *ProjectDocumentStore) GetContentForInjection(projectID string) (string, error) {
	docs, err := s.ListByProject(projectID)
	if err != nil {
		return "", err
	}

	if len(docs) == 0 {
		return "", nil
	}

	var builder strings.Builder
	totalBytes := 0

	for i, doc := range docs {
		// Build the document section header
		header := fmt.Sprintf("--- Document: %s (%s) ---\n", doc.Name, doc.ContentType)
		headerLen := len(header)
		contentLen := len(doc.Content)

		// Check if adding this document would exceed the injection limit
		if totalBytes+headerLen+contentLen+2 > MaxInjectionSize {
			remaining := MaxInjectionSize - totalBytes - headerLen - 50 // 50 bytes for truncation notice
			if remaining > 0 {
				builder.WriteString(header)
				builder.WriteString(doc.Content[:remaining])
				builder.WriteString("\n[... content truncated ...]\n")
			}

			// Note how many documents were skipped
			skipped := len(docs) - i - 1
			if skipped > 0 {
				builder.WriteString(fmt.Sprintf("\n[%d additional document(s) omitted due to size limits]\n", skipped))
			}
			break
		}

		builder.WriteString(header)
		builder.WriteString(doc.Content)
		builder.WriteString("\n\n")
		totalBytes += headerLen + contentLen + 2
	}

	return builder.String(), nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// docsDir returns the documents directory path for a project.
func (s *ProjectDocumentStore) docsDir(projectID string) string {
	return filepath.Join(s.baseDir, projectID, "documents")
}

// filePath returns the file path for a document.
func (s *ProjectDocumentStore) filePath(projectID, docID string) string {
	return filepath.Join(s.docsDir(projectID), docID+".json")
}

// loadLocked loads a document from disk (caller must hold lock).
func (s *ProjectDocumentStore) loadLocked(projectID, docID string) (*ProjectDocument, error) {
	filePath := s.filePath(projectID, docID)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrProjectDocumentNotFound
		}
		return nil, err
	}

	var doc ProjectDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	return &doc, nil
}

// saveLocked writes a document to disk atomically (caller must hold lock).
func (s *ProjectDocumentStore) saveLocked(doc *ProjectDocument) error {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(doc.ProjectID, doc.ID), data, 0600)
}

// generateDocumentID creates a unique document ID with "doc_" prefix.
func generateDocumentID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("doc_%x", time.Now().UnixNano())
	}
	return "doc_" + hex.EncodeToString(bytes)
}

// validateDocumentID checks that a document ID is safe and does not contain
// path traversal characters.
// IL5 SECURITY: Prevents directory traversal attacks via crafted document IDs.
func validateDocumentID(id string) error {
	if id == "" {
		return &ProjectDocumentError{Message: "document ID is required"}
	}
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		return &ProjectDocumentError{Message: "invalid document ID: path traversal detected"}
	}
	if strings.Contains(id, "\x00") {
		return &ProjectDocumentError{Message: "invalid document ID: null byte detected"}
	}
	return nil
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrProjectDocumentNotFound is returned when a document does not exist.
var ErrProjectDocumentNotFound = &ProjectDocumentError{Message: "project document not found"}

// ProjectDocumentError represents a project document-related error.
type ProjectDocumentError struct {
	Message string
}

// Error implements the error interface.
func (e *ProjectDocumentError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *ProjectDocumentError) Is(target error) bool {
	t, ok := target.(*ProjectDocumentError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
