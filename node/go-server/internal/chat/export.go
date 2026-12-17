// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ============================================================================
// EXPORT SCHEMA VERSION
// ============================================================================

const (
	// ExportSchemaVersion is the current export format version.
	ExportSchemaVersion = "1.0"
)

// ============================================================================
// EXPORT TYPES
// ============================================================================

// ExportEnvelope is the top-level export JSON structure.
type ExportEnvelope struct {
	Version      string             `json:"version"`
	ExportedAt   time.Time          `json:"exported_at"`
	Conversation ExportConversation `json:"conversation"`
}

// ExportConversation holds conversation metadata and the full message tree.
type ExportConversation struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	Model          string          `json:"model"`
	Classification string          `json:"classification"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Messages       []ExportMessage `json:"messages"`
	ActivePath     []string        `json:"active_path"`
	Metadata       ExportMetadata  `json:"metadata"`
}

// ExportMessage represents a message in the export tree with nested children.
type ExportMessage struct {
	ID           string          `json:"id"`
	ParentID     *string         `json:"parent_id,omitempty"`
	Role         MessageRole     `json:"role"`
	Content      MessageContent  `json:"content"`
	TokensInput  *int            `json:"tokens_input,omitempty"`
	TokensOutput *int            `json:"tokens_output,omitempty"`
	Cost         *float64        `json:"cost,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	Children     []ExportMessage `json:"children,omitempty"`
}

// ExportMetadata holds computed statistics about the exported conversation.
type ExportMetadata struct {
	TotalTokens  int     `json:"total_tokens"`
	TotalCost    float64 `json:"total_cost"`
	MessageCount int     `json:"message_count"`
	BranchCount  int     `json:"branch_count"`
}

// ============================================================================
// EXPORT JSON
// ============================================================================

// ExportJSON exports a full conversation including ALL branches as indented JSON.
func ExportJSON(conv *Conversation, messages []*Message) ([]byte, error) {
	if conv == nil {
		return nil, fmt.Errorf("conversation is nil")
	}

	tree := buildExportTree(messages, conv.RootID)

	// Count branches (messages that have more than one child)
	branchCount := countBranches(messages)

	envelope := ExportEnvelope{
		Version:    ExportSchemaVersion,
		ExportedAt: time.Now().UTC(),
		Conversation: ExportConversation{
			ID:             conv.ID,
			Title:          conv.Title,
			Model:          conv.Model,
			Classification: conv.Classification,
			CreatedAt:      conv.CreatedAt,
			UpdatedAt:      conv.UpdatedAt,
			Messages:       tree,
			ActivePath:     conv.ActivePath,
			Metadata: ExportMetadata{
				TotalTokens:  conv.TotalTokens,
				TotalCost:    conv.TotalCost,
				MessageCount: len(messages),
				BranchCount:  branchCount,
			},
		},
	}

	return json.MarshalIndent(envelope, "", "  ")
}

// ============================================================================
// EXPORT MARKDOWN
// ============================================================================

// ExportMarkdown exports ONLY the active path as readable Markdown.
func ExportMarkdown(conv *Conversation, messages []*Message) (string, error) {
	if conv == nil {
		return "", fmt.Errorf("conversation is nil")
	}

	// Build a message index for fast lookup
	index := make(map[string]*Message, len(messages))
	for _, msg := range messages {
		index[msg.ID] = msg
	}

	// Walk the active path: start at root, follow ActiveChildID pointers
	var activePath []*Message
	current := index[conv.RootID]
	for current != nil {
		activePath = append(activePath, current)
		if current.ActiveChildID == nil {
			break
		}
		current = index[*current.ActiveChildID]
	}

	var sb strings.Builder

	// Header
	sb.WriteString("# ")
	sb.WriteString(conv.Title)
	sb.WriteString("\n\n")
	sb.WriteString("**Model:** ")
	sb.WriteString(conv.Model)
	sb.WriteString(" | **Created:** ")
	sb.WriteString(conv.CreatedAt.Format("2006-01-02 15:04:05"))
	sb.WriteString("\n\n---\n")

	// Messages (skip system root sentinel if content is empty or is system prompt)
	for _, msg := range activePath {
		if msg.Role == RoleSystem {
			// Include system messages only if they have meaningful content
			if msg.Content.Type == "text" && msg.Content.Text != "" {
				sb.WriteString("\n## System\n\n")
				sb.WriteString(msg.Content.Text)
				sb.WriteString("\n")
			}
			continue
		}

		roleName := strings.Title(string(msg.Role)) //nolint:staticcheck
		sb.WriteString("\n## ")
		sb.WriteString(roleName)
		sb.WriteString("\n\n")

		if msg.Content.Type == "text" {
			sb.WriteString(msg.Content.Text)
		} else if msg.Content.Type == "tool_use" {
			sb.WriteString("**Tool:** ")
			sb.WriteString(msg.Content.ToolName)
			sb.WriteString("\n")
		} else if msg.Content.Type == "tool_result" {
			sb.WriteString("**Tool Result:**\n")
			sb.WriteString(msg.Content.Output)
		}

		sb.WriteString("\n")
	}

	return sb.String(), nil
}

// ============================================================================
// IMPORT JSON
// ============================================================================

// ImportJSON round-trips an exported JSON back into a Conversation and Messages.
func ImportJSON(data []byte) (*Conversation, []*Message, error) {
	var envelope ExportEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, nil, fmt.Errorf("invalid export JSON: %w", err)
	}

	if envelope.Version != ExportSchemaVersion {
		return nil, nil, fmt.Errorf("unsupported export version: %s (expected %s)", envelope.Version, ExportSchemaVersion)
	}

	ec := envelope.Conversation

	conv := &Conversation{
		ID:             ec.ID,
		Title:          ec.Title,
		Model:          ec.Model,
		Classification: ec.Classification,
		CreatedAt:      ec.CreatedAt,
		UpdatedAt:      ec.UpdatedAt,
		ActivePath:     ec.ActivePath,
		TotalTokens:    ec.Metadata.TotalTokens,
		TotalCost:      ec.Metadata.TotalCost,
		MessageCount:   ec.Metadata.MessageCount,
	}

	// Flatten the tree back into a message list
	var messages []*Message
	flattenExportTree(ec.Messages, ec.ID, &messages)

	// Set RootID if we have messages
	if len(messages) > 0 {
		conv.RootID = messages[0].ID
	}

	// Rebuild Children and ActiveChildID from the tree structure
	rebuildActiveChildren(messages)

	conv.MessageCount = len(messages)

	return conv, messages, nil
}

// ============================================================================
// HELPERS
// ============================================================================

// buildExportTree recursively builds a tree of ExportMessage from a flat message list.
func buildExportTree(messages []*Message, rootID string) []ExportMessage {
	// Build parent -> children map
	childrenOf := make(map[string][]*Message)
	var roots []*Message

	for _, msg := range messages {
		if msg.ParentID == nil {
			// This is a root message (or the root sentinel)
			roots = append(roots, msg)
		} else {
			childrenOf[*msg.ParentID] = append(childrenOf[*msg.ParentID], msg)
		}
	}

	// If rootID is specified, find it specifically
	if rootID != "" {
		for _, msg := range messages {
			if msg.ID == rootID {
				return []ExportMessage{buildExportNode(msg, childrenOf)}
			}
		}
	}

	// Fallback: build from all root messages
	var result []ExportMessage
	for _, root := range roots {
		result = append(result, buildExportNode(root, childrenOf))
	}
	return result
}

// buildExportNode recursively converts a Message into an ExportMessage with children.
func buildExportNode(msg *Message, childrenOf map[string][]*Message) ExportMessage {
	node := ExportMessage{
		ID:           msg.ID,
		ParentID:     msg.ParentID,
		Role:         msg.Role,
		Content:      msg.Content,
		TokensInput:  msg.TokensInput,
		TokensOutput: msg.TokensOutput,
		Cost:         msg.Cost,
		CreatedAt:    msg.CreatedAt,
	}

	for _, child := range childrenOf[msg.ID] {
		node.Children = append(node.Children, buildExportNode(child, childrenOf))
	}

	return node
}

// flattenExportTree recursively flattens an ExportMessage tree into a flat message list.
func flattenExportTree(nodes []ExportMessage, convID string, out *[]*Message) {
	for _, node := range nodes {
		msg := &Message{
			ID:             node.ID,
			ConversationID: convID,
			ParentID:       node.ParentID,
			Role:           node.Role,
			Content:        node.Content,
			TokensInput:    node.TokensInput,
			TokensOutput:   node.TokensOutput,
			Cost:           node.Cost,
			CreatedAt:      node.CreatedAt,
			Status:         StatusDelivered,
		}
		*out = append(*out, msg)
		flattenExportTree(node.Children, convID, out)
	}
}

// rebuildActiveChildren sets ActiveChildID on parent messages based on the last child
// in the flattened order (same heuristic used by the store's rebuildChildren).
func rebuildActiveChildren(messages []*Message) {
	index := make(map[string]*Message, len(messages))
	for _, msg := range messages {
		msg.Children = nil
		index[msg.ID] = msg
	}
	for _, msg := range messages {
		if msg.ParentID != nil {
			if parent, ok := index[*msg.ParentID]; ok {
				parent.Children = append(parent.Children, msg.ID)
				// Set ActiveChildID to the last child encountered
				id := msg.ID
				parent.ActiveChildID = &id
			}
		}
	}
}

// countBranches counts the number of messages that have more than one child (branch points).
func countBranches(messages []*Message) int {
	childCount := make(map[string]int)
	for _, msg := range messages {
		if msg.ParentID != nil {
			childCount[*msg.ParentID]++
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
