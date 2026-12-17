// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// =============================================================================
// HELPERS
// =============================================================================

func newTestProjectDocumentStore(t *testing.T) *ProjectDocumentStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects")
	store, err := NewProjectDocumentStore(dir)
	if err != nil {
		t.Fatalf("failed to create project document store: %v", err)
	}
	return store
}

// =============================================================================
// CRUD TESTS
// =============================================================================

func TestProjectDocumentStore_CreateAndGet(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID:   "proj_test1",
		Name:        "README",
		Content:     "# Hello World",
		ContentType: "markdown",
	}

	if err := store.Create(doc); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if doc.ID == "" {
		t.Fatal("expected document ID to be set")
	}
	if !strings.HasPrefix(doc.ID, "doc_") {
		t.Errorf("expected ID prefix 'doc_', got %q", doc.ID)
	}
	if doc.SizeBytes != int64(len("# Hello World")) {
		t.Errorf("expected SizeBytes = %d, got %d", len("# Hello World"), doc.SizeBytes)
	}
	if doc.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}

	got, err := store.Get("proj_test1", doc.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Name != "README" {
		t.Errorf("expected name 'README', got %q", got.Name)
	}
	if got.Content != "# Hello World" {
		t.Errorf("expected content '# Hello World', got %q", got.Content)
	}
	if got.ContentType != "markdown" {
		t.Errorf("expected content type 'markdown', got %q", got.ContentType)
	}
}

func TestProjectDocumentStore_GetNotFound(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	_, err := store.Get("proj_test1", "doc_nonexistent")
	if err == nil {
		t.Fatal("expected error for non-existent document")
	}
	if !errors.Is(err, ErrProjectDocumentNotFound) {
		t.Errorf("expected ErrProjectDocumentNotFound, got: %v", err)
	}
}

func TestProjectDocumentStore_Update(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID:   "proj_test1",
		Name:        "Original",
		Content:     "original content",
		ContentType: "text",
	}
	if err := store.Create(doc); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	originalCreatedAt := doc.CreatedAt

	doc.Name = "Updated"
	doc.Content = "updated content here"
	if err := store.Update(doc); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := store.Get("proj_test1", doc.ID)
	if err != nil {
		t.Fatalf("Get after update failed: %v", err)
	}

	if got.Name != "Updated" {
		t.Errorf("expected name 'Updated', got %q", got.Name)
	}
	if got.Content != "updated content here" {
		t.Errorf("expected updated content, got %q", got.Content)
	}
	if got.SizeBytes != int64(len("updated content here")) {
		t.Errorf("expected SizeBytes = %d, got %d", len("updated content here"), got.SizeBytes)
	}
	if !got.CreatedAt.Equal(originalCreatedAt) {
		t.Error("expected CreatedAt to be preserved after update")
	}
	if !got.UpdatedAt.After(originalCreatedAt) {
		t.Error("expected UpdatedAt to be newer than CreatedAt")
	}
}

func TestProjectDocumentStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID:   "proj_test1",
		Name:        "To Delete",
		Content:     "deletable",
		ContentType: "text",
	}
	if err := store.Create(doc); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete("proj_test1", doc.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get("proj_test1", doc.ID)
	if !errors.Is(err, ErrProjectDocumentNotFound) {
		t.Errorf("expected ErrProjectDocumentNotFound after delete, got: %v", err)
	}
}

func TestProjectDocumentStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	err := store.Delete("proj_test1", "doc_nonexistent")
	if err == nil {
		t.Fatal("expected error deleting non-existent document")
	}
	if !errors.Is(err, ErrProjectDocumentNotFound) {
		t.Errorf("expected ErrProjectDocumentNotFound, got: %v", err)
	}
}

func TestProjectDocumentStore_ListByProject(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	// Create documents in reverse alphabetical order
	names := []string{"Charlie", "Alpha", "Bravo"}
	for _, name := range names {
		err := store.Create(&ProjectDocument{
			ProjectID:   "proj_list_test",
			Name:        name,
			Content:     "content for " + name,
			ContentType: "text",
		})
		if err != nil {
			t.Fatalf("Create %q failed: %v", name, err)
		}
	}

	docs, err := store.ListByProject("proj_list_test")
	if err != nil {
		t.Fatalf("ListByProject failed: %v", err)
	}

	if len(docs) != 3 {
		t.Fatalf("expected 3 documents, got %d", len(docs))
	}

	// Should be sorted alphabetically by name
	expected := []string{"Alpha", "Bravo", "Charlie"}
	for i, d := range docs {
		if d.Name != expected[i] {
			t.Errorf("docs[%d].Name = %q, want %q", i, d.Name, expected[i])
		}
	}
}

func TestProjectDocumentStore_ListByProjectEmpty(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	docs, err := store.ListByProject("proj_empty")
	if err != nil {
		t.Fatalf("ListByProject failed: %v", err)
	}
	if len(docs) != 0 {
		t.Errorf("expected 0 documents, got %d", len(docs))
	}
}

// =============================================================================
// CONTENT INJECTION
// =============================================================================

func TestProjectDocumentStore_GetContentForInjection(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	// Create a couple of documents
	for _, name := range []string{"API Guide", "Glossary"} {
		err := store.Create(&ProjectDocument{
			ProjectID:   "proj_inject_test",
			Name:        name,
			Content:     "Content for " + name,
			ContentType: "markdown",
		})
		if err != nil {
			t.Fatalf("Create %q failed: %v", name, err)
		}
	}

	content, err := store.GetContentForInjection("proj_inject_test")
	if err != nil {
		t.Fatalf("GetContentForInjection failed: %v", err)
	}

	if !strings.Contains(content, "API Guide") {
		t.Error("expected content to contain 'API Guide'")
	}
	if !strings.Contains(content, "Glossary") {
		t.Error("expected content to contain 'Glossary'")
	}
	if !strings.Contains(content, "--- Document:") {
		t.Error("expected content to contain document headers")
	}
}

func TestProjectDocumentStore_GetContentForInjectionEmpty(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	content, err := store.GetContentForInjection("proj_empty")
	if err != nil {
		t.Fatalf("GetContentForInjection failed: %v", err)
	}
	if content != "" {
		t.Errorf("expected empty content for project with no documents, got %q", content)
	}
}

// =============================================================================
// VALIDATION TESTS
// =============================================================================

func TestProjectDocumentStore_MaxSizeEnforcement(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	// Content exceeding MaxDocumentContentSize (512KB)
	hugeContent := strings.Repeat("x", MaxDocumentContentSize+1)
	doc := &ProjectDocument{
		ProjectID:   "proj_test1",
		Name:        "Huge Doc",
		Content:     hugeContent,
		ContentType: "text",
	}

	err := store.Create(doc)
	if err == nil {
		t.Fatal("expected error for content exceeding max size")
	}
	if !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Errorf("expected 'exceeds maximum size' error, got: %v", err)
	}
}

func TestProjectDocumentStore_ContentTypeValidation(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	validTypes := []string{"text", "markdown", "code"}
	for _, ct := range validTypes {
		t.Run("valid_"+ct, func(t *testing.T) {			t.Parallel()

			doc := &ProjectDocument{
				ProjectID:   "proj_ct_test",
				Name:        "doc_" + ct,
				Content:     "some content",
				ContentType: ct,
			}
			if err := store.Create(doc); err != nil {
				t.Errorf("Create with content type %q failed: %v", ct, err)
			}
		})
	}

	invalidTypes := []string{"html", "binary", "pdf", "application/json"}
	for _, ct := range invalidTypes {
		t.Run("invalid_"+ct, func(t *testing.T) {			t.Parallel()

			doc := &ProjectDocument{
				ProjectID:   "proj_ct_test",
				Name:        "doc_bad",
				Content:     "some content",
				ContentType: ct,
			}
			err := store.Create(doc)
			if err == nil {
				t.Errorf("expected error for invalid content type %q", ct)
			}
			if err != nil && !strings.Contains(err.Error(), "invalid content type") {
				t.Errorf("expected 'invalid content type' error, got: %v", err)
			}
		})
	}
}

func TestProjectDocumentStore_ContentTypeDefaultsToText(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID: "proj_default_ct",
		Name:      "No Type",
		Content:   "just text",
		// ContentType intentionally left empty
	}
	if err := store.Create(doc); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	got, err := store.Get("proj_default_ct", doc.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.ContentType != "text" {
		t.Errorf("expected default content type 'text', got %q", got.ContentType)
	}
}

func TestProjectDocumentStore_EmptyNameRejected(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID:   "proj_test1",
		Name:        "",
		Content:     "content",
		ContentType: "text",
	}
	err := store.Create(doc)
	if err == nil {
		t.Fatal("expected error for empty document name")
	}
	if !strings.Contains(err.Error(), "name is required") {
		t.Errorf("expected 'name is required' error, got: %v", err)
	}
}

func TestProjectDocumentStore_MissingProjectIDRejected(t *testing.T) {	t.Parallel()

	store := newTestProjectDocumentStore(t)

	doc := &ProjectDocument{
		ProjectID:   "",
		Name:        "Orphan",
		Content:     "content",
		ContentType: "text",
	}
	err := store.Create(doc)
	if err == nil {
		t.Fatal("expected error for empty project ID")
	}
}
