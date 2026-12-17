// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// =============================================================================
// HELPERS
// =============================================================================

func newTestProjectStore(t *testing.T) *ProjectStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects")
	store, err := NewProjectStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create project store: %v", err)
	}
	return store
}

// =============================================================================
// CRUD TESTS
// =============================================================================

func TestProjectStore_CreateAndGet(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		Name:                "Test Project",
		Description:         "A test project",
		ClassificationFloor: "unclassified",
	}

	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if project.ID == "" {
		t.Fatal("expected project ID to be set")
	}
	if !strings.HasPrefix(project.ID, "proj_") {
		t.Errorf("expected ID prefix 'proj_', got %q", project.ID)
	}
	if project.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}
	if project.UpdatedAt.IsZero() {
		t.Fatal("expected UpdatedAt to be set")
	}

	got, err := store.Get(project.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Name != "Test Project" {
		t.Errorf("expected name 'Test Project', got %q", got.Name)
	}
	if got.Description != "A test project" {
		t.Errorf("expected description 'A test project', got %q", got.Description)
	}
	if got.ClassificationFloor != "unclassified" {
		t.Errorf("expected classification floor 'unclassified', got %q", got.ClassificationFloor)
	}
}

func TestProjectStore_CreateWithExplicitID(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		ID:                  "proj_custom_id",
		Name:                "Custom ID Project",
		ClassificationFloor: "cui",
	}

	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if project.ID != "proj_custom_id" {
		t.Errorf("expected custom ID 'proj_custom_id', got %q", project.ID)
	}

	// Creating again with the same ID should fail
	dup := &Project{
		ID:                  "proj_custom_id",
		Name:                "Duplicate",
		ClassificationFloor: "unclassified",
	}
	err := store.Create(dup)
	if err == nil {
		t.Fatal("expected error for duplicate ID")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Errorf("expected 'already exists' error, got: %v", err)
	}
}

func TestProjectStore_GetNotFound(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	_, err := store.Get("proj_nonexistent")
	if err == nil {
		t.Fatal("expected error for non-existent project")
	}
	if !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("expected ErrProjectNotFound, got: %v", err)
	}
	if !IsProjectNotFound(err) {
		t.Error("expected IsProjectNotFound to return true")
	}
}

func TestProjectStore_Update(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		Name:                "Original",
		ClassificationFloor: "unclassified",
	}
	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	originalCreatedAt := project.CreatedAt

	// Update the project
	project.Name = "Updated"
	project.Description = "updated description"
	if err := store.Update(project); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := store.Get(project.ID)
	if err != nil {
		t.Fatalf("Get after update failed: %v", err)
	}

	if got.Name != "Updated" {
		t.Errorf("expected name 'Updated', got %q", got.Name)
	}
	if got.Description != "updated description" {
		t.Errorf("expected description 'updated description', got %q", got.Description)
	}
	// CreatedAt should be preserved
	if !got.CreatedAt.Equal(originalCreatedAt) {
		t.Error("expected CreatedAt to be preserved after update")
	}
	// UpdatedAt should be newer
	if !got.UpdatedAt.After(originalCreatedAt) {
		t.Error("expected UpdatedAt to be newer than CreatedAt after update")
	}
}

func TestProjectStore_UpdateNotFound(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		ID:                  "proj_nonexistent",
		Name:                "Ghost",
		ClassificationFloor: "unclassified",
	}
	err := store.Update(project)
	if err == nil {
		t.Fatal("expected error updating non-existent project")
	}
	if !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("expected ErrProjectNotFound, got: %v", err)
	}
}

func TestProjectStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		Name:                "To Delete",
		ClassificationFloor: "unclassified",
	}
	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete(project.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get(project.ID)
	if !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("expected ErrProjectNotFound after delete, got: %v", err)
	}
}

func TestProjectStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	err := store.Delete("proj_nonexistent")
	if err == nil {
		t.Fatal("expected error deleting non-existent project")
	}
	if !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("expected ErrProjectNotFound, got: %v", err)
	}
}

func TestProjectStore_List(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	// Create projects in reverse alphabetical order
	names := []string{"Charlie", "Alpha", "Bravo"}
	for _, name := range names {
		err := store.Create(&Project{
			Name:                name,
			ClassificationFloor: "unclassified",
		})
		if err != nil {
			t.Fatalf("Create %q failed: %v", name, err)
		}
	}

	projects, err := store.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(projects) != 3 {
		t.Fatalf("expected 3 projects, got %d", len(projects))
	}

	// Should be sorted alphabetically
	expected := []string{"Alpha", "Bravo", "Charlie"}
	for i, p := range projects {
		if p.Name != expected[i] {
			t.Errorf("projects[%d].Name = %q, want %q", i, p.Name, expected[i])
		}
	}
}

func TestProjectStore_ListEmpty(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	projects, err := store.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(projects) != 0 {
		t.Errorf("expected 0 projects, got %d", len(projects))
	}
}

// =============================================================================
// VALIDATION TESTS
// =============================================================================

func TestProjectStore_CreateEmptyName(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	tests := []struct {
		name string
		val  string
	}{
		{"empty", ""},
		{"whitespace only", "   "},
		{"tabs", "\t\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			project := &Project{
				Name:                tt.val,
				ClassificationFloor: "unclassified",
			}
			err := store.Create(project)
			if err == nil {
				t.Error("expected error for empty/whitespace name")
			}
			if err != nil && !strings.Contains(err.Error(), "name is required") {
				t.Errorf("expected 'name is required' error, got: %v", err)
			}
		})
	}
}

func TestProjectStore_PathTraversalRejection(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	badIDs := []struct {
		name string
		id   string
	}{
		{"dot-dot", "proj_../../etc/passwd"},
		{"forward slash", "proj_foo/bar"},
		{"backslash", "proj_foo\\bar"},
		{"null byte", "proj_\x00evil"},
	}

	for _, tt := range badIDs {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			project := &Project{
				ID:                  tt.id,
				Name:                "Malicious",
				ClassificationFloor: "unclassified",
			}
			err := store.Create(project)
			if err == nil {
				t.Error("expected error for path traversal ID")
			}

			// Also test Get with bad IDs
			_, err = store.Get(tt.id)
			if err == nil {
				t.Error("expected error for Get with path traversal ID")
			}

			// And Delete
			err = store.Delete(tt.id)
			if err == nil {
				t.Error("expected error for Delete with path traversal ID")
			}
		})
	}
}

func TestProjectStore_ClassificationFloorValidation(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	validFloors := []string{"unclassified", "cui", "confidential", "secret", "top_secret"}
	for _, floor := range validFloors {
		t.Run("valid_"+floor, func(t *testing.T) {			t.Parallel()

			project := &Project{
				Name:                "Project " + floor,
				ClassificationFloor: floor,
			}
			if err := store.Create(project); err != nil {
				t.Errorf("Create with valid floor %q failed: %v", floor, err)
			}
		})
	}

	invalidFloors := []string{"BOGUS", "toplevel", "TS//SCI", "unknown"}
	for _, floor := range invalidFloors {
		t.Run("invalid_"+floor, func(t *testing.T) {			t.Parallel()

			project := &Project{
				Name:                "Bad Floor Project",
				ClassificationFloor: floor,
			}
			err := store.Create(project)
			if err == nil {
				t.Errorf("expected error for invalid floor %q", floor)
			}
			if err != nil && !strings.Contains(err.Error(), "invalid classification floor") {
				t.Errorf("expected 'invalid classification floor' error, got: %v", err)
			}
		})
	}
}

func TestProjectStore_ClassificationFloorDefaultsToUnclassified(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		Name: "No Floor Set",
		// ClassificationFloor intentionally left empty
	}
	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	got, err := store.Get(project.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.ClassificationFloor != "unclassified" {
		t.Errorf("expected default floor 'unclassified', got %q", got.ClassificationFloor)
	}
}

// =============================================================================
// ARCHIVE / UNARCHIVE TESTS
// =============================================================================

func TestProjectStore_ArchiveAndUnarchive(t *testing.T) {	t.Parallel()

	store := newTestProjectStore(t)

	project := &Project{
		Name:                "Archivable",
		ClassificationFloor: "unclassified",
	}
	if err := store.Create(project); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// Archive
	if err := store.Archive(project.ID); err != nil {
		t.Fatalf("Archive failed: %v", err)
	}

	got, err := store.Get(project.ID)
	if err != nil {
		t.Fatalf("Get after archive failed: %v", err)
	}
	if got.ArchivedAt == nil {
		t.Fatal("expected ArchivedAt to be set after archive")
	}

	// List should exclude archived projects
	list, err := store.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected 0 projects in List (archived), got %d", len(list))
	}

	// ListAll should include archived projects
	listAll, err := store.ListAll()
	if err != nil {
		t.Fatalf("ListAll failed: %v", err)
	}
	if len(listAll) != 1 {
		t.Errorf("expected 1 project in ListAll, got %d", len(listAll))
	}

	// Archive again should fail
	err = store.Archive(project.ID)
	if err == nil {
		t.Error("expected error archiving already archived project")
	}
	if err != nil && !strings.Contains(err.Error(), "already archived") {
		t.Errorf("expected 'already archived' error, got: %v", err)
	}

	// Unarchive
	if err := store.Unarchive(project.ID); err != nil {
		t.Fatalf("Unarchive failed: %v", err)
	}

	got, err = store.Get(project.ID)
	if err != nil {
		t.Fatalf("Get after unarchive failed: %v", err)
	}
	if got.ArchivedAt != nil {
		t.Error("expected ArchivedAt to be nil after unarchive")
	}

	// Unarchive again should fail
	err = store.Unarchive(project.ID)
	if err == nil {
		t.Error("expected error unarchiving non-archived project")
	}
	if err != nil && !strings.Contains(err.Error(), "not archived") {
		t.Errorf("expected 'not archived' error, got: %v", err)
	}
}

// =============================================================================
// CLASSIFICATION LEVEL TESTS
// =============================================================================

func TestClassificationLevel(t *testing.T) {	t.Parallel()

	tests := []struct {
		input    string
		expected int
	}{
		{"unclassified", 0},
		{"UNCLASSIFIED", 0},
		{"cui", 1},
		{"CUI", 1},
		{"fouo", 1},
		{"FOUO", 1},
		{"confidential", 2},
		{"secret", 3},
		{"top_secret", 4},
		{"bogus", -1},
		{"", -1},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {			t.Parallel()

			got := ClassificationLevel(tt.input)
			if got != tt.expected {
				t.Errorf("ClassificationLevel(%q) = %d, want %d", tt.input, got, tt.expected)
			}
		})
	}
}

// =============================================================================
// CONCURRENT ACCESS
// =============================================================================

func TestProjectStore_ConcurrentAccess(t *testing.T) {
	store := newTestProjectStore(t)

	// Create a base project
	base := &Project{
		Name:                "Concurrent Base",
		ClassificationFloor: "unclassified",
	}
	if err := store.Create(base); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// Concurrent reads and writes
	var wg sync.WaitGroup
	errCh := make(chan error, 30)

	// 10 concurrent reads
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Get(base.ID)
			if err != nil {
				errCh <- err
			}
		}()
	}

	// 10 concurrent creates
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			p := &Project{
				Name:                strings.Repeat("P", n+1),
				ClassificationFloor: "unclassified",
			}
			if err := store.Create(p); err != nil {
				errCh <- err
			}
		}(i)
	}

	// 10 concurrent lists
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.List()
			if err != nil {
				errCh <- err
			}
		}()
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent operation error: %v", err)
	}
}
