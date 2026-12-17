// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package connectors_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/server/connectors"
	"github.com/jeranaias/mycelium/internal/storage"
)

// setupService creates a connectors.Service backed by a temp-dir store and
// returns the service and a ready-to-use ServeMux.
func setupService(t *testing.T) (*connectors.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()

	connStore, err := storage.NewConnectorStoreWithDir(dir)
	if err != nil {
		t.Fatalf("NewConnectorStoreWithDir: %v", err)
	}

	svc := connectors.NewService(connStore)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return svc, mux
}

// createConnector is a test helper that POSTs a connector and returns its
// parsed response. It fails the test on any error.
func createConnector(t *testing.T, mux *http.ServeMux, name string) connectors.ConnectorV1Response {
	t.Helper()
	body := `{
		"name":"` + name + `",
		"description":"test connector",
		"config":{"serverUrl":"https://example.com"}
	}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("create connector %q: status=%d body=%s", name, w.Code, w.Body.String())
	}

	var resp connectors.ConnectorV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestCreateConnector_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{
		"name":"GitHub",
		"description":"GitHub integration",
		"category":"development",
		"icon":"github",
		"config":{"serverUrl":"https://github.com","token":"abc"}
	}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", w.Code, w.Body.String())
	}

	var resp connectors.ConnectorV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "GitHub" {
		t.Errorf("name = %q, want GitHub", resp.Name)
	}
	if resp.Type != "custom" {
		t.Errorf("type = %q, want custom", resp.Type)
	}
	if resp.Status != "disconnected" {
		t.Errorf("status = %q, want disconnected", resp.Status)
	}
	if resp.Category != "development" {
		t.Errorf("category = %q, want development", resp.Category)
	}
	if resp.ID == "" {
		t.Error("expected non-empty ID")
	}
}

func TestCreateConnector_MissingName(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"description":"no name","config":{"serverUrl":"https://x.com"}}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestCreateConnector_MissingDescription(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"X","config":{"serverUrl":"https://x.com"}}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestCreateConnector_MissingServerUrl(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"X","description":"y","config":{}}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestListConnectors_AfterCreate(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	createConnector(t, mux, "Conn-1")
	createConnector(t, mux, "Conn-2")

	req := httptest.NewRequest("GET", "/v1/connectors", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Connectors []connectors.ConnectorV1Response `json:"connectors"`
		Total      int                               `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Errorf("total = %d, want 2", resp.Total)
	}
}

func TestGetConnector_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createConnector(t, mux, "GetMe")

	req := httptest.NewRequest("GET", "/v1/connectors/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp connectors.ConnectorV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "GetMe" {
		t.Errorf("name = %q, want GetMe", resp.Name)
	}
}

func TestGetConnector_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/connectors/nonexistent", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestUpdateConnector_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createConnector(t, mux, "Original")

	body := `{"name":"Renamed","status":"connected"}`
	req := httptest.NewRequest("PUT", "/v1/connectors/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp connectors.ConnectorV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Renamed" {
		t.Errorf("name = %q, want Renamed", resp.Name)
	}
	if resp.Status != "connected" {
		t.Errorf("status = %q, want connected", resp.Status)
	}
}

func TestUpdateConnector_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"X"}`
	req := httptest.NewRequest("PUT", "/v1/connectors/bogus-id", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestDeleteConnector_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createConnector(t, mux, "DeleteMe")

	req := httptest.NewRequest("DELETE", "/v1/connectors/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}

	// Verify it's gone
	req2 := httptest.NewRequest("GET", "/v1/connectors/"+created.ID, nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Fatalf("after delete: status = %d, want 404", w2.Code)
	}
}

func TestDeleteConnector_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("DELETE", "/v1/connectors/no-such-id", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestUpdateConnector_InvalidJSON(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createConnector(t, mux, "InvalidUpdate")

	// Send malformed JSON body.
	body := `{invalid json`
	req := httptest.NewRequest("PUT", "/v1/connectors/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
	}
}

func TestDeleteConnector_NonExistentID(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("DELETE", "/v1/connectors/totally-fake-id-12345", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
	}
}

func TestCreateConnector_DefaultCategory(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	// Omit category -- should default to "custom"
	body := `{"name":"NoCat","description":"no category","config":{"serverUrl":"https://x.com"}}`
	req := httptest.NewRequest("POST", "/v1/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", w.Code, w.Body.String())
	}

	var resp connectors.ConnectorV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Category != "custom" {
		t.Errorf("category = %q, want custom (default)", resp.Category)
	}
}
