// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ============================================================================
// TESTS: RenderTemplate
// ============================================================================

func TestRenderTemplate_Basic(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Test",
		Content: "Hello, {{name}}! Welcome to {{place}}.",
		Variables: []TemplateVariable{
			{Name: "name", Required: true},
			{Name: "place", Default: "the world", Required: false},
		},
	}

	result, err := RenderTemplate(tmpl, map[string]string{
		"name":  "Alice",
		"place": "RigRun",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := "Hello, Alice! Welcome to RigRun."
	if result != expected {
		t.Errorf("expected %q, got %q", expected, result)
	}
}

func TestRenderTemplate_DefaultValues(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Test",
		Content: "Language: {{language}}",
		Variables: []TemplateVariable{
			{Name: "language", Default: "Go", Required: false},
		},
	}

	result, err := RenderTemplate(tmpl, map[string]string{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := "Language: Go"
	if result != expected {
		t.Errorf("expected %q, got %q", expected, result)
	}
}

func TestRenderTemplate_MissingRequiredVariable(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Test",
		Content: "Task: {{task}}",
		Variables: []TemplateVariable{
			{Name: "task", Required: true},
		},
	}

	_, err := RenderTemplate(tmpl, map[string]string{})
	if err == nil {
		t.Fatal("expected error for missing required variable")
	}
	if !strings.Contains(err.Error(), "task") {
		t.Errorf("error should mention missing variable 'task': %v", err)
	}
}

func TestRenderTemplate_EmptyVarsMap(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Test",
		Content: "No vars here.",
	}

	result, err := RenderTemplate(tmpl, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result != "No vars here." {
		t.Errorf("expected 'No vars here.', got %q", result)
	}
}

// ============================================================================
// TESTS: ValidateTemplate
// ============================================================================

func TestValidateTemplate_Valid(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Valid Template",
		Content: "Some content here.",
	}
	if err := ValidateTemplate(tmpl); err != nil {
		t.Errorf("unexpected validation error: %v", err)
	}
}

func TestValidateTemplate_EmptyContent(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Empty Content",
		Content: "",
	}
	err := ValidateTemplate(tmpl)
	if err == nil {
		t.Fatal("expected validation error for empty content")
	}
}

func TestValidateTemplate_EmptyName(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "",
		Content: "Some content.",
	}
	err := ValidateTemplate(tmpl)
	if err == nil {
		t.Fatal("expected validation error for empty name")
	}
}

func TestValidateTemplate_ContentTooLong(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    "Long Content",
		Content: strings.Repeat("x", MaxTemplateContentLength+1),
	}
	err := ValidateTemplate(tmpl)
	if err == nil {
		t.Fatal("expected validation error for content too long")
	}
}

func TestValidateTemplate_NameTooLong(t *testing.T) {	t.Parallel()

	tmpl := &Template{
		Name:    strings.Repeat("x", MaxTemplateNameLength+1),
		Content: "Some content.",
	}
	err := ValidateTemplate(tmpl)
	if err == nil {
		t.Fatal("expected validation error for name too long")
	}
}

// ============================================================================
// TESTS: FileTemplateStore CRUD
// ============================================================================

func TestFileTemplateStore_CRUD(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, err := NewFileTemplateStoreWithDir(tmpDir)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	// Create
	tmpl := &Template{
		Name:    "Test Template",
		Content: "Hello, {{name}}!",
		Variables: []TemplateVariable{
			{Name: "name", Required: true},
		},
		Category: "test",
	}

	if err := store.Create(tmpl); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	if tmpl.ID == "" {
		t.Fatal("template ID should be set after create")
	}
	if tmpl.CreatedAt.IsZero() {
		t.Fatal("created_at should be set after create")
	}

	// Verify file exists
	if _, err := os.Stat(filepath.Join(tmpDir, tmpl.ID+".json")); os.IsNotExist(err) {
		t.Fatal("template file should exist on disk")
	}

	// Get
	retrieved, err := store.Get(tmpl.ID)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if retrieved.Name != "Test Template" {
		t.Errorf("expected name 'Test Template', got %q", retrieved.Name)
	}

	// Update
	retrieved.Name = "Updated Template"
	if err := store.Update(retrieved); err != nil {
		t.Fatalf("update failed: %v", err)
	}

	updated, err := store.Get(tmpl.ID)
	if err != nil {
		t.Fatalf("get after update failed: %v", err)
	}
	if updated.Name != "Updated Template" {
		t.Errorf("expected updated name, got %q", updated.Name)
	}

	// List
	all, err := store.List()
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	// Should include built-in templates + our custom one
	builtinCount := len(builtinTemplates())
	if len(all) != builtinCount+1 {
		t.Errorf("expected %d templates, got %d", builtinCount+1, len(all))
	}

	// Delete
	if err := store.Delete(tmpl.ID); err != nil {
		t.Fatalf("delete failed: %v", err)
	}

	_, err = store.Get(tmpl.ID)
	if err != ErrTemplateNotFound {
		t.Errorf("expected ErrTemplateNotFound after delete, got %v", err)
	}
}

func TestFileTemplateStore_GetNotFound(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, _ := NewFileTemplateStoreWithDir(tmpDir)

	_, err := store.Get("nonexistent_id")
	if err != ErrTemplateNotFound {
		t.Errorf("expected ErrTemplateNotFound, got %v", err)
	}
}

func TestFileTemplateStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, _ := NewFileTemplateStoreWithDir(tmpDir)

	err := store.Delete("nonexistent_id")
	if err != ErrTemplateNotFound {
		t.Errorf("expected ErrTemplateNotFound, got %v", err)
	}
}

func TestFileTemplateStore_CannotModifyBuiltin(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, _ := NewFileTemplateStoreWithDir(tmpDir)

	// Try to update a built-in template
	tmpl := &Template{
		ID:      "builtin_default_chat",
		Name:    "Modified",
		Content: "Modified content",
	}
	err := store.Update(tmpl)
	if err != ErrBuiltinTemplate {
		t.Errorf("expected ErrBuiltinTemplate, got %v", err)
	}

	// Try to delete a built-in template
	err = store.Delete("builtin_default_chat")
	if err != ErrBuiltinTemplate {
		t.Errorf("expected ErrBuiltinTemplate for delete, got %v", err)
	}
}

// ============================================================================
// TESTS: Built-in Templates
// ============================================================================

func TestBuiltinTemplates(t *testing.T) {	t.Parallel()

	templates := builtinTemplates()

	if len(templates) != 4 {
		t.Fatalf("expected 4 built-in templates, got %d", len(templates))
	}

	expectedNames := map[string]bool{
		"Default Chat":       false,
		"Code Assistant":     false,
		"Creative Writing":   false,
		"Technical Analysis": false,
	}

	for _, tmpl := range templates {
		if !tmpl.IsBuiltin {
			t.Errorf("template %q should be marked as built-in", tmpl.Name)
		}
		if _, ok := expectedNames[tmpl.Name]; !ok {
			t.Errorf("unexpected built-in template: %q", tmpl.Name)
		}
		expectedNames[tmpl.Name] = true

		// Validate each built-in template
		if err := ValidateTemplate(tmpl); err != nil {
			t.Errorf("built-in template %q fails validation: %v", tmpl.Name, err)
		}
	}

	for name, found := range expectedNames {
		if !found {
			t.Errorf("missing built-in template: %q", name)
		}
	}
}

func TestBuiltinTemplates_GetByID(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, _ := NewFileTemplateStoreWithDir(tmpDir)

	tmpl, err := store.Get("builtin_code_assistant")
	if err != nil {
		t.Fatalf("failed to get built-in template: %v", err)
	}
	if tmpl.Name != "Code Assistant" {
		t.Errorf("expected 'Code Assistant', got %q", tmpl.Name)
	}
}

func TestBuiltinTemplates_Render(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	store, _ := NewFileTemplateStoreWithDir(tmpDir)

	tmpl, err := store.Get("builtin_code_assistant")
	if err != nil {
		t.Fatalf("failed to get template: %v", err)
	}

	result, err := RenderTemplate(tmpl, map[string]string{
		"language": "Rust",
		"task":     "Implement a binary search.",
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}

	if !strings.Contains(result, "Rust") {
		t.Error("rendered template should contain 'Rust'")
	}
	if !strings.Contains(result, "Implement a binary search") {
		t.Error("rendered template should contain the task")
	}
}
