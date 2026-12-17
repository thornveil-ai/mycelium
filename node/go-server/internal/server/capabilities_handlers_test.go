// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleModelCapabilities_ToolCapableModel(t *testing.T) {	t.Parallel()

	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/capabilities", s.handleModelCapabilities)

	req := httptest.NewRequest("GET", "/v1/models/qwen3/capabilities", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var caps ModelCapabilities
	if err := json.Unmarshal(w.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if !caps.Tools {
		t.Error("expected Tools=true for qwen3")
	}
}

func TestHandleModelCapabilities_NonToolModel(t *testing.T) {	t.Parallel()

	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/capabilities", s.handleModelCapabilities)

	req := httptest.NewRequest("GET", "/v1/models/tinyllama/capabilities", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var caps ModelCapabilities
	if err := json.Unmarshal(w.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if caps.Tools {
		t.Error("expected Tools=false for tinyllama")
	}
}

func TestHandleModelCapabilities_MissingName(t *testing.T) {	t.Parallel()

	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/capabilities", s.handleModelCapabilities)

	req := httptest.NewRequest("GET", "/v1/models//capabilities", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	// Empty path param should get a validation error.
	if w.Code == http.StatusOK {
		t.Error("expected non-200 for missing model name")
	}
}
