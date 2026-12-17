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

// =============================================================================
// REQUEST / RESPONSE TYPES (Stage 11 Wave 2)
// =============================================================================

// CreateTemplateV1Request represents the request to create a template.
type CreateTemplateV1Request struct {
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	SystemPrompt string   `json:"system_prompt"`
	Tags         []string `json:"tags,omitempty"`
}

// UpdateTemplateV1Request represents the request to update a template.
type UpdateTemplateV1Request struct {
	Title        string   `json:"title,omitempty"`
	Description  string   `json:"description,omitempty"`
	SystemPrompt string   `json:"system_prompt,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// TemplateV1Response represents a template in API responses.
type TemplateV1Response struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	SystemPrompt string   `json:"system_prompt"`
	Tags         []string `json:"tags,omitempty"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

// UseTemplateV1Request represents the request to create a conversation from a template.
type UseTemplateV1Request struct {
	Model   string `json:"model,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getTemplateStoreV1 safely returns the Stage 11 template store or writes an error.
func (s *Server) getTemplateStoreV1(w http.ResponseWriter, r *http.Request) *storage.TemplateStore {
	s.mu.RLock()
	store := s.templateStoreV1
	s.mu.RUnlock()

	if store == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Template storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return store
}

func templateV1ToResponse(t storage.Template) TemplateV1Response {
	return TemplateV1Response{
		ID:           t.ID,
		Title:        t.Title,
		Description:  t.Description,
		SystemPrompt: t.SystemPrompt,
		Tags:         t.Tags,
		CreatedAt:    t.CreatedAt.Format(time.RFC3339),
		UpdatedAt:    t.UpdatedAt.Format(time.RFC3339),
	}
}

// =============================================================================
// GET /v1/templates - List templates
// =============================================================================

func (s *Server) handleListTemplatesV1(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStoreV1(w, r)
	if store == nil {
		return
	}

	userID := getUserID(r)
	query := r.URL.Query().Get("search")

	var templates []storage.Template
	var err error

	if query != "" {
		templates, err = store.Search(userID, query)
	} else {
		templates, err = store.List(userID)
	}

	if err != nil {
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	items := make([]TemplateV1Response, 0, len(templates))
	for _, t := range templates {
		items = append(items, templateV1ToResponse(t))
	}

	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"templates": items,
		"total":     len(items),
	})
}

// =============================================================================
// POST /v1/templates - Create template
// =============================================================================

func (s *Server) handleCreateTemplateV1(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStoreV1(w, r)
	if store == nil {
		return
	}

	var req CreateTemplateV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.Title == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("title", "title is required"))
		return
	}
	if req.SystemPrompt == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("system_prompt", "system_prompt is required"))
		return
	}

	userID := getUserID(r)
	tmpl := &storage.Template{
		Title:        req.Title,
		Description:  req.Description,
		SystemPrompt: req.SystemPrompt,
		Tags:         req.Tags,
		UserID:       userID,
	}

	if err := store.Create(tmpl); err != nil {
		var tmplErr *storage.TemplateError
		if errors.As(err, &tmplErr) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   tmplErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	s.writeJSON(w, http.StatusCreated, templateV1ToResponse(*tmpl))
}

// =============================================================================
// PUT /v1/templates/{id} - Update template
// =============================================================================

func (s *Server) handleUpdateTemplateV1(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "template ID is required"))
		return
	}

	existing, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrTemplateNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Template", id))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	var req UpdateTemplateV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	// Apply partial updates
	if req.Title != "" {
		existing.Title = req.Title
	}
	if req.Description != "" {
		existing.Description = req.Description
	}
	if req.SystemPrompt != "" {
		existing.SystemPrompt = req.SystemPrompt
	}
	if req.Tags != nil {
		existing.Tags = req.Tags
	}

	if err := store.Update(existing); err != nil {
		var tmplErr *storage.TemplateError
		if errors.As(err, &tmplErr) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   tmplErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	s.writeJSON(w, http.StatusOK, templateV1ToResponse(*existing))
}

// =============================================================================
// DELETE /v1/templates/{id} - Delete template
// =============================================================================

func (s *Server) handleDeleteTemplateV1(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "template ID is required"))
		return
	}

	if err := store.Delete(id); err != nil {
		if errors.Is(err, storage.ErrTemplateNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Template", id))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// POST /v1/templates/{id}/use - Create conversation from template
// =============================================================================

func (s *Server) handleUseTemplateV1(w http.ResponseWriter, r *http.Request) {
	tmplStore := s.getTemplateStoreV1(w, r)
	if tmplStore == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "template ID is required"))
		return
	}

	tmpl, err := tmplStore.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrTemplateNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Template", id))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	var req UseTemplateV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// Allow empty body
		req = UseTemplateV1Request{}
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	summary := req.Summary
	if summary == "" {
		summary = tmpl.Title
	}

	now := time.Now()
	conv := &storage.StoredConversation{
		Summary:   summary,
		Model:     req.Model,
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []storage.StoredMessage{
			{
				ID:        "system_" + tmpl.ID,
				Role:      "system",
				Content:   tmpl.SystemPrompt,
				Timestamp: now,
			},
		},
	}

	convID, err := convStore.Save(conv)
	if err != nil {
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	s.writeJSON(w, http.StatusCreated, ConversationResponse{
		ID:           convID,
		Summary:      conv.Summary,
		Model:        conv.Model,
		CreatedAt:    conv.CreatedAt,
		UpdatedAt:    conv.UpdatedAt,
		MessageCount: len(conv.Messages),
	})
}
