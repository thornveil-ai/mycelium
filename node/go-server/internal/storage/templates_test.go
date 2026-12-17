// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"errors"
	"path/filepath"
	"testing"
)

func newTestTemplateStore(t *testing.T) *TemplateStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "templates")
	store, err := NewTemplateStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create template store: %v", err)
	}
	return store
}

func TestTemplateStore_CreateAndGet(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	tmpl := &Template{
		Title:        "Code Review",
		Description:  "Expert code reviewer",
		SystemPrompt: "You are an expert code reviewer.",
		Tags:         []string{"coding", "review"},
		UserID:       "user1",
	}

	if err := store.Create(tmpl); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if tmpl.ID == "" {
		t.Fatal("expected template ID to be set")
	}

	got, err := store.Get(tmpl.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Title != "Code Review" {
		t.Errorf("expected title 'Code Review', got '%s'", got.Title)
	}
	if got.SystemPrompt != "You are an expert code reviewer." {
		t.Errorf("expected system_prompt mismatch")
	}
	if len(got.Tags) != 2 {
		t.Errorf("expected 2 tags, got %d", len(got.Tags))
	}
}

func TestTemplateStore_CreateRequiresTitle(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	err := store.Create(&Template{
		SystemPrompt: "test",
		UserID:       "user1",
	})
	if err == nil {
		t.Fatal("expected error for empty title")
	}
}

func TestTemplateStore_CreateRequiresSystemPrompt(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	err := store.Create(&Template{
		Title:  "Test",
		UserID: "user1",
	})
	if err == nil {
		t.Fatal("expected error for empty system_prompt")
	}
}

func TestTemplateStore_List(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	for _, title := range []string{"Beta", "Alpha", "Charlie"} {
		err := store.Create(&Template{
			Title:        title,
			SystemPrompt: "prompt",
			UserID:       "user1",
		})
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	}

	// Create for another user
	err := store.Create(&Template{
		Title:        "Other",
		SystemPrompt: "prompt",
		UserID:       "user2",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	templates, err := store.List("user1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(templates) != 3 {
		t.Errorf("expected 3 templates for user1, got %d", len(templates))
	}

	// Verify alphabetical sort
	if templates[0].Title != "Alpha" {
		t.Errorf("expected first template 'Alpha', got '%s'", templates[0].Title)
	}
	if templates[1].Title != "Beta" {
		t.Errorf("expected second template 'Beta', got '%s'", templates[1].Title)
	}

	// List all
	all, err := store.List("")
	if err != nil {
		t.Fatalf("List all failed: %v", err)
	}
	if len(all) != 4 {
		t.Errorf("expected 4 total templates, got %d", len(all))
	}
}

func TestTemplateStore_Update(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	tmpl := &Template{
		Title:        "Original",
		SystemPrompt: "original prompt",
		UserID:       "user1",
	}
	if err := store.Create(tmpl); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	tmpl.Title = "Updated"
	tmpl.SystemPrompt = "updated prompt"
	tmpl.Tags = []string{"new-tag"}
	if err := store.Update(tmpl); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := store.Get(tmpl.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Title != "Updated" {
		t.Errorf("expected title 'Updated', got '%s'", got.Title)
	}
	if got.SystemPrompt != "updated prompt" {
		t.Errorf("expected updated system_prompt")
	}
	if !got.UpdatedAt.After(got.CreatedAt) {
		t.Error("expected UpdatedAt to be after CreatedAt")
	}
}

func TestTemplateStore_UpdateNotFound(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	err := store.Update(&Template{ID: "nonexistent", Title: "Test", UserID: "user1"})
	if !errors.Is(err, ErrTemplateNotFound) {
		t.Errorf("expected ErrTemplateNotFound, got %v", err)
	}
}

func TestTemplateStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	tmpl := &Template{
		Title:        "ToDelete",
		SystemPrompt: "prompt",
		UserID:       "user1",
	}
	if err := store.Create(tmpl); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete(tmpl.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get(tmpl.ID)
	if !errors.Is(err, ErrTemplateNotFound) {
		t.Errorf("expected ErrTemplateNotFound, got %v", err)
	}
}

func TestTemplateStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	err := store.Delete("nonexistent")
	if !errors.Is(err, ErrTemplateNotFound) {
		t.Errorf("expected ErrTemplateNotFound, got %v", err)
	}
}

func TestTemplateStore_Search(t *testing.T) {	t.Parallel()

	store := newTestTemplateStore(t)

	store.Create(&Template{Title: "Code Review", Description: "Expert reviewer", SystemPrompt: "prompt", Tags: []string{"coding"}, UserID: "user1"})
	store.Create(&Template{Title: "Writing Helper", Description: "Creative writing", SystemPrompt: "prompt", Tags: []string{"writing"}, UserID: "user1"})
	store.Create(&Template{Title: "Math Tutor", Description: "Math assistance", SystemPrompt: "prompt", Tags: []string{"education", "math"}, UserID: "user1"})

	// Search by title
	results, err := store.Search("user1", "code")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result for 'code', got %d", len(results))
	}

	// Search by tag
	results, err = store.Search("user1", "math")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result for 'math' tag, got %d", len(results))
	}

	// Search by description
	results, err = store.Search("user1", "creative")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result for 'creative', got %d", len(results))
	}

	// Empty query returns all
	results, err = store.Search("user1", "")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 3 {
		t.Errorf("expected 3 results for empty query, got %d", len(results))
	}

	// No matches
	results, err = store.Search("user1", "nonexistent")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}
