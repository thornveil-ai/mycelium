// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// HELPERS
// =============================================================================

func newTestResearchStore(t *testing.T) *ResearchSessionStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "research")
	store, err := NewResearchSessionStoreWithDir(dir)
	if err != nil {
		t.Fatalf("failed to create research session store: %v", err)
	}
	return store
}

// =============================================================================
// CRUD TESTS
// =============================================================================

func TestResearchSessionStore_SaveAndGet(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	session := &ResearchSession{
		ID:     "rs_test1",
		Topic:  "Quantum Computing",
		Status: "planning",
	}

	if err := store.Save(session); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	got, err := store.Get("rs_test1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.ID != "rs_test1" {
		t.Errorf("expected ID 'rs_test1', got %q", got.ID)
	}
	if got.Topic != "Quantum Computing" {
		t.Errorf("expected topic 'Quantum Computing', got %q", got.Topic)
	}
	if got.Status != "planning" {
		t.Errorf("expected status 'planning', got %q", got.Status)
	}
	if got.CreatedAt.IsZero() {
		t.Error("expected CreatedAt to be set automatically")
	}
}

func TestResearchSessionStore_SaveEmptyID(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	session := &ResearchSession{
		ID:    "",
		Topic: "No ID",
	}

	err := store.Save(session)
	if err == nil {
		t.Fatal("expected error for empty session ID")
	}
	if !strings.Contains(err.Error(), "ID is empty") {
		t.Errorf("expected 'ID is empty' error, got: %v", err)
	}
}

func TestResearchSessionStore_GetNotFound(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	_, err := store.Get("rs_nonexistent")
	if err == nil {
		t.Fatal("expected error for non-existent session")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected 'not found' error, got: %v", err)
	}
}

func TestResearchSessionStore_Delete(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	session := &ResearchSession{
		ID:     "rs_delete_me",
		Topic:  "Disposable",
		Status: "complete",
	}
	if err := store.Save(session); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := store.Delete("rs_delete_me"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err := store.Get("rs_delete_me")
	if err == nil {
		t.Fatal("expected error after deleting session")
	}
}

func TestResearchSessionStore_DeleteNonexistent(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	// Deleting a non-existent session should not return an error
	err := store.Delete("rs_ghost")
	if err != nil {
		t.Errorf("expected no error deleting non-existent session, got: %v", err)
	}
}

// =============================================================================
// STATUS UPDATES
// =============================================================================

func TestResearchSessionStore_UpdateStatus(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	session := &ResearchSession{
		ID:     "rs_status_test",
		Topic:  "Status Transitions",
		Status: "planning",
	}
	if err := store.Save(session); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Transition: planning -> searching -> synthesizing -> complete
	transitions := []struct {
		status        string
		expectComplAt bool
	}{
		{"searching", false},
		{"synthesizing", false},
		{"complete", true},
	}

	for _, tt := range transitions {
		t.Run(tt.status, func(t *testing.T) {
			// NOT parallel: subtests share the same file (rs_status_test.json)

			if err := store.UpdateStatus("rs_status_test", tt.status); err != nil {
				t.Fatalf("UpdateStatus to %q failed: %v", tt.status, err)
			}

			got, err := store.Get("rs_status_test")
			if err != nil {
				t.Fatalf("Get after status update failed: %v", err)
			}

			if got.Status != tt.status {
				t.Errorf("expected status %q, got %q", tt.status, got.Status)
			}

			if tt.expectComplAt && got.CompletedAt == nil {
				t.Error("expected CompletedAt to be set for 'complete' status")
			}
		})
	}
}

func TestResearchSessionStore_UpdateStatusFailed(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	session := &ResearchSession{
		ID:     "rs_fail_test",
		Topic:  "Will Fail",
		Status: "searching",
	}
	if err := store.Save(session); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := store.UpdateStatus("rs_fail_test", "failed"); err != nil {
		t.Fatalf("UpdateStatus to 'failed' failed: %v", err)
	}

	got, err := store.Get("rs_fail_test")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if got.Status != "failed" {
		t.Errorf("expected status 'failed', got %q", got.Status)
	}
	if got.CompletedAt == nil {
		t.Error("expected CompletedAt to be set for 'failed' status")
	}
}

func TestResearchSessionStore_UpdateStatusNotFound(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	err := store.UpdateStatus("rs_nonexistent", "complete")
	if err == nil {
		t.Fatal("expected error updating status of non-existent session")
	}
}

// =============================================================================
// LISTING
// =============================================================================

func TestResearchSessionStore_ListNewestFirst(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	// Create sessions with ascending creation times
	for i, topic := range []string{"First", "Second", "Third"} {
		session := &ResearchSession{
			ID:        "rs_list_" + topic,
			Topic:     topic,
			Status:    "complete",
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		if err := store.Save(session); err != nil {
			t.Fatalf("Save %q failed: %v", topic, err)
		}
	}

	metas, err := store.List(0)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(metas) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(metas))
	}

	// Newest first
	if metas[0].Topic != "Third" {
		t.Errorf("expected first item 'Third' (newest), got %q", metas[0].Topic)
	}
	if metas[2].Topic != "First" {
		t.Errorf("expected last item 'First' (oldest), got %q", metas[2].Topic)
	}
}

func TestResearchSessionStore_ListWithLimit(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	for i := 0; i < 5; i++ {
		session := &ResearchSession{
			ID:        strings.Repeat("x", 4) + string(rune('0'+i)),
			Topic:     "Topic",
			Status:    "complete",
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		if err := store.Save(session); err != nil {
			t.Fatalf("Save failed: %v", err)
		}
	}

	metas, err := store.List(3)
	if err != nil {
		t.Fatalf("List with limit failed: %v", err)
	}

	if len(metas) != 3 {
		t.Errorf("expected 3 sessions (limited), got %d", len(metas))
	}
}

func TestResearchSessionStore_ListEmpty(t *testing.T) {	t.Parallel()

	store := newTestResearchStore(t)

	metas, err := store.List(0)
	if err != nil {
		t.Fatalf("List on empty store failed: %v", err)
	}
	if len(metas) != 0 {
		t.Errorf("expected 0 sessions, got %d", len(metas))
	}
}
