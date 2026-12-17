// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package folders_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/server/folders"
	"github.com/jeranaias/mycelium/internal/storage"
)

// setupService creates a folders.Service backed by temp-dir stores and
// returns the service and a ready-to-use ServeMux.
func setupService(t *testing.T) (*folders.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()

	folderStore, err := storage.NewFolderStoreWithDir(filepath.Join(dir, "folders"))
	if err != nil {
		t.Fatalf("NewFolderStoreWithDir: %v", err)
	}
	convStore, err := storage.NewConversationStoreWithDir(filepath.Join(dir, "conversations"))
	if err != nil {
		t.Fatalf("NewConversationStoreWithDir: %v", err)
	}

	svc := folders.NewService(folderStore, convStore)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return svc, mux
}

// createFolder is a test helper that POSTs a folder and returns its parsed response.
func createFolder(t *testing.T, mux *http.ServeMux, name string) folders.FolderResponse {
	t.Helper()
	body := `{"name":"` + name + `"}`
	req := httptest.NewRequest("POST", "/v1/folders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("create folder %q: status=%d body=%s", name, w.Code, w.Body.String())
	}

	var resp folders.FolderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestCreateFolder_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"Work","color":"#3366ff"}`
	req := httptest.NewRequest("POST", "/v1/folders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", w.Code, w.Body.String())
	}

	var resp folders.FolderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Work" {
		t.Errorf("name = %q, want Work", resp.Name)
	}
	if resp.ID == "" {
		t.Error("expected non-empty ID")
	}
}

func TestCreateFolder_MissingName(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"color":"#ff0000"}`
	req := httptest.NewRequest("POST", "/v1/folders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestListFolders_Empty(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/folders", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Folders []folders.FolderResponse `json:"folders"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Folders) != 0 {
		t.Errorf("len(folders) = %d, want 0", len(resp.Folders))
	}
}

func TestListFolders_AfterCreate(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	createFolder(t, mux, "Folder-A")
	createFolder(t, mux, "Folder-B")

	req := httptest.NewRequest("GET", "/v1/folders", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Folders []folders.FolderResponse `json:"folders"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Folders) != 2 {
		t.Errorf("len(folders) = %d, want 2", len(resp.Folders))
	}
}

func TestUpdateFolder_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createFolder(t, mux, "Original")

	body := `{"name":"Renamed"}`
	req := httptest.NewRequest("PUT", "/v1/folders/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp folders.FolderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Renamed" {
		t.Errorf("name = %q, want Renamed", resp.Name)
	}
}

func TestUpdateFolder_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"X"}`
	req := httptest.NewRequest("PUT", "/v1/folders/nonexistent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestDeleteFolder_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createFolder(t, mux, "DeleteMe")

	req := httptest.NewRequest("DELETE", "/v1/folders/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body = %s", w.Code, w.Body.String())
	}
}

func TestDeleteFolder_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("DELETE", "/v1/folders/no-such-id", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestApiV1Prefix_CreateFolder(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"ViaApiPrefix"}`
	req := httptest.NewRequest("POST", "/api/v1/folders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("/api/v1 prefix: status = %d, want 201; body = %s", w.Code, w.Body.String())
	}
}
