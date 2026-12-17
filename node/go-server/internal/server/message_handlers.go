// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/storage"
)

// MessageResponse represents a message in API responses.
type MessageResponse struct {
	ID           string    `json:"id"`
	Role         string    `json:"role"`
	Content      string    `json:"content"`
	Timestamp    time.Time `json:"timestamp"`
	TokenCount   int       `json:"token_count,omitempty"`
	DurationMs   int64     `json:"duration_ms,omitempty"`
	TokensPerSec float64   `json:"tokens_per_sec,omitempty"`
	ToolName     string    `json:"tool_name,omitempty"`
	ToolInput    string    `json:"tool_input,omitempty"`
	ToolResult   string    `json:"tool_result,omitempty"`
}

// UpdateMessageRequest represents the request to update a message.
type UpdateMessageRequest struct {
	Content string `json:"content,omitempty"`
}

// handleListMessages handles GET /v1/conversations/{id}/messages
func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	if convID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	convStore := s.conversationStore
	s.mu.RUnlock()

	if convStore == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Conversation storage not configured",
			Instance: r.URL.Path,
		})
		return
	}

	conv, err := convStore.Load(convID)
	if err != nil {
		if errors.Is(err, storage.ErrConversationNotFound) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Not Found",
				Status:   http.StatusNotFound,
				Detail:   "Conversation not found",
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to retrieve conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Convert messages to response format
	messages := make([]MessageResponse, 0, len(conv.Messages))
	for _, msg := range conv.Messages {
		messages = append(messages, MessageResponse{
			ID:           msg.ID,
			Role:         msg.Role,
			Content:      msg.Content,
			Timestamp:    msg.Timestamp,
			TokenCount:   msg.TokenCount,
			DurationMs:   msg.DurationMs,
			TokensPerSec: msg.TokensPerSec,
			ToolName:     msg.ToolName,
			ToolInput:    msg.ToolInput,
			ToolResult:   msg.ToolResult,
		})
	}

	s.writeJSON(w, http.StatusOK, messages)
}

// handleGetMessage handles GET /v1/conversations/{id}/messages/{msg_id}
func (s *Server) handleGetMessage(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	msgID := r.PathValue("msg_id")

	if convID == "" || msgID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID and message ID are required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	convStore := s.conversationStore
	s.mu.RUnlock()

	if convStore == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Conversation storage not configured",
			Instance: r.URL.Path,
		})
		return
	}

	conv, err := convStore.Load(convID)
	if err != nil {
		if errors.Is(err, storage.ErrConversationNotFound) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Not Found",
				Status:   http.StatusNotFound,
				Detail:   "Conversation not found",
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to retrieve conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Find the message
	for _, msg := range conv.Messages {
		if msg.ID == msgID {
			s.writeJSON(w, http.StatusOK, MessageResponse{
				ID:           msg.ID,
				Role:         msg.Role,
				Content:      msg.Content,
				Timestamp:    msg.Timestamp,
				TokenCount:   msg.TokenCount,
				DurationMs:   msg.DurationMs,
				TokensPerSec: msg.TokensPerSec,
				ToolName:     msg.ToolName,
				ToolInput:    msg.ToolInput,
				ToolResult:   msg.ToolResult,
			})
			return
		}
	}

	s.writeProblem(w, &ProblemDetails{
		Type:     "about:blank",
		Title:    "Not Found",
		Status:   http.StatusNotFound,
		Detail:   "Message not found",
		Instance: r.URL.Path,
	})
}

// handleUpdateMessage handles PUT /v1/conversations/{id}/messages/{msg_id}
func (s *Server) handleUpdateMessage(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	msgID := r.PathValue("msg_id")

	if convID == "" || msgID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID and message ID are required",
			Instance: r.URL.Path,
		})
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req UpdateMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	convStore := s.conversationStore
	s.mu.RUnlock()

	if convStore == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Conversation storage not configured",
			Instance: r.URL.Path,
		})
		return
	}

	conv, err := convStore.Load(convID)
	if err != nil {
		if errors.Is(err, storage.ErrConversationNotFound) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Not Found",
				Status:   http.StatusNotFound,
				Detail:   "Conversation not found",
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to retrieve conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Find and update the message
	found := false
	for i, msg := range conv.Messages {
		if msg.ID == msgID {
			if req.Content != "" {
				conv.Messages[i].Content = req.Content
			}
			found = true
			break
		}
	}

	if !found {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Message not found",
			Instance: r.URL.Path,
		})
		return
	}

	conv.UpdatedAt = time.Now()
	if _, err := convStore.Save(conv); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to update message",
			Instance: r.URL.Path,
		})
		return
	}

	// Find the updated message to return
	for _, msg := range conv.Messages {
		if msg.ID == msgID {
			s.writeJSON(w, http.StatusOK, MessageResponse{
				ID:           msg.ID,
				Role:         msg.Role,
				Content:      msg.Content,
				Timestamp:    msg.Timestamp,
				TokenCount:   msg.TokenCount,
				DurationMs:   msg.DurationMs,
				TokensPerSec: msg.TokensPerSec,
				ToolName:     msg.ToolName,
				ToolInput:    msg.ToolInput,
				ToolResult:   msg.ToolResult,
			})
			return
		}
	}
}

// handleDeleteMessage handles DELETE /v1/conversations/{id}/messages/{msg_id}
func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	msgID := r.PathValue("msg_id")

	if convID == "" || msgID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID and message ID are required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	convStore := s.conversationStore
	s.mu.RUnlock()

	if convStore == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Conversation storage not configured",
			Instance: r.URL.Path,
		})
		return
	}

	conv, err := convStore.Load(convID)
	if err != nil {
		if errors.Is(err, storage.ErrConversationNotFound) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Not Found",
				Status:   http.StatusNotFound,
				Detail:   "Conversation not found",
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to retrieve conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Find and delete the message
	found := false
	newMessages := make([]storage.StoredMessage, 0, len(conv.Messages))
	for _, msg := range conv.Messages {
		if msg.ID == msgID {
			found = true
			continue
		}
		newMessages = append(newMessages, msg)
	}

	if !found {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Message not found",
			Instance: r.URL.Path,
		})
		return
	}

	conv.Messages = newMessages
	conv.UpdatedAt = time.Now()

	if _, err := convStore.Save(conv); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to delete message",
			Instance: r.URL.Path,
		})
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
