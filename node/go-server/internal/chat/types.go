// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package chat provides the conversation and message engine for RigRun,
// supporting branching message trees, user-scoped access, and cost tracking.
package chat

import (
	"encoding/json"
	"time"
)

// ============================================================================
// CONVERSATION
// ============================================================================

// Conversation represents a chat conversation with branching support,
// user scoping, soft delete, and cost tracking.
type Conversation struct {
	ID             string     `json:"id"`
	UserID         string     `json:"user_id"`
	Title          string     `json:"title"`
	Model          string     `json:"model"`
	SystemPrompt   string     `json:"system_prompt,omitempty"`
	Classification string     `json:"classification"` // unclassified|cui|confidential|secret|top_secret
	FolderID       *string    `json:"folder_id,omitempty"`
	ProjectID      *string    `json:"project_id,omitempty"` // Feature 4: Projects/Workspaces
	Pinned         bool       `json:"pinned"`
	Archived       bool       `json:"archived"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	Tags           []string   `json:"tags,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	MessageCount   int        `json:"message_count"`
	TotalTokens    int        `json:"total_tokens"`
	TotalCost      float64    `json:"total_cost"` // cents
	RootID         string     `json:"root_id"`
	ActivePath     []string   `json:"active_path,omitempty"`
}

// ============================================================================
// MESSAGE
// ============================================================================

// Message represents a single message within a conversation tree.
// ParentID enables branching: nil means root, otherwise points to the parent message.
type Message struct {
	ID             string          `json:"id"`
	ConversationID string          `json:"conversation_id"`
	ParentID       *string         `json:"parent_id,omitempty"`
	ActiveChildID  *string         `json:"active_child_id,omitempty"`
	Role           MessageRole     `json:"role"`
	Content        MessageContent  `json:"content"`
	Model          *string         `json:"model,omitempty"`
	Tier           *string         `json:"tier,omitempty"`
	TokensInput    *int            `json:"tokens_input,omitempty"`
	TokensOutput   *int            `json:"tokens_output,omitempty"`
	Cost           *float64        `json:"cost,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	EditedAt       *time.Time      `json:"edited_at,omitempty"`
	Status         MessageStatus   `json:"status"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
	Children       []string        `json:"-"` // computed, not stored directly
}

// ============================================================================
// MESSAGE ROLE
// ============================================================================

// MessageRole defines the role of a message sender.
type MessageRole string

const (
	// RoleUser is a message from the human user.
	RoleUser MessageRole = "user"
	// RoleAssistant is a message from the AI assistant.
	RoleAssistant MessageRole = "assistant"
	// RoleSystem is a system/instruction message.
	RoleSystem MessageRole = "system"
	// RoleTool is a message from a tool invocation.
	RoleTool MessageRole = "tool"
)

// ValidRoles is the set of valid message roles.
var ValidRoles = map[MessageRole]bool{
	RoleUser:      true,
	RoleAssistant: true,
	RoleSystem:    true,
	RoleTool:      true,
}

// ============================================================================
// MESSAGE STATUS
// ============================================================================

// MessageStatus defines the delivery status of a message.
type MessageStatus string

const (
	// StatusPending means the message is queued for sending.
	StatusPending MessageStatus = "pending"
	// StatusSent means the message has been sent to the model.
	StatusSent MessageStatus = "sent"
	// StatusDelivered means the response has been fully received.
	StatusDelivered MessageStatus = "delivered"
	// StatusFailed means the message processing failed.
	StatusFailed MessageStatus = "failed"
	// StatusCancelled means the message was cancelled by the user.
	StatusCancelled MessageStatus = "cancelled"
)

// ValidStatuses is the set of valid message statuses.
var ValidStatuses = map[MessageStatus]bool{
	StatusPending:   true,
	StatusSent:      true,
	StatusDelivered: true,
	StatusFailed:    true,
	StatusCancelled: true,
}

// ============================================================================
// MESSAGE CONTENT
// ============================================================================

// MessageContent is polymorphic content based on the Type field.
type MessageContent struct {
	Type string `json:"type"` // text, tool_use, tool_result, image, file, error
	// For type="text":
	Text string `json:"text,omitempty"`
	// For type="tool_use":
	ToolID   string          `json:"tool_id,omitempty"`
	ToolName string          `json:"tool_name,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	// For type="tool_result":
	ToolUseID string `json:"tool_use_id,omitempty"`
	Output    string `json:"output,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// ============================================================================
// CONVERSATION META (lightweight list response)
// ============================================================================

// ConversationMeta is a lightweight representation for list responses.
type ConversationMeta struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Model        string    `json:"model"`
	Preview      string    `json:"preview"`
	Pinned       bool      `json:"pinned"`
	Archived     bool      `json:"archived"`
	ProjectID    *string   `json:"project_id,omitempty"` // Feature 4: Projects/Workspaces
	MessageCount int       `json:"message_count"`
	TotalTokens  int       `json:"total_tokens"`
	TotalCost    float64   `json:"total_cost"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ============================================================================
// PAGINATION
// ============================================================================

// PageCursor defines cursor-based pagination parameters.
type PageCursor struct {
	After  string `json:"after,omitempty"`
	Before string `json:"before,omitempty"`
	Limit  int    `json:"limit"`
}

// PagedResult is a generic paginated result.
type PagedResult[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	PrevCursor string `json:"prev_cursor,omitempty"`
	Total      int    `json:"total"`
}

// ============================================================================
// CLASSIFICATION
// ============================================================================

// ValidClassifications is the set of valid classification levels.
var ValidClassifications = map[string]bool{
	"unclassified": true,
	"cui":          true,
	"confidential": true,
	"secret":       true,
	"top_secret":   true,
}
