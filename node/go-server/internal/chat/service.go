// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"time"
)

// ============================================================================
// SERVICE
// ============================================================================

// Service provides the business logic layer for conversations and messages.
// It enforces user-scoping (AC-3) and emits audit log entries (AU-3).
type Service struct {
	store *ChatStore
}

// NewService creates a new chat Service backed by the given store.
func NewService(store *ChatStore) *Service {
	return &Service{store: store}
}

// Store returns the underlying ChatStore for direct access by trusted
// internal components (e.g. share handlers that need to load conversations
// without user-scoping for public share views).
func (s *Service) Store() *ChatStore {
	return s.store
}

// ============================================================================
// REQUEST / RESPONSE TYPES
// ============================================================================

// CreateConversationRequest holds the fields needed to create a conversation.
type CreateConversationRequest struct {
	Title          string `json:"title"`
	Model          string `json:"model"`
	SystemPrompt   string `json:"system_prompt,omitempty"`
	Classification string `json:"classification,omitempty"`
}

// UpdateConversationRequest holds optional update fields (nil means no change).
type UpdateConversationRequest struct {
	Title        *string  `json:"title,omitempty"`
	Model        *string  `json:"model,omitempty"`
	SystemPrompt *string  `json:"system_prompt,omitempty"`
	Pinned       *bool    `json:"pinned,omitempty"`
	Archived     *bool    `json:"archived,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// AddMessageRequest holds the fields needed to add a message.
type AddMessageRequest struct {
	ParentID *string         `json:"parent_id,omitempty"`
	Role     MessageRole     `json:"role"`
	Content  MessageContent  `json:"content"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// ============================================================================
// ID GENERATION
// ============================================================================

func generateConvID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("conv_%x", time.Now().UnixNano())
	}
	return "conv_" + hex.EncodeToString(b)
}

func generateMsgID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("msg_%x", time.Now().UnixNano())
	}
	return "msg_" + hex.EncodeToString(b)
}

// ============================================================================
// CONVERSATION OPERATIONS
// ============================================================================

// CreateConversation creates a new conversation owned by the given user.
func (s *Service) CreateConversation(userID string, req CreateConversationRequest) (*Conversation, error) {
	if err := ValidateCreateConversation(req); err != nil {
		return nil, err
	}

	classification := req.Classification
	if classification == "" {
		classification = "unclassified"
	}

	now := time.Now()
	rootID := generateMsgID()

	conv := &Conversation{
		ID:             generateConvID(),
		UserID:         userID,
		Title:          req.Title,
		Model:          req.Model,
		SystemPrompt:   req.SystemPrompt,
		Classification: classification,
		CreatedAt:      now,
		UpdatedAt:      now,
		RootID:         rootID,
	}

	// Create the root sentinel message (system role, empty content)
	rootMsg := &Message{
		ID:             rootID,
		ConversationID: conv.ID,
		Role:           RoleSystem,
		Content:        MessageContent{Type: "text", Text: req.SystemPrompt},
		CreatedAt:      now,
		Status:         StatusDelivered,
	}

	messages := []*Message{rootMsg}

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=create_conversation user=%s conv=%s", userID, conv.ID)
	return conv, nil
}

// GetConversation retrieves a conversation and its messages, enforcing user scoping.
func (s *Service) GetConversation(userID, convID string) (*Conversation, []*Message, error) {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, nil, err
	}
	if conv.UserID != userID {
		return nil, nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, nil, ErrConversationNotFound
	}
	return conv, messages, nil
}

// UpdateConversation applies partial updates to a conversation.
func (s *Service) UpdateConversation(userID, convID string, req UpdateConversationRequest) (*Conversation, error) {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}

	// Apply updates
	if req.Title != nil {
		if err := ValidateTitle(*req.Title); err != nil {
			return nil, err
		}
		conv.Title = *req.Title
	}
	if req.Model != nil {
		if err := ValidateModel(*req.Model); err != nil {
			return nil, err
		}
		conv.Model = *req.Model
	}
	if req.SystemPrompt != nil {
		conv.SystemPrompt = *req.SystemPrompt
	}
	if req.Pinned != nil {
		conv.Pinned = *req.Pinned
	}
	if req.Archived != nil {
		conv.Archived = *req.Archived
	}
	if req.Tags != nil {
		if err := ValidateTags(req.Tags); err != nil {
			return nil, err
		}
		conv.Tags = req.Tags
	}

	conv.UpdatedAt = time.Now()

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=update_conversation user=%s conv=%s", userID, convID)
	return conv, nil
}

// DeleteConversation soft-deletes a conversation.
func (s *Service) DeleteConversation(userID, convID string) error {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return err
	}
	if conv.UserID != userID {
		return ErrAccessDenied
	}

	now := time.Now()
	conv.DeletedAt = &now
	conv.UpdatedAt = now

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return err
	}

	log.Printf("AUDIT | action=delete_conversation user=%s conv=%s", userID, convID)
	return nil
}

// ListConversations lists conversations for a user with pagination.
func (s *Service) ListConversations(userID string, cursor PageCursor, includeArchived bool) (*PagedResult[ConversationMeta], error) {
	return s.store.ListConversations(userID, cursor, includeArchived)
}

// SearchConversations searches conversations for a user by query string.
func (s *Service) SearchConversations(userID, query string, cursor PageCursor) (*PagedResult[ConversationMeta], error) {
	return s.store.Search(userID, query, cursor)
}

// ============================================================================
// FULL CONVERSATION UPDATE (for branch navigation)
// ============================================================================

// UpdateConversationFull saves the full conversation and messages state.
// Used by branch navigation which modifies ActiveChildID pointers directly.
func (s *Service) UpdateConversationFull(userID string, conv *Conversation, messages []*Message) (*Conversation, error) {
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}

	conv.UpdatedAt = time.Now()

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=update_conversation_full user=%s conv=%s", userID, conv.ID)
	return conv, nil
}

// SaveForkedConversation persists a newly forked conversation and its messages.
func (s *Service) SaveForkedConversation(conv *Conversation, messages []*Message) error {
	if err := s.store.SaveConversation(conv, messages); err != nil {
		return err
	}

	log.Printf("AUDIT | action=save_forked_conversation conv=%s", conv.ID)
	return nil
}

// ============================================================================
// MESSAGE OPERATIONS
// ============================================================================

// AddMessage adds a new message to a conversation.
func (s *Service) AddMessage(userID, convID string, req AddMessageRequest) (*Message, error) {
	if err := ValidateAddMessage(req); err != nil {
		return nil, err
	}

	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}

	// Validate parent exists if specified; fall back to root if not found
	// (handles race conditions where parent hasn't been persisted yet).
	if req.ParentID != nil {
		found := false
		for _, m := range messages {
			if m.ID == *req.ParentID {
				found = true
				break
			}
		}
		if !found {
			log.Printf("WARN | parent_id=%s not found in conv=%s, defaulting to root", *req.ParentID, convID)
			req.ParentID = nil
		}
	}

	now := time.Now()
	msg := &Message{
		ID:             generateMsgID(),
		ConversationID: convID,
		ParentID:       req.ParentID,
		Role:           req.Role,
		Content:        req.Content,
		Metadata:       req.Metadata,
		CreatedAt:      now,
		Status:         StatusDelivered,
	}

	// If no parent specified, default to root
	if msg.ParentID == nil {
		rootID := conv.RootID
		msg.ParentID = &rootID
	}

	// Update parent's active child
	for _, m := range messages {
		if m.ID == *msg.ParentID {
			m.ActiveChildID = &msg.ID
			break
		}
	}

	messages = append(messages, msg)

	// Update conversation metadata
	conv.MessageCount = len(messages)
	conv.UpdatedAt = now

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=add_message user=%s conv=%s msg=%s role=%s", userID, convID, msg.ID, msg.Role)
	return msg, nil
}

// GetMessage retrieves a single message from a conversation.
func (s *Service) GetMessage(userID, convID, msgID string) (*Message, error) {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}

	for _, m := range messages {
		if m.ID == msgID {
			return m, nil
		}
	}
	return nil, ErrMessageNotFound
}

// EditMessage edits a message by creating a new sibling branch.
// The original message is preserved; a new message is created with the same parent.
func (s *Service) EditMessage(userID, convID, msgID string, content MessageContent) (*Message, error) {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}

	// Find the original message
	var original *Message
	for _, m := range messages {
		if m.ID == msgID {
			original = m
			break
		}
	}
	if original == nil {
		return nil, ErrMessageNotFound
	}

	if content.Type == "text" {
		if err := ValidateContentText(content.Text); err != nil {
			return nil, err
		}
	}

	now := time.Now()

	// Mark original as edited
	original.EditedAt = &now

	// Create a new sibling with the same parent
	edited := &Message{
		ID:             generateMsgID(),
		ConversationID: convID,
		ParentID:       original.ParentID,
		Role:           original.Role,
		Content:        content,
		CreatedAt:      now,
		Status:         StatusDelivered,
	}

	// Update parent's active child to the new message
	if original.ParentID != nil {
		for _, m := range messages {
			if m.ID == *original.ParentID {
				m.ActiveChildID = &edited.ID
				break
			}
		}
	}

	messages = append(messages, edited)

	conv.MessageCount = len(messages)
	conv.UpdatedAt = now

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=edit_message user=%s conv=%s original_msg=%s new_msg=%s", userID, convID, msgID, edited.ID)
	return edited, nil
}

// DeleteMessage removes a message from the conversation.
// In a tree structure, we mark it as deleted rather than removing it,
// to preserve child references. For simplicity, we remove it from the list.
func (s *Service) DeleteMessage(userID, convID, msgID string) error {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return err
	}
	if conv.UserID != userID {
		return ErrAccessDenied
	}

	found := false
	newMessages := make([]*Message, 0, len(messages))
	for _, m := range messages {
		if m.ID == msgID {
			found = true
			continue
		}
		newMessages = append(newMessages, m)
	}
	if !found {
		return ErrMessageNotFound
	}

	conv.MessageCount = len(newMessages)
	conv.UpdatedAt = time.Now()

	if err := s.store.SaveConversation(conv, newMessages); err != nil {
		return err
	}

	log.Printf("AUDIT | action=delete_message user=%s conv=%s msg=%s", userID, convID, msgID)
	return nil
}

// RegenerateMessage creates a placeholder for regeneration with a new sibling.
// The caller is expected to fill in the actual response content later.
func (s *Service) RegenerateMessage(userID, convID, msgID string) (*Message, error) {
	conv, messages, err := s.store.LoadConversation(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}

	// Find the original message
	var original *Message
	for _, m := range messages {
		if m.ID == msgID {
			original = m
			break
		}
	}
	if original == nil {
		return nil, ErrMessageNotFound
	}

	now := time.Now()

	// Create a new sibling with pending status
	regen := &Message{
		ID:             generateMsgID(),
		ConversationID: convID,
		ParentID:       original.ParentID,
		Role:           RoleAssistant,
		Content:        MessageContent{Type: "text", Text: ""},
		CreatedAt:      now,
		Status:         StatusPending,
	}

	// Update parent's active child
	if original.ParentID != nil {
		for _, m := range messages {
			if m.ID == *original.ParentID {
				m.ActiveChildID = &regen.ID
				break
			}
		}
	}

	messages = append(messages, regen)

	conv.MessageCount = len(messages)
	conv.UpdatedAt = now

	if err := s.store.SaveConversation(conv, messages); err != nil {
		return nil, err
	}

	log.Printf("AUDIT | action=regenerate_message user=%s conv=%s original_msg=%s new_msg=%s", userID, convID, msgID, regen.ID)
	return regen, nil
}

// ============================================================================
// ARTIFACT OPERATIONS
// ============================================================================

// GetConversationArtifacts retrieves all artifacts for a conversation.
func (s *Service) GetConversationArtifacts(userID, convID string) ([]*Artifact, error) {
	conv, _, artifacts, err := s.store.LoadConversationWithArtifacts(convID)
	if err != nil {
		return nil, err
	}
	if conv.UserID != userID {
		return nil, ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return nil, ErrConversationNotFound
	}
	if artifacts == nil {
		artifacts = []*Artifact{}
	}
	return artifacts, nil
}

// GetArtifact retrieves a single artifact from a conversation.
func (s *Service) GetArtifact(userID, convID, artifactID string) (*Artifact, error) {
	artifacts, err := s.GetConversationArtifacts(userID, convID)
	if err != nil {
		return nil, err
	}
	for _, a := range artifacts {
		if a.ID == artifactID {
			return a, nil
		}
	}
	return nil, ErrArtifactNotFound
}

// SaveArtifact persists a new or updated artifact to the conversation.
func (s *Service) SaveArtifact(userID, convID string, artifact *Artifact) error {
	conv, messages, artifacts, err := s.store.LoadConversationWithArtifacts(convID)
	if err != nil {
		return err
	}
	if conv.UserID != userID {
		return ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return ErrConversationNotFound
	}

	// Update existing or append new.
	found := false
	for i, a := range artifacts {
		if a.ID == artifact.ID {
			artifacts[i] = artifact
			found = true
			break
		}
	}
	if !found {
		artifacts = append(artifacts, artifact)
	}

	conv.UpdatedAt = time.Now()

	if err := s.store.SaveConversationWithArtifacts(conv, messages, artifacts); err != nil {
		return err
	}

	log.Printf("AUDIT | action=save_artifact user=%s conv=%s artifact=%s", userID, convID, artifact.ID)
	return nil
}

// DeleteArtifact removes an artifact from a conversation.
func (s *Service) DeleteArtifact(userID, convID, artifactID string) error {
	conv, messages, artifacts, err := s.store.LoadConversationWithArtifacts(convID)
	if err != nil {
		return err
	}
	if conv.UserID != userID {
		return ErrAccessDenied
	}
	if conv.DeletedAt != nil {
		return ErrConversationNotFound
	}

	found := false
	newArtifacts := make([]*Artifact, 0, len(artifacts))
	for _, a := range artifacts {
		if a.ID == artifactID {
			found = true
			continue
		}
		newArtifacts = append(newArtifacts, a)
	}
	if !found {
		return ErrArtifactNotFound
	}

	conv.UpdatedAt = time.Now()

	if err := s.store.SaveConversationWithArtifacts(conv, messages, newArtifacts); err != nil {
		return err
	}

	log.Printf("AUDIT | action=delete_artifact user=%s conv=%s artifact=%s", userID, convID, artifactID)
	return nil
}
