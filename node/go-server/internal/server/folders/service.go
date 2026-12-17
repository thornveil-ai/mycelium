// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package folders implements the folder management HTTP handlers for RigRun.
package folders

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/storage"
)

// maxRequestBodySize is the maximum allowed request body size (1 MiB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// SERVICE
// =============================================================================

// Service handles folder CRUD operations.
type Service struct {
	folderStore       *storage.FolderStore
	conversationStore *storage.ConversationStore
}

// NewService creates a new folder service.
func NewService(folders *storage.FolderStore, conversations *storage.ConversationStore) *Service {
	return &Service{
		folderStore:       folders,
		conversationStore: conversations,
	}
}

// RegisterRoutes registers all folder routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	// Primary routes
	mux.HandleFunc("GET /v1/folders", svc.handleListFolders)
	mux.HandleFunc("POST /v1/folders", svc.handleCreateFolder)
	mux.HandleFunc("POST /v1/folders/reorder", svc.handleReorderFolders)
	mux.HandleFunc("PUT /v1/folders/{id}", svc.handleUpdateFolder)
	mux.HandleFunc("DELETE /v1/folders/{id}", svc.handleDeleteFolder)

	// Alias: frontend uses /api/v1/ prefix for folders
	mux.HandleFunc("GET /api/v1/folders", svc.handleListFolders)
	mux.HandleFunc("POST /api/v1/folders", svc.handleCreateFolder)
	mux.HandleFunc("POST /api/v1/folders/reorder", svc.handleReorderFolders)
	mux.HandleFunc("PUT /api/v1/folders/{id}", svc.handleUpdateFolder)
	mux.HandleFunc("DELETE /api/v1/folders/{id}", svc.handleDeleteFolder)
}

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateFolderRequest represents the request to create a folder.
type CreateFolderRequest struct {
	Name     string `json:"name"`
	ParentID string `json:"parent_id,omitempty"`
	Color    string `json:"color,omitempty"`
}

// UpdateFolderRequest represents the request to update a folder.
type UpdateFolderRequest struct {
	Name     string  `json:"name,omitempty"`
	ParentID *string `json:"parent_id,omitempty"`
	Color    *string `json:"color,omitempty"`
}

// ReorderFoldersRequest represents the request to reorder folders.
type ReorderFoldersRequest struct {
	IDs []string `json:"ids"`
}

// FolderResponse represents a folder in API responses.
type FolderResponse struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	ParentID  string           `json:"parent_id,omitempty"`
	Color     string           `json:"color,omitempty"`
	SortOrder int              `json:"sort_order"`
	CreatedAt string           `json:"created_at"`
	UpdatedAt string           `json:"updated_at"`
	Children  []FolderResponse `json:"children,omitempty"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getFolderStore returns the folder store or writes an error if nil.
func (svc *Service) getFolderStore(w http.ResponseWriter, r *http.Request) *storage.FolderStore {
	if svc.folderStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Folder storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.folderStore
}

// getConvStore returns the conversation store or writes an error if nil.
func (svc *Service) getConvStore(w http.ResponseWriter, r *http.Request) *storage.ConversationStore {
	if svc.conversationStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Conversation storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.conversationStore
}

func folderToResponse(f storage.Folder) FolderResponse {
	return FolderResponse{
		ID:        f.ID,
		Name:      f.Name,
		ParentID:  f.ParentID,
		Color:     f.Color,
		SortOrder: f.SortOrder,
		CreatedAt: f.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt: f.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func folderTreeToResponse(tree []storage.FolderTree) []FolderResponse {
	if len(tree) == 0 {
		return []FolderResponse{}
	}
	result := make([]FolderResponse, 0, len(tree))
	for _, t := range tree {
		resp := folderToResponse(t.Folder)
		resp.Children = folderTreeToResponse(t.Children)
		result = append(result, resp)
	}
	return result
}

// =============================================================================
// GET /v1/folders - List folders as tree
// =============================================================================

func (svc *Service) handleListFolders(w http.ResponseWriter, r *http.Request) {
	store := svc.getFolderStore(w, r)
	if store == nil {
		return
	}

	userID := httputil.GetUserID(r)

	tree, err := store.ListTree(userID)
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Internal Server Error",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to list folders",
			Instance: r.URL.Path,
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"folders": folderTreeToResponse(tree),
	})
}

// =============================================================================
// POST /v1/folders - Create folder
// =============================================================================

func (svc *Service) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	store := svc.getFolderStore(w, r)
	if store == nil {
		return
	}

	var req CreateFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Name == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("name", "name is required"))
		return
	}

	userID := httputil.GetUserID(r)
	folder := &storage.Folder{
		Name:     req.Name,
		ParentID: req.ParentID,
		Color:    req.Color,
		UserID:   userID,
	}

	if err := store.Create(folder); err != nil {
		var folderErr *storage.FolderError
		if errors.As(err, &folderErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   folderErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, folderToResponse(*folder))
}

// =============================================================================
// PUT /v1/folders/{id} - Update folder
// =============================================================================

func (svc *Service) handleUpdateFolder(w http.ResponseWriter, r *http.Request) {
	store := svc.getFolderStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "folder ID is required"))
		return
	}

	existing, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrFolderNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Folder", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	var req UpdateFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Apply partial updates
	if req.Name != "" {
		existing.Name = req.Name
	}
	if req.ParentID != nil {
		existing.ParentID = *req.ParentID
	}
	if req.Color != nil {
		existing.Color = *req.Color
	}

	if err := store.Update(existing); err != nil {
		var folderErr *storage.FolderError
		if errors.As(err, &folderErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   folderErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, folderToResponse(*existing))
}

// =============================================================================
// DELETE /v1/folders/{id} - Delete folder
// =============================================================================

func (svc *Service) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	store := svc.getFolderStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "folder ID is required"))
		return
	}

	force := r.URL.Query().Get("force") == "true"

	// Check if folder has conversations
	convStore := svc.getConvStore(w, r)
	if convStore == nil {
		return
	}

	metas, err := convStore.List()
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	hasConversations := false
	for _, meta := range metas {
		if meta.FolderID == id {
			hasConversations = true
			break
		}
	}

	if hasConversations {
		if !force {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   "Folder contains conversations. Use ?force=true to move conversations to root and delete.",
				Instance: r.URL.Path,
			})
			return
		}

		// Move conversations to root (clear folder_id)
		for _, meta := range metas {
			if meta.FolderID == id {
				_, updateErr := convStore.UpdateConversation(meta.ID, map[string]interface{}{
					"folder_id": "",
				})
				if updateErr != nil {
					httputil.WriteProblem(w, httputil.ProblemServerInternal(updateErr))
					return
				}
			}
		}
	}

	if err := store.Delete(id); err != nil {
		if errors.Is(err, storage.ErrFolderNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Folder", id))
			return
		}
		var folderErr *storage.FolderError
		if errors.As(err, &folderErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   folderErr.Message,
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
// POST /v1/folders/reorder - Reorder folders
// =============================================================================

func (svc *Service) handleReorderFolders(w http.ResponseWriter, r *http.Request) {
	store := svc.getFolderStore(w, r)
	if store == nil {
		return
	}

	var req ReorderFoldersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if len(req.IDs) == 0 {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("ids", "at least one folder ID is required"))
		return
	}

	if err := store.Reorder(req.IDs); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Bad Request",
			Status:   http.StatusBadRequest,
			Detail:   err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}
