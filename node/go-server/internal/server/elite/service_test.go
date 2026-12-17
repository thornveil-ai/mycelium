// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package elite

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jeranaias/mycelium/internal/feedback"

	// Pure Go SQLite driver (required by feedback.Store)
	_ "modernc.org/sqlite"
)

// newTestFeedbackStore creates a real feedback.Store backed by a temp SQLite DB.
// The store is automatically closed during test cleanup (before TempDir removal)
// to avoid Windows file-locking errors.
func newTestFeedbackStore(t *testing.T) *feedback.Store {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "feedback_test.db")
	store, err := feedback.NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to create feedback store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// newTestMux creates a Service with the given dependencies, registers routes,
// and returns the ServeMux for use in httptest.
func newTestMux(t *testing.T, fbStore *feedback.Store) *http.ServeMux {
	t.Helper()
	// All dependencies nil except what's provided — handlers guard nil deps.
	svc := NewService(nil, fbStore, nil, nil, nil, nil)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux
}

// -----------------------------------------------------------------------
// FEEDBACK HANDLERS
// -----------------------------------------------------------------------

func TestMessageFeedback_SubmitPositive(t *testing.T) {
	t.Parallel()
	fbStore := newTestFeedbackStore(t)
	mux := newTestMux(t, fbStore)

	body := `{"rating":"positive"}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg1/feedback",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if resp["message_id"] != "msg1" {
		t.Errorf("expected message_id=msg1, got %q", resp["message_id"])
	}
	if resp["status"] != "ok" {
		t.Errorf("expected status=ok, got %q", resp["status"])
	}
}

func TestMessageFeedback_InvalidRating(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	body := `{"rating":"terrible"}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg2/feedback",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMessageFeedback_ClearWithNull(t *testing.T) {
	t.Parallel()
	fbStore := newTestFeedbackStore(t)
	mux := newTestMux(t, fbStore)

	// First submit positive feedback.
	body := `{"rating":"positive"}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg3/feedback",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: expected 200, got %d", rec.Code)
	}

	// Clear feedback with null rating.
	body = `{"rating":null}`
	req = httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg3/feedback",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMessageFeedback_InvalidBody(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg4/feedback",
		bytes.NewBufferString("not-json"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

// -----------------------------------------------------------------------
// FEEDBACK LIST & STATS (nil dependency)
// -----------------------------------------------------------------------

func TestFeedbackStats_NilStore(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil) // no feedback store

	req := httptest.NewRequest("GET", "/api/v1/elite/feedback/stats", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false, got %v", resp["enabled"])
	}
}

func TestFeedbackList_NilStore(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/feedback?rating=positive&limit=10", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when feedback store is nil")
	}
}

func TestFeedbackStats_WithStore(t *testing.T) {
	t.Parallel()
	fbStore := newTestFeedbackStore(t)
	mux := newTestMux(t, fbStore)

	req := httptest.NewRequest("GET", "/api/v1/elite/feedback/stats", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// MODEL POOL (nil pool = not enabled)
// -----------------------------------------------------------------------

func TestEliteModels_NilPool(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/models", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when pool is nil")
	}
}

func TestEliteVRAM_NilPool(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/vram", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when pool is nil")
	}
}

// -----------------------------------------------------------------------
// NIL DEPENDENCY HANDLERS (training, dataset, eval, ab)
// -----------------------------------------------------------------------

func TestTrainingStatus_NilTrainer(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/training/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when trainer is nil")
	}
}

func TestDatasetStatus_NilBuilder(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/dataset/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when builder is nil")
	}
}

func TestEvalResults_NilEvaluator(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/eval/results", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when evaluator is nil")
	}
}

func TestABStatus_NilManager(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	req := httptest.NewRequest("GET", "/api/v1/elite/ab/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["enabled"] != false {
		t.Errorf("expected enabled=false when AB manager is nil")
	}
}

// -----------------------------------------------------------------------
// CORRECTION HANDLER
// -----------------------------------------------------------------------

func TestMessageCorrection_NilFeedbackStore(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, nil)

	body := `{"correction":"The right answer is 42"}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg5/correction",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	// Should return 400 because the feedback store is nil
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 (store not available), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMessageCorrection_Success(t *testing.T) {
	t.Parallel()
	fbStore := newTestFeedbackStore(t)
	mux := newTestMux(t, fbStore)

	body := `{"correction":"The right answer is 42"}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg6/correction",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp["message_id"] != "msg6" {
		t.Errorf("expected message_id=msg6, got %q", resp["message_id"])
	}
}

func TestMessageCorrection_EmptyBody(t *testing.T) {
	t.Parallel()
	fbStore := newTestFeedbackStore(t)
	mux := newTestMux(t, fbStore)

	body := `{"correction":""}`
	req := httptest.NewRequest("POST",
		"/api/v1/conversations/conv1/messages/msg7/correction",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty correction, got %d", rec.Code)
	}
}
