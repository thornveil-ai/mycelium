// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// RESEARCH SESSION PERSISTENCE
//
// Stores research sessions as individual JSON files following the same
// file-per-entity pattern used by ConversationStore, FolderStore, etc.
// Storage location: {dataDir}/research/{id}.json
// =============================================================================

// ResearchSession represents a persisted research session with its full state.
type ResearchSession struct {
	ID             string              `json:"id"`
	Topic          string              `json:"topic"`
	DepthLevel     string              `json:"depth_level,omitempty"`
	Status         string              `json:"status"` // "planning", "searching", "synthesizing", "complete", "failed"
	Strategy       *ResearchStrategyRef `json:"strategy,omitempty"`
	Sources        []SourceCredRef     `json:"sources,omitempty"`
	FollowUps      []FollowUpRef       `json:"follow_ups,omitempty"`
	ReportPath     string              `json:"report_path,omitempty"`
	ErrorMessage   string              `json:"error_message,omitempty"`
	TotalSources   int                 `json:"total_sources"`
	TotalQueries   int                 `json:"total_queries"`
	DurationMs     int64               `json:"duration_ms,omitempty"`
	CreatedAt      time.Time           `json:"created_at"`
	CompletedAt    *time.Time          `json:"completed_at,omitempty"`
	ConversationID string              `json:"conversation_id,omitempty"`
}

// ResearchStrategyRef is a lightweight reference to the research strategy
// stored within the session (avoids importing the research package).
type ResearchStrategyRef struct {
	Topic         string `json:"topic"`
	DepthLevel    string `json:"depth_level"`
	QuestionCount int    `json:"question_count"`
	PhaseCount    int    `json:"phase_count"`
	TotalQueries  int    `json:"total_queries"`
	EstimatedTime string `json:"estimated_time"`
}

// SourceCredRef is a lightweight source credibility reference for storage.
type SourceCredRef struct {
	URL          string  `json:"url"`
	Domain       string  `json:"domain"`
	DomainTier   int     `json:"domain_tier"`
	OverallScore float64 `json:"overall_score"`
	Tier         string  `json:"tier"`
}

// FollowUpRef stores a follow-up question reference.
type FollowUpRef struct {
	Question  string `json:"question"`
	Rationale string `json:"rationale"`
	Depth     string `json:"depth"`
}

// ResearchSessionMeta is a lightweight listing entry for research sessions.
type ResearchSessionMeta struct {
	ID           string     `json:"id"`
	Topic        string     `json:"topic"`
	Status       string     `json:"status"`
	TotalSources int        `json:"total_sources"`
	DurationMs   int64      `json:"duration_ms,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
}

// =============================================================================
// RESEARCH SESSION STORE
// =============================================================================

// ResearchSessionStore handles research session persistence.
type ResearchSessionStore struct {
	BaseDir     string
	MaxSessions int
}

// NewResearchSessionStore creates a research session store at the default location.
func NewResearchSessionStore() (*ResearchSessionStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "research")
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &ResearchSessionStore{
		BaseDir:     baseDir,
		MaxSessions: 200,
	}, nil
}

// NewResearchSessionStoreWithDir creates a store with a custom directory.
func NewResearchSessionStoreWithDir(baseDir string) (*ResearchSessionStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &ResearchSessionStore{
		BaseDir:     baseDir,
		MaxSessions: 200,
	}, nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// Save persists a research session to disk.
func (s *ResearchSessionStore) Save(session *ResearchSession) error {
	if session.ID == "" {
		return fmt.Errorf("research session ID is empty")
	}

	if session.CreatedAt.IsZero() {
		session.CreatedAt = time.Now()
	}

	data, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal research session: %w", err)
	}

	filePath := s.filePath(session.ID)
	return util.AtomicWriteFile(filePath, data, 0600)
}

// Get retrieves a research session by ID.
func (s *ResearchSessionStore) Get(id string) (*ResearchSession, error) {
	filePath := s.filePath(id)

	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("research session %s not found", id)
		}
		return nil, err
	}

	var session ResearchSession
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("unmarshal research session %s: %w", id, err)
	}

	return &session, nil
}

// List returns metadata for all research sessions, sorted by creation time
// (newest first). Limit controls maximum entries returned (0 = all).
func (s *ResearchSessionStore) List(limit int) ([]ResearchSessionMeta, error) {
	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var metas []ResearchSessionMeta
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.BaseDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		var session ResearchSession
		if err := json.Unmarshal(data, &session); err != nil {
			continue
		}

		metas = append(metas, ResearchSessionMeta{
			ID:           session.ID,
			Topic:        session.Topic,
			Status:       session.Status,
			TotalSources: session.TotalSources,
			DurationMs:   session.DurationMs,
			CreatedAt:    session.CreatedAt,
			CompletedAt:  session.CompletedAt,
		})
	}

	// Sort by CreatedAt descending (newest first).
	sort.Slice(metas, func(i, j int) bool {
		return metas[i].CreatedAt.After(metas[j].CreatedAt)
	})

	if limit > 0 && len(metas) > limit {
		metas = metas[:limit]
	}

	return metas, nil
}

// Delete removes a research session by ID.
func (s *ResearchSessionStore) Delete(id string) error {
	filePath := s.filePath(id)
	err := os.Remove(filePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// UpdateStatus updates just the status field of a research session.
// This is used during pipeline execution to track progress.
func (s *ResearchSessionStore) UpdateStatus(id string, status string) error {
	session, err := s.Get(id)
	if err != nil {
		return err
	}
	session.Status = status
	if status == "complete" || status == "failed" {
		now := time.Now()
		session.CompletedAt = &now
	}
	return s.Save(session)
}

// =============================================================================
// HELPERS
// =============================================================================

func (s *ResearchSessionStore) filePath(id string) string {
	return filepath.Join(s.BaseDir, id+".json")
}
