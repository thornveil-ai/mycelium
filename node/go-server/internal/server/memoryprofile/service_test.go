// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memoryprofile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/storage"
)

// newTestService creates a Service backed by a temp-dir MemoryProfileStore.
func newTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.NewMemoryProfileStoreWithDir(dir)
	if err != nil {
		t.Fatalf("NewMemoryProfileStoreWithDir: %v", err)
	}
	return NewService(store)
}

// serveMux registers routes on a fresh mux and returns it.
func serveMux(svc *Service) *http.ServeMux {
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux
}

// TestGetProfileEmpty verifies that GET /v1/memory/profile returns a default
// profile with empty sections when no profile has been created yet.
func TestGetProfileEmpty(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/v1/memory/profile", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp MemoryProfileV1Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.Sections == nil {
		t.Fatal("expected non-nil sections map")
	}
	if resp.LastUpdated == "" {
		t.Fatal("expected non-empty last_updated")
	}

	// Default sections should exist (work_context, personal_context, etc.)
	expectedKeys := []string{"work_context", "personal_context", "top_of_mind", "communication_style"}
	for _, key := range expectedKeys {
		if _, ok := resp.Sections[key]; !ok {
			t.Errorf("expected default section %q to be present", key)
		}
	}
}

// TestUpdateSections verifies that PUT /v1/memory/profile merges sections
// and returns the updated profile.
func TestUpdateSections(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	body := `{"sections":{"work_context":"I am a Go developer","custom_key":"custom_value"}}`
	req := httptest.NewRequest(http.MethodPut, "/v1/memory/profile", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp MemoryProfileV1Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.Sections["work_context"] != "I am a Go developer" {
		t.Errorf("work_context = %q, want %q", resp.Sections["work_context"], "I am a Go developer")
	}
	if resp.Sections["custom_key"] != "custom_value" {
		t.Errorf("custom_key = %q, want %q", resp.Sections["custom_key"], "custom_value")
	}
}

// TestGetAfterUpdate verifies that sections persist across requests.
func TestGetAfterUpdate(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	// Update
	body := `{"sections":{"work_context":"Updated context"}}`
	putReq := httptest.NewRequest(http.MethodPut, "/v1/memory/profile", strings.NewReader(body))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, putReq)

	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT: expected 200, got %d", putRec.Code)
	}

	// Get
	getReq := httptest.NewRequest(http.MethodGet, "/v1/memory/profile", nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("GET: expected 200, got %d", getRec.Code)
	}

	var resp MemoryProfileV1Response
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.Sections["work_context"] != "Updated context" {
		t.Errorf("work_context = %q, want %q", resp.Sections["work_context"], "Updated context")
	}
}

// TestDeleteProfile verifies that DELETE /v1/memory/profile resets the profile
// and subsequent GET returns defaults.
func TestDeleteProfile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	// First update the profile
	body := `{"sections":{"work_context":"To be deleted"}}`
	putReq := httptest.NewRequest(http.MethodPut, "/v1/memory/profile", strings.NewReader(body))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, putReq)

	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT: expected 200, got %d", putRec.Code)
	}

	// Delete
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/memory/profile", nil)
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: expected 204, got %d: %s", delRec.Code, delRec.Body.String())
	}

	// Get should return defaults again (empty sections)
	getReq := httptest.NewRequest(http.MethodGet, "/v1/memory/profile", nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("GET: expected 200, got %d", getRec.Code)
	}

	var resp MemoryProfileV1Response
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// After delete+re-get, work_context should be empty string (default)
	if resp.Sections["work_context"] != "" {
		t.Errorf("work_context = %q, want empty string after reset", resp.Sections["work_context"])
	}
}

// TestUpdateEmptySections verifies that an update with empty sections returns
// a validation error.
func TestUpdateEmptySections(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)
	mux := serveMux(svc)

	body := `{"sections":{}}`
	req := httptest.NewRequest(http.MethodPut, "/v1/memory/profile", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	// Should return 400 Bad Request (validation error for invalid parameter)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestNilStore verifies that all endpoints return 503 when the store is nil.
func TestNilStore(t *testing.T) {
	t.Parallel()

	svc := NewService(nil)
	mux := serveMux(svc)

	tests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/memory/profile", ""},
		{http.MethodPut, "/v1/memory/profile", `{"sections":{"k":"v"}}`},
		{http.MethodDelete, "/v1/memory/profile", ""},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			t.Parallel()
			var bodyReader *strings.Reader
			if tt.body != "" {
				bodyReader = strings.NewReader(tt.body)
			}

			var req *http.Request
			if bodyReader != nil {
				req = httptest.NewRequest(tt.method, tt.path, bodyReader)
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("%s %s: expected 503, got %d", tt.method, tt.path, rec.Code)
			}
		})
	}
}
