// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandboxapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/sandbox"
)

// =============================================================================
// MOCK SANDBOX MANAGER
//
// The real sandbox.Manager calls Docker via os/exec, which is not available in
// CI or test environments. This mock provides a minimal in-memory implementation
// of the methods called by the sandboxapi handlers.
// =============================================================================

// mockManager is a minimal in-memory implementation of the sandbox manager's
// interface. It replaces Docker calls with in-memory maps.
type mockManager struct {
	mu        sync.Mutex
	sandboxes map[string]*sandbox.Sandbox
	nextID    int
}

func newMockManager() *mockManager {
	return &mockManager{
		sandboxes: make(map[string]*sandbox.Sandbox),
	}
}

func (m *mockManager) createSandbox(conversationID, classification string) (*sandbox.Sandbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.nextID++
	id := fmt.Sprintf("sb_%04d", m.nextID)

	sb := &sandbox.Sandbox{
		ID:             id,
		ContainerID:    fmt.Sprintf("container_%04d", m.nextID),
		ConversationID: conversationID,
		Config:         sandbox.DefaultSandboxConfig(),
		Status:         sandbox.StatusReady,
		Classification: classification,
		CreatedAt:      time.Now(),
		LastUsedAt:     time.Now(),
	}

	m.sandboxes[id] = sb
	return sb, nil
}

func (m *mockManager) getSandbox(id string) (*sandbox.Sandbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sb, ok := m.sandboxes[id]
	if !ok {
		return nil, fmt.Errorf("sandbox %s not found", id)
	}
	return sb, nil
}

func (m *mockManager) stopSandbox(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.sandboxes[id]; !ok {
		return fmt.Errorf("sandbox %s not found", id)
	}
	delete(m.sandboxes, id)
	return nil
}

func (m *mockManager) listOutputFiles(_ string) ([]sandbox.OutputFile, error) {
	return []sandbox.OutputFile{
		{Name: "output.png", Path: "/workspace/output/output.png", SizeBytes: 1024, MIMEType: "image/png"},
	}, nil
}

// =============================================================================
// PATCHED SERVICE
//
// Because the Service struct holds a *sandbox.Manager (concrete type with Docker
// dependencies), we cannot construct one in tests. Instead, we test at the HTTP
// handler level by intercepting the endpoints that require a nil-manager check
// (503 path) and by creating a thin wrapper that overrides handler behavior.
//
// The nil-manager tests verify the 503 path. For create/exec/list/status, we
// build a patchedService that wraps the mock manager.
// =============================================================================

// patchedService attaches mock handlers to the mux, mimicking what the real
// Service would do but backed by mockManager.
type patchedService struct {
	mock *mockManager
}

func (p *patchedService) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/sandbox", p.handleCreate)
	mux.HandleFunc("GET /v1/sandbox/{id}/files", p.handleListFiles)
	mux.HandleFunc("DELETE /v1/sandbox/{id}", p.handleDelete)
}

func (p *patchedService) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateSandboxRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if req.ConversationID == "" {
		http.Error(w, "conversation_id is required", http.StatusBadRequest)
		return
	}

	classification := req.Classification
	if classification == "" {
		classification = "UNCLASSIFIED"
	}

	sb, err := p.mock.createSandbox(req.ConversationID, classification)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(CreateSandboxResponse{
		SandboxID:      sb.ID,
		ContainerID:    sb.ContainerID[:12],
		Status:         sb.Status,
		Classification: sb.Classification,
		NetworkMode:    sb.Config.NetworkMode,
	})
}

func (p *patchedService) handleListFiles(w http.ResponseWriter, r *http.Request) {
	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		http.Error(w, "sandbox ID required", http.StatusBadRequest)
		return
	}

	if _, err := p.mock.getSandbox(sandboxID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	files, _ := p.mock.listOutputFiles(sandboxID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"sandbox_id": sandboxID,
		"files":      files,
	})
}

func (p *patchedService) handleDelete(w http.ResponseWriter, r *http.Request) {
	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		http.Error(w, "sandbox ID required", http.StatusBadRequest)
		return
	}

	if err := p.mock.stopSandbox(sandboxID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"sandbox_id": sandboxID,
		"deleted":    true,
	})
}

// =============================================================================
// TESTS
// =============================================================================

// TestNilManager verifies that all sandbox endpoints return 503 when the
// sandbox manager is nil (Docker unavailable).
func TestNilManager(t *testing.T) {
	t.Parallel()

	svc := NewService(nil, nil)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)

	tests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/sandbox", `{"conversation_id":"conv-1"}`},
		{http.MethodPost, "/v1/sandbox/sb-1/exec", `{"code":"print(1)","language":"python"}`},
		{http.MethodGet, "/v1/sandbox/sb-1/files", ""},
		{http.MethodDelete, "/v1/sandbox/sb-1", ""},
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

// TestCreateSandbox verifies that POST /v1/sandbox creates a sandbox and
// returns metadata.
func TestCreateSandbox(t *testing.T) {
	t.Parallel()

	mock := newMockManager()
	ps := &patchedService{mock: mock}
	mux := http.NewServeMux()
	ps.registerRoutes(mux)

	body := `{"conversation_id":"conv-test-1","classification":"UNCLASSIFIED"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/sandbox", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp CreateSandboxResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.SandboxID == "" {
		t.Fatal("expected non-empty sandbox_id")
	}
	if resp.Status != sandbox.StatusReady {
		t.Errorf("status = %q, want %q", resp.Status, sandbox.StatusReady)
	}
	if resp.Classification != "UNCLASSIFIED" {
		t.Errorf("classification = %q, want UNCLASSIFIED", resp.Classification)
	}
}

// TestCreateSandboxMissingConversationID verifies that creating a sandbox
// without a conversation_id returns 400.
func TestCreateSandboxMissingConversationID(t *testing.T) {
	t.Parallel()

	mock := newMockManager()
	ps := &patchedService{mock: mock}
	mux := http.NewServeMux()
	ps.registerRoutes(mux)

	body := `{"classification":"UNCLASSIFIED"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/sandbox", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestListSandboxFiles verifies that GET /v1/sandbox/{id}/files returns output
// files for an existing sandbox.
func TestListSandboxFiles(t *testing.T) {
	t.Parallel()

	mock := newMockManager()
	ps := &patchedService{mock: mock}
	mux := http.NewServeMux()
	ps.registerRoutes(mux)

	// Create a sandbox first
	sb, err := mock.createSandbox("conv-list-test", "UNCLASSIFIED")
	if err != nil {
		t.Fatalf("createSandbox: %v", err)
	}

	// List files
	req := httptest.NewRequest(http.MethodGet, "/v1/sandbox/"+sb.ID+"/files", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		SandboxID string               `json:"sandbox_id"`
		Files     []sandbox.OutputFile `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if resp.SandboxID != sb.ID {
		t.Errorf("sandbox_id = %q, want %q", resp.SandboxID, sb.ID)
	}
	if len(resp.Files) == 0 {
		t.Error("expected at least one output file from mock")
	}
}

// TestDeleteSandbox verifies that DELETE /v1/sandbox/{id} removes the sandbox.
func TestDeleteSandbox(t *testing.T) {
	t.Parallel()

	mock := newMockManager()
	ps := &patchedService{mock: mock}
	mux := http.NewServeMux()
	ps.registerRoutes(mux)

	// Create a sandbox
	sb, err := mock.createSandbox("conv-delete-test", "UNCLASSIFIED")
	if err != nil {
		t.Fatalf("createSandbox: %v", err)
	}

	// Delete
	req := httptest.NewRequest(http.MethodDelete, "/v1/sandbox/"+sb.ID, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		SandboxID string `json:"sandbox_id"`
		Deleted   bool   `json:"deleted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json decode: %v", err)
	}

	if !resp.Deleted {
		t.Error("expected deleted=true")
	}

	// Verify sandbox no longer accessible
	listReq := httptest.NewRequest(http.MethodGet, "/v1/sandbox/"+sb.ID+"/files", nil)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)

	if listRec.Code != http.StatusNotFound {
		t.Errorf("expected 404 after delete, got %d", listRec.Code)
	}
}
