// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// CHAT SERVICE INTEGRATION
// ============================================================================

// getChatService returns the chat service from the server, or writes a 503 problem.
// Returns nil if the service is unavailable.
func (s *Server) getChatService(w http.ResponseWriter, r *http.Request) *chat.Service {
	s.mu.RLock()
	svc := s.chatService
	s.mu.RUnlock()

	if svc == nil {
		s.writeProblem(w, ProblemServerUnavailable("chat service not configured"))
		return nil
	}
	return svc
}

// getUserID extracts the user ID from the request context.
// Delegates to getUserIDFromContext defined in streaming_handlers.go.
func getUserID(r *http.Request) string {
	return getUserIDFromContext(r)
}

// parseChatCursor extracts cursor-based pagination parameters from query string.
func parseChatCursor(r *http.Request) chat.PageCursor {
	limit := 20
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	// Cap limit to prevent DoS via unbounded pagination requests.
	if limit > 100 {
		limit = 100
	}
	return chat.PageCursor{
		After:  r.URL.Query().Get("after"),
		Before: r.URL.Query().Get("before"),
		Limit:  limit,
	}
}

// writeChatError maps chat package errors to RFC 7807 problem responses.
func (s *Server) writeChatError(w http.ResponseWriter, r *http.Request, err error) {
	var ve *chat.ValidationError
	if errors.As(err, &ve) {
		s.writeProblem(w, ProblemValidationInvalidParameter(ve.Field, ve.Message))
		return
	}
	if errors.Is(err, chat.ErrConversationNotFound) {
		s.writeProblem(w, ProblemResourceNotFound("Conversation", r.PathValue("id")))
		return
	}
	if errors.Is(err, chat.ErrMessageNotFound) {
		s.writeProblem(w, ProblemResourceNotFound("Message", r.PathValue("msgId")))
		return
	}
	if errors.Is(err, chat.ErrAccessDenied) {
		s.writeProblem(w, ProblemResourceNotFound("Conversation", r.PathValue("id")))
		return
	}
	s.writeProblem(w, ProblemServerInternal(err))
}

// ============================================================================
// POST /api/v1/conversations — Create conversation
// ============================================================================

func (s *Server) handleChatCreateConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	var req chat.CreateConversationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	conv, err := svc.CreateConversation(getUserID(r), req)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusCreated, conv)
}

// ============================================================================
// GET /api/v1/conversations — List conversations
// ============================================================================

func (s *Server) handleChatListConversations(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	cursor := parseChatCursor(r)
	search := r.URL.Query().Get("search")
	includeArchived := r.URL.Query().Get("include_archived") == "true"

	var result *chat.PagedResult[chat.ConversationMeta]
	var err error

	if search != "" {
		result, err = svc.SearchConversations(getUserID(r), search, cursor)
	} else {
		result, err = svc.ListConversations(getUserID(r), cursor, includeArchived)
	}

	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, result)
}

// ============================================================================
// GET /api/v1/conversations/{id} — Get conversation with messages
// ============================================================================

func (s *Server) handleChatGetConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	conv, messages, err := svc.GetConversation(getUserID(r), convID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	// Return conversation with embedded messages
	type conversationWithMessages struct {
		*chat.Conversation
		Messages []*chat.Message `json:"messages"`
	}

	s.writeJSON(w, http.StatusOK, conversationWithMessages{
		Conversation: conv,
		Messages:     messages,
	})
}

// ============================================================================
// PATCH /api/v1/conversations/{id} — Update conversation
// ============================================================================

func (s *Server) handleChatUpdateConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")

	var req chat.UpdateConversationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	conv, err := svc.UpdateConversation(getUserID(r), convID, req)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, conv)
}

// ============================================================================
// DELETE /api/v1/conversations/{id} — Soft delete conversation
// ============================================================================

func (s *Server) handleChatDeleteConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")

	if err := svc.DeleteConversation(getUserID(r), convID); err != nil {
		s.writeChatError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
