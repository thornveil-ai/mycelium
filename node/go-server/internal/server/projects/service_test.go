// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package projects_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/server/projects"
	"github.com/jeranaias/mycelium/internal/storage"
)

// setupService creates a projects.Service backed by temp-dir stores and
// returns the service and a ready-to-use ServeMux with routes registered.
func setupService(t *testing.T) (*projects.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()

	projStore, err := storage.NewProjectStoreWithDir(dir)
	if err != nil {
		t.Fatalf("NewProjectStoreWithDir: %v", err)
	}
	docStore, err := storage.NewProjectDocumentStore(dir)
	if err != nil {
		t.Fatalf("NewProjectDocumentStore: %v", err)
	}

	svc := projects.NewService(projStore, docStore, "test-v0.0.1")
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return svc, mux
}

// createProject is a test helper that POSTs a project and returns the parsed
// response. It fails the test on any error.
func createProject(t *testing.T, mux *http.ServeMux, name string) projects.ProjectResponse {
	t.Helper()
	body := `{"name":"` + name + `","description":"test project"}`
	req := httptest.NewRequest("POST", "/v1/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("create project: status=%d body=%s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestCreateProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"Alpha","description":"first project","color":"#ff0000"}`
	req := httptest.NewRequest("POST", "/v1/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Alpha" {
		t.Errorf("name = %q, want Alpha", resp.Name)
	}
	if resp.ID == "" {
		t.Error("expected non-empty ID")
	}
	if resp.ClassificationFloor != "unclassified" {
		t.Errorf("classification_floor = %q, want unclassified", resp.ClassificationFloor)
	}
}

func TestCreateProject_MissingName(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"description":"no name"}`
	req := httptest.NewRequest("POST", "/v1/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestCreateProject_InvalidBody(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("POST", "/v1/projects", strings.NewReader("not-json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestListProjects_Empty(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/projects", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Projects []projects.ProjectResponse `json:"projects"`
		Total    int                         `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 0 {
		t.Errorf("total = %d, want 0", resp.Total)
	}
}

func TestListProjects_AfterCreate(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	createProject(t, mux, "Proj-1")
	createProject(t, mux, "Proj-2")

	req := httptest.NewRequest("GET", "/v1/projects", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Projects []projects.ProjectResponse `json:"projects"`
		Total    int                         `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Errorf("total = %d, want 2", resp.Total)
	}
}

func TestGetProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createProject(t, mux, "GetMe")

	req := httptest.NewRequest("GET", "/v1/projects/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "GetMe" {
		t.Errorf("name = %q, want GetMe", resp.Name)
	}
}

func TestGetProject_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/projects/nonexistent-id", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestUpdateProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createProject(t, mux, "Original")

	body := `{"name":"Updated","color":"#00ff00"}`
	req := httptest.NewRequest("PUT", "/v1/projects/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Updated" {
		t.Errorf("name = %q, want Updated", resp.Name)
	}
	if resp.Color != "#00ff00" {
		t.Errorf("color = %q, want #00ff00", resp.Color)
	}
}

func TestUpdateProject_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"Nope"}`
	req := httptest.NewRequest("PUT", "/v1/projects/does-not-exist", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestDeleteProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createProject(t, mux, "DeleteMe")

	req := httptest.NewRequest("DELETE", "/v1/projects/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}

	// Verify it's gone
	req2 := httptest.NewRequest("GET", "/v1/projects/"+created.ID, nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Fatalf("after delete: status = %d, want 404", w2.Code)
	}
}

func TestDeleteProject_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("DELETE", "/v1/projects/no-such-id", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestArchiveProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createProject(t, mux, "ArchiveMe")

	// Archive
	req := httptest.NewRequest("POST", "/v1/projects/"+created.ID+"/archive", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("archive status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ArchivedAt == nil {
		t.Error("expected archived_at to be set after archive")
	}

	// Archived project should be hidden from default list
	listReq := httptest.NewRequest("GET", "/v1/projects", nil)
	listW := httptest.NewRecorder()
	mux.ServeHTTP(listW, listReq)

	var listResp struct {
		Projects []projects.ProjectResponse `json:"projects"`
		Total    int                         `json:"total"`
	}
	if err := json.Unmarshal(listW.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listResp.Total != 0 {
		t.Errorf("archived project should not appear in default list, got total=%d", listResp.Total)
	}

	// But should appear with include_archived=true
	listReq2 := httptest.NewRequest("GET", "/v1/projects?include_archived=true", nil)
	listW2 := httptest.NewRecorder()
	mux.ServeHTTP(listW2, listReq2)

	var listResp2 struct {
		Projects []projects.ProjectResponse `json:"projects"`
		Total    int                         `json:"total"`
	}
	if err := json.Unmarshal(listW2.Body.Bytes(), &listResp2); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listResp2.Total != 1 {
		t.Errorf("archived project should appear with include_archived=true, got total=%d", listResp2.Total)
	}
}

func TestUnarchiveProject_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createProject(t, mux, "UnarchiveMe")

	// Archive first
	archiveReq := httptest.NewRequest("POST", "/v1/projects/"+created.ID+"/archive", nil)
	archiveW := httptest.NewRecorder()
	mux.ServeHTTP(archiveW, archiveReq)
	if archiveW.Code != http.StatusOK {
		t.Fatalf("archive: status=%d", archiveW.Code)
	}

	// Unarchive
	req := httptest.NewRequest("POST", "/v1/projects/"+created.ID+"/unarchive", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("unarchive status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp projects.ProjectResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ArchivedAt != nil {
		t.Error("expected archived_at to be nil after unarchive")
	}
}

func TestArchiveProject_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("POST", "/v1/projects/bogus-id/archive", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestCreateAndGetProject_Persistence(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	// Step 1: Create a project via POST.
	body := `{"name":"Round Trip Test","description":"persistence check","color":"#abcdef"}`
	createReq := httptest.NewRequest("POST", "/v1/projects", strings.NewReader(body))
	createReq.Header.Set("Content-Type", "application/json")
	createW := httptest.NewRecorder()
	mux.ServeHTTP(createW, createReq)

	if createW.Code != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201; body = %s", createW.Code, createW.Body.String())
	}

	var created projects.ProjectResponse
	if err := json.Unmarshal(createW.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected non-empty project ID from create")
	}

	// Step 2: GET the same project by ID.
	getReq := httptest.NewRequest("GET", "/v1/projects/"+created.ID, nil)
	getW := httptest.NewRecorder()
	mux.ServeHTTP(getW, getReq)

	if getW.Code != http.StatusOK {
		t.Fatalf("get: status = %d, want 200; body = %s", getW.Code, getW.Body.String())
	}

	var fetched projects.ProjectResponse
	if err := json.Unmarshal(getW.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode get response: %v", err)
	}

	// Step 3: Assert all fields match the created project.
	if fetched.ID != created.ID {
		t.Errorf("id mismatch: got %q, want %q", fetched.ID, created.ID)
	}
	if fetched.Name != "Round Trip Test" {
		t.Errorf("name = %q, want %q", fetched.Name, "Round Trip Test")
	}
	if fetched.Description != "persistence check" {
		t.Errorf("description = %q, want %q", fetched.Description, "persistence check")
	}
	if fetched.Color != "#abcdef" {
		t.Errorf("color = %q, want %q", fetched.Color, "#abcdef")
	}
	if fetched.ClassificationFloor != created.ClassificationFloor {
		t.Errorf("classification_floor = %q, want %q", fetched.ClassificationFloor, created.ClassificationFloor)
	}
	if fetched.CreatedAt != created.CreatedAt {
		t.Errorf("created_at = %q, want %q", fetched.CreatedAt, created.CreatedAt)
	}
	if fetched.UpdatedAt != created.UpdatedAt {
		t.Errorf("updated_at = %q, want %q", fetched.UpdatedAt, created.UpdatedAt)
	}
}

func TestApiV1Prefix_CreateProject(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"ViaApiPrefix"}`
	req := httptest.NewRequest("POST", "/api/v1/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("/api/v1 prefix: status = %d, want 201; body = %s", w.Code, w.Body.String())
	}
}
