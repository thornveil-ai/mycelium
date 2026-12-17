// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package skillsapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/server/skillsapi"
	"github.com/jeranaias/mycelium/internal/storage"
)

// setupService creates a skillsapi.Service backed by a temp-dir skill store
// (no registry) and returns the service and a ready-to-use ServeMux.
func setupService(t *testing.T) (*skillsapi.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()

	skillStore, err := storage.NewSkillStoreWithDir(dir)
	if err != nil {
		t.Fatalf("NewSkillStoreWithDir: %v", err)
	}

	// Pass nil registry -- tests don't need embedded skill enrichment.
	svc := skillsapi.NewService(skillStore, nil)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return svc, mux
}

// setupServiceWithBuiltins creates a service and seeds built-in skills.
func setupServiceWithBuiltins(t *testing.T) (*skillsapi.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()

	skillStore, err := storage.NewSkillStoreWithDir(dir)
	if err != nil {
		t.Fatalf("NewSkillStoreWithDir: %v", err)
	}

	if err := skillStore.SeedBuiltInSkills(); err != nil {
		t.Fatalf("SeedBuiltInSkills: %v", err)
	}

	svc := skillsapi.NewService(skillStore, nil)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return svc, mux
}

// createSkill is a test helper that POSTs a skill and returns its parsed response.
func createSkill(t *testing.T, mux *http.ServeMux, name string) skillsapi.SkillV1Response {
	t.Helper()
	body := `{"name":"` + name + `","description":"test skill","body":"do stuff","tags":["test"]}`
	req := httptest.NewRequest("POST", "/v1/skills", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("create skill %q: status=%d body=%s", name, w.Code, w.Body.String())
	}

	var resp skillsapi.SkillV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestCreateSkill_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"name":"Summarizer","description":"Summarize text","body":"You are a summarizer.","tags":["nlp"]}`
	req := httptest.NewRequest("POST", "/v1/skills", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", w.Code, w.Body.String())
	}

	var resp skillsapi.SkillV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "Summarizer" {
		t.Errorf("name = %q, want Summarizer", resp.Name)
	}
	if !resp.Enabled {
		t.Error("expected new skill to be enabled by default")
	}
	if resp.ID == "" {
		t.Error("expected non-empty ID")
	}
}

func TestCreateSkill_MissingName(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	body := `{"description":"no name"}`
	req := httptest.NewRequest("POST", "/v1/skills", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestListSkills_AfterCreate(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	createSkill(t, mux, "Skill-1")
	createSkill(t, mux, "Skill-2")

	req := httptest.NewRequest("GET", "/v1/skills", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Skills []skillsapi.SkillV1Response `json:"skills"`
		Total  int                          `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Errorf("total = %d, want 2", resp.Total)
	}
}

func TestGetSkill_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createSkill(t, mux, "GetMe")

	req := httptest.NewRequest("GET", "/v1/skills/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp skillsapi.SkillV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "GetMe" {
		t.Errorf("name = %q, want GetMe", resp.Name)
	}
}

func TestGetSkill_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/skills/nonexistent", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestUpdateSkill_DisableToggle(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createSkill(t, mux, "Toggleable")

	// Disable the skill
	body := `{"enabled":false}`
	req := httptest.NewRequest("PUT", "/v1/skills/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp skillsapi.SkillV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Enabled {
		t.Error("expected Enabled=false after disable")
	}

	// Re-enable the skill
	body2 := `{"enabled":true}`
	req2 := httptest.NewRequest("PUT", "/v1/skills/"+created.ID, strings.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)

	if w2.Code != http.StatusOK {
		t.Fatalf("re-enable status = %d, want 200", w2.Code)
	}

	var resp2 skillsapi.SkillV1Response
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp2.Enabled {
		t.Error("expected Enabled=true after re-enable")
	}
}

func TestDeleteSkill_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createSkill(t, mux, "DeleteMe")

	req := httptest.NewRequest("DELETE", "/v1/skills/"+created.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}

	// Verify it's gone
	req2 := httptest.NewRequest("GET", "/v1/skills/"+created.ID, nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Fatalf("after delete: status = %d, want 404", w2.Code)
	}
}

func TestDeleteSkill_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("DELETE", "/v1/skills/no-such-id", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestCreateAndGetSkill_Persistence(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	// Step 1: Create a skill via POST.
	createBody := `{"name":"Persist Skill","description":"round-trip test","body":"You are a helpful assistant.","tags":["test","persist"]}`
	createReq := httptest.NewRequest("POST", "/v1/skills", strings.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createW := httptest.NewRecorder()
	mux.ServeHTTP(createW, createReq)

	if createW.Code != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201; body = %s", createW.Code, createW.Body.String())
	}

	var created skillsapi.SkillV1Response
	if err := json.Unmarshal(createW.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected non-empty skill ID from create")
	}

	// Step 2: GET the same skill by ID.
	getReq := httptest.NewRequest("GET", "/v1/skills/"+created.ID, nil)
	getW := httptest.NewRecorder()
	mux.ServeHTTP(getW, getReq)

	if getW.Code != http.StatusOK {
		t.Fatalf("get: status = %d, want 200; body = %s", getW.Code, getW.Body.String())
	}

	var fetched skillsapi.SkillV1Response
	if err := json.Unmarshal(getW.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode get response: %v", err)
	}

	// Step 3: Assert name and body content match.
	if fetched.Name != "Persist Skill" {
		t.Errorf("name = %q, want %q", fetched.Name, "Persist Skill")
	}
	if fetched.Body != "You are a helpful assistant." {
		t.Errorf("body = %q, want %q", fetched.Body, "You are a helpful assistant.")
	}
	if fetched.Description != "round-trip test" {
		t.Errorf("description = %q, want %q", fetched.Description, "round-trip test")
	}
	if fetched.ID != created.ID {
		t.Errorf("id mismatch: got %q, want %q", fetched.ID, created.ID)
	}
	if !fetched.Enabled {
		t.Error("expected Enabled=true for newly created skill")
	}
	if fetched.CreatedAt != created.CreatedAt {
		t.Errorf("created_at = %q, want %q", fetched.CreatedAt, created.CreatedAt)
	}
}

// ---------------------------------------------------------------------------
// Toggle endpoint tests
// ---------------------------------------------------------------------------

func TestToggleSkill_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	created := createSkill(t, mux, "ToggleMe")
	if !created.Enabled {
		t.Fatal("expected new skill to be enabled")
	}

	// Toggle to disabled
	req := httptest.NewRequest("POST", "/v1/skills/"+created.ID+"/toggle", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("toggle status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp skillsapi.SkillV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Enabled {
		t.Error("expected Enabled=false after toggle")
	}

	// Toggle back to enabled
	req2 := httptest.NewRequest("POST", "/v1/skills/"+created.ID+"/toggle", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)

	if w2.Code != http.StatusOK {
		t.Fatalf("re-toggle status = %d, want 200", w2.Code)
	}

	var resp2 skillsapi.SkillV1Response
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp2.Enabled {
		t.Error("expected Enabled=true after re-toggle")
	}
}

func TestToggleSkill_NotFound(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("POST", "/v1/skills/nonexistent/toggle", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

// ---------------------------------------------------------------------------
// Categories (tags) endpoint tests
// ---------------------------------------------------------------------------

func TestListCategories_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupServiceWithBuiltins(t)

	req := httptest.NewRequest("GET", "/v1/skills/categories", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp struct {
		Categories []string `json:"categories"`
		Total      int      `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp.Total == 0 {
		t.Error("expected at least 1 category from built-in skills")
	}
	if len(resp.Categories) != resp.Total {
		t.Errorf("categories length %d != total %d", len(resp.Categories), resp.Total)
	}
}

func TestListCategories_Empty(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	req := httptest.NewRequest("GET", "/v1/skills/categories", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Categories []string `json:"categories"`
		Total      int      `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 0 {
		t.Errorf("expected 0 categories, got %d", resp.Total)
	}
}

// ---------------------------------------------------------------------------
// Active (enabled only) endpoint tests
// ---------------------------------------------------------------------------

func TestListActiveSkills_Success(t *testing.T) {
	t.Parallel()
	_, mux := setupService(t)

	// Create 2 skills, then disable one
	s1 := createSkill(t, mux, "Active-1")
	createSkill(t, mux, "Active-2")

	// Disable the first one via toggle
	toggleReq := httptest.NewRequest("POST", "/v1/skills/"+s1.ID+"/toggle", nil)
	toggleW := httptest.NewRecorder()
	mux.ServeHTTP(toggleW, toggleReq)
	if toggleW.Code != http.StatusOK {
		t.Fatalf("toggle status = %d", toggleW.Code)
	}

	// List active
	req := httptest.NewRequest("GET", "/v1/skills/active", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp struct {
		Skills []skillsapi.SkillV1Response `json:"skills"`
		Total  int                          `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp.Total != 1 {
		t.Errorf("expected 1 active skill, got %d", resp.Total)
	}
	if len(resp.Skills) > 0 && resp.Skills[0].Name != "Active-2" {
		t.Errorf("expected Active-2, got %q", resp.Skills[0].Name)
	}
}

// ---------------------------------------------------------------------------
// Delete built-in rejection tests
// ---------------------------------------------------------------------------

func TestDeleteSkill_BuiltInRejected(t *testing.T) {
	t.Parallel()
	_, mux := setupServiceWithBuiltins(t)

	req := httptest.NewRequest("DELETE", "/v1/skills/builtin_pdf", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", w.Code, w.Body.String())
	}
}

// ---------------------------------------------------------------------------
// Category filter on list endpoint tests
// ---------------------------------------------------------------------------

func TestListSkills_CategoryFilter(t *testing.T) {
	t.Parallel()
	_, mux := setupServiceWithBuiltins(t)

	// Filter by "document" tag — should return several built-in skills
	req := httptest.NewRequest("GET", "/v1/skills?category=document", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}

	var resp struct {
		Skills []skillsapi.SkillV1Response `json:"skills"`
		Total  int                          `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp.Total == 0 {
		t.Error("expected at least 1 skill with 'document' tag")
	}

	// Filter by nonexistent category
	req2 := httptest.NewRequest("GET", "/v1/skills?category=nonexistent_category_xyz", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)

	if w2.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w2.Code)
	}

	var resp2 struct {
		Skills []skillsapi.SkillV1Response `json:"skills"`
		Total  int                          `json:"total"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp2.Total != 0 {
		t.Errorf("expected 0 skills for nonexistent category, got %d", resp2.Total)
	}
}
