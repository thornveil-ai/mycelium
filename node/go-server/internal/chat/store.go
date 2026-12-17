// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// ERRORS
// ============================================================================

var (
	// ErrConversationNotFound is returned when a conversation does not exist.
	ErrConversationNotFound = errors.New("conversation not found")

	// ErrMessageNotFound is returned when a message does not exist.
	ErrMessageNotFound = errors.New("message not found")

	// ErrArtifactNotFound is returned when an artifact does not exist.
	ErrArtifactNotFound = errors.New("artifact not found")

	// ErrAccessDenied is returned when a user tries to access another user's conversation.
	ErrAccessDenied = errors.New("access denied")
)

// ============================================================================
// STORED FILE FORMAT
// ============================================================================

// storedConversation is the on-disk JSON format for a conversation and its messages.
type storedConversation struct {
	Conversation *Conversation `json:"conversation"`
	Messages     []*Message    `json:"messages"`
	Artifacts    []*Artifact   `json:"artifacts,omitempty"`
}

// ============================================================================
// CHAT STORE
// ============================================================================

// ChatStore manages conversation and message persistence.
// Conversations are stored as individual JSON files in ~/.rigrun/chat/{conv_id}.json.
// Each file contains the Conversation metadata and all Messages in a tree.
type ChatStore struct {
	baseDir string
	mu      sync.RWMutex
}

// NewChatStore creates a ChatStore with the default directory (~/.rigrun/chat/).
func NewChatStore() (*ChatStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "chat")
	return NewChatStoreWithDir(baseDir)
}

// NewChatStoreWithDir creates a ChatStore with a custom directory.
func NewChatStoreWithDir(baseDir string) (*ChatStore, error) {
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		return nil, err
	}
	return &ChatStore{baseDir: baseDir}, nil
}

// ============================================================================
// SAVE
// ============================================================================

// SaveConversation persists a conversation and its messages to disk.
// Existing artifacts are preserved from the on-disk file.
func (s *ChatStore) SaveConversation(conv *Conversation, messages []*Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Preserve existing artifacts from disk.
	var existing []*Artifact
	if data, err := os.ReadFile(s.filePath(conv.ID)); err == nil {
		var prev storedConversation
		if err := json.Unmarshal(data, &prev); err == nil {
			existing = prev.Artifacts
		}
	}

	return s.saveConversationLocked(conv, messages, existing)
}

// SaveConversationWithArtifacts persists a conversation, its messages, and artifacts to disk.
func (s *ChatStore) SaveConversationWithArtifacts(conv *Conversation, messages []*Message, artifacts []*Artifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveConversationLocked(conv, messages, artifacts)
}

// saveConversationLocked writes the conversation file. Caller must hold s.mu.
func (s *ChatStore) saveConversationLocked(conv *Conversation, messages []*Message, artifacts []*Artifact) error {
	stored := &storedConversation{
		Conversation: conv,
		Messages:     messages,
		Artifacts:    artifacts,
	}

	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}

	filePath := s.filePath(conv.ID)

	// Write to temp file and rename for atomicity.
	tmpPath := filePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, filePath)
}

// ============================================================================
// LOAD
// ============================================================================

// LoadConversation loads a conversation and its messages from disk.
func (s *ChatStore) LoadConversation(id string) (*Conversation, []*Message, error) {
	conv, messages, _, err := s.LoadConversationWithArtifacts(id)
	return conv, messages, err
}

// LoadConversationWithArtifacts loads a conversation, its messages, and artifacts from disk.
func (s *ChatStore) LoadConversationWithArtifacts(id string) (*Conversation, []*Message, []*Artifact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.filePath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil, ErrConversationNotFound
		}
		return nil, nil, nil, err
	}

	var stored storedConversation
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, nil, nil, err
	}

	// Rebuild the Children slice for each message from parent references.
	s.rebuildChildren(stored.Messages)

	return stored.Conversation, stored.Messages, stored.Artifacts, nil
}

// rebuildChildren populates the Children slice on each message by scanning ParentIDs.
func (s *ChatStore) rebuildChildren(messages []*Message) {
	index := make(map[string]*Message, len(messages))
	for _, msg := range messages {
		msg.Children = nil // reset
		index[msg.ID] = msg
	}
	for _, msg := range messages {
		if msg.ParentID != nil {
			if parent, ok := index[*msg.ParentID]; ok {
				parent.Children = append(parent.Children, msg.ID)
			}
		}
	}
}

// ============================================================================
// DELETE
// ============================================================================

// DeleteConversation performs a soft delete by setting the DeletedAt timestamp.
func (s *ChatStore) DeleteConversation(id string) error {
	conv, messages, err := s.LoadConversation(id)
	if err != nil {
		return err
	}

	now := time.Now()
	conv.DeletedAt = &now
	conv.UpdatedAt = now

	return s.SaveConversation(conv, messages)
}

// PermanentDelete removes the conversation file from disk.
func (s *ChatStore) PermanentDelete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrConversationNotFound
		}
		return err
	}
	return nil
}

// ============================================================================
// LIST
// ============================================================================

// ListConversations returns conversations for a user with cursor-based pagination.
// If includeArchived is false, archived conversations are filtered out.
// Soft-deleted conversations are always filtered out.
func (s *ChatStore) ListConversations(userID string, cursor PageCursor, includeArchived bool) (*PagedResult[ConversationMeta], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return &PagedResult[ConversationMeta]{Items: []ConversationMeta{}}, nil
		}
		return nil, err
	}

	var metas []ConversationMeta

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		data, err := os.ReadFile(filepath.Join(s.baseDir, entry.Name()))
		if err != nil {
			continue
		}

		var stored storedConversation
		if err := json.Unmarshal(data, &stored); err != nil {
			continue
		}

		conv := stored.Conversation
		if conv == nil {
			continue
		}

		// Filter by user
		if conv.UserID != userID {
			continue
		}

		// Filter out soft-deleted
		if conv.DeletedAt != nil {
			continue
		}

		// Filter archived unless requested
		if !includeArchived && conv.Archived {
			continue
		}

		// Build preview from first user text message
		preview := ""
		for _, msg := range stored.Messages {
			if msg.Role == RoleUser && msg.Content.Type == "text" && msg.Content.Text != "" {
				preview = msg.Content.Text
				runes := []rune(preview)
				if len(runes) > 80 {
					preview = string(runes[:77]) + "..."
				}
				break
			}
		}

		metas = append(metas, ConversationMeta{
			ID:           id,
			Title:        conv.Title,
			Model:        conv.Model,
			Preview:      preview,
			Pinned:       conv.Pinned,
			Archived:     conv.Archived,
			ProjectID:    conv.ProjectID,
			MessageCount: conv.MessageCount,
			TotalTokens:  conv.TotalTokens,
			TotalCost:    conv.TotalCost,
			CreatedAt:    conv.CreatedAt,
			UpdatedAt:    conv.UpdatedAt,
		})
	}

	// Sort by pinned first, then by updated_at descending
	sort.Slice(metas, func(i, j int) bool {
		if metas[i].Pinned != metas[j].Pinned {
			return metas[i].Pinned
		}
		return metas[i].UpdatedAt.After(metas[j].UpdatedAt)
	})

	// Apply cursor-based pagination
	return s.paginateMetas(metas, cursor), nil
}

// ============================================================================
// SEARCH
// ============================================================================

// Search finds conversations matching a query string in title or message text.
func (s *ChatStore) Search(userID, query string, cursor PageCursor) (*PagedResult[ConversationMeta], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query = strings.ToLower(query)

	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return &PagedResult[ConversationMeta]{Items: []ConversationMeta{}}, nil
		}
		return nil, err
	}

	var metas []ConversationMeta

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(s.baseDir, entry.Name()))
		if err != nil {
			continue
		}

		var stored storedConversation
		if err := json.Unmarshal(data, &stored); err != nil {
			continue
		}

		conv := stored.Conversation
		if conv == nil || conv.UserID != userID || conv.DeletedAt != nil {
			continue
		}

		// Search in title
		matched := strings.Contains(strings.ToLower(conv.Title), query)

		// Search in message content
		if !matched {
			for _, msg := range stored.Messages {
				if msg.Content.Type == "text" && strings.Contains(strings.ToLower(msg.Content.Text), query) {
					matched = true
					break
				}
			}
		}

		if !matched {
			continue
		}

		preview := ""
		for _, msg := range stored.Messages {
			if msg.Role == RoleUser && msg.Content.Type == "text" && msg.Content.Text != "" {
				preview = msg.Content.Text
				runes := []rune(preview)
				if len(runes) > 80 {
					preview = string(runes[:77]) + "..."
				}
				break
			}
		}

		metas = append(metas, ConversationMeta{
			ID:           conv.ID,
			Title:        conv.Title,
			Model:        conv.Model,
			Preview:      preview,
			Pinned:       conv.Pinned,
			Archived:     conv.Archived,
			ProjectID:    conv.ProjectID,
			MessageCount: conv.MessageCount,
			TotalTokens:  conv.TotalTokens,
			TotalCost:    conv.TotalCost,
			CreatedAt:    conv.CreatedAt,
			UpdatedAt:    conv.UpdatedAt,
		})
	}

	sort.Slice(metas, func(i, j int) bool {
		return metas[i].UpdatedAt.After(metas[j].UpdatedAt)
	})

	return s.paginateMetas(metas, cursor), nil
}

// ============================================================================
// HELPERS
// ============================================================================

func (s *ChatStore) filePath(id string) string {
	return filepath.Join(s.baseDir, id+".json")
}

// paginateMetas applies cursor-based pagination to a slice of ConversationMeta.
func (s *ChatStore) paginateMetas(metas []ConversationMeta, cursor PageCursor) *PagedResult[ConversationMeta] {
	total := len(metas)

	if cursor.Limit <= 0 {
		cursor.Limit = 20
	}
	if cursor.Limit > 100 {
		cursor.Limit = 100
	}

	// Find start index based on "after" cursor (which is a conversation ID)
	startIdx := 0
	if cursor.After != "" {
		for i, m := range metas {
			if m.ID == cursor.After {
				startIdx = i + 1
				break
			}
		}
	}

	// Slice the results
	endIdx := startIdx + cursor.Limit
	if endIdx > total {
		endIdx = total
	}

	if startIdx >= total {
		return &PagedResult[ConversationMeta]{
			Items: []ConversationMeta{},
			Total: total,
		}
	}

	page := metas[startIdx:endIdx]

	result := &PagedResult[ConversationMeta]{
		Items: page,
		Total: total,
	}

	// Set cursors
	if endIdx < total {
		result.NextCursor = page[len(page)-1].ID
	}
	if startIdx > 0 {
		result.PrevCursor = metas[startIdx-1].ID
	}

	return result
}
