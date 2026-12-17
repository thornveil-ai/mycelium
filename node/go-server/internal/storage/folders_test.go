// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func newTestFolderStore(t *testing.T) *FolderStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "folders")
	store, err := NewFolderStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create folder store: %v", err)
	}
	return store
}

func TestFolderStore_CreateAndGet(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{
		Name:   "Test Folder",
		Color:  "#ff0000",
		UserID: "user1",
	}

	if err := store.Create(folder); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if folder.ID == "" {
		t.Fatal("expected folder ID to be set")
	}
	if folder.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}

	got, err := store.Get(folder.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Name != "Test Folder" {
		t.Errorf("expected name 'Test Folder', got '%s'", got.Name)
	}
	if got.Color != "#ff0000" {
		t.Errorf("expected color '#ff0000', got '%s'", got.Color)
	}
	if got.UserID != "user1" {
		t.Errorf("expected userID 'user1', got '%s'", got.UserID)
	}
}

func TestFolderStore_CreateRequiresName(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{
		Name:   "",
		UserID: "user1",
	}

	err := store.Create(folder)
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestFolderStore_List(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	// Create folders for two users
	for _, name := range []string{"A", "B", "C"} {
		err := store.Create(&Folder{Name: name, UserID: "user1", SortOrder: 0})
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	}
	err := store.Create(&Folder{Name: "Other", UserID: "user2"})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	folders, err := store.List("user1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(folders) != 3 {
		t.Errorf("expected 3 folders for user1, got %d", len(folders))
	}

	// List all
	all, err := store.List("")
	if err != nil {
		t.Fatalf("List all failed: %v", err)
	}
	if len(all) != 4 {
		t.Errorf("expected 4 total folders, got %d", len(all))
	}
}

func TestFolderStore_Update(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{Name: "Original", UserID: "user1"}
	if err := store.Create(folder); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	folder.Name = "Updated"
	folder.Color = "#00ff00"
	if err := store.Update(folder); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := store.Get(folder.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Name != "Updated" {
		t.Errorf("expected name 'Updated', got '%s'", got.Name)
	}
	if got.Color != "#00ff00" {
		t.Errorf("expected color '#00ff00', got '%s'", got.Color)
	}
}

func TestFolderStore_UpdateNotFound(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	err := store.Update(&Folder{ID: "nonexistent", Name: "Test", UserID: "user1"})
	if !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("expected ErrFolderNotFound, got %v", err)
	}
}

func TestFolderStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{Name: "ToDelete", UserID: "user1"}
	if err := store.Create(folder); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if err := store.Delete(folder.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get(folder.ID)
	if !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("expected ErrFolderNotFound after delete, got %v", err)
	}
}

func TestFolderStore_DeleteNotFound(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	err := store.Delete("nonexistent")
	if !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("expected ErrFolderNotFound, got %v", err)
	}
}

func TestFolderStore_DeleteWithChildFolders(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	parent := &Folder{Name: "Parent", UserID: "user1"}
	if err := store.Create(parent); err != nil {
		t.Fatalf("Create parent failed: %v", err)
	}

	child := &Folder{Name: "Child", UserID: "user1", ParentID: parent.ID}
	if err := store.Create(child); err != nil {
		t.Fatalf("Create child failed: %v", err)
	}

	err := store.Delete(parent.ID)
	if err == nil {
		t.Fatal("expected error deleting folder with children")
	}
}

func TestFolderStore_NestingLimit(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	// Create chain: root -> child1 -> child2
	root := &Folder{Name: "Root", UserID: "user1"}
	if err := store.Create(root); err != nil {
		t.Fatalf("Create root failed: %v", err)
	}

	child1 := &Folder{Name: "Child1", UserID: "user1", ParentID: root.ID}
	if err := store.Create(child1); err != nil {
		t.Fatalf("Create child1 failed: %v", err)
	}

	child2 := &Folder{Name: "Child2", UserID: "user1", ParentID: child1.ID}
	if err := store.Create(child2); err != nil {
		t.Fatalf("Create child2 failed: %v", err)
	}

	// This should fail - depth 3 would exceed limit
	child3 := &Folder{Name: "Child3", UserID: "user1", ParentID: child2.ID}
	err := store.Create(child3)
	if err == nil {
		t.Fatal("expected error for exceeding nesting depth")
	}
}

func TestFolderStore_Reorder(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	a := &Folder{Name: "A", UserID: "user1", SortOrder: 0}
	b := &Folder{Name: "B", UserID: "user1", SortOrder: 1}
	c := &Folder{Name: "C", UserID: "user1", SortOrder: 2}

	for _, f := range []*Folder{a, b, c} {
		if err := store.Create(f); err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	}

	// Reorder: C, A, B
	if err := store.Reorder([]string{c.ID, a.ID, b.ID}); err != nil {
		t.Fatalf("Reorder failed: %v", err)
	}

	folders, err := store.List("user1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(folders) != 3 {
		t.Fatalf("expected 3 folders, got %d", len(folders))
	}
	if folders[0].Name != "C" {
		t.Errorf("expected first folder 'C', got '%s'", folders[0].Name)
	}
	if folders[1].Name != "A" {
		t.Errorf("expected second folder 'A', got '%s'", folders[1].Name)
	}
	if folders[2].Name != "B" {
		t.Errorf("expected third folder 'B', got '%s'", folders[2].Name)
	}
}

func TestFolderStore_ListTree(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	parent := &Folder{Name: "Parent", UserID: "user1"}
	if err := store.Create(parent); err != nil {
		t.Fatalf("Create parent failed: %v", err)
	}

	child := &Folder{Name: "Child", UserID: "user1", ParentID: parent.ID}
	if err := store.Create(child); err != nil {
		t.Fatalf("Create child failed: %v", err)
	}

	tree, err := store.ListTree("user1")
	if err != nil {
		t.Fatalf("ListTree failed: %v", err)
	}

	if len(tree) != 1 {
		t.Fatalf("expected 1 root node, got %d", len(tree))
	}
	if tree[0].Name != "Parent" {
		t.Errorf("expected root 'Parent', got '%s'", tree[0].Name)
	}
	if len(tree[0].Children) != 1 {
		t.Fatalf("expected 1 child, got %d", len(tree[0].Children))
	}
	if tree[0].Children[0].Name != "Child" {
		t.Errorf("expected child 'Child', got '%s'", tree[0].Children[0].Name)
	}
}

func TestFolderStore_CircularReference(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	a := &Folder{Name: "A", UserID: "user1"}
	if err := store.Create(a); err != nil {
		t.Fatalf("Create A failed: %v", err)
	}

	b := &Folder{Name: "B", UserID: "user1", ParentID: a.ID}
	if err := store.Create(b); err != nil {
		t.Fatalf("Create B failed: %v", err)
	}

	// Try to make A a child of B (circular)
	a.ParentID = b.ID
	err := store.Update(a)
	if err == nil {
		t.Fatal("expected error for circular reference")
	}
}

func TestFolderStore_SelfParent(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{Name: "Self", UserID: "user1"}
	if err := store.Create(folder); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	folder.ParentID = folder.ID
	err := store.Update(folder)
	if err == nil {
		t.Fatal("expected error for self-parent")
	}
}

func TestFolderStore_ConcurrentAccess(t *testing.T) {
	store := newTestFolderStore(t)

	var wg sync.WaitGroup
	errCh := make(chan error, 20)

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			folder := &Folder{
				Name:   "Folder",
				UserID: "user1",
			}
			if err := store.Create(folder); err != nil {
				errCh <- err
				return
			}
			if _, err := store.Get(folder.ID); err != nil {
				errCh <- err
				return
			}
			if _, err := store.List("user1"); err != nil {
				errCh <- err
			}
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent operation failed: %v", err)
	}

	folders, err := store.List("user1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(folders) != 20 {
		t.Errorf("expected 20 folders, got %d", len(folders))
	}
}

func TestFolderStore_ParentNotFound(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{Name: "Orphan", UserID: "user1", ParentID: "nonexistent"}
	err := store.Create(folder)
	if err == nil {
		t.Fatal("expected error for nonexistent parent")
	}
}

func TestFolderStore_AtomicWrite(t *testing.T) {	t.Parallel()

	store := newTestFolderStore(t)

	folder := &Folder{Name: "Atomic", UserID: "user1"}
	if err := store.Create(folder); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// Verify file exists and is valid JSON
	data, err := os.ReadFile(store.filePath(folder.ID))
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}

	var loaded Folder
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("file contains invalid JSON: %v", err)
	}
	if loaded.Name != "Atomic" {
		t.Errorf("expected name 'Atomic', got '%s'", loaded.Name)
	}
}
