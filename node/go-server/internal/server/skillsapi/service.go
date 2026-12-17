// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package skillsapi provides the extracted Skills v1 HTTP service.
package skillsapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/skills"
	"github.com/jeranaias/mycelium/internal/storage"
)

// maxRequestBodySize is the maximum size for request bodies (1 MB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// SERVICE
// =============================================================================

// Service provides Skills v1 HTTP handlers.
type Service struct {
	skillsStore    *storage.SkillStore
	skillsRegistry *skills.Registry
}

// NewService creates a new Skills v1 service.
func NewService(store *storage.SkillStore, registry *skills.Registry) *Service {
	return &Service{
		skillsStore:    store,
		skillsRegistry: registry,
	}
}

// RegisterRoutes registers all Skills v1 routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	// Static paths must be registered before parameterized ones so that
	// /v1/skills/categories and /v1/skills/active don't get swallowed by {id}.
	mux.HandleFunc("GET /v1/skills/categories", svc.handleListSkillTagsV1)
	mux.HandleFunc("GET /v1/skills/active", svc.handleListActiveSkillsV1)
	mux.HandleFunc("GET /v1/skills", svc.handleListSkillsV1)
	mux.HandleFunc("GET /v1/skills/{id}", svc.handleGetSkillV1)
	mux.HandleFunc("POST /v1/skills", svc.handleCreateSkillV1)
	mux.HandleFunc("PUT /v1/skills/{id}", svc.handleUpdateSkillV1)
	mux.HandleFunc("DELETE /v1/skills/{id}", svc.handleDeleteSkillV1)
	mux.HandleFunc("POST /v1/skills/{id}/toggle", svc.handleToggleSkillV1)

	mux.HandleFunc("GET /api/v1/skills/categories", svc.handleListSkillTagsV1)
	mux.HandleFunc("GET /api/v1/skills/active", svc.handleListActiveSkillsV1)
	mux.HandleFunc("GET /api/v1/skills", svc.handleListSkillsV1)
	mux.HandleFunc("GET /api/v1/skills/{id}", svc.handleGetSkillV1)
	mux.HandleFunc("POST /api/v1/skills", svc.handleCreateSkillV1)
	mux.HandleFunc("PUT /api/v1/skills/{id}", svc.handleUpdateSkillV1)
	mux.HandleFunc("DELETE /api/v1/skills/{id}", svc.handleDeleteSkillV1)
	mux.HandleFunc("POST /api/v1/skills/{id}/toggle", svc.handleToggleSkillV1)
}

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateSkillV1Request represents the request to create a skill.
type CreateSkillV1Request struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// UpdateSkillV1Request represents the request to update a skill.
type UpdateSkillV1Request struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
}

// SkillV1Response represents a skill in API responses.
type SkillV1Response struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body,omitempty"`
	Enabled     bool     `json:"enabled"`
	BuiltIn     bool     `json:"built_in"`
	Tags        []string `json:"tags,omitempty"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getSkillStoreV1 returns the skill store or writes an error if it is nil.
func (svc *Service) getSkillStoreV1(w http.ResponseWriter, r *http.Request) *storage.SkillStore {
	if svc.skillsStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Skill storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.skillsStore
}

func skillV1ToResponse(sk storage.Skill) SkillV1Response {
	return SkillV1Response{
		ID:          sk.ID,
		Name:        sk.Name,
		Description: sk.Description,
		Body:        sk.Body,
		Enabled:     sk.Enabled,
		BuiltIn:     sk.BuiltIn,
		Tags:        sk.Tags,
		CreatedAt:   sk.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   sk.UpdatedAt.Format(time.RFC3339),
	}
}

// =============================================================================
// GET /v1/skills/{id} - Get skill by ID (with full body)
// =============================================================================

func (svc *Service) handleGetSkillV1(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "skill ID is required"))
		return
	}

	// Try the storage-backed store first (user + built-in skills)
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	sk, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrSkillNotFound) {
			// Fall back to the in-memory registry (embedded .md skills)
			if svc.skillsRegistry != nil {
				if embedded := svc.skillsRegistry.Get(id); embedded != nil {
					httputil.WriteJSON(w, http.StatusOK, SkillV1Response{
						ID:          embedded.ID,
						Name:        embedded.Name,
						Description: embedded.Description,
						Body:        embedded.Body,
						BuiltIn:     true,
						Enabled:     true,
					})
					return
				}
			}
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Skill", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// If the stored skill has no body, try enriching from the registry
	resp := skillV1ToResponse(*sk)
	if resp.Body == "" && svc.skillsRegistry != nil {
		if embedded := svc.skillsRegistry.Get(id); embedded != nil {
			resp.Body = embedded.Body
		}
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// =============================================================================
// GET /v1/skills - List skills
// =============================================================================

func (svc *Service) handleListSkillsV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)
	query := r.URL.Query().Get("search")

	var storedSkills []storage.Skill
	var err error

	if query != "" {
		storedSkills, err = store.Search(userID, query)
	} else {
		storedSkills, err = store.List(userID)
	}

	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Optional category (tag) filter
	category := r.URL.Query().Get("category")
	if category != "" {
		filtered := storedSkills[:0]
		for _, sk := range storedSkills {
			for _, tag := range sk.Tags {
				if strings.EqualFold(tag, category) {
					filtered = append(filtered, sk)
					break
				}
			}
		}
		storedSkills = filtered
	}

	// Grab the registry for body enrichment
	reg := svc.skillsRegistry

	items := make([]SkillV1Response, 0, len(storedSkills))
	for _, sk := range storedSkills {
		resp := skillV1ToResponse(sk)
		// Enrich empty bodies from the embedded registry (same as GET single)
		if resp.Body == "" && reg != nil {
			if embedded := reg.Get(sk.ID); embedded != nil {
				resp.Body = embedded.Body
			}
		}
		items = append(items, resp)
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"skills": items,
		"total":  len(items),
	})
}

// =============================================================================
// POST /v1/skills - Create skill
// =============================================================================

func (svc *Service) handleCreateSkillV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req CreateSkillV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Name == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("name", "name is required"))
		return
	}

	userID := httputil.GetUserID(r)
	skill := &storage.Skill{
		Name:        req.Name,
		Description: req.Description,
		Body:        req.Body,
		Enabled:     true,
		Tags:        req.Tags,
		UserID:      userID,
	}

	if err := store.Create(skill); err != nil {
		var skillErr *storage.SkillError
		if errors.As(err, &skillErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   skillErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, skillV1ToResponse(*skill))
}

// =============================================================================
// PUT /v1/skills/{id} - Update skill
// =============================================================================

func (svc *Service) handleUpdateSkillV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "skill ID is required"))
		return
	}

	existing, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrSkillNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Skill", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req UpdateSkillV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Apply partial updates
	if req.Name != "" {
		existing.Name = req.Name
	}
	if req.Description != "" {
		existing.Description = req.Description
	}
	if req.Body != "" {
		existing.Body = req.Body
	}
	if req.Tags != nil {
		existing.Tags = req.Tags
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}

	if err := store.Update(existing); err != nil {
		var skillErr *storage.SkillError
		if errors.As(err, &skillErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   skillErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, skillV1ToResponse(*existing))
}

// =============================================================================
// DELETE /v1/skills/{id} - Delete skill
// =============================================================================

func (svc *Service) handleDeleteSkillV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "skill ID is required"))
		return
	}

	if err := store.Delete(id); err != nil {
		if errors.Is(err, storage.ErrSkillNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Skill", id))
			return
		}
		if errors.Is(err, storage.ErrSkillBuiltIn) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Forbidden",
				Status:   http.StatusForbidden,
				Detail:   "Cannot delete a built-in skill",
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// POST /v1/skills/{id}/toggle - Toggle skill enabled/disabled
// =============================================================================

func (svc *Service) handleToggleSkillV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "skill ID is required"))
		return
	}

	skill, err := store.ToggleEnabled(id)
	if err != nil {
		if errors.Is(err, storage.ErrSkillNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Skill", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, skillV1ToResponse(*skill))
}

// =============================================================================
// GET /v1/skills/categories - List distinct tags (categories)
// =============================================================================

func (svc *Service) handleListSkillTagsV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)
	tags, err := store.Tags(userID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"categories": tags,
		"total":      len(tags),
	})
}

// =============================================================================
// GET /v1/skills/active - List enabled skills only
// =============================================================================

func (svc *Service) handleListActiveSkillsV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getSkillStoreV1(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)
	enabledSkills, err := store.ListEnabled(userID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	reg := svc.skillsRegistry

	items := make([]SkillV1Response, 0, len(enabledSkills))
	for _, sk := range enabledSkills {
		resp := skillV1ToResponse(sk)
		if resp.Body == "" && reg != nil {
			if embedded := reg.Get(sk.ID); embedded != nil {
				resp.Body = embedded.Body
			}
		}
		items = append(items, resp)
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"skills": items,
		"total":  len(items),
	})
}
