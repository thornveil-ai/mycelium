// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"errors"
	"strings"
	"testing"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

func setupTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	store, err := NewChatStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	return NewService(store)
}

func createTestConversation(t *testing.T, svc *Service, userID string) *Conversation {
	t.Helper()
	conv, err := svc.CreateConversation(userID, CreateConversationRequest{
		Title:          "Test Conversation",
		Model:          "sonnet",
		Classification: "unclassified",
	})
	if err != nil {
		t.Fatalf("failed to create conversation: %v", err)
	}
	return conv
}

// ============================================================================
// CONVERSATION TESTS
// ============================================================================

func TestCreateConversation(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	conv, err := svc.CreateConversation("user1", CreateConversationRequest{
		Title:          "My Chat",
		Model:          "sonnet",
		SystemPrompt:   "You are helpful.",
		Classification: "unclassified",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if conv.ID == "" {
		t.Error("expected non-empty ID")
	}
	if !strings.HasPrefix(conv.ID, "conv_") {
		t.Errorf("expected conv_ prefix, got %s", conv.ID)
	}
	if conv.UserID != "user1" {
		t.Errorf("expected user1, got %s", conv.UserID)
	}
	if conv.Title != "My Chat" {
		t.Errorf("expected 'My Chat', got %s", conv.Title)
	}
	if conv.Model != "sonnet" {
		t.Errorf("expected sonnet, got %s", conv.Model)
	}
	if conv.SystemPrompt != "You are helpful." {
		t.Errorf("expected system prompt, got %s", conv.SystemPrompt)
	}
	if conv.Classification != "unclassified" {
		t.Errorf("expected unclassified, got %s", conv.Classification)
	}
	if conv.RootID == "" {
		t.Error("expected non-empty root ID")
	}
}

func TestGetConversation_NotFound(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	_, _, err := svc.GetConversation("user1", "conv_nonexistent")
	if !errors.Is(err, ErrConversationNotFound) {
		t.Errorf("expected ErrConversationNotFound, got %v", err)
	}
}

func TestGetConversation_WrongUser(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	conv := createTestConversation(t, svc, "user1")

	_, _, err := svc.GetConversation("user2", conv.ID)
	if !errors.Is(err, ErrAccessDenied) {
		t.Errorf("expected ErrAccessDenied, got %v", err)
	}
}

func TestUpdateConversation(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	newTitle := "Updated Title"
	updated, err := svc.UpdateConversation("user1", conv.ID, UpdateConversationRequest{
		Title: &newTitle,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if updated.Title != "Updated Title" {
		t.Errorf("expected 'Updated Title', got %s", updated.Title)
	}
	if !updated.UpdatedAt.After(conv.UpdatedAt) {
		t.Error("expected UpdatedAt to advance")
	}
}

func TestDeleteConversation(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	err := svc.DeleteConversation("user1", conv.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should not appear in list
	result, err := svc.ListConversations("user1", PageCursor{Limit: 10}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, item := range result.Items {
		if item.ID == conv.ID {
			t.Error("deleted conversation should not appear in list")
		}
	}

	// Should return not found on get
	_, _, err = svc.GetConversation("user1", conv.ID)
	if !errors.Is(err, ErrConversationNotFound) {
		t.Errorf("expected ErrConversationNotFound after delete, got %v", err)
	}
}

func TestListConversations(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	// Create 5 conversations
	for i := 0; i < 5; i++ {
		_, err := svc.CreateConversation("user1", CreateConversationRequest{
			Title:          "Conv " + string(rune('A'+i)),
			Model:          "sonnet",
			Classification: "unclassified",
		})
		if err != nil {
			t.Fatalf("failed to create conversation %d: %v", i, err)
		}
	}

	// List all
	result, err := svc.ListConversations("user1", PageCursor{Limit: 10}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Total != 5 {
		t.Errorf("expected 5 total, got %d", result.Total)
	}
	if len(result.Items) != 5 {
		t.Errorf("expected 5 items, got %d", len(result.Items))
	}

	// List with pagination (limit 2)
	page1, err := svc.ListConversations("user1", PageCursor{Limit: 2}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(page1.Items) != 2 {
		t.Errorf("expected 2 items on page 1, got %d", len(page1.Items))
	}
	if page1.NextCursor == "" {
		t.Error("expected next cursor on page 1")
	}

	// Get page 2
	page2, err := svc.ListConversations("user1", PageCursor{Limit: 2, After: page1.NextCursor}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(page2.Items) != 2 {
		t.Errorf("expected 2 items on page 2, got %d", len(page2.Items))
	}
}

func TestSearchConversations(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	_, err := svc.CreateConversation("user1", CreateConversationRequest{
		Title:          "Golang Tutorial",
		Model:          "sonnet",
		Classification: "unclassified",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	_, err = svc.CreateConversation("user1", CreateConversationRequest{
		Title:          "Python Basics",
		Model:          "sonnet",
		Classification: "unclassified",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	result, err := svc.SearchConversations("user1", "golang", PageCursor{Limit: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Total != 1 {
		t.Errorf("expected 1 result, got %d", result.Total)
	}
	if result.Total > 0 && result.Items[0].Title != "Golang Tutorial" {
		t.Errorf("expected 'Golang Tutorial', got %s", result.Items[0].Title)
	}
}

// ============================================================================
// MESSAGE TESTS
// ============================================================================

func TestAddMessage(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	msg, err := svc.AddMessage("user1", conv.ID, AddMessageRequest{
		Role: RoleUser,
		Content: MessageContent{
			Type: "text",
			Text: "Hello, world!",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if msg.ID == "" {
		t.Error("expected non-empty message ID")
	}
	if !strings.HasPrefix(msg.ID, "msg_") {
		t.Errorf("expected msg_ prefix, got %s", msg.ID)
	}
	if msg.Role != RoleUser {
		t.Errorf("expected user role, got %s", msg.Role)
	}
	if msg.Content.Text != "Hello, world!" {
		t.Errorf("expected 'Hello, world!', got %s", msg.Content.Text)
	}
	if msg.ConversationID != conv.ID {
		t.Errorf("expected conversation ID %s, got %s", conv.ID, msg.ConversationID)
	}
}

func TestEditMessage_CreatesBranch(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	// Add original message
	original, err := svc.AddMessage("user1", conv.ID, AddMessageRequest{
		Role:    RoleUser,
		Content: MessageContent{Type: "text", Text: "Original text"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Edit it (creates a sibling branch)
	edited, err := svc.EditMessage("user1", conv.ID, original.ID, MessageContent{
		Type: "text",
		Text: "Edited text",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if edited.ID == original.ID {
		t.Error("edited message should have a new ID (sibling)")
	}
	if edited.Content.Text != "Edited text" {
		t.Errorf("expected 'Edited text', got %s", edited.Content.Text)
	}

	// Both messages should share the same parent
	if original.ParentID == nil || edited.ParentID == nil {
		t.Fatal("both messages should have a parent ID")
	}
	if *original.ParentID != *edited.ParentID {
		t.Error("edited message should share the same parent as original")
	}

	// The parent should now have two children
	_, messages, err := svc.GetConversation("user1", conv.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	parentID := *original.ParentID
	var parent *Message
	for _, m := range messages {
		if m.ID == parentID {
			parent = m
			break
		}
	}
	if parent == nil {
		t.Fatal("parent message not found")
	}
	if len(parent.Children) != 2 {
		t.Errorf("expected parent to have 2 children, got %d", len(parent.Children))
	}
}

func TestDeleteMessage(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	msg, err := svc.AddMessage("user1", conv.ID, AddMessageRequest{
		Role:    RoleUser,
		Content: MessageContent{Type: "text", Text: "To be deleted"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = svc.DeleteMessage("user1", conv.ID, msg.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should not be found
	_, err = svc.GetMessage("user1", conv.ID, msg.ID)
	if !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("expected ErrMessageNotFound, got %v", err)
	}
}

// ============================================================================
// COST TESTS
// ============================================================================

func TestCostCalculation(t *testing.T) {	t.Parallel()

	tests := []struct {
		model        string
		inputTokens  int
		outputTokens int
		wantPositive bool
	}{
		{"sonnet", 1000, 500, true},
		{"opus", 1000, 500, true},
		{"haiku", 1000, 500, true},
		{"local", 1000, 500, false},  // free tier
		{"cache", 1000, 500, false},  // free tier
		{"ollama", 1000, 500, false}, // free tier
		{"unknown-model", 1000, 500, false},
	}

	for _, tt := range tests {
		cost := CalculateCost(tt.model, tt.inputTokens, tt.outputTokens)
		if tt.wantPositive && cost <= 0 {
			t.Errorf("CalculateCost(%s, %d, %d) = %f, expected positive", tt.model, tt.inputTokens, tt.outputTokens, cost)
		}
		if !tt.wantPositive && cost != 0 {
			t.Errorf("CalculateCost(%s, %d, %d) = %f, expected 0", tt.model, tt.inputTokens, tt.outputTokens, cost)
		}
	}

	// Verify specific known cost: sonnet = 300 input + 1500 output per million
	cost := CalculateCost("sonnet", 1_000_000, 1_000_000)
	// Expected: 300 + 1500 = 1800 cents
	if cost != 1800.0 {
		t.Errorf("expected 1800 cents for 1M input + 1M output on sonnet, got %f", cost)
	}
}

// ============================================================================
// VALIDATION TESTS
// ============================================================================

func TestValidation_TitleTooLong(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	longTitle := strings.Repeat("a", 201)
	_, err := svc.CreateConversation("user1", CreateConversationRequest{
		Title:          longTitle,
		Model:          "sonnet",
		Classification: "unclassified",
	})

	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if ve.Field != "title" {
		t.Errorf("expected field 'title', got '%s'", ve.Field)
	}
}

func TestValidation_InvalidRole(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)
	conv := createTestConversation(t, svc, "user1")

	_, err := svc.AddMessage("user1", conv.ID, AddMessageRequest{
		Role:    MessageRole("invalid"),
		Content: MessageContent{Type: "text", Text: "test"},
	})

	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if ve.Field != "role" {
		t.Errorf("expected field 'role', got '%s'", ve.Field)
	}
}

func TestValidation_InvalidClassification(t *testing.T) {	t.Parallel()

	svc := setupTestService(t)

	_, err := svc.CreateConversation("user1", CreateConversationRequest{
		Title:          "Test",
		Model:          "sonnet",
		Classification: "super_secret",
	})

	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if ve.Field != "classification" {
		t.Errorf("expected field 'classification', got '%s'", ve.Field)
	}
}
