// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// ============================================================================
// HELPERS
// ============================================================================

// makeTestConversation creates a test conversation with a branching message tree.
//
// Tree structure:
//
//	root (system)
//	  ├── msg1 (user: "Hello")
//	  │     ├── msg2 (assistant: "Hi there!" - active child)
//	  │     │     └── msg4 (user: "How are you?")
//	  │     └── msg3 (assistant: "Hey!" - branch sibling)
func makeTestConversation() (*Conversation, []*Message) {
	now := time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)
	rootID := "msg_root"
	msg1ID := "msg_001"
	msg2ID := "msg_002"
	msg3ID := "msg_003"
	msg4ID := "msg_004"

	conv := &Conversation{
		ID:             "conv_test_001",
		UserID:         "user_alice",
		Title:          "Test Conversation",
		Model:          "gpt-4",
		Classification: "unclassified",
		CreatedAt:      now,
		UpdatedAt:      now.Add(5 * time.Minute),
		RootID:         rootID,
		MessageCount:   5,
		TotalTokens:    500,
		TotalCost:      1.25,
	}

	messages := []*Message{
		{
			ID:             rootID,
			ConversationID: conv.ID,
			Role:           RoleSystem,
			Content:        MessageContent{Type: "text", Text: "You are a helpful assistant."},
			CreatedAt:      now,
			Status:         StatusDelivered,
			ActiveChildID:  &msg1ID,
		},
		{
			ID:             msg1ID,
			ConversationID: conv.ID,
			ParentID:       &rootID,
			Role:           RoleUser,
			Content:        MessageContent{Type: "text", Text: "Hello"},
			CreatedAt:      now.Add(1 * time.Minute),
			Status:         StatusDelivered,
			ActiveChildID:  &msg2ID,
			Children:       []string{msg2ID, msg3ID},
		},
		{
			ID:             msg2ID,
			ConversationID: conv.ID,
			ParentID:       &msg1ID,
			Role:           RoleAssistant,
			Content:        MessageContent{Type: "text", Text: "Hi there!"},
			CreatedAt:      now.Add(2 * time.Minute),
			Status:         StatusDelivered,
			ActiveChildID:  &msg4ID,
			Children:       []string{msg4ID},
		},
		{
			ID:             msg3ID,
			ConversationID: conv.ID,
			ParentID:       &msg1ID,
			Role:           RoleAssistant,
			Content:        MessageContent{Type: "text", Text: "Hey!"},
			CreatedAt:      now.Add(2 * time.Minute),
			Status:         StatusDelivered,
		},
		{
			ID:             msg4ID,
			ConversationID: conv.ID,
			ParentID:       &msg2ID,
			Role:           RoleUser,
			Content:        MessageContent{Type: "text", Text: "How are you?"},
			CreatedAt:      now.Add(3 * time.Minute),
			Status:         StatusDelivered,
		},
	}

	return conv, messages
}

// ============================================================================
// EXPORT JSON TESTS
// ============================================================================

func TestExportJSON_ValidSchema(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	data, err := ExportJSON(conv, messages)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}

	var envelope ExportEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("failed to unmarshal export: %v", err)
	}

	// Check top-level fields
	if envelope.Version != ExportSchemaVersion {
		t.Errorf("version = %q, want %q", envelope.Version, ExportSchemaVersion)
	}
	if envelope.ExportedAt.IsZero() {
		t.Error("exported_at should not be zero")
	}

	// Check conversation fields
	ec := envelope.Conversation
	if ec.ID != conv.ID {
		t.Errorf("conversation.id = %q, want %q", ec.ID, conv.ID)
	}
	if ec.Title != conv.Title {
		t.Errorf("conversation.title = %q, want %q", ec.Title, conv.Title)
	}
	if ec.Model != conv.Model {
		t.Errorf("conversation.model = %q, want %q", ec.Model, conv.Model)
	}
	if ec.Classification != conv.Classification {
		t.Errorf("conversation.classification = %q, want %q", ec.Classification, conv.Classification)
	}

	// Check metadata
	if ec.Metadata.MessageCount != 5 {
		t.Errorf("metadata.message_count = %d, want 5", ec.Metadata.MessageCount)
	}
	if ec.Metadata.TotalTokens != 500 {
		t.Errorf("metadata.total_tokens = %d, want 500", ec.Metadata.TotalTokens)
	}
	if ec.Metadata.TotalCost != 1.25 {
		t.Errorf("metadata.total_cost = %f, want 1.25", ec.Metadata.TotalCost)
	}
}

func TestExportJSON_IncludesBranches(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	data, err := ExportJSON(conv, messages)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}

	// Verify all message IDs appear in the output
	jsonStr := string(data)
	for _, msg := range messages {
		if !strings.Contains(jsonStr, msg.ID) {
			t.Errorf("exported JSON does not contain message %s", msg.ID)
		}
	}

	// Verify the branch (msg3 sibling) is present
	if !strings.Contains(jsonStr, "Hey!") {
		t.Error("exported JSON does not contain branch sibling content 'Hey!'")
	}

	// Verify branch_count in metadata
	var envelope ExportEnvelope
	json.Unmarshal(data, &envelope)
	if envelope.Conversation.Metadata.BranchCount != 1 {
		t.Errorf("branch_count = %d, want 1 (msg1 has 2 children)", envelope.Conversation.Metadata.BranchCount)
	}
}

func TestExportJSON_RoundTrip(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	data, err := ExportJSON(conv, messages)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}

	imported, importedMsgs, err := ImportJSON(data)
	if err != nil {
		t.Fatalf("ImportJSON failed: %v", err)
	}

	// Compare conversation fields
	if imported.ID != conv.ID {
		t.Errorf("imported ID = %q, want %q", imported.ID, conv.ID)
	}
	if imported.Title != conv.Title {
		t.Errorf("imported Title = %q, want %q", imported.Title, conv.Title)
	}
	if imported.Model != conv.Model {
		t.Errorf("imported Model = %q, want %q", imported.Model, conv.Model)
	}
	if imported.Classification != conv.Classification {
		t.Errorf("imported Classification = %q, want %q", imported.Classification, conv.Classification)
	}
	if imported.TotalTokens != conv.TotalTokens {
		t.Errorf("imported TotalTokens = %d, want %d", imported.TotalTokens, conv.TotalTokens)
	}

	// Compare message count
	if len(importedMsgs) != len(messages) {
		t.Fatalf("imported %d messages, want %d", len(importedMsgs), len(messages))
	}

	// Build index of imported messages
	importedIndex := make(map[string]*Message, len(importedMsgs))
	for _, msg := range importedMsgs {
		importedIndex[msg.ID] = msg
	}

	// Check each original message has a matching import
	for _, orig := range messages {
		imp, ok := importedIndex[orig.ID]
		if !ok {
			t.Errorf("message %s missing from import", orig.ID)
			continue
		}
		if imp.Role != orig.Role {
			t.Errorf("message %s role = %q, want %q", orig.ID, imp.Role, orig.Role)
		}
		if imp.Content.Text != orig.Content.Text {
			t.Errorf("message %s content = %q, want %q", orig.ID, imp.Content.Text, orig.Content.Text)
		}
	}
}

// ============================================================================
// EXPORT MARKDOWN TESTS
// ============================================================================

func TestExportMarkdown_Readable(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	md, err := ExportMarkdown(conv, messages)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}

	// Check title header
	if !strings.Contains(md, "# Test Conversation") {
		t.Error("markdown does not contain title header")
	}

	// Check model info
	if !strings.Contains(md, "**Model:** gpt-4") {
		t.Error("markdown does not contain model info")
	}

	// Check separator
	if !strings.Contains(md, "---") {
		t.Error("markdown does not contain separator")
	}

	// Check role headers
	if !strings.Contains(md, "## User") {
		t.Error("markdown does not contain '## User' header")
	}
	if !strings.Contains(md, "## Assistant") {
		t.Error("markdown does not contain '## Assistant' header")
	}
}

func TestExportMarkdown_ActivePathOnly(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	md, err := ExportMarkdown(conv, messages)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}

	// Active path: root -> msg1("Hello") -> msg2("Hi there!") -> msg4("How are you?")
	if !strings.Contains(md, "Hello") {
		t.Error("markdown does not contain active path message 'Hello'")
	}
	if !strings.Contains(md, "Hi there!") {
		t.Error("markdown does not contain active path message 'Hi there!'")
	}
	if !strings.Contains(md, "How are you?") {
		t.Error("markdown does not contain active path message 'How are you?'")
	}

	// Branch sibling "Hey!" should NOT appear (not on active path)
	if strings.Contains(md, "Hey!") {
		t.Error("markdown should NOT contain branch sibling 'Hey!' (not on active path)")
	}
}

func TestExportMarkdown_CodeBlocks(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	// Replace assistant content with a code block
	for _, msg := range messages {
		if msg.ID == "msg_002" {
			msg.Content.Text = "Here is some code:\n\n```go\nfunc main() {\n\tfmt.Println(\"Hello\")\n}\n```\n\nThat should work."
		}
	}

	md, err := ExportMarkdown(conv, messages)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}

	if !strings.Contains(md, "```go") {
		t.Error("markdown does not preserve code block opening")
	}
	if !strings.Contains(md, "```\n") {
		t.Error("markdown does not preserve code block closing")
	}
	if !strings.Contains(md, `fmt.Println("Hello")`) {
		t.Error("markdown does not preserve code block content")
	}
}

// ============================================================================
// EXPORT ENCRYPTED TESTS
// ============================================================================

func TestExportEncrypted_RoundTrip(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()
	passphrase := "super-secret-passphrase-42"

	encrypted, err := ExportEncrypted(conv, messages, passphrase)
	if err != nil {
		t.Fatalf("ExportEncrypted failed: %v", err)
	}

	// Encrypted data should be non-empty and start with version byte
	if len(encrypted) == 0 {
		t.Fatal("encrypted output is empty")
	}
	if encrypted[0] != encryptedVersionByte {
		t.Errorf("first byte = 0x%02x, want 0x%02x", encrypted[0], encryptedVersionByte)
	}

	// Decrypt
	imported, importedMsgs, err := ImportEncrypted(encrypted, passphrase)
	if err != nil {
		t.Fatalf("ImportEncrypted failed: %v", err)
	}

	// Verify round-trip
	if imported.ID != conv.ID {
		t.Errorf("imported ID = %q, want %q", imported.ID, conv.ID)
	}
	if imported.Title != conv.Title {
		t.Errorf("imported Title = %q, want %q", imported.Title, conv.Title)
	}
	if len(importedMsgs) != len(messages) {
		t.Errorf("imported %d messages, want %d", len(importedMsgs), len(messages))
	}
}

func TestExportEncrypted_WrongPassphrase(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	encrypted, err := ExportEncrypted(conv, messages, "correct-password")
	if err != nil {
		t.Fatalf("ExportEncrypted failed: %v", err)
	}

	_, _, err = ImportEncrypted(encrypted, "wrong-password")
	if err == nil {
		t.Fatal("ImportEncrypted should fail with wrong passphrase")
	}
	if err != ErrDecryptionFailed {
		t.Errorf("error = %v, want ErrDecryptionFailed", err)
	}
}

func TestExportEncrypted_EmptyPassphrase(t *testing.T) {	t.Parallel()

	conv, messages := makeTestConversation()

	_, err := ExportEncrypted(conv, messages, "")
	if err == nil {
		t.Fatal("ExportEncrypted should fail with empty passphrase")
	}
	if err != ErrEmptyPassphrase {
		t.Errorf("error = %v, want ErrEmptyPassphrase", err)
	}

	_, _, err = ImportEncrypted([]byte("dummy"), "")
	if err == nil {
		t.Fatal("ImportEncrypted should fail with empty passphrase")
	}
	if err != ErrEmptyPassphrase {
		t.Errorf("error = %v, want ErrEmptyPassphrase", err)
	}
}

// ============================================================================
// IMPORT JSON ERROR TESTS
// ============================================================================

func TestImportJSON_InvalidVersion(t *testing.T) {	t.Parallel()

	envelope := ExportEnvelope{
		Version: "99.0",
		Conversation: ExportConversation{
			ID:    "conv_1",
			Title: "test",
		},
	}
	data, _ := json.Marshal(envelope)

	_, _, err := ImportJSON(data)
	if err == nil {
		t.Fatal("ImportJSON should fail for unsupported version")
	}
	if !strings.Contains(err.Error(), "unsupported export version") {
		t.Errorf("error = %q, want to contain 'unsupported export version'", err.Error())
	}
}

func TestImportJSON_InvalidSchema(t *testing.T) {	t.Parallel()

	_, _, err := ImportJSON([]byte("not valid json"))
	if err == nil {
		t.Fatal("ImportJSON should fail for invalid JSON")
	}
	if !strings.Contains(err.Error(), "invalid export JSON") {
		t.Errorf("error = %q, want to contain 'invalid export JSON'", err.Error())
	}
}
