// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jeranaias/mycelium/internal/security/audit"
	"github.com/jeranaias/mycelium/internal/storage"
)

// =============================================================================
// RESPONSE / REQUEST TYPES
// =============================================================================

// ConversationResponse represents a conversation in API responses.
type ConversationResponse struct {
	ID           string     `json:"id"`
	Summary      string     `json:"summary"`
	Model        string     `json:"model"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	MessageCount int        `json:"message_count"`
	Pinned       bool       `json:"pinned,omitempty"`
	PinOrder     int        `json:"pin_order,omitempty"`
	Archived     bool       `json:"archived,omitempty"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	TotalCost    float64    `json:"total_cost,omitempty"`
	TokensUsed   int        `json:"tokens_used,omitempty"`
	FolderID     string     `json:"folder_id,omitempty"`
}

// CreateConversationRequest represents the request to create a conversation.
type CreateConversationRequest struct {
	Summary string `json:"summary,omitempty"`
	Model   string `json:"model,omitempty"`
}

// UpdateConversationRequest represents the request to update a conversation.
// Used for both PUT (full update) and PATCH (partial update).
type UpdateConversationRequest struct {
	Summary  string   `json:"summary,omitempty"`
	Pinned   *bool    `json:"pinned,omitempty"`
	PinOrder *int     `json:"pin_order,omitempty"`
	Archived *bool    `json:"archived,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	FolderID *string  `json:"folder_id,omitempty"`
}

// ForkConversationRequest represents the request to fork a conversation.
type ForkConversationRequest struct {
	AtMessageID string `json:"at_message_id,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// BulkOperationRequest represents a bulk operation on multiple conversations.
type BulkOperationRequest struct {
	Action string   `json:"action"` // "archive", "delete", "unarchive", "restore"
	IDs    []string `json:"ids"`
}

// BulkOperationResponse represents the result of a bulk operation.
type BulkOperationResponse struct {
	Action       string `json:"action"`
	Requested    int    `json:"requested"`
	Succeeded    int    `json:"succeeded"`
	Failed       int    `json:"failed"`
}

// SearchResultResponse wraps a search result with score and highlight.
type SearchResultResponse struct {
	ConversationResponse
	Score     float64 `json:"score"`
	Highlight string  `json:"highlight,omitempty"`
}

// =============================================================================
// HELPER: CONVERT STORED CONVERSATION TO RESPONSE
// =============================================================================

func convToResponse(conv *storage.StoredConversation) ConversationResponse {
	return ConversationResponse{
		ID:           conv.ID,
		Summary:      conv.Summary,
		Model:        conv.Model,
		CreatedAt:    conv.CreatedAt,
		UpdatedAt:    conv.UpdatedAt,
		MessageCount: len(conv.Messages),
		Pinned:       conv.Pinned,
		PinOrder:     conv.PinOrder,
		Archived:     conv.Archived,
		DeletedAt:    conv.DeletedAt,
		Tags:         conv.Tags,
		TotalCost:    conv.TotalCost,
		TokensUsed:   conv.TokensUsed,
		FolderID:     conv.FolderID,
	}
}

func metaToResponse(meta storage.ConversationMeta) ConversationResponse {
	return ConversationResponse{
		ID:           meta.ID,
		Summary:      meta.Summary,
		Model:        meta.Model,
		CreatedAt:    meta.CreatedAt,
		UpdatedAt:    meta.UpdatedAt,
		MessageCount: meta.MessageCount,
		Pinned:       meta.Pinned,
		PinOrder:     meta.PinOrder,
		Archived:     meta.Archived,
		DeletedAt:    meta.DeletedAt,
		Tags:         meta.Tags,
		TotalCost:    meta.TotalCost,
		TokensUsed:   meta.TokensUsed,
		FolderID:     meta.FolderID,
	}
}

// getConvStore safely returns the conversation store or writes an error.
func (s *Server) getConvStore(w http.ResponseWriter, r *http.Request) *storage.ConversationStore {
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
		return nil
	}
	return convStore
}

// =============================================================================
// GET /v1/conversations - List with pagination, sort, filter
// =============================================================================

// handleListConversations handles GET /v1/conversations.
// Query params: page, limit, sort (recent/alpha/cost/tokens), direction (asc/desc),
// search, archived (true/false).
func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	// Build list options from query params
	opts := storage.ListOptions{
		Page:      clamp(parseIntParam(r, "page", 1), 1, 10000),
		Limit:     clamp(parseIntParam(r, "limit", 20), 1, 100),
		Sort:      r.URL.Query().Get("sort"),
		Direction: r.URL.Query().Get("direction"),
		Search:    r.URL.Query().Get("search"),
	}

	// Also support per_page for backward compatibility
	if r.URL.Query().Get("per_page") != "" {
		opts.Limit = clamp(parseIntParam(r, "per_page", 20), 1, 100)
	}

	// Parse archived filter
	if archStr := r.URL.Query().Get("archived"); archStr != "" {
		archived := archStr == "true"
		opts.Archived = &archived
	}

	result, err := convStore.ListConversations(opts)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to retrieve conversations",
			Instance: r.URL.Path,
		})
		return
	}

	// Convert to response format
	items := make([]ConversationResponse, 0, len(result.Items))
	for _, meta := range result.Items {
		items = append(items, metaToResponse(meta))
	}

	s.writeJSON(w, http.StatusOK, PaginatedResponse{
		Items:      items,
		Total:      result.Total,
		Page:       result.Page,
		PerPage:    result.Limit,
		TotalPages: result.TotalPages,
	})
}

// =============================================================================
// GET /v1/conversations/search - Full-text search
// =============================================================================

// handleSearchConversations handles GET /v1/conversations/search.
// Query params: q (search query), limit.
// Searches title AND message content. Returns scored results with highlights.
func (s *Server) handleSearchConversations(w http.ResponseWriter, r *http.Request) {
	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	q := r.URL.Query().Get("q")
	limit := clamp(parseIntParam(r, "limit", 20), 1, 100)

	// Audit log the search (sanitize query to prevent log injection).
	audit.LogEvent("", "conversation.search", map[string]string{
		"query": sanitizeLogValue(q),
	})

	if q == "" {
		// Empty query returns all conversations with pagination
		page := clamp(parseIntParam(r, "page", 1), 1, 10000)
		result, err := convStore.ListConversations(storage.ListOptions{
			Page:  page,
			Limit: limit,
		})
		if err != nil {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Internal Server Error",
				Status:   http.StatusInternalServerError,
				Detail:   "Failed to search conversations",
				Instance: r.URL.Path,
			})
			return
		}

		items := make([]ConversationResponse, 0, len(result.Items))
		for _, meta := range result.Items {
			items = append(items, metaToResponse(meta))
		}

		s.writeJSON(w, http.StatusOK, PaginatedResponse{
			Items:      items,
			Total:      result.Total,
			Page:       result.Page,
			PerPage:    result.Limit,
			TotalPages: result.TotalPages,
		})
		return
	}

	// Full-text search
	results, err := convStore.SearchConversations(q, limit)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to search conversations",
			Instance: r.URL.Path,
		})
		return
	}

	// Audit result count
	audit.LogEvent("", "conversation.search", map[string]string{
		"query":        q,
		"result_count": strconv.Itoa(len(results)),
	})

	// Convert to response
	items := make([]SearchResultResponse, 0, len(results))
	for _, sr := range results {
		items = append(items, SearchResultResponse{
			ConversationResponse: metaToResponse(sr.ConversationMeta),
			Score:                sr.Score,
			Highlight:            sr.Highlight,
		})
	}

	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"items": items,
		"total": len(items),
		"query": q,
	})
}

// =============================================================================
// POST /v1/conversations - Create conversation
// =============================================================================

// handleCreateConversation handles POST /v1/conversations.
func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req CreateConversationRequest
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

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv := &storage.StoredConversation{
		Summary:   req.Summary,
		Model:     req.Model,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Messages:  []storage.StoredMessage{},
	}

	id, err := convStore.Save(conv)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to create conversation",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusCreated, ConversationResponse{
		ID:           id,
		Summary:      conv.Summary,
		Model:        conv.Model,
		CreatedAt:    conv.CreatedAt,
		UpdatedAt:    conv.UpdatedAt,
		MessageCount: 0,
	})
}

// =============================================================================
// GET /v1/conversations/{id} - Get conversation
// =============================================================================

// handleGetConversation handles GET /v1/conversations/{id}.
func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.Load(id)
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

	s.writeJSON(w, http.StatusOK, convToResponse(conv))
}

// =============================================================================
// PUT /v1/conversations/{id} - Full update (legacy)
// =============================================================================

// handleUpdateConversation handles PUT /v1/conversations/{id}.
func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	var req UpdateConversationRequest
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

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.Load(id)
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

	// Update fields
	if req.Summary != "" {
		conv.Summary = req.Summary
	}
	if req.Pinned != nil {
		conv.Pinned = *req.Pinned
	}
	if req.Archived != nil {
		conv.Archived = *req.Archived
	}
	if req.Tags != nil {
		conv.Tags = req.Tags
	}
	if req.FolderID != nil {
		conv.FolderID = *req.FolderID
	}
	conv.UpdatedAt = time.Now()

	if _, err := convStore.Save(conv); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to update conversation",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusOK, convToResponse(conv))
}

// =============================================================================
// PATCH /v1/conversations/{id} - Partial update
// =============================================================================

// handlePatchConversation handles PATCH /v1/conversations/{id}.
// Body: partial update (title, pinned, archived, tags).
func (s *Server) handlePatchConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	// Parse raw JSON to get only the fields that were sent
	var rawUpdates map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&rawUpdates); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.UpdateConversation(id, rawUpdates)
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
			Detail:   "Failed to update conversation",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusOK, convToResponse(conv))
}

// =============================================================================
// DELETE /v1/conversations/{id} - Soft delete
// =============================================================================

// handleDeleteConversation handles DELETE /v1/conversations/{id}.
// Sets DeletedAt timestamp (soft delete), does not actually remove.
func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	err := convStore.SoftDelete(id)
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
			Detail:   "Failed to delete conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Audit log
	audit.LogEvent("", "conversation.delete", map[string]string{
		"conversation_id": id,
	})

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// POST /v1/conversations/{id}/restore - Restore soft-deleted
// =============================================================================

// handleRestoreConversation handles POST /v1/conversations/{id}/restore.
func (s *Server) handleRestoreConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	err := convStore.Restore(id)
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
			Detail:   "Failed to restore conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Audit log
	audit.LogEvent("", "conversation.restore", map[string]string{
		"conversation_id": id,
	})

	// Load and return the restored conversation
	conv, err := convStore.Load(id)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to load restored conversation",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusOK, convToResponse(conv))
}

// =============================================================================
// POST /v1/conversations/bulk - Bulk operations
// =============================================================================

// handleBulkConversationOperation handles POST /v1/conversations/bulk.
// Body: { "action": "archive|delete|unarchive|restore", "ids": [...] }
func (s *Server) handleBulkConversationOperation(w http.ResponseWriter, r *http.Request) {
	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req BulkOperationRequest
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

	// Validate action
	validActions := map[string]bool{
		"archive":   true,
		"delete":    true,
		"unarchive": true,
		"restore":   true,
	}
	if !validActions[req.Action] {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Action must be one of: archive, delete, unarchive, restore",
			Instance: r.URL.Path,
		})
		return
	}

	if len(req.IDs) == 0 {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "At least one conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	if len(req.IDs) > 1000 {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Bad Request",
			Status:   http.StatusBadRequest,
			Detail:   "Bulk operations are limited to 1000 IDs per request",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	succeeded, err := convStore.BulkOperation(req.IDs, req.Action)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to execute bulk operation",
			Instance: r.URL.Path,
		})
		return
	}

	// Audit log
	audit.LogEvent("", "conversation.bulk", map[string]string{
		"action": req.Action,
		"count":  fmt.Sprintf("%d", len(req.IDs)),
	})

	s.writeJSON(w, http.StatusOK, BulkOperationResponse{
		Action:    req.Action,
		Requested: len(req.IDs),
		Succeeded: succeeded,
		Failed:    len(req.IDs) - succeeded,
	})
}

// =============================================================================
// POST /v1/conversations/{id}/archive - Archive conversation
// =============================================================================

// handleArchiveConversation handles POST /v1/conversations/{id}/archive.
func (s *Server) handleArchiveConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.UpdateConversation(id, map[string]interface{}{
		"archived": true,
	})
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
			Detail:   "Failed to archive conversation",
			Instance: r.URL.Path,
		})
		return
	}

	// Audit log
	audit.LogEvent("", "conversation.archive", map[string]string{
		"conversation_id": id,
	})

	s.writeJSON(w, http.StatusOK, convToResponse(conv))
}

// =============================================================================
// POST /v1/conversations/{id}/fork - Fork conversation
// =============================================================================

// handleForkConversation handles POST /v1/conversations/{id}/fork.
func (s *Server) handleForkConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Conversation ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	var req ForkConversationRequest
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

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.Load(id)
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

	// Create fork
	fork := &storage.StoredConversation{
		Summary:   req.Summary,
		Model:     conv.Model,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Messages:  make([]storage.StoredMessage, 0),
	}

	// Copy messages up to the fork point
	if req.AtMessageID != "" {
		for _, msg := range conv.Messages {
			fork.Messages = append(fork.Messages, msg)
			if msg.ID == req.AtMessageID {
				break
			}
		}
	} else {
		fork.Messages = append(fork.Messages, conv.Messages...)
	}

	if fork.Summary == "" {
		fork.Summary = "Fork of " + conv.Summary
	}

	forkID, err := convStore.Save(fork)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to create fork",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusCreated, ConversationResponse{
		ID:           forkID,
		Summary:      fork.Summary,
		Model:        fork.Model,
		CreatedAt:    fork.CreatedAt,
		UpdatedAt:    fork.UpdatedAt,
		MessageCount: len(fork.Messages),
	})
}
