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
// CONNECTOR TYPE
// =============================================================================

// Connector represents an external service integration (e.g. GitHub, JIRA).
type Connector struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`     // "builtin" or "custom"
	Category    string            `json:"category"` // "development", "productivity", "communication", "data", "custom"
	Status      string            `json:"status"`   // "connected", "disconnected", "error", "connecting"
	Icon        string            `json:"icon,omitempty"`
	Config      map[string]string `json:"config"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// =============================================================================
// CONNECTOR STORE
// =============================================================================

// ConnectorStore handles connector persistence with file-based JSON storage.
type ConnectorStore struct {
	BaseDir string
	mu      sync.RWMutex
}

// NewConnectorStore creates a new connector store with default directory.
func NewConnectorStore() (*ConnectorStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "connectors")
	return NewConnectorStoreWithDir(baseDir)
}

// NewConnectorStoreWithDir creates a connector store with a custom directory.
func NewConnectorStoreWithDir(baseDir string) (*ConnectorStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &ConnectorStore{
		BaseDir: baseDir,
	}, nil
}

// =============================================================================
// BUILT-IN CONNECTOR SEEDING
// =============================================================================

// builtInConnectorDef defines a built-in connector to seed.
type builtInConnectorDef struct {
	ID          string
	Name        string
	Description string
	Category    string
	Icon        string
}

// builtInConnectors is the canonical list of built-in connectors.
var builtInConnectors = []builtInConnectorDef{
	{ID: "builtin_github", Name: "GitHub", Description: "Connect to GitHub repositories for code search, PR tracking, and issue management.", Category: "development", Icon: "github"},
	{ID: "builtin_jira", Name: "JIRA", Description: "Connect to Atlassian JIRA for issue tracking, sprint management, and project boards.", Category: "productivity", Icon: "jira"},
	{ID: "builtin_confluence", Name: "Confluence", Description: "Connect to Atlassian Confluence for wiki pages, knowledge bases, and documentation.", Category: "productivity", Icon: "confluence"},
	{ID: "builtin_sharepoint", Name: "SharePoint", Description: "Connect to Microsoft SharePoint for document libraries, sites, and collaboration.", Category: "data", Icon: "sharepoint"},
	{ID: "builtin_mattermost", Name: "Mattermost", Description: "Connect to Mattermost for team messaging, channels, and notifications.", Category: "communication", Icon: "mattermost"},
	{ID: "builtin_gitlab", Name: "GitLab", Description: "Connect to GitLab repositories for code search, merge requests, and CI/CD pipelines.", Category: "development", Icon: "gitlab"},
}

// SeedBuiltInConnectors creates built-in connectors in storage if they don't already exist.
func (s *ConnectorStore) SeedBuiltInConnectors() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	seeded := 0

	for _, def := range builtInConnectors {
		// Skip if already exists
		if _, err := s.loadLocked(def.ID); err == nil {
			continue
		}

		conn := &Connector{
			ID:          def.ID,
			Name:        def.Name,
			Description: def.Description,
			Type:        "builtin",
			Category:    def.Category,
			Status:      "disconnected",
			Icon:        def.Icon,
			Config:      make(map[string]string),
			CreatedAt:   now,
			UpdatedAt:   now,
		}

		if err := s.saveLocked(conn); err != nil {
			return err
		}
		seeded++
	}

	if seeded > 0 {
		// Log handled by caller
	}

	return nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// List returns all connectors, sorted by name.
func (s *ConnectorStore) List() ([]Connector, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Connector{}, nil
		}
		return nil, err
	}

	var connectors []Connector
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		conn, err := s.loadLocked(id)
		if err != nil {
			continue
		}

		connectors = append(connectors, *conn)
	}

	sort.Slice(connectors, func(i, j int) bool {
		return strings.ToLower(connectors[i].Name) < strings.ToLower(connectors[j].Name)
	})

	return connectors, nil
}

// Get retrieves a connector by ID.
func (s *ConnectorStore) Get(id string) (*Connector, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.loadLocked(id)
}

// Create persists a new connector.
func (s *ConnectorStore) Create(conn *Connector) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if conn.ID == "" {
		conn.ID = generateConnectorID()
	}

	if strings.TrimSpace(conn.Name) == "" {
		return &ConnectorError{Message: "connector name is required"}
	}

	now := time.Now()
	conn.CreatedAt = now
	conn.UpdatedAt = now

	return s.saveLocked(conn)
}

// Update persists changes to an existing connector.
func (s *ConnectorStore) Update(conn *Connector) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.loadLocked(conn.ID)
	if err != nil {
		return err
	}

	if strings.TrimSpace(conn.Name) == "" {
		return &ConnectorError{Message: "connector name is required"}
	}

	conn.CreatedAt = existing.CreatedAt
	conn.UpdatedAt = time.Now()

	return s.saveLocked(conn)
}

// Delete removes a connector by ID. Only custom connectors can be deleted.
func (s *ConnectorStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.loadLocked(id)
	if err != nil {
		return err
	}

	if existing.Type == "builtin" {
		return &ConnectorError{Message: "cannot delete built-in connector"}
	}

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrConnectorNotFound
		}
		return err
	}

	return nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a connector from disk (caller must hold lock).
func (s *ConnectorStore) loadLocked(id string) (*Connector, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrConnectorNotFound
		}
		return nil, err
	}

	var conn Connector
	if err := json.Unmarshal(data, &conn); err != nil {
		return nil, err
	}

	return &conn, nil
}

// saveLocked writes a connector to disk atomically (caller must hold lock).
func (s *ConnectorStore) saveLocked(conn *Connector) error {
	data, err := json.MarshalIndent(conn, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(conn.ID), data, 0600)
}

// filePath returns the file path for a connector ID.
func (s *ConnectorStore) filePath(id string) string {
	return filepath.Join(s.BaseDir, id+".json")
}

// generateConnectorID creates a unique connector ID.
func generateConnectorID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("conn_%x", time.Now().UnixNano())
	}
	return "conn_" + hex.EncodeToString(bytes)
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrConnectorNotFound is returned when a connector does not exist.
var ErrConnectorNotFound = &ConnectorError{Message: "connector not found"}

// ConnectorError represents a connector-related error.
type ConnectorError struct {
	Message string
}

// Error implements the error interface.
func (e *ConnectorError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *ConnectorError) Is(target error) bool {
	t, ok := target.(*ConnectorError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
