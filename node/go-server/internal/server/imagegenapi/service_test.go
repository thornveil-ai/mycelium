// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegenapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/imagegen"
)

// =============================================================================
// MOCK FILE STORER
// =============================================================================

// mockFileStorer implements imagegen.FileStorer for testing without disk access.
type mockFileStorer struct{}

func (m *mockFileStorer) SaveFile(name string, data []byte, mimeType string) (string, string, error) {
	return "file_mock_001", "/tmp/mock/" + name, nil
}

// =============================================================================
// HELPERS
// =============================================================================

// newTestImagegenService creates an imagegen.Service with no real providers
// (URLs pointed to nowhere), suitable for config/model listing tests.
func newTestImagegenService() *imagegen.Service {
	cfg := imagegen.Config{
		ComfyUIURL:      "", // No providers configured — tests that call Generate will fail
		SDWebUIURL:      "",
		DefaultProvider: imagegen.ProviderComfyUI,
		VRAMManagement:  imagegen.VRAMModeNeverUnload,
		MaxBatchSize:    4,
		DefaultWidth:    1024,
		DefaultHeight:   1024,
		DefaultSteps:    30,
	}
	return imagegen.NewService(cfg, &mockFileStorer{})
}

// serveMux registers routes on a fresh mux and returns it.
func serveMux(svc *Service) *http.ServeMux {
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux
}

// =============================================================================
// TESTS
// =============================================================================

// TestNilService verifies that all endpoints return 503 when the imagegen
// service is nil.
func TestNilService(t *testing.T) {
	t.Parallel()

	svc := NewService(nil)
	mux := serveMux(svc)

	tests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/imagegen/models", ""},
		{http.MethodGet, "/v1/imagegen/providers", ""},
		{http.MethodGet, "/v1/imagegen/config", ""},
		{http.MethodPut, "/v1/imagegen/config", `{"max_batch_size":2}`},
		{http.MethodPut, "/v1/imagegen/models/active", `{"provider":"comfyui","model":"test"}`},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s_%s", tt.method, tt.path), func(t *testing.T) {
			var req *http.Request
			if tt.body != "" {
				req = httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
				req.Header.Set("Content-Type", "application/json")
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("%s %s: expected 503, got %d: %s", tt.method, tt.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestListModels verifies that GET /v1/imagegen/models returns a JSON response.
// With no providers configured, it should return an error (502) since no
// providers can be queried.
func TestListModels(t *testing.T) {
	t.Parallel()

	igSvc := newTestImagegenService()
	svc := NewService(igSvc)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/v1/imagegen/models", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	// With no providers configured, this returns either 200 with empty models
	// or 502 from the "failed to list models" error path. Both are valid.
	if rec.Code != http.StatusOK && rec.Code != http.StatusBadGateway {
		t.Errorf("expected 200 or 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestGetProviders verifies that GET /v1/imagegen/providers returns a valid
// JSON response with a providers array.
func TestGetProviders(t *testing.T) {
	t.Parallel()

	igSvc := newTestImagegenService()
	svc := NewService(igSvc)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/v1/imagegen/providers", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Providers []imagegen.ProviderStatus `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	// With no providers configured, the array should be empty (not nil).
	if resp.Providers == nil {
		t.Error("expected non-nil providers array")
	}
}

// TestGetConfig verifies that GET /v1/imagegen/config returns the current
// service configuration.
func TestGetConfig(t *testing.T) {
	t.Parallel()

	igSvc := newTestImagegenService()
	svc := NewService(igSvc)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/v1/imagegen/config", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var cfg imagegen.Config
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if cfg.MaxBatchSize != 4 {
		t.Errorf("max_batch_size = %d, want 4", cfg.MaxBatchSize)
	}
	if cfg.DefaultWidth != 1024 {
		t.Errorf("default_width = %d, want 1024", cfg.DefaultWidth)
	}
}

// TestUpdateConfig verifies that PUT /v1/imagegen/config updates configuration
// and returns the updated values.
func TestUpdateConfig(t *testing.T) {
	t.Parallel()

	igSvc := newTestImagegenService()
	svc := NewService(igSvc)
	mux := serveMux(svc)

	body := `{"max_batch_size":2,"default_width":512,"default_height":512,"default_steps":20}`
	req := httptest.NewRequest(http.MethodPut, "/v1/imagegen/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Status string          `json:"status"`
		Config imagegen.Config `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.Status != "updated" {
		t.Errorf("status = %q, want %q", resp.Status, "updated")
	}
	if resp.Config.MaxBatchSize != 2 {
		t.Errorf("max_batch_size = %d, want 2", resp.Config.MaxBatchSize)
	}
	if resp.Config.DefaultWidth != 512 {
		t.Errorf("default_width = %d, want 512", resp.Config.DefaultWidth)
	}

	// Verify config persists via GET
	getReq := httptest.NewRequest(http.MethodGet, "/v1/imagegen/config", nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("GET config: expected 200, got %d", getRec.Code)
	}

	var getCfg imagegen.Config
	if err := json.Unmarshal(getRec.Body.Bytes(), &getCfg); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if getCfg.MaxBatchSize != 2 {
		t.Errorf("GET config: max_batch_size = %d, want 2", getCfg.MaxBatchSize)
	}
}

// TestApiV1Prefix verifies that the /api/v1/ prefix routes also work
// (dual registration for frontend compatibility).
func TestApiV1Prefix(t *testing.T) {
	t.Parallel()

	igSvc := newTestImagegenService()
	svc := NewService(igSvc)
	mux := serveMux(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/imagegen/config", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for /api/v1/ prefix, got %d: %s", rec.Code, rec.Body.String())
	}
}
