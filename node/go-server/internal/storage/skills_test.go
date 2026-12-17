// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"errors"
	"path/filepath"
	"testing"
)

func newTestSkillStore(t *testing.T) *SkillStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "skills")
	store, err := NewSkillStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create skill store: %v", err)
	}
	return store
}

func TestSkillStore_CreateAndGet(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	skill := &Skill{
		Name:        "Summarizer",
		Description: "Summarize text",
		Body:        "You are a summarizer.",
		Tags:        []string{"nlp", "writing"},
		UserID:      "user1",
		Enabled:     true,
	}

	if err := store.Create(skill); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if skill.ID == "" {
		t.Fatal("expected skill ID to be set")
	}
	if !skill.Enabled {
		t.Error("expected skill to be enabled")
	}
	if skill.CreatedAt.IsZero() {
		t.Error("expected CreatedAt to be set")
	}

	got, err := store.Get(skill.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Name != "Summarizer" {
		t.Errorf("expected name 'Summarizer', got '%s'", got.Name)
	}
	if got.Body != "You are a summarizer." {
		t.Errorf("expected body mismatch, got '%s'", got.Body)
	}
	if len(got.Tags) != 2 {
		t.Errorf("expected 2 tags, got %d", len(got.Tags))
	}
}

func TestSkillStore_CreateRequiresName(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	err := store.Create(&Skill{
		Body:   "test",
		UserID: "user1",
	})
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestSkillStore_GetNotFound(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	_, err := store.Get("nonexistent")
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound, got %v", err)
	}
}

func TestSkillStore_List(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	for _, name := range []string{"Beta", "Alpha", "Charlie"} {
		err := store.Create(&Skill{
			Name:    name,
			Body:    "prompt",
			UserID:  "user1",
			Enabled: true,
		})
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	}

	// Create for another user
	err := store.Create(&Skill{
		Name:    "Other",
		Body:    "prompt",
		UserID:  "user2",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	skills, err := store.List("user1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(skills) != 3 {
		t.Errorf("expected 3 skills for user1, got %d", len(skills))
	}

	// Verify alphabetical sort
	if skills[0].Name != "Alpha" {
		t.Errorf("expected first skill 'Alpha', got '%s'", skills[0].Name)
	}
	if skills[1].Name != "Beta" {
		t.Errorf("expected second skill 'Beta', got '%s'", skills[1].Name)
	}

	// List all (empty userID)
	all, err := store.List("")
	if err != nil {
		t.Fatalf("List all failed: %v", err)
	}
	if len(all) != 4 {
		t.Errorf("expected 4 total skills, got %d", len(all))
	}
}

func TestSkillStore_Update(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	skill := &Skill{
		Name:    "Original",
		Body:    "original body",
		UserID:  "user1",
		Enabled: true,
	}
	if err := store.Create(skill); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	skill.Name = "Updated"
	skill.Body = "updated body"
	skill.Tags = []string{"new-tag"}
	if err := store.Update(skill); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := store.Get(skill.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Name != "Updated" {
		t.Errorf("expected name 'Updated', got '%s'", got.Name)
	}
	if got.Body != "updated body" {
		t.Errorf("expected updated body")
	}
	if !got.UpdatedAt.After(got.CreatedAt) {
		t.Error("expected UpdatedAt to be after CreatedAt")
	}
}

func TestSkillStore_UpdateNotFound(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	err := store.Update(&Skill{ID: "nonexistent", Name: "Test", UserID: "user1"})
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound, got %v", err)
	}
}

func TestSkillStore_Delete(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	skill := &Skill{
		Name:    "ToDelete",
		Body:    "prompt",
		UserID:  "user1",
		Enabled: true,
	}
	if err := store.Create(skill); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete(skill.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get(skill.ID)
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound after delete, got %v", err)
	}
}

func TestSkillStore_DeleteNotFound(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	err := store.Delete("nonexistent")
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound, got %v", err)
	}
}

func TestSkillStore_DeleteBuiltInRejected(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	if err := store.SeedBuiltInSkills(); err != nil {
		t.Fatalf("SeedBuiltInSkills failed: %v", err)
	}

	err := store.Delete("builtin_pdf")
	if !errors.Is(err, ErrSkillBuiltIn) {
		t.Errorf("expected ErrSkillBuiltIn, got %v", err)
	}

	// Verify the skill still exists
	got, err := store.Get("builtin_pdf")
	if err != nil {
		t.Fatalf("Get after failed delete: %v", err)
	}
	if got.Name != "PDF Processing" {
		t.Errorf("expected built-in skill to still exist, got %q", got.Name)
	}
}

func TestSkillStore_ToggleEnabled(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	skill := &Skill{
		Name:    "Toggleable",
		Body:    "prompt",
		UserID:  "user1",
		Enabled: true,
	}
	if err := store.Create(skill); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if !skill.Enabled {
		t.Fatal("expected skill to be enabled")
	}

	// Toggle to disabled
	toggled, err := store.ToggleEnabled(skill.ID)
	if err != nil {
		t.Fatalf("ToggleEnabled failed: %v", err)
	}
	if toggled.Enabled {
		t.Error("expected skill to be disabled after first toggle")
	}

	// Toggle back to enabled
	toggled2, err := store.ToggleEnabled(skill.ID)
	if err != nil {
		t.Fatalf("ToggleEnabled failed: %v", err)
	}
	if !toggled2.Enabled {
		t.Error("expected skill to be enabled after second toggle")
	}
}

func TestSkillStore_ToggleNotFound(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	_, err := store.ToggleEnabled("nonexistent")
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound, got %v", err)
	}
}

func TestSkillStore_ListEnabled(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	// Create 3 skills: 2 enabled, 1 disabled
	for _, name := range []string{"EnabledA", "EnabledB"} {
		if err := store.Create(&Skill{Name: name, Body: "p", UserID: "user1", Enabled: true}); err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	}
	disabled := &Skill{Name: "DisabledOne", Body: "p", UserID: "user1", Enabled: true}
	if err := store.Create(disabled); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	// Toggle the disabled one off
	if _, err := store.ToggleEnabled(disabled.ID); err != nil {
		t.Fatalf("ToggleEnabled failed: %v", err)
	}

	enabled, err := store.ListEnabled("user1")
	if err != nil {
		t.Fatalf("ListEnabled failed: %v", err)
	}

	if len(enabled) != 2 {
		t.Errorf("expected 2 enabled skills, got %d", len(enabled))
	}

	for _, sk := range enabled {
		if !sk.Enabled {
			t.Errorf("ListEnabled returned disabled skill: %s", sk.Name)
		}
	}
}

func TestSkillStore_Tags(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	store.Create(&Skill{Name: "A", Body: "p", Tags: []string{"coding", "review"}, UserID: "user1", Enabled: true})
	store.Create(&Skill{Name: "B", Body: "p", Tags: []string{"writing"}, UserID: "user1", Enabled: true})
	store.Create(&Skill{Name: "C", Body: "p", Tags: []string{"coding", "testing"}, UserID: "user1", Enabled: true})

	tags, err := store.Tags("user1")
	if err != nil {
		t.Fatalf("Tags failed: %v", err)
	}

	if len(tags) != 4 {
		t.Errorf("expected 4 distinct tags, got %d: %v", len(tags), tags)
	}

	// Verify sorted
	expected := []string{"coding", "review", "testing", "writing"}
	for i, want := range expected {
		if i >= len(tags) || tags[i] != want {
			t.Errorf("tags[%d] = %q, want %q", i, tags[i], want)
		}
	}
}

func TestSkillStore_TagsEmpty(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	tags, err := store.Tags("user1")
	if err != nil {
		t.Fatalf("Tags failed: %v", err)
	}

	if len(tags) != 0 {
		t.Errorf("expected 0 tags for empty store, got %d", len(tags))
	}
}

func TestSkillStore_Search(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	store.Create(&Skill{Name: "Code Review", Description: "Expert reviewer", Body: "p", Tags: []string{"coding"}, UserID: "user1", Enabled: true})
	store.Create(&Skill{Name: "Writing Helper", Description: "Creative writing", Body: "p", Tags: []string{"writing"}, UserID: "user1", Enabled: true})
	store.Create(&Skill{Name: "Math Tutor", Description: "Math assistance", Body: "p", Tags: []string{"education", "math"}, UserID: "user1", Enabled: true})

	// Search by name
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

func TestSkillStore_CRUDRoundTrip(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	// Create
	skill := &Skill{
		Name:        "Round Trip",
		Description: "full round trip test",
		Body:        "You are helpful.",
		Tags:        []string{"test", "roundtrip"},
		UserID:      "user1",
		Enabled:     true,
	}
	if err := store.Create(skill); err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := skill.ID

	// Read
	got, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "Round Trip" {
		t.Errorf("Name = %q, want 'Round Trip'", got.Name)
	}

	// Update
	got.Name = "Round Trip Updated"
	got.Description = "updated description"
	if err := store.Update(got); err != nil {
		t.Fatalf("Update: %v", err)
	}

	got2, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if got2.Name != "Round Trip Updated" {
		t.Errorf("Name after update = %q", got2.Name)
	}
	if got2.Description != "updated description" {
		t.Errorf("Description after update = %q", got2.Description)
	}

	// Toggle
	toggled, err := store.ToggleEnabled(id)
	if err != nil {
		t.Fatalf("ToggleEnabled: %v", err)
	}
	if toggled.Enabled {
		t.Error("expected disabled after toggle")
	}

	// List
	all, err := store.List("user1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Errorf("List count = %d, want 1", len(all))
	}

	// Delete
	if err := store.Delete(id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, err = store.Get(id)
	if !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("expected ErrSkillNotFound after delete, got %v", err)
	}
}

func TestSkillStore_SeedBuiltInSkills(t *testing.T) {
	t.Parallel()

	store := newTestSkillStore(t)

	if err := store.SeedBuiltInSkills(); err != nil {
		t.Fatalf("SeedBuiltInSkills: %v", err)
	}

	all, err := store.List("")
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(all) != len(builtInSkills) {
		t.Errorf("expected %d built-in skills, got %d", len(builtInSkills), len(all))
	}

	// Verify they are marked built-in
	for _, sk := range all {
		if !sk.BuiltIn {
			t.Errorf("skill %q should be marked built-in", sk.Name)
		}
	}

	// Verify idempotent — second call should not error or duplicate
	if err := store.SeedBuiltInSkills(); err != nil {
		t.Fatalf("SeedBuiltInSkills (idempotent): %v", err)
	}

	all2, err := store.List("")
	if err != nil {
		t.Fatalf("List after re-seed: %v", err)
	}
	if len(all2) != len(builtInSkills) {
		t.Errorf("after re-seed: expected %d skills, got %d", len(builtInSkills), len(all2))
	}
}
