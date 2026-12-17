// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"testing"
	"time"
)

// ============================================================================
// HELPERS
// ============================================================================

func strPtr(s string) *string { return &s }

func newTestConversation() (*Conversation, []*Message) {
	rootID := "msg_root"
	msg1ID := "msg_1"
	msg2ID := "msg_2"
	msg3ID := "msg_3"

	conv := &Conversation{
		ID:     "conv_test",
		UserID: "user_1",
		Title:  "Test Conversation",
		RootID: rootID,
	}

	now := time.Now()
	messages := []*Message{
		{
			ID: rootID, ConversationID: conv.ID,
			Role: RoleSystem, Content: MessageContent{Type: "text", Text: "You are a helpful assistant"},
			ActiveChildID: strPtr(msg1ID), CreatedAt: now, Status: StatusDelivered,
		},
		{
			ID: msg1ID, ConversationID: conv.ID,
			ParentID: strPtr(rootID), Role: RoleUser,
			Content:       MessageContent{Type: "text", Text: "Hello, how are you today?"},
			ActiveChildID: strPtr(msg2ID), CreatedAt: now.Add(time.Second), Status: StatusDelivered,
		},
		{
			ID: msg2ID, ConversationID: conv.ID,
			ParentID: strPtr(msg1ID), Role: RoleAssistant,
			Content:  MessageContent{Type: "text", Text: "I'm doing great, thank you for asking!"},
			CreatedAt: now.Add(2 * time.Second), Status: StatusDelivered,
		},
		{
			ID: msg3ID, ConversationID: conv.ID,
			ParentID: strPtr(msg1ID), Role: RoleAssistant,
			Content:  MessageContent{Type: "text", Text: "I'm an AI, I don't have feelings, but I'm here to help!"},
			CreatedAt: now.Add(3 * time.Second), Status: StatusDelivered,
		},
	}

	return conv, messages
}

// ============================================================================
// TESTS: BuildBranchTree
// ============================================================================

func TestBuildBranchTree(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	nodes := BuildBranchTree(conv, messages)

	if len(nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(nodes))
	}

	// Root should be at depth 0
	if nodes[0].Depth != 0 {
		t.Errorf("root depth: expected 0, got %d", nodes[0].Depth)
	}

	// Check that root has a child
	if len(nodes[0].Children) != 1 {
		t.Errorf("root children: expected 1, got %d", len(nodes[0].Children))
	}
}

func TestBuildBranchTree_EmptyMessages(t *testing.T) {	t.Parallel()

	conv := &Conversation{ID: "conv_empty", RootID: "root"}
	nodes := BuildBranchTree(conv, nil)
	if nodes != nil {
		t.Errorf("expected nil nodes for empty messages, got %d", len(nodes))
	}
}

// ============================================================================
// TESTS: GetActivePath
// ============================================================================

func TestGetActivePath(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	path := GetActivePath(conv, messages)

	// Root -> msg_1 -> msg_2 (msg_2 is active child of msg_1)
	if len(path) != 3 {
		t.Fatalf("expected path length 3, got %d: %v", len(path), path)
	}

	if path[0] != "msg_root" {
		t.Errorf("path[0]: expected msg_root, got %s", path[0])
	}
	if path[1] != "msg_1" {
		t.Errorf("path[1]: expected msg_1, got %s", path[1])
	}
	if path[2] != "msg_2" {
		t.Errorf("path[2]: expected msg_2, got %s", path[2])
	}
}

func TestGetActivePath_Empty(t *testing.T) {	t.Parallel()

	conv := &Conversation{RootID: ""}
	path := GetActivePath(conv, nil)
	if path != nil {
		t.Errorf("expected nil path, got %v", path)
	}
}

// ============================================================================
// TESTS: NavigateBranch
// ============================================================================

func TestNavigateBranch_Next(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	// msg_2 and msg_3 are siblings (both children of msg_1)
	// msg_2 is currently active, navigate to next
	newID, err := NavigateBranch(conv, messages, "msg_2", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if newID != "msg_3" {
		t.Errorf("expected msg_3, got %s", newID)
	}
}

func TestNavigateBranch_Previous(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	// Navigate from msg_3 to previous (msg_2)
	newID, err := NavigateBranch(conv, messages, "msg_3", -1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if newID != "msg_2" {
		t.Errorf("expected msg_2, got %s", newID)
	}
}

func TestNavigateBranch_InvalidDirection(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	_, err := NavigateBranch(conv, messages, "msg_2", 0)
	if err != ErrInvalidDirection {
		t.Errorf("expected ErrInvalidDirection, got %v", err)
	}
}

func TestNavigateBranch_BoundaryReached(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	// msg_3 is last sibling, trying to go next should fail
	_, err := NavigateBranch(conv, messages, "msg_3", 1)
	if err != ErrBoundaryReached {
		t.Errorf("expected ErrBoundaryReached, got %v", err)
	}
}

func TestNavigateBranch_NoSiblings(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	// msg_1 is the only child of root
	_, err := NavigateBranch(conv, messages, "msg_1", 1)
	if err != ErrNoSiblings {
		t.Errorf("expected ErrNoSiblings, got %v", err)
	}
}

func TestNavigateBranch_MessageNotFound(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	_, err := NavigateBranch(conv, messages, "nonexistent", 1)
	if err != ErrMessageNotFound {
		t.Errorf("expected ErrMessageNotFound, got %v", err)
	}
}

// ============================================================================
// TESTS: GetSiblings
// ============================================================================

func TestGetSiblings(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	siblings, idx, err := GetSiblings(conv, messages, "msg_2")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(siblings) != 2 {
		t.Fatalf("expected 2 siblings, got %d", len(siblings))
	}

	if idx != 0 {
		t.Errorf("expected index 0, got %d", idx)
	}
}

func TestGetSiblings_Root(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	siblings, idx, err := GetSiblings(conv, messages, "msg_root")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(siblings) != 1 {
		t.Fatalf("expected 1 sibling (self), got %d", len(siblings))
	}
	if idx != 0 {
		t.Errorf("expected index 0, got %d", idx)
	}
}

func TestGetSiblings_NotFound(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	_, _, err := GetSiblings(conv, messages, "nonexistent")
	if err != ErrMessageNotFound {
		t.Errorf("expected ErrMessageNotFound, got %v", err)
	}
}

// ============================================================================
// TESTS: ForkConversation
// ============================================================================

func TestForkConversation(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	newConv, newMsgs, err := ForkConversation(conv, messages, "msg_2")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if newConv.ID == conv.ID {
		t.Error("forked conversation should have a new ID")
	}

	if newConv.Title != "Test Conversation (fork)" {
		t.Errorf("expected title 'Test Conversation (fork)', got '%s'", newConv.Title)
	}

	// Path from root -> msg_1 -> msg_2 = 3 messages
	if len(newMsgs) != 3 {
		t.Fatalf("expected 3 messages in fork, got %d", len(newMsgs))
	}

	// Verify the chain is linear
	if newMsgs[0].ID != "msg_root" {
		t.Errorf("expected first message to be msg_root, got %s", newMsgs[0].ID)
	}
	if newMsgs[2].ID != "msg_2" {
		t.Errorf("expected last message to be msg_2, got %s", newMsgs[2].ID)
	}
}

func TestForkConversation_MessageNotFound(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()
	_, _, err := ForkConversation(conv, messages, "nonexistent")
	if err != ErrMessageNotFound {
		t.Errorf("expected ErrMessageNotFound, got %v", err)
	}
}

// ============================================================================
// TESTS: MaxBranchDepth
// ============================================================================

func TestMaxBranchDepth_Enforced(t *testing.T) {	t.Parallel()

	// Build a chain of MaxBranchDepth+2 messages to exceed the limit
	conv := &Conversation{ID: "conv_deep", UserID: "user_1", RootID: "msg_0"}

	messages := make([]*Message, MaxBranchDepth+2)
	for i := 0; i < len(messages); i++ {
		msg := &Message{
			ID:             "msg_" + string(rune('0'+i)),
			ConversationID: conv.ID,
			Role:           RoleUser,
			Content:        MessageContent{Type: "text", Text: "msg"},
			Status:         StatusDelivered,
		}
		if i > 0 {
			parentID := "msg_" + string(rune('0'+i-1))
			msg.ParentID = &parentID
		}
		messages[i] = msg
	}

	// Try to fork at the deepest message
	lastID := messages[len(messages)-1].ID
	_, _, err := ForkConversation(conv, messages, lastID)
	if err != ErrMaxBranchDepthExceeded {
		t.Errorf("expected ErrMaxBranchDepthExceeded, got %v", err)
	}
}

// ============================================================================
// TESTS: CountBranchPoints
// ============================================================================

func TestCountBranchPoints(t *testing.T) {	t.Parallel()

	conv, messages := newTestConversation()

	// msg_1 has 2 children (msg_2 and msg_3) = 1 branch point
	count := CountBranchPoints(conv, messages)
	if count != 1 {
		t.Errorf("expected 1 branch point, got %d", count)
	}
}

func TestCountBranchPoints_NoBranches(t *testing.T) {	t.Parallel()

	conv := &Conversation{ID: "conv_linear", RootID: "msg_root"}
	messages := []*Message{
		{ID: "msg_root", Role: RoleSystem, Content: MessageContent{Type: "text", Text: "system"}, Status: StatusDelivered},
		{ID: "msg_1", ParentID: strPtr("msg_root"), Role: RoleUser, Content: MessageContent{Type: "text", Text: "hi"}, Status: StatusDelivered},
	}

	count := CountBranchPoints(conv, messages)
	if count != 0 {
		t.Errorf("expected 0 branch points, got %d", count)
	}
}
