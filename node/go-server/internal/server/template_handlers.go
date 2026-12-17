// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// TEMPLATE STORE ACCESS
// ============================================================================

// getTemplateStore returns the template store from the server, or writes a 503 problem.
func (s *Server) getTemplateStore(w http.ResponseWriter) chat.TemplateStore {
	s.mu.RLock()
	store := s.templateStore
	s.mu.RUnlock()

	if store == nil {
		s.writeProblem(w, ProblemServerUnavailable("template service not configured"))
		return nil
	}
	return store
}

// writeTemplateError maps template package errors to RFC 7807 problem responses.
func (s *Server) writeTemplateError(w http.ResponseWriter, r *http.Request, err error) {
	var ve *chat.ValidationError
	if errors.As(err, &ve) {
		s.writeProblem(w, ProblemValidationInvalidParameter(ve.Field, ve.Message))
		return
	}
	if errors.Is(err, chat.ErrTemplateNotFound) {
		s.writeProblem(w, ProblemResourceNotFound("Template", r.PathValue("id")))
		return
	}
	if errors.Is(err, chat.ErrBuiltinTemplate) {
		s.writeProblem(w, &ProblemDetails{
			Type:   "urn:rigrun:error:resource:immutable",
			Title:  "Immutable Resource",
			Status: 403,
			Detail: "Built-in templates cannot be modified or deleted.",
		})
		return
	}
	if errors.Is(err, chat.ErrMissingVariable) {
		s.writeProblem(w, ProblemValidationInvalidParameter("variables", err.Error()))
		return
	}
	s.writeProblem(w, ProblemServerInternal(err))
}

// ============================================================================
// GET /api/v1/templates — List templates
// ============================================================================

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	templates, err := store.List()
	if err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, templates)
}

// ============================================================================
// GET /api/v1/templates/{id} — Get template
// ============================================================================

func (s *Server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	tmplID := r.PathValue("id")
	tmpl, err := store.Get(tmplID)
	if err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, tmpl)
}

// ============================================================================
// POST /api/v1/templates — Create template
// ============================================================================

func (s *Server) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	var tmpl chat.Template
	if err := json.NewDecoder(r.Body).Decode(&tmpl); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if err := chat.ValidateTemplate(&tmpl); err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	if err := store.Create(&tmpl); err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	userID := getUserID(r)
	log.Printf("AUDIT | action=create_template user=%s tmpl=%s name=%s", userID, tmpl.ID, tmpl.Name)

	s.writeJSON(w, http.StatusCreated, tmpl)
}

// ============================================================================
// PUT /api/v1/templates/{id} — Update template
// ============================================================================

func (s *Server) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	tmplID := r.PathValue("id")

	var tmpl chat.Template
	if err := json.NewDecoder(r.Body).Decode(&tmpl); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	tmpl.ID = tmplID

	if err := chat.ValidateTemplate(&tmpl); err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	if err := store.Update(&tmpl); err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	userID := getUserID(r)
	log.Printf("AUDIT | action=update_template user=%s tmpl=%s", userID, tmplID)

	s.writeJSON(w, http.StatusOK, tmpl)
}

// ============================================================================
// DELETE /api/v1/templates/{id} — Delete template
// ============================================================================

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	tmplID := r.PathValue("id")

	if err := store.Delete(tmplID); err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	userID := getUserID(r)
	log.Printf("AUDIT | action=delete_template user=%s tmpl=%s", userID, tmplID)

	w.WriteHeader(http.StatusNoContent)
}

// ============================================================================
// POST /api/v1/templates/{id}/render — Render template with variables
// ============================================================================

func (s *Server) handleRenderTemplate(w http.ResponseWriter, r *http.Request) {
	store := s.getTemplateStore(w)
	if store == nil {
		return
	}

	tmplID := r.PathValue("id")

	tmpl, err := store.Get(tmplID)
	if err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	var req struct {
		Variables map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.Variables == nil {
		req.Variables = make(map[string]string)
	}

	rendered, err := chat.RenderTemplate(tmpl, req.Variables)
	if err != nil {
		s.writeTemplateError(w, r, err)
		return
	}

	type renderResponse struct {
		TemplateID string `json:"template_id"`
		Rendered   string `json:"rendered"`
	}

	s.writeJSON(w, http.StatusOK, renderResponse{
		TemplateID: tmplID,
		Rendered:   rendered,
	})
}
