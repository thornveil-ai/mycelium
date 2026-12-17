// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"errors"
	"time"
)

// ============================================================================
// CONSTANTS
// ============================================================================

// MaxBranchDepth is the maximum allowed depth of the message tree.
const MaxBranchDepth = 10

// ============================================================================
// ERRORS
// ============================================================================

var (
	// ErrMaxBranchDepthExceeded is returned when a branch exceeds MaxBranchDepth.
	ErrMaxBranchDepthExceeded = errors.New("maximum branch depth exceeded")

	// ErrNoSiblings is returned when navigating branches but no siblings exist.
	ErrNoSiblings = errors.New("no sibling branches available")

	// ErrInvalidDirection is returned for invalid navigation direction.
	ErrInvalidDirection = errors.New("direction must be -1 (previous) or +1 (next)")

	// ErrBoundaryReached is returned when navigating past the first or last sibling.
	ErrBoundaryReached = errors.New("already at boundary of sibling list")
)

// ============================================================================
// BRANCH NODE
// ============================================================================

// BranchNode represents a node in the branch tree for visualization.
type BranchNode struct {
	MessageID     string `json:"message_id"`
	ParentID      string `json:"parent_id,omitempty"`
	Children      []string `json:"children,omitempty"`
	ActiveChildID string `json:"active_child_id,omitempty"`
	Role          MessageRole `json:"role"`
	Preview       string `json:"preview"`
	Depth         int    `json:"depth"`
}

// ============================================================================
// TREE CONSTRUCTION
// ============================================================================

// BuildBranchTree constructs the full branch tree from a conversation's messages.
// Returns a flat list of BranchNode structs representing the tree structure.
func BuildBranchTree(conv *Conversation, messages []*Message) []BranchNode {
	if len(messages) == 0 {
		return nil
	}

	// Build index for quick lookup
	index := make(map[string]*Message, len(messages))
	for _, m := range messages {
		index[m.ID] = m
	}

	// Rebuild children from parent references
	childrenMap := make(map[string][]string)
	for _, m := range messages {
		if m.ParentID != nil {
			childrenMap[*m.ParentID] = append(childrenMap[*m.ParentID], m.ID)
		}
	}

	// BFS from root to build nodes with depth
	nodes := make([]BranchNode, 0, len(messages))
	type queueItem struct {
		id    string
		depth int
	}

	queue := []queueItem{{id: conv.RootID, depth: 0}}
	visited := make(map[string]bool)

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		if visited[item.id] {
			continue
		}
		visited[item.id] = true

		msg, ok := index[item.id]
		if !ok {
			continue
		}

		parentID := ""
		if msg.ParentID != nil {
			parentID = *msg.ParentID
		}

		activeChild := ""
		if msg.ActiveChildID != nil {
			activeChild = *msg.ActiveChildID
		}

		preview := messagePreview(msg, 50)
		children := childrenMap[msg.ID]

		nodes = append(nodes, BranchNode{
			MessageID:     msg.ID,
			ParentID:      parentID,
			Children:      children,
			ActiveChildID: activeChild,
			Role:          msg.Role,
			Preview:       preview,
			Depth:         item.depth,
		})

		for _, childID := range children {
			queue = append(queue, queueItem{id: childID, depth: item.depth + 1})
		}
	}

	return nodes
}

// ============================================================================
// ACTIVE PATH
// ============================================================================

// GetActivePath returns the message IDs from root to active leaf by following
// ActiveChildID pointers from the root.
func GetActivePath(conv *Conversation, messages []*Message) []string {
	if conv.RootID == "" || len(messages) == 0 {
		return nil
	}

	index := make(map[string]*Message, len(messages))
	for _, m := range messages {
		index[m.ID] = m
	}

	path := []string{}
	current := conv.RootID

	for {
		msg, ok := index[current]
		if !ok {
			break
		}
		path = append(path, current)

		if msg.ActiveChildID == nil || *msg.ActiveChildID == "" {
			break
		}
		current = *msg.ActiveChildID
	}

	return path
}

// ============================================================================
// BRANCH NAVIGATION
// ============================================================================

// NavigateBranch switches to a sibling branch for the given message.
// Direction: -1 = previous sibling, +1 = next sibling.
// Updates the parent's ActiveChildID and returns the new active sibling ID.
func NavigateBranch(conv *Conversation, messages []*Message, messageID string, direction int) (string, error) {
	if direction != -1 && direction != 1 {
		return "", ErrInvalidDirection
	}

	siblings, currentIdx, err := GetSiblings(conv, messages, messageID)
	if err != nil {
		return "", err
	}

	if len(siblings) <= 1 {
		return "", ErrNoSiblings
	}

	newIdx := currentIdx + direction
	if newIdx < 0 || newIdx >= len(siblings) {
		return "", ErrBoundaryReached
	}

	newActiveID := siblings[newIdx]

	// Find the target message to get its parent
	index := make(map[string]*Message, len(messages))
	for _, m := range messages {
		index[m.ID] = m
	}

	msg, ok := index[messageID]
	if !ok {
		return "", ErrMessageNotFound
	}

	// Update parent's ActiveChildID
	if msg.ParentID != nil {
		parent, ok := index[*msg.ParentID]
		if ok {
			parent.ActiveChildID = &newActiveID
		}
	}

	// Recalculate active path
	conv.ActivePath = GetActivePath(conv, messages)

	return newActiveID, nil
}

// ============================================================================
// SIBLINGS
// ============================================================================

// GetSiblings returns the sibling IDs for a given message and the current message's
// index within that list. Siblings are messages sharing the same parent.
func GetSiblings(conv *Conversation, messages []*Message, messageID string) ([]string, int, error) {
	index := make(map[string]*Message, len(messages))
	for _, m := range messages {
		index[m.ID] = m
	}

	msg, ok := index[messageID]
	if !ok {
		return nil, 0, ErrMessageNotFound
	}

	// Root messages have no siblings
	if msg.ParentID == nil {
		return []string{messageID}, 0, nil
	}

	// Collect all messages with the same parent
	var siblings []string
	for _, m := range messages {
		if m.ParentID != nil && *m.ParentID == *msg.ParentID {
			siblings = append(siblings, m.ID)
		}
	}

	currentIdx := -1
	for i, id := range siblings {
		if id == messageID {
			currentIdx = i
			break
		}
	}

	if currentIdx == -1 {
		return nil, 0, ErrMessageNotFound
	}

	return siblings, currentIdx, nil
}

// ============================================================================
// FORK CONVERSATION
// ============================================================================

// ForkConversation creates a new conversation containing messages from root to atMessageID.
// The new conversation is an independent copy.
func ForkConversation(conv *Conversation, messages []*Message, atMessageID string) (*Conversation, []*Message, error) {
	index := make(map[string]*Message, len(messages))
	for _, m := range messages {
		index[m.ID] = m
	}

	// Verify the target message exists
	if _, ok := index[atMessageID]; !ok {
		return nil, nil, ErrMessageNotFound
	}

	// Walk from atMessageID back to root to get the path
	var pathIDs []string
	current := atMessageID
	for {
		pathIDs = append([]string{current}, pathIDs...)
		msg, ok := index[current]
		if !ok {
			break
		}
		if msg.ParentID == nil {
			break
		}
		current = *msg.ParentID
	}

	// Check depth limit
	if len(pathIDs) > MaxBranchDepth {
		return nil, nil, ErrMaxBranchDepthExceeded
	}

	// Create the path set for quick membership check
	pathSet := make(map[string]bool, len(pathIDs))
	for _, id := range pathIDs {
		pathSet[id] = true
	}

	// Deep copy messages along the path
	now := time.Now()
	newMessages := make([]*Message, 0, len(pathIDs))
	for _, id := range pathIDs {
		orig := index[id]
		copied := *orig
		// Clear children and active child for the forked copy
		copied.Children = nil
		copied.ActiveChildID = nil
		newMessages = append(newMessages, &copied)
	}

	// Re-link active child pointers along the linear path
	for i := 0; i < len(newMessages)-1; i++ {
		nextID := newMessages[i+1].ID
		newMessages[i].ActiveChildID = &nextID
	}

	// Create new conversation
	newConv := &Conversation{
		ID:             generateConvID(),
		UserID:         conv.UserID,
		Title:          conv.Title + " (fork)",
		Model:          conv.Model,
		SystemPrompt:   conv.SystemPrompt,
		Classification: conv.Classification,
		CreatedAt:      now,
		UpdatedAt:      now,
		MessageCount:   len(newMessages),
		RootID:         conv.RootID,
		ActivePath:     pathIDs,
	}

	return newConv, newMessages, nil
}

// ============================================================================
// BRANCH STATISTICS
// ============================================================================

// CountBranchPoints counts the number of messages that have more than one child,
// indicating a branch point in the conversation tree.
func CountBranchPoints(conv *Conversation, messages []*Message) int {
	// Build children map from parent references
	childCount := make(map[string]int)
	for _, m := range messages {
		if m.ParentID != nil {
			childCount[*m.ParentID]++
		}
	}

	count := 0
	for _, c := range childCount {
		if c > 1 {
			count++
		}
	}
	return count
}

// ============================================================================
// HELPERS
// ============================================================================

// messagePreview returns the first n characters of a message's text content.
func messagePreview(msg *Message, n int) string {
	text := msg.Content.Text
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}
