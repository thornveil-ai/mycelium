// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package connectors

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/storage"
)

// maxRequestBodySize is the maximum size for request bodies to prevent DoS (1MB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// SERVICE
// =============================================================================

// Service handles connector-related HTTP endpoints.
type Service struct {
	connectorStore *storage.ConnectorStore
}

// NewService creates a new connector service backed by the given store.
func NewService(store *storage.ConnectorStore) *Service {
	return &Service{connectorStore: store}
}

// RegisterRoutes registers all connector routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/connectors", svc.handleListConnectorsV1)
	mux.HandleFunc("GET /v1/connectors/{id}", svc.handleGetConnectorV1)
	mux.HandleFunc("POST /v1/connectors", svc.handleCreateConnectorV1)
	mux.HandleFunc("PUT /v1/connectors/{id}", svc.handleUpdateConnectorV1)
	mux.HandleFunc("DELETE /v1/connectors/{id}", svc.handleDeleteConnectorV1)

	mux.HandleFunc("GET /api/v1/connectors", svc.handleListConnectorsV1)
	mux.HandleFunc("GET /api/v1/connectors/{id}", svc.handleGetConnectorV1)
	mux.HandleFunc("POST /api/v1/connectors", svc.handleCreateConnectorV1)
	mux.HandleFunc("PUT /api/v1/connectors/{id}", svc.handleUpdateConnectorV1)
	mux.HandleFunc("DELETE /api/v1/connectors/{id}", svc.handleDeleteConnectorV1)
}

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateConnectorV1Request represents the request to create a connector.
type CreateConnectorV1Request struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Category    string            `json:"category,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Config      map[string]string `json:"config"`
}

// UpdateConnectorV1Request represents the request to update a connector.
type UpdateConnectorV1Request struct {
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Status      string            `json:"status,omitempty"`
	Category    string            `json:"category,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
}

// ConnectorV1Response represents a connector in API responses.
type ConnectorV1Response struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	Category    string            `json:"category"`
	Status      string            `json:"status"`
	Icon        string            `json:"icon,omitempty"`
	Config      map[string]string `json:"config"`
	CreatedAt   string            `json:"created_at"`
	UpdatedAt   string            `json:"updated_at"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getConnectorStoreV1 returns the connector store or writes an error if nil.
func (svc *Service) getConnectorStoreV1(w http.ResponseWriter, r *http.Request) *storage.ConnectorStore {
	if svc.connectorStore == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Connector storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.connectorStore
}

func connectorV1ToResponse(c storage.Connector) ConnectorV1Response {
	return ConnectorV1Response{
		ID:          c.ID,
		Name:        c.Name,
		Description: c.Description,
		Type:        c.Type,
		Category:    c.Category,
		Status:      c.Status,
		Icon:        c.Icon,
		Config:      c.Config,
		CreatedAt:   c.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   c.UpdatedAt.Format(time.RFC3339),
	}
}

// =============================================================================
// GET /v1/connectors - List connectors
// =============================================================================

func (svc *Service) handleListConnectorsV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getConnectorStoreV1(w, r)
	if store == nil {
		return
	}

	connectors, err := store.List()
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	items := make([]ConnectorV1Response, 0, len(connectors))
	for _, c := range connectors {
		items = append(items, connectorV1ToResponse(c))
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"connectors": items,
		"total":      len(items),
	})
}

// =============================================================================
// GET /v1/connectors/{id} - Get connector
// =============================================================================

func (svc *Service) handleGetConnectorV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getConnectorStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "connector ID is required"))
		return
	}

	conn, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrConnectorNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Connector", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, connectorV1ToResponse(*conn))
}

// =============================================================================
// POST /v1/connectors - Create connector
// =============================================================================

func (svc *Service) handleCreateConnectorV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getConnectorStoreV1(w, r)
	if store == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req CreateConnectorV1Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Name == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("name", "name is required"))
		return
	}

	if req.Description == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("description", "description is required"))
		return
	}

	if req.Config == nil || req.Config["serverUrl"] == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("config.serverUrl", "server URL is required in config"))
		return
	}

	category := req.Category
	if category == "" {
		category = "custom"
	}

	conn := &storage.Connector{
		Name:        req.Name,
		Description: req.Description,
		Type:        "custom",
		Category:    category,
		Status:      "disconnected",
		Icon:        req.Icon,
		Config:      req.Config,
	}

	if err := store.Create(conn); err != nil {
		var connErr *storage.ConnectorError
		if errors.As(err, &connErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   connErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, connectorV1ToResponse(*conn))
}

// =============================================================================
// PUT /v1/connectors/{id} - Update connector
// =============================================================================

func (svc *Service) handleUpdateConnectorV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getConnectorStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "connector ID is required"))
		return
	}

	existing, err := store.Get(id)
	if err != nil {
		if errors.Is(err, storage.ErrConnectorNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Connector", id))
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req UpdateConnectorV1Request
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
	if req.Status != "" {
		existing.Status = req.Status
	}
	if req.Category != "" {
		existing.Category = req.Category
	}
	if req.Icon != "" {
		existing.Icon = req.Icon
	}
	if req.Config != nil {
		for k, v := range req.Config {
			existing.Config[k] = v
		}
	}

	if err := store.Update(existing); err != nil {
		var connErr *storage.ConnectorError
		if errors.As(err, &connErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   connErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, connectorV1ToResponse(*existing))
}

// =============================================================================
// DELETE /v1/connectors/{id} - Delete connector
// =============================================================================

func (svc *Service) handleDeleteConnectorV1(w http.ResponseWriter, r *http.Request) {
	store := svc.getConnectorStoreV1(w, r)
	if store == nil {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "connector ID is required"))
		return
	}

	if err := store.Delete(id); err != nil {
		if errors.Is(err, storage.ErrConnectorNotFound) {
			httputil.WriteProblem(w, httputil.ProblemResourceNotFound("Connector", id))
			return
		}
		var connErr *storage.ConnectorError
		if errors.As(err, &connErr) {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:     "about:blank",
				Title:    "Bad Request",
				Status:   http.StatusBadRequest,
				Detail:   connErr.Message,
				Instance: r.URL.Path,
			})
			return
		}
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
