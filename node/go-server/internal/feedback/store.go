// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package feedback provides SQLite-backed feedback and correction storage
// for the Elite continuous improvement pipeline. Feedback data is used to
// build fine-tuning datasets: thumbs-up responses become positive examples,
// corrections become supervised training pairs.
package feedback

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // Pure Go SQLite driver
)

// =============================================================================
// SCHEMA
// =============================================================================

const schemaVersion = 1

const schema = `
CREATE TABLE IF NOT EXISTS metadata (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
) WITHOUT ROWID;

-- Feedback entries: thumbs-up/down per message
CREATE TABLE IF NOT EXISTS feedback (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id TEXT NOT NULL,
    message_id TEXT NOT NULL UNIQUE,
    rating TEXT NOT NULL,         -- "positive" or "negative"
    model TEXT,                   -- which model generated the response
    prompt TEXT,                  -- the user message that triggered the response
    response TEXT,                -- the assistant's response
    created_at INTEGER NOT NULL,  -- Unix timestamp
    updated_at INTEGER NOT NULL   -- Unix timestamp
);

CREATE INDEX IF NOT EXISTS idx_feedback_conv ON feedback(conversation_id);
CREATE INDEX IF NOT EXISTS idx_feedback_msg ON feedback(message_id);
CREATE INDEX IF NOT EXISTS idx_feedback_rating ON feedback(rating);
CREATE INDEX IF NOT EXISTS idx_feedback_model ON feedback(model);

-- Corrections: user-provided "better" responses for negative feedback
CREATE TABLE IF NOT EXISTS corrections (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    correction TEXT NOT NULL,     -- the user's preferred response
    created_at INTEGER NOT NULL   -- Unix timestamp
);

CREATE INDEX IF NOT EXISTS idx_corrections_msg ON corrections(message_id);
`

const initMetadata = `
INSERT OR IGNORE INTO metadata (key, value) VALUES ('schema_version', '1');
INSERT OR IGNORE INTO metadata (key, value) VALUES ('created_at', strftime('%s', 'now'));
`

// =============================================================================
// TYPES
// =============================================================================

// Entry represents a feedback record for a single message.
type Entry struct {
	ID             int64  `json:"id"`
	ConversationID string `json:"conversation_id"`
	MessageID      string `json:"message_id"`
	Rating         string `json:"rating"`            // "positive" or "negative"
	Model          string `json:"model,omitempty"`    // which model generated this
	Prompt         string `json:"prompt,omitempty"`   // the user's message
	Response       string `json:"response,omitempty"` // the assistant's response
	Correction     string `json:"correction,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

// Stats holds aggregate feedback statistics.
type Stats struct {
	TotalFeedback    int64 `json:"total_feedback"`
	PositiveCount    int64 `json:"positive_count"`
	NegativeCount    int64 `json:"negative_count"`
	CorrectionCount  int64 `json:"correction_count"`
	UniqueModels     int64 `json:"unique_models"`
	TrainableEntries int64 `json:"trainable_entries"` // positive + corrected negative
}

// =============================================================================
// STORE
// =============================================================================

// Store provides SQLite-backed feedback persistence.
type Store struct {
	db *sql.DB
}

// NewStore creates a new feedback store at the given path.
// If dbPath is empty, defaults to ~/.rigrun/feedback.db.
func NewStore(dbPath string) (*Store, error) {
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot find home dir: %w", err)
		}
		dir := filepath.Join(home, ".rigrun")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("cannot create .rigrun dir: %w", err)
		}
		dbPath = filepath.Join(dir, "feedback.db")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open feedback db: %w", err)
	}

	// Performance pragmas (same pattern as codebase index)
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA cache_size=-65536", // 64MB
		"PRAGMA temp_store=MEMORY",
		"PRAGMA mmap_size=268435456", // 256MB
		"PRAGMA foreign_keys=ON",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("pragma %s: %w", p, err)
		}
	}

	// Single writer
	db.SetMaxOpenConns(1)

	// Create schema
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	if _, err := db.Exec(initMetadata); err != nil {
		db.Close()
		return nil, fmt.Errorf("init metadata: %w", err)
	}

	log.Printf("FEEDBACK_STORE | opened %s", dbPath)
	return &Store{db: db}, nil
}

// Close closes the database connection.
func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// =============================================================================
// FEEDBACK CRUD
// =============================================================================

// SaveFeedback upserts a feedback rating for a message.
func (s *Store) SaveFeedback(ctx context.Context, convID, msgID, rating, model, prompt, response string) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO feedback (conversation_id, message_id, rating, model, prompt, response, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_id) DO UPDATE SET
			rating = excluded.rating,
			model = CASE WHEN excluded.model != '' THEN excluded.model ELSE feedback.model END,
			prompt = CASE WHEN excluded.prompt != '' THEN excluded.prompt ELSE feedback.prompt END,
			response = CASE WHEN excluded.response != '' THEN excluded.response ELSE feedback.response END,
			updated_at = excluded.updated_at
	`, convID, msgID, rating, model, prompt, response, now, now)
	if err != nil {
		return fmt.Errorf("save feedback: %w", err)
	}
	return nil
}

// DeleteFeedback removes feedback for a message (when user clears their rating).
func (s *Store) DeleteFeedback(ctx context.Context, msgID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM feedback WHERE message_id = ?`, msgID)
	if err != nil {
		return fmt.Errorf("delete feedback: %w", err)
	}
	// Also delete any associated correction
	_, err = s.db.ExecContext(ctx, `DELETE FROM corrections WHERE message_id = ?`, msgID)
	if err != nil {
		return fmt.Errorf("delete correction: %w", err)
	}
	return nil
}

// SaveCorrection stores a user's preferred response for a message.
func (s *Store) SaveCorrection(ctx context.Context, convID, msgID, correction string) error {
	now := time.Now().Unix()
	// Delete any existing correction for this message, then insert new one.
	_, err := s.db.ExecContext(ctx, `DELETE FROM corrections WHERE message_id = ?`, msgID)
	if err != nil {
		return fmt.Errorf("clear old correction: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO corrections (conversation_id, message_id, correction, created_at)
		VALUES (?, ?, ?, ?)
	`, convID, msgID, correction, now)
	if err != nil {
		return fmt.Errorf("save correction: %w", err)
	}
	return nil
}

// GetFeedback returns the feedback entry for a message, or nil if none.
func (s *Store) GetFeedback(ctx context.Context, msgID string) (*Entry, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT f.id, f.conversation_id, f.message_id, f.rating, f.model, f.prompt, f.response, f.created_at, f.updated_at,
		       COALESCE(c.correction, '')
		FROM feedback f
		LEFT JOIN corrections c ON c.message_id = f.message_id
		WHERE f.message_id = ?
	`, msgID)

	var e Entry
	err := row.Scan(&e.ID, &e.ConversationID, &e.MessageID, &e.Rating,
		&e.Model, &e.Prompt, &e.Response, &e.CreatedAt, &e.UpdatedAt, &e.Correction)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get feedback: %w", err)
	}
	return &e, nil
}

// ListFeedback returns feedback entries with pagination.
// If rating is non-empty, filters by that rating.
func (s *Store) ListFeedback(ctx context.Context, rating string, limit, offset int) ([]Entry, error) {
	if limit <= 0 {
		limit = 50
	}

	var rows *sql.Rows
	var err error
	if rating != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT f.id, f.conversation_id, f.message_id, f.rating, f.model, f.prompt, f.response, f.created_at, f.updated_at,
			       COALESCE(c.correction, '')
			FROM feedback f
			LEFT JOIN corrections c ON c.message_id = f.message_id
			WHERE f.rating = ?
			ORDER BY f.created_at DESC
			LIMIT ? OFFSET ?
		`, rating, limit, offset)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT f.id, f.conversation_id, f.message_id, f.rating, f.model, f.prompt, f.response, f.created_at, f.updated_at,
			       COALESCE(c.correction, '')
			FROM feedback f
			LEFT JOIN corrections c ON c.message_id = f.message_id
			ORDER BY f.created_at DESC
			LIMIT ? OFFSET ?
		`, limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("list feedback: %w", err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.ConversationID, &e.MessageID, &e.Rating,
			&e.Model, &e.Prompt, &e.Response, &e.CreatedAt, &e.UpdatedAt, &e.Correction); err != nil {
			return nil, fmt.Errorf("scan feedback: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// =============================================================================
// TRAINING DATA EXPORT
// =============================================================================

// ListTrainable returns entries suitable for training data:
// - Positive feedback (good examples)
// - Negative feedback WITH corrections (supervised pairs)
func (s *Store) ListTrainable(ctx context.Context, limit, offset int) ([]Entry, error) {
	if limit <= 0 {
		limit = 500
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT f.id, f.conversation_id, f.message_id, f.rating, f.model, f.prompt, f.response, f.created_at, f.updated_at,
		       COALESCE(c.correction, '')
		FROM feedback f
		LEFT JOIN corrections c ON c.message_id = f.message_id
		WHERE f.prompt != '' AND f.response != ''
		  AND (f.rating = 'positive' OR (f.rating = 'negative' AND c.correction IS NOT NULL))
		ORDER BY f.created_at DESC
		LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list trainable: %w", err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.ConversationID, &e.MessageID, &e.Rating,
			&e.Model, &e.Prompt, &e.Response, &e.CreatedAt, &e.UpdatedAt, &e.Correction); err != nil {
			return nil, fmt.Errorf("scan trainable: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// Stats returns aggregate feedback statistics.
func (s *Store) Stats(ctx context.Context) (*Stats, error) {
	var stats Stats

	row := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM feedback`)
	if err := row.Scan(&stats.TotalFeedback); err != nil {
		return nil, fmt.Errorf("count feedback: %w", err)
	}

	row = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM feedback WHERE rating = 'positive'`)
	if err := row.Scan(&stats.PositiveCount); err != nil {
		return nil, fmt.Errorf("count positive: %w", err)
	}

	row = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM feedback WHERE rating = 'negative'`)
	if err := row.Scan(&stats.NegativeCount); err != nil {
		return nil, fmt.Errorf("count negative: %w", err)
	}

	row = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM corrections`)
	if err := row.Scan(&stats.CorrectionCount); err != nil {
		return nil, fmt.Errorf("count corrections: %w", err)
	}

	row = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT model) FROM feedback WHERE model != ''`)
	if err := row.Scan(&stats.UniqueModels); err != nil {
		return nil, fmt.Errorf("count models: %w", err)
	}

	row = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM feedback f
		LEFT JOIN corrections c ON c.message_id = f.message_id
		WHERE f.prompt != '' AND f.response != ''
		  AND (f.rating = 'positive' OR (f.rating = 'negative' AND c.correction IS NOT NULL))
	`)
	if err := row.Scan(&stats.TrainableEntries); err != nil {
		return nil, fmt.Errorf("count trainable: %w", err)
	}

	return &stats, nil
}
