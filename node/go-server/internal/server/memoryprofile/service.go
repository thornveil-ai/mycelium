// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package memoryprofile provides the memory-profile HTTP handlers as a
// standalone service, extracted from the monolithic server package.
package memoryprofile

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/storage"
)

// maxRequestBodySize is the maximum size for request body to prevent DoS (1 MB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// UpdateMemoryProfileV1Request represents the request to update memory profile sections.
type UpdateMemoryProfileV1Request struct {
	Sections map[string]string `json:"sections"`
}

// MemoryProfileV1Response represents a memory profile in API responses.
type MemoryProfileV1Response struct {
	Sections    map[string]string `json:"sections"`
	LastUpdated string            `json:"last_updated"`
}

// =============================================================================
// SERVICE
// =============================================================================

// Service holds the dependencies for memory-profile handlers.
type Service struct {
	memoryProfileStore *storage.MemoryProfileStore
}

// NewService creates a new memory-profile service.
func NewService(store *storage.MemoryProfileStore) *Service {
	return &Service{memoryProfileStore: store}
}

// RegisterRoutes registers all memory-profile routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/memory/profile", svc.handleGetMemoryProfileV1)
	mux.HandleFunc("PUT /v1/memory/profile", svc.handleUpdateMemoryProfileV1)
	mux.HandleFunc("DELETE /v1/memory/profile", svc.handleDeleteMemoryProfileV1)

	mux.HandleFunc("GET /api/v1/memory/profile", svc.handleGetMemoryProfileV1)
	mux.HandleFunc("PUT /api/v1/memory/profile", svc.handleUpdateMemoryProfileV1)
	mux.HandleFunc("DELETE /api/v1/memory/profile", svc.handleDeleteMemoryProfileV1)
}

// =============================================================================
// HELPERS
// =============================================================================

// getMemoryProfileStoreV1 returns the memory profile store or writes an error
// if it is nil.
func (svc *Service) getMemoryProfileStoreV1(w http.ResponseWriter, r *http.Request) *storage.MemoryProfileStore {
	if svc.memoryProfileStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Memory profile storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.memoryProfileStore
}

func memoryProfileV1ToResponse(profile *storage.MemoryProfile) MemoryProfileV1Response {
	return MemoryProfileV1Response{
		Sections:    profile.Sections,
		LastUpdated: profile.LastUpdated.Format(time.RFC3339),
	}
}

// =============================================================================
// GET /v1/memory/profile - Get memory profile
// =============================================================================

func (svc *Service) handleGetMemoryProfileV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getMemoryProfileStoreV1(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)
	profile, err := store.Get(userID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, memoryProfileV1ToResponse(profile))
}

// =============================================================================
// PUT /v1/memory/profile - Update memory profile sections
// =============================================================================

func (svc *Service) handleUpdateMemoryProfileV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getMemoryProfileStoreV1(w, r)
	if store == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req UpdateMemoryProfileV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Sections == nil || len(req.Sections) == 0 {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("sections", "at least one section is required"))
		return
	}

	userID := httputil.GetUserID(r)
	profile, err := store.Update(userID, req.Sections)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, memoryProfileV1ToResponse(profile))
}

// =============================================================================
// DELETE /v1/memory/profile - Reset memory profile to defaults
// =============================================================================

func (svc *Service) handleDeleteMemoryProfileV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getMemoryProfileStoreV1(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)
	if err := store.Reset(userID); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
