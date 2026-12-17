// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// MaxTemplateContentLength is the maximum length for template content.
	MaxTemplateContentLength = 50000

	// MaxTemplateNameLength is the maximum length for a template name.
	MaxTemplateNameLength = 200
)

// ============================================================================
// ERRORS
// ============================================================================

var (
	// ErrTemplateNotFound is returned when a template does not exist.
	ErrTemplateNotFound = errors.New("template not found")

	// ErrBuiltinTemplate is returned when attempting to modify a built-in template.
	ErrBuiltinTemplate = errors.New("cannot modify built-in template")

	// ErrMissingVariable is returned when a required template variable is not provided.
	ErrMissingVariable = errors.New("missing required template variable")
)

// ============================================================================
// TEMPLATE TYPES
// ============================================================================

// Template represents a reusable prompt template.
type Template struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Content     string             `json:"content"`
	Variables   []TemplateVariable `json:"variables,omitempty"`
	Category    string             `json:"category,omitempty"`
	IsBuiltin   bool               `json:"is_builtin"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// TemplateVariable defines a variable placeholder within a template.
type TemplateVariable struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Default     string `json:"default,omitempty"`
	Required    bool   `json:"required"`
}

// ============================================================================
// TEMPLATE STORE INTERFACE
// ============================================================================

// TemplateStore defines the persistence interface for templates.
type TemplateStore interface {
	List() ([]*Template, error)
	Get(id string) (*Template, error)
	Create(tmpl *Template) error
	Update(tmpl *Template) error
	Delete(id string) error
}

// ============================================================================
// FILE TEMPLATE STORE
// ============================================================================

// FileTemplateStore persists templates as JSON files in a directory.
type FileTemplateStore struct {
	baseDir string
	mu      sync.RWMutex
}

// NewFileTemplateStore creates a FileTemplateStore in the default location (~/.rigrun/templates/).
func NewFileTemplateStore() (*FileTemplateStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Join(homeDir, ".rigrun", "templates")
	return NewFileTemplateStoreWithDir(baseDir)
}

// NewFileTemplateStoreWithDir creates a FileTemplateStore with a custom directory.
func NewFileTemplateStoreWithDir(baseDir string) (*FileTemplateStore, error) {
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		return nil, err
	}
	return &FileTemplateStore{baseDir: baseDir}, nil
}

// List returns all templates (built-in + user-created).
func (s *FileTemplateStore) List() ([]*Template, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Start with built-in templates
	result := builtinTemplates()

	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return nil, err
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(s.baseDir, entry.Name()))
		if err != nil {
			continue
		}

		var tmpl Template
		if err := json.Unmarshal(data, &tmpl); err != nil {
			continue
		}

		result = append(result, &tmpl)
	}

	return result, nil
}

// Get retrieves a template by ID, checking built-in templates first.
func (s *FileTemplateStore) Get(id string) (*Template, error) {
	// Check built-in templates first
	for _, tmpl := range builtinTemplates() {
		if tmpl.ID == id {
			return tmpl, nil
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.filePath(id))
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

// Create persists a new template.
func (s *FileTemplateStore) Create(tmpl *Template) error {
	if tmpl.ID == "" {
		tmpl.ID = generateTemplateID()
	}

	now := time.Now()
	tmpl.CreatedAt = now
	tmpl.UpdatedAt = now
	tmpl.IsBuiltin = false

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.save(tmpl)
}

// Update modifies an existing template.
func (s *FileTemplateStore) Update(tmpl *Template) error {
	// Prevent modifying built-in templates
	for _, bt := range builtinTemplates() {
		if bt.ID == tmpl.ID {
			return ErrBuiltinTemplate
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Verify it exists
	if _, err := os.Stat(s.filePath(tmpl.ID)); os.IsNotExist(err) {
		return ErrTemplateNotFound
	}

	tmpl.UpdatedAt = time.Now()
	return s.save(tmpl)
}

// Delete removes a template from disk.
func (s *FileTemplateStore) Delete(id string) error {
	// Prevent deleting built-in templates
	for _, bt := range builtinTemplates() {
		if bt.ID == id {
			return ErrBuiltinTemplate
		}
	}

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

// save writes a template to disk atomically.
func (s *FileTemplateStore) save(tmpl *Template) error {
	data, err := json.MarshalIndent(tmpl, "", "  ")
	if err != nil {
		return err
	}

	filePath := s.filePath(tmpl.ID)
	tmpPath := filePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, filePath)
}

func (s *FileTemplateStore) filePath(id string) string {
	return filepath.Join(s.baseDir, id+".json")
}

func generateTemplateID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "tmpl_" + hex.EncodeToString(b)
}

// ============================================================================
// TEMPLATE RENDERING
// ============================================================================

// RenderTemplate interpolates {{variable}} placeholders in the template content
// using the provided variables map. Variables not in the map use defaults if available,
// or return an error if they are required.
func RenderTemplate(tmpl *Template, vars map[string]string) (string, error) {
	if err := ValidateTemplate(tmpl); err != nil {
		return "", err
	}

	result := tmpl.Content

	// Check required variables are provided and apply defaults
	for _, v := range tmpl.Variables {
		placeholder := "{{" + v.Name + "}}"
		value, ok := vars[v.Name]
		if !ok || value == "" {
			if v.Required {
				return "", fmt.Errorf("%w: %s", ErrMissingVariable, v.Name)
			}
			value = v.Default
		}
		result = strings.ReplaceAll(result, placeholder, value)
	}

	return result, nil
}

// ============================================================================
// TEMPLATE VALIDATION
// ============================================================================

// ValidateTemplate checks that a template has valid fields.
func ValidateTemplate(tmpl *Template) error {
	if tmpl.Content == "" {
		return &ValidationError{Field: "content", Message: "template content is required"}
	}
	if len(tmpl.Content) > MaxTemplateContentLength {
		return &ValidationError{Field: "content", Message: fmt.Sprintf("template content must be at most %d characters", MaxTemplateContentLength)}
	}

	nameLen := utf8.RuneCountInString(tmpl.Name)
	if nameLen == 0 {
		return &ValidationError{Field: "name", Message: "template name is required"}
	}
	if nameLen > MaxTemplateNameLength {
		return &ValidationError{Field: "name", Message: fmt.Sprintf("template name must be at most %d characters", MaxTemplateNameLength)}
	}

	return nil
}

// ============================================================================
// BUILT-IN TEMPLATES
// ============================================================================

// builtinTemplates returns the set of built-in prompt templates.
func builtinTemplates() []*Template {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	return []*Template{
		{
			ID:          "builtin_default_chat",
			Name:        "Default Chat",
			Description: "A general-purpose chat prompt.",
			Content:     "You are a helpful assistant. {{instructions}}",
			Variables: []TemplateVariable{
				{Name: "instructions", Description: "Additional instructions for the assistant", Default: "Answer questions clearly and concisely.", Required: false},
			},
			Category:  "general",
			IsBuiltin: true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:          "builtin_code_assistant",
			Name:        "Code Assistant",
			Description: "A programming-focused assistant.",
			Content:     "You are an expert software engineer. Language: {{language}}. {{task}}",
			Variables: []TemplateVariable{
				{Name: "language", Description: "Programming language", Default: "Go", Required: false},
				{Name: "task", Description: "The coding task or question", Default: "", Required: true},
			},
			Category:  "coding",
			IsBuiltin: true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:          "builtin_creative_writing",
			Name:        "Creative Writing",
			Description: "A creative writing assistant.",
			Content:     "You are a creative writing assistant. Genre: {{genre}}. Tone: {{tone}}. {{prompt}}",
			Variables: []TemplateVariable{
				{Name: "genre", Description: "Writing genre", Default: "fiction", Required: false},
				{Name: "tone", Description: "Desired tone", Default: "engaging", Required: false},
				{Name: "prompt", Description: "The writing prompt", Default: "", Required: true},
			},
			Category:  "creative",
			IsBuiltin: true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:          "builtin_technical_analysis",
			Name:        "Technical Analysis",
			Description: "A technical analysis assistant for documents and systems.",
			Content:     "You are a technical analyst. Domain: {{domain}}. Analyze the following: {{subject}}",
			Variables: []TemplateVariable{
				{Name: "domain", Description: "Technical domain", Default: "software architecture", Required: false},
				{Name: "subject", Description: "The subject to analyze", Default: "", Required: true},
			},
			Category:  "analysis",
			IsBuiltin: true,
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
}
