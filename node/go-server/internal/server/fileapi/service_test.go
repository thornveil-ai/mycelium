// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package fileapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeranaias/mycelium/internal/auth"
	"github.com/jeranaias/mycelium/internal/files"
	"github.com/jeranaias/mycelium/internal/httputil"
)

// reqWithFileScope attaches JWT claims with the "files" scope to the request
// context, simulating an authenticated user with file write permissions.
func reqWithFileScope(r *http.Request) *http.Request {
	claims := &auth.RigRunClaims{
		Role:  "user",
		Perms: []string{"files"},
	}
	claims.Subject = "test-user"
	return r.WithContext(httputil.WithClaims(r.Context(), claims))
}

// newTestService creates a Service backed by temp directories for metadata and file storage.
func newTestService(t *testing.T) *Service {
	t.Helper()

	metaDir := t.TempDir()
	storageDir := t.TempDir()

	store, err := files.NewFileMetadataStore(metaDir)
	if err != nil {
		t.Fatalf("NewFileMetadataStore: %v", err)
	}

	return NewService(store, storageDir)
}

// serveMux registers routes on a fresh mux and returns it.
func serveMux(svc *Service) *http.ServeMux {
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux
}

// uploadFile performs a multipart file upload and returns the response recorder.
func uploadFile(t *testing.T, mux *http.ServeMux, filename, contentType string, content []byte) *httptest.ResponseRecorder {
	t.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("part.Write: %v", err)
	}
	_ = writer.WriteField("purpose", "test")
	writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/files", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = reqWithFileScope(req)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)
	return rec
}

// TestUploadFile verifies that POST /v1/files accepts a multipart upload and
// returns file metadata with a file_id.
func TestUploadFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	rec := uploadFile(t, mux, "test.txt", "text/plain", []byte("hello world"))

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	var meta files.FileMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if meta.ID == "" {
		t.Fatal("expected non-empty file ID")
	}
	if meta.Filename == "" {
		t.Fatal("expected non-empty filename")
	}
	if meta.Status != files.FileStatusReady {
		t.Errorf("status = %q, want %q", meta.Status, files.FileStatusReady)
	}
}

// TestListFiles verifies that GET /v1/files returns uploaded files.
func TestListFiles(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	// Upload a file first
	rec := uploadFile(t, mux, "list-test.txt", "text/plain", []byte("list test content"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: expected 201, got %d", rec.Code)
	}

	// List files (inject claims so user ID matches the upload)
	listReq := httptest.NewRequest(http.MethodGet, "/v1/files", nil)
	listReq = reqWithFileScope(listReq)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)

	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}

	var filesList []files.FileMetadata
	if err := json.Unmarshal(listRec.Body.Bytes(), &filesList); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// With no user ID filtering (anonymous), all files should appear.
	if len(filesList) == 0 {
		t.Fatal("expected at least 1 file in list")
	}
}

// TestDownloadFile verifies that GET /v1/files/{id} returns the file content.
func TestDownloadFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	fileContent := []byte("downloadable content here")
	rec := uploadFile(t, mux, "download.txt", "text/plain", fileContent)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	var meta files.FileMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// Download (inject claims so user ID matches the upload)
	dlReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+meta.ID, nil)
	dlReq = reqWithFileScope(dlReq)
	dlRec := httptest.NewRecorder()
	mux.ServeHTTP(dlRec, dlReq)

	if dlRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", dlRec.Code, dlRec.Body.String())
	}

	body, _ := io.ReadAll(dlRec.Body)
	if !bytes.Equal(body, fileContent) {
		t.Errorf("downloaded content = %q, want %q", string(body), string(fileContent))
	}
}

// TestDeleteFile verifies that DELETE /v1/files/{id} removes the file and
// subsequent GET returns 404.
func TestDeleteFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	rec := uploadFile(t, mux, "to-delete.txt", "text/plain", []byte("delete me"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: expected 201, got %d", rec.Code)
	}

	var meta files.FileMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// Delete
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/files/"+meta.ID, nil)
	delReq = reqWithFileScope(delReq)
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: expected 204, got %d: %s", delRec.Code, delRec.Body.String())
	}

	// Verify file is gone from metadata
	getReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+meta.ID, nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusNotFound {
		t.Errorf("GET after DELETE: expected 404, got %d", getRec.Code)
	}
}

// TestNilStore verifies that all endpoints return 503 when the file store is nil.
func TestNilStore(t *testing.T) {
	t.Parallel()

	svc := NewService(nil, t.TempDir())
	mux := serveMux(svc)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/files"},
		{http.MethodGet, "/v1/files/file_0000000000000000"},
		{http.MethodDelete, "/v1/files/file_0000000000000000"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s_%s", tt.method, tt.path), func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			// Inject claims for write endpoints (DELETE) so scope middleware passes.
			if tt.method == http.MethodDelete {
				req = reqWithFileScope(req)
			}
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("%s %s: expected 503, got %d", tt.method, tt.path, rec.Code)
			}
		})
	}
}

// TestNilStoreUpload verifies that POST /v1/files returns 503 when the file
// store is nil.
func TestNilStoreUpload(t *testing.T) {
	t.Parallel()

	svc := NewService(nil, t.TempDir())
	mux := serveMux(svc)

	rec := uploadFile(t, mux, "nil-store.txt", "text/plain", []byte("data"))

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestDownloadMissingFile verifies that GET /v1/files/{id} returns 404 for
// a file ID that does not exist.
func TestDownloadMissingFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/v1/files/file_aaaaaaaaaaaaaaaa", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestDeleteMissingFile verifies that DELETE /v1/files/{id} returns 404 for
// a file ID that does not exist.
func TestDeleteMissingFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodDelete, "/v1/files/file_bbbbbbbbbbbbbbbb", nil)
	req = reqWithFileScope(req)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestUpload_EmptyBody verifies that POST /v1/files with an empty body returns
// an error (multipart parse fails).
func TestUpload_EmptyBody(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodPost, "/v1/files", nil)
	req = reqWithFileScope(req)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	// Empty body fails ParseMultipartForm — server returns 400 or 413.
	if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
		t.Fatalf("expected error status for empty body upload, got %d", rec.Code)
	}
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 400 or 413 for empty body, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestUpload_MissingContentType verifies that POST /v1/files without a
// Content-Type header returns an error.
func TestUpload_MissingContentType(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodPost, "/v1/files", bytes.NewReader([]byte("not a real file")))
	req = reqWithFileScope(req)
	// Deliberately omit Content-Type — server expects multipart/form-data.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
		t.Fatalf("expected error status for missing Content-Type, got %d", rec.Code)
	}
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 400 or 413 for missing Content-Type, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestDeleteRemovesFileFromDisk verifies that DELETE removes the actual file
// from disk, not just the metadata.
func TestDeleteRemovesFileFromDisk(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	rec := uploadFile(t, mux, "on-disk.txt", "text/plain", []byte("on disk"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: expected 201, got %d", rec.Code)
	}

	var meta files.FileMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// Construct the expected file path
	ext := filepath.Ext(meta.Filename)
	storageName := meta.ID + ext
	filePath := filepath.Join(svc.fileStoragePath, meta.UserID, storageName)

	// Verify file exists on disk
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		t.Fatalf("expected file to exist on disk at %s", filePath)
	}

	// Delete via API
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/files/"+meta.ID, nil)
	delReq = reqWithFileScope(delReq)
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: expected 204, got %d", delRec.Code)
	}

	// Verify file is removed from disk
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Errorf("expected file to be removed from disk at %s", filePath)
	}
}
