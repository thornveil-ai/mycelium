// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/storage"
)

// maxRequestBodySize is the IL5 security limit for request bodies (1 MiB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateProjectRequest represents the request body for creating a project.
type CreateProjectRequest struct {
	Name                string                  `json:"name"`
	Description         string                  `json:"description,omitempty"`
	Icon                string                  `json:"icon,omitempty"`
	Color               string                  `json:"color,omitempty"`
	ClassificationFloor string                  `json:"classification_floor,omitempty"`
	CustomInstructions  string                  `json:"custom_instructions,omitempty"`
	SystemPromptPrefix  string                  `json:"system_prompt_prefix,omitempty"`
	Settings            *ProjectSettingsRequest `json:"settings,omitempty"`
}

// UpdateProjectRequest represents the request body for updating a project.
type UpdateProjectRequest struct {
	Name                *string                 `json:"name,omitempty"`
	Description         *string                 `json:"description,omitempty"`
	Icon                *string                 `json:"icon,omitempty"`
	Color               *string                 `json:"color,omitempty"`
	ClassificationFloor *string                 `json:"classification_floor,omitempty"`
	CustomInstructions  *string                 `json:"custom_instructions,omitempty"`
	SystemPromptPrefix  *string                 `json:"system_prompt_prefix,omitempty"`
	Settings            *ProjectSettingsRequest `json:"settings,omitempty"`
}

// ProjectSettingsRequest represents settings in API requests.
type ProjectSettingsRequest struct {
	DefaultModel    *string `json:"default_model,omitempty"`
	ThinkingEnabled *bool   `json:"thinking_enabled,omitempty"`
	ToolsEnabled    *bool   `json:"tools_enabled,omitempty"`
	MaxTokens       *int    `json:"max_tokens,omitempty"`
}

// ProjectResponse represents a project in API responses.
type ProjectResponse struct {
	ID                  string                  `json:"id"`
	Name                string                  `json:"name"`
	Description         string                  `json:"description,omitempty"`
	Icon                string                  `json:"icon,omitempty"`
	Color               string                  `json:"color,omitempty"`
	ClassificationFloor string                  `json:"classification_floor"`
	CustomInstructions  string                  `json:"custom_instructions,omitempty"`
	SystemPromptPrefix  string                  `json:"system_prompt_prefix,omitempty"`
	Settings            ProjectSettingsResponse `json:"settings"`
	CreatedAt           string                  `json:"created_at"`
	UpdatedAt           string                  `json:"updated_at"`
	ArchivedAt          *string                 `json:"archived_at,omitempty"`
}

// ProjectSettingsResponse represents settings in API responses.
type ProjectSettingsResponse struct {
	DefaultModel    string `json:"default_model,omitempty"`
	ThinkingEnabled *bool  `json:"thinking_enabled,omitempty"`
	ToolsEnabled    *bool  `json:"tools_enabled,omitempty"`
	MaxTokens       *int   `json:"max_tokens,omitempty"`
}

// CreateDocumentRequest represents the request body for creating a document.
type CreateDocumentRequest struct {
	Name        string `json:"name"`
	Content     string `json:"content"`
	ContentType string `json:"content_type,omitempty"`
}

// UpdateDocumentRequest represents the request body for updating a document.
type UpdateDocumentRequest struct {
	Name        *string `json:"name,omitempty"`
	Content     *string `json:"content,omitempty"`
	ContentType *string `json:"content_type,omitempty"`
}

// DocumentResponse represents a document in API responses.
type DocumentResponse struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	Content     string `json:"content"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	IsEmbedded  bool   `json:"is_embedded"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ProjectContextResponse represents the assembled context preview.
type ProjectContextResponse struct {
	ProjectID          string `json:"project_id"`
	ProjectName        string `json:"project_name"`
	CustomInstructions string `json:"custom_instructions,omitempty"`
	SystemPromptPrefix string `json:"system_prompt_prefix,omitempty"`
	DocumentContext    string `json:"document_context,omitempty"`
	TotalDocuments     int    `json:"total_documents"`
	TotalSizeBytes     int64  `json:"total_size_bytes"`
}

// ProjectExportResponse represents a full project export.
type ProjectExportResponse struct {
	Project    ProjectResponse    `json:"project"`
	Documents  []DocumentResponse `json:"documents"`
	ExportedAt string             `json:"exported_at"`
	Version    string             `json:"version"`
}

// =============================================================================
// SERVICE
// =============================================================================

// Service handles all project and project-document HTTP operations.
type Service struct {
	projectStore    *storage.ProjectStore
	projectDocStore *storage.ProjectDocumentStore
	version         string
}

// NewService creates a new project service.
func NewService(projects *storage.ProjectStore, docs *storage.ProjectDocumentStore, version string) *Service {
	return &Service{
		projectStore:    projects,
		projectDocStore: docs,
		version:         version,
	}
}

// RegisterRoutes registers all project routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	for _, prefix := range []string{"/v1", "/api/v1"} {
		mux.HandleFunc("POST "+prefix+"/projects", svc.handleCreateProject)
		mux.HandleFunc("GET "+prefix+"/projects", svc.handleListProjects)
		mux.HandleFunc("GET "+prefix+"/projects/{id}", svc.handleGetProject)
		mux.HandleFunc("PUT "+prefix+"/projects/{id}", svc.handleUpdateProject)
		mux.HandleFunc("DELETE "+prefix+"/projects/{id}", svc.handleDeleteProject)
		mux.HandleFunc("POST "+prefix+"/projects/{id}/archive", svc.handleArchiveProject)
		mux.HandleFunc("POST "+prefix+"/projects/{id}/unarchive", svc.handleUnarchiveProject)
		mux.HandleFunc("GET "+prefix+"/projects/{id}/documents", svc.handleListProjectDocuments)
		mux.HandleFunc("POST "+prefix+"/projects/{id}/documents", svc.handleCreateProjectDocument)
		mux.HandleFunc("GET "+prefix+"/projects/{id}/documents/{docId}", svc.handleGetProjectDocument)
		mux.HandleFunc("PUT "+prefix+"/projects/{id}/documents/{docId}", svc.handleUpdateProjectDocument)
		mux.HandleFunc("DELETE "+prefix+"/projects/{id}/documents/{docId}", svc.handleDeleteProjectDocument)
		mux.HandleFunc("GET "+prefix+"/projects/{id}/context", svc.handleGetProjectContext)
		mux.HandleFunc("POST "+prefix+"/projects/{id}/export", svc.handleExportProject)
	}
}

// =============================================================================
// STORE ACCESSORS
// =============================================================================

// getProjectStore returns the project store or writes an error if nil.
func (svc *Service) getProjectStore(w http.ResponseWriter, r *http.Request) *storage.ProjectStore {
	if svc.projectStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Project storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.projectStore
}

// getProjectDocStore returns the project document store or writes an error if nil.
func (svc *Service) getProjectDocStore(w http.ResponseWriter, r *http.Request) *storage.ProjectDocumentStore {
	if svc.projectDocStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Project document storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.projectDocStore
}

// =============================================================================
// CONVERSION HELPERS
// =============================================================================

func projectToResponse(p storage.Project) ProjectResponse {
	resp := ProjectResponse{
		ID:                  p.ID,
		Name:                p.Name,
		Description:         p.Description,
		Icon:                p.Icon,
		Color:               p.Color,
		ClassificationFloor: p.ClassificationFloor,
		CustomInstructions:  p.CustomInstructions,
		SystemPromptPrefix:  p.SystemPromptPrefix,
		Settings: ProjectSettingsResponse{
			DefaultModel:    p.Settings.DefaultModel,
			ThinkingEnabled: p.Settings.ThinkingEnabled,
			ToolsEnabled:    p.Settings.ToolsEnabled,
			MaxTokens:       p.Settings.MaxTokens,
		},
		CreatedAt: p.CreatedAt.Format(time.RFC3339),
		UpdatedAt: p.UpdatedAt.Format(time.RFC3339),
	}
	if p.ArchivedAt != nil {
		ts := p.ArchivedAt.Format(time.RFC3339)
		resp.ArchivedAt = &ts
	}
	return resp
}

func documentToResponse(d storage.ProjectDocument) DocumentResponse {
	return DocumentResponse{
		ID:          d.ID,
		ProjectID:   d.ProjectID,
		Name:        d.Name,
		Content:     d.Content,
		ContentType: d.ContentType,
		SizeBytes:   d.SizeBytes,
		IsEmbedded:  d.IsEmbedded,
		CreatedAt:   d.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   d.UpdatedAt.Format(time.RFC3339),
	}
}

// =============================================================================
// POST /v1/projects - Create project
// =============================================================================

func (svc *Service) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	// IL5 SECURITY: Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req CreateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Name == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("name", "name is required"))
		return
	}

	classFloor := "unclassified"
	if req.ClassificationFloor != "" {
		classFloor = req.ClassificationFloor
	}

	project := &storage.Project{
		Name:                req.Name,
		Description:         req.Description,
		Icon:                req.Icon,
		Color:               req.Color,
		ClassificationFloor: classFloor,
		CustomInstructions:  req.CustomInstructions,
		SystemPromptPrefix:  req.SystemPromptPrefix,
	}

	if req.Settings != nil {
		project.Settings = storage.ProjectSettings{
			ThinkingEnabled: req.Settings.ThinkingEnabled,
			ToolsEnabled:    req.Settings.ToolsEnabled,
			MaxTokens:       req.Settings.MaxTokens,
		}
		if req.Settings.DefaultModel != nil {
			project.Settings.DefaultModel = *req.Settings.DefaultModel
		}
	}

	if err := store.Create(project); err != nil {
		var projErr *storage.ProjectError
		if errors.As(err, &projErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   projErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, projectToResponse(*project))
}

// =============================================================================
// GET /v1/projects - List all projects
// =============================================================================

func (svc *Service) handleListProjects(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	includeArchived := r.URL.Query().Get("include_archived") == "true"

	var projects []storage.Project
	var err error
	if includeArchived {
		projects, err = store.ListAll()
	} else {
		projects, err = store.List()
	}
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	responses := make([]ProjectResponse, 0, len(projects))
	for _, p := range projects {
		responses = append(responses, projectToResponse(p))
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"projects": responses,
		"total":    len(responses),
	})
}

// =============================================================================
// GET /v1/projects/{id} - Get project
// =============================================================================

func (svc *Service) handleGetProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	project, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", id))
			return
		}
		var projErr *storage.ProjectError
		if errors.As(err, &projErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   projErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, projectToResponse(*project))
}

// =============================================================================
// PUT /v1/projects/{id} - Update project
// =============================================================================

func (svc *Service) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	// IL5 SECURITY: Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	existing, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	var req UpdateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Apply partial updates
	if req.Name != nil {
		existing.Name = *req.Name
	}
	if req.Description != nil {
		existing.Description = *req.Description
	}
	if req.Icon != nil {
		existing.Icon = *req.Icon
	}
	if req.Color != nil {
		existing.Color = *req.Color
	}
	if req.ClassificationFloor != nil {
		existing.ClassificationFloor = *req.ClassificationFloor
	}
	if req.CustomInstructions != nil {
		existing.CustomInstructions = *req.CustomInstructions
	}
	if req.SystemPromptPrefix != nil {
		existing.SystemPromptPrefix = *req.SystemPromptPrefix
	}
	if req.Settings != nil {
		if req.Settings.DefaultModel != nil {
			existing.Settings.DefaultModel = *req.Settings.DefaultModel
		}
		if req.Settings.ThinkingEnabled != nil {
			existing.Settings.ThinkingEnabled = req.Settings.ThinkingEnabled
		}
		if req.Settings.ToolsEnabled != nil {
			existing.Settings.ToolsEnabled = req.Settings.ToolsEnabled
		}
		if req.Settings.MaxTokens != nil {
			existing.Settings.MaxTokens = req.Settings.MaxTokens
		}
	}

	if err := store.Update(existing); err != nil {
		var projErr *storage.ProjectError
		if errors.As(err, &projErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   projErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, projectToResponse(*existing))
}

// =============================================================================
// DELETE /v1/projects/{id} - Delete project
// =============================================================================

func (svc *Service) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	if err := store.Delete(id); err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// POST /v1/projects/{id}/archive - Archive project
// =============================================================================

func (svc *Service) handleArchiveProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	if err := store.Archive(id); err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", id))
			return
		}
		var projErr *storage.ProjectError
		if errors.As(err, &projErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   projErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	project, err := store.Get(id)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, projectToResponse(*project))
}

// =============================================================================
// POST /v1/projects/{id}/unarchive - Unarchive project
// =============================================================================

func (svc *Service) handleUnarchiveProject(w http.ResponseWriter, r *http.Request) {
	store := svc.getProjectStore(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	if err := store.Unarchive(id); err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", id))
			return
		}
		var projErr *storage.ProjectError
		if errors.As(err, &projErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   projErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	project, err := store.Get(id)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, projectToResponse(*project))
}

// =============================================================================
// GET /v1/projects/{id}/documents - List project documents
// =============================================================================

func (svc *Service) handleListProjectDocuments(w http.ResponseWriter, r *http.Request) {
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	if projectID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	// Verify project exists
	projStore := svc.getProjectStore(w, r)
	if projStore == nil {
		return
	}
	if _, err := projStore.Get(projectID); err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", projectID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	docs, err := docStore.ListByProject(projectID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	responses := make([]DocumentResponse, 0, len(docs))
	for _, d := range docs {
		responses = append(responses, documentToResponse(d))
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"documents": responses,
		"total":     len(responses),
	})
}

// =============================================================================
// POST /v1/projects/{id}/documents - Add document
// =============================================================================

func (svc *Service) handleCreateProjectDocument(w http.ResponseWriter, r *http.Request) {
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	if projectID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	// Verify project exists
	projStore := svc.getProjectStore(w, r)
	if projStore == nil {
		return
	}
	if _, err := projStore.Get(projectID); err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", projectID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// IL5 SECURITY: Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req CreateDocumentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Name == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("name", "name is required"))
		return
	}
	if req.Content == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("content", "content is required"))
		return
	}

	contentType := "text"
	if req.ContentType != "" {
		contentType = req.ContentType
	}

	doc := &storage.ProjectDocument{
		ProjectID:   projectID,
		Name:        req.Name,
		Content:     req.Content,
		ContentType: contentType,
	}

	if err := docStore.Create(doc); err != nil {
		var docErr *storage.ProjectDocumentError
		if errors.As(err, &docErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   docErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, documentToResponse(*doc))
}

// =============================================================================
// GET /v1/projects/{id}/documents/{docId} - Get document
// =============================================================================

func (svc *Service) handleGetProjectDocument(w http.ResponseWriter, r *http.Request) {
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	docID := r.PathValue("docId")
	if projectID == "" || docID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID and document ID are required"))
		return
	}

	doc, err := docStore.Get(projectID, docID)
	if err != nil {
		if errors.Is(err, storage.ErrProjectDocumentNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Document", docID))
			return
		}
		var docErr *storage.ProjectDocumentError
		if errors.As(err, &docErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   docErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, documentToResponse(*doc))
}

// =============================================================================
// PUT /v1/projects/{id}/documents/{docId} - Update document
// =============================================================================

func (svc *Service) handleUpdateProjectDocument(w http.ResponseWriter, r *http.Request) {
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	docID := r.PathValue("docId")
	if projectID == "" || docID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID and document ID are required"))
		return
	}

	// IL5 SECURITY: Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	existing, err := docStore.Get(projectID, docID)
	if err != nil {
		if errors.Is(err, storage.ErrProjectDocumentNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Document", docID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	var req UpdateDocumentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Apply partial updates
	if req.Name != nil {
		existing.Name = *req.Name
	}
	if req.Content != nil {
		existing.Content = *req.Content
	}
	if req.ContentType != nil {
		existing.ContentType = *req.ContentType
	}

	if err := docStore.Update(existing); err != nil {
		var docErr *storage.ProjectDocumentError
		if errors.As(err, &docErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   docErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, documentToResponse(*existing))
}

// =============================================================================
// DELETE /v1/projects/{id}/documents/{docId} - Delete document
// =============================================================================

func (svc *Service) handleDeleteProjectDocument(w http.ResponseWriter, r *http.Request) {
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	docID := r.PathValue("docId")
	if projectID == "" || docID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID and document ID are required"))
		return
	}

	if err := docStore.Delete(projectID, docID); err != nil {
		if errors.Is(err, storage.ErrProjectDocumentNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Document", docID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// GET /v1/projects/{id}/context - Get assembled context (preview)
// =============================================================================

func (svc *Service) handleGetProjectContext(w http.ResponseWriter, r *http.Request) {
	projStore := svc.getProjectStore(w, r)
	if projStore == nil {
		return
	}
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	if projectID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	project, err := projStore.Get(projectID)
	if err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", projectID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Get document content for injection
	docContent, err := docStore.GetContentForInjection(projectID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Get document list for metadata
	docs, err := docStore.ListByProject(projectID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	var totalSize int64
	for _, d := range docs {
		totalSize += d.SizeBytes
	}

	httputil.WriteJSON(w, http.StatusOK, ProjectContextResponse{
		ProjectID:          project.ID,
		ProjectName:        project.Name,
		CustomInstructions: project.CustomInstructions,
		SystemPromptPrefix: project.SystemPromptPrefix,
		DocumentContext:    docContent,
		TotalDocuments:     len(docs),
		TotalSizeBytes:     totalSize,
	})
}

// =============================================================================
// POST /v1/projects/{id}/export - Export project as JSON
// =============================================================================

func (svc *Service) handleExportProject(w http.ResponseWriter, r *http.Request) {
	projStore := svc.getProjectStore(w, r)
	if projStore == nil {
		return
	}
	docStore := svc.getProjectDocStore(w, r)
	if docStore == nil {
		return
	}

	projectID := r.PathValue("id")
	if projectID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "project ID is required"))
		return
	}

	project, err := projStore.Get(projectID)
	if err != nil {
		if errors.Is(err, storage.ErrProjectNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Project", projectID))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	docs, err := docStore.ListByProject(projectID)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	docResponses := make([]DocumentResponse, 0, len(docs))
	for _, d := range docs {
		docResponses = append(docResponses, documentToResponse(d))
	}

	export := ProjectExportResponse{
		Project:    projectToResponse(*project),
		Documents:  docResponses,
		ExportedAt: time.Now().Format(time.RFC3339),
		Version:    svc.version,
	}

	// Set content disposition for download
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"project_%s.json\"", project.ID))
	httputil.WriteJSON(w, http.StatusOK, export)
}
