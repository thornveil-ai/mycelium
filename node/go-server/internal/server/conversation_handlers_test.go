// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/storage"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestServerWithConvStore creates a server with a temp conversation store.
func newTestServerWithConvStore(t *testing.T) (*Server, *storage.ConversationStore) {
	t.Helper()
	store, err := storage.NewConversationStoreWithDir(t.TempDir())
	if err != nil {
		t.Fatalf("Failed to create conversation store: %v", err)
	}
	srv := NewServer(0)
	srv.conversationStore = store
	return srv, store
}

// seedConversation creates a test conversation and returns its ID.
func seedConversation(t *testing.T, store *storage.ConversationStore, summary, model string, msgs ...storage.StoredMessage) string {
	t.Helper()
	conv := &storage.StoredConversation{
		Summary:   summary,
		Model:     model,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Messages:  msgs,
	}
	id, err := store.Save(conv)
	if err != nil {
		t.Fatalf("Failed to seed conversation: %v", err)
	}
	return id
}

// doRequest sends an HTTP request to the server and returns the response.
func doRequest(t *testing.T, srv *Server, method, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("Failed to encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.router.ServeHTTP(w, req)
	return w
}

// decodeJSON decodes a JSON response body into the given type.
func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to decode response body: %v\nBody: %s", err, w.Body.String())
	}
	return result
}

// =============================================================================
// LIST WITH PAGINATION TESTS
// =============================================================================

func TestHandleListConversations_Pagination(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	// Seed 5 conversations
	for i := 0; i < 5; i++ {
		seedConversation(t, store, "Conversation "+string(rune('A'+i)), "test-model",
			storage.StoredMessage{Role: "user", Content: "Hello " + string(rune('A'+i))},
		)
		time.Sleep(10 * time.Millisecond) // Ensure different timestamps
	}

	// Page 1 with limit 2
	w := doRequest(t, srv, "GET", "/v1/conversations?page=1&limit=2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	if resp.Total != 5 {
		t.Errorf("Total = %d, want 5", resp.Total)
	}
	if resp.Page != 1 {
		t.Errorf("Page = %d, want 1", resp.Page)
	}
	if resp.PerPage != 2 {
		t.Errorf("PerPage = %d, want 2", resp.PerPage)
	}
	if resp.TotalPages != 3 {
		t.Errorf("TotalPages = %d, want 3", resp.TotalPages)
	}

	// Decode items
	itemsJSON, _ := json.Marshal(resp.Items)
	var items []ConversationResponse
	json.Unmarshal(itemsJSON, &items)
	if len(items) != 2 {
		t.Errorf("Items count = %d, want 2", len(items))
	}

	// Page 3 should have 1 item
	w = doRequest(t, srv, "GET", "/v1/conversations?page=3&limit=2", nil)
	json.Unmarshal(w.Body.Bytes(), &resp)
	itemsJSON, _ = json.Marshal(resp.Items)
	json.Unmarshal(itemsJSON, &items)
	if len(items) != 1 {
		t.Errorf("Page 3 items = %d, want 1", len(items))
	}
}

// =============================================================================
// SEARCH ENDPOINT TESTS
// =============================================================================

func TestHandleSearchConversations(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	seedConversation(t, store, "Rust programming guide", "test-model",
		storage.StoredMessage{Role: "user", Content: "Tell me about Rust"},
	)
	seedConversation(t, store, "Go programming guide", "test-model",
		storage.StoredMessage{Role: "user", Content: "Tell me about Go"},
	)
	seedConversation(t, store, "Weather today", "test-model",
		storage.StoredMessage{Role: "user", Content: "What is the weather?"},
	)

	// Search for "programming"
	w := doRequest(t, srv, "GET", "/v1/conversations/search?q=programming", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)

	total, ok := resp["total"].(float64)
	if !ok || int(total) != 2 {
		t.Errorf("Expected 2 search results for 'programming', got %v", resp["total"])
	}

	// Search for "Rust"
	w = doRequest(t, srv, "GET", "/v1/conversations/search?q=Rust", nil)
	json.Unmarshal(w.Body.Bytes(), &resp)
	total = resp["total"].(float64)
	if int(total) != 1 {
		t.Errorf("Expected 1 search result for 'Rust', got %v", total)
	}

	// Empty query returns paginated list
	w = doRequest(t, srv, "GET", "/v1/conversations/search?q=", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200 for empty query, got %d", w.Code)
	}
}

func TestHandleSearchConversations_MessageContent(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	// Title does not mention "binary tree", but message does
	seedConversation(t, store, "Data structures discussion", "test-model",
		storage.StoredMessage{Role: "user", Content: "How do I implement a binary tree in Go?"},
		storage.StoredMessage{Role: "assistant", Content: "Here is an implementation..."},
	)

	w := doRequest(t, srv, "GET", "/v1/conversations/search?q=binary+tree", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	total := resp["total"].(float64)
	if int(total) != 1 {
		t.Errorf("Expected 1 result for message content search, got %v", total)
	}
}

// =============================================================================
// PIN / UNPIN TESTS
// =============================================================================

func TestHandlePatchConversation_Pin(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id := seedConversation(t, store, "Test conversation", "test-model")

	// Pin the conversation
	w := doRequest(t, srv, "PATCH", "/v1/conversations/"+id, map[string]interface{}{
		"pinned": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[ConversationResponse](t, w)
	if !resp.Pinned {
		t.Error("Expected conversation to be pinned")
	}

	// Verify persistence
	conv, _ := store.Load(id)
	if !conv.Pinned {
		t.Error("Pinned state not persisted")
	}

	// Unpin
	w = doRequest(t, srv, "PATCH", "/v1/conversations/"+id, map[string]interface{}{
		"pinned": false,
	})
	resp = decodeJSON[ConversationResponse](t, w)
	if resp.Pinned {
		t.Error("Expected conversation to be unpinned")
	}
}

func TestPinnedConversations_SortFirst(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	// Create 3 conversations
	id1 := seedConversation(t, store, "Unpinned A", "test-model")
	time.Sleep(10 * time.Millisecond)
	id2 := seedConversation(t, store, "Pinned B", "test-model")
	time.Sleep(10 * time.Millisecond)
	_ = seedConversation(t, store, "Unpinned C", "test-model")

	// Pin the middle one
	doRequest(t, srv, "PATCH", "/v1/conversations/"+id2, map[string]interface{}{
		"pinned": true,
	})

	// List conversations - pinned should be first
	w := doRequest(t, srv, "GET", "/v1/conversations?sort=recent&direction=desc", nil)
	var resp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	itemsJSON, _ := json.Marshal(resp.Items)
	var items []ConversationResponse
	json.Unmarshal(itemsJSON, &items)

	if len(items) < 3 {
		t.Fatalf("Expected 3 items, got %d", len(items))
	}

	// First should be pinned
	if items[0].ID != id2 {
		t.Errorf("First item should be pinned conversation (id=%s), got id=%s", id2, items[0].ID)
	}

	_ = id1 // used above
}

// =============================================================================
// ARCHIVE / UNARCHIVE TESTS
// =============================================================================

func TestHandleArchiveConversation(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id := seedConversation(t, store, "Test conversation", "test-model")

	// Archive
	w := doRequest(t, srv, "POST", "/v1/conversations/"+id+"/archive", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[ConversationResponse](t, w)
	if !resp.Archived {
		t.Error("Expected conversation to be archived")
	}

	// Verify filtered from default list
	w = doRequest(t, srv, "GET", "/v1/conversations?archived=false", nil)
	var listResp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Total != 0 {
		t.Errorf("Archived conversation should not appear in non-archived list, got total=%d", listResp.Total)
	}

	// Verify appears in archived list
	w = doRequest(t, srv, "GET", "/v1/conversations?archived=true", nil)
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Total != 1 {
		t.Errorf("Expected 1 archived conversation, got %d", listResp.Total)
	}
}

func TestHandlePatchConversation_Unarchive(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id := seedConversation(t, store, "Test conversation", "test-model")

	// Archive first
	doRequest(t, srv, "POST", "/v1/conversations/"+id+"/archive", nil)

	// Unarchive via PATCH
	w := doRequest(t, srv, "PATCH", "/v1/conversations/"+id, map[string]interface{}{
		"archived": false,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[ConversationResponse](t, w)
	if resp.Archived {
		t.Error("Expected conversation to be unarchived")
	}
}

// =============================================================================
// SOFT DELETE AND RESTORE TESTS
// =============================================================================

func TestHandleSoftDeleteAndRestore(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id := seedConversation(t, store, "Test conversation", "test-model",
		storage.StoredMessage{Role: "user", Content: "Hello"},
	)

	// Soft delete
	w := doRequest(t, srv, "DELETE", "/v1/conversations/"+id, nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("Expected 204, got %d: %s", w.Code, w.Body.String())
	}

	// Verify it is soft-deleted (not in default list)
	w = doRequest(t, srv, "GET", "/v1/conversations", nil)
	var listResp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Total != 0 {
		t.Errorf("Soft-deleted conversation should not appear in list, got total=%d", listResp.Total)
	}

	// But the conversation still exists on disk
	conv, err := store.Load(id)
	if err != nil {
		t.Fatalf("Soft-deleted conversation should still be loadable: %v", err)
	}
	if conv.DeletedAt == nil {
		t.Error("DeletedAt should be set after soft delete")
	}

	// Restore
	w = doRequest(t, srv, "POST", "/v1/conversations/"+id+"/restore", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[ConversationResponse](t, w)
	if resp.DeletedAt != nil {
		t.Error("DeletedAt should be nil after restore")
	}

	// Verify it's back in the list
	w = doRequest(t, srv, "GET", "/v1/conversations", nil)
	json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Total != 1 {
		t.Errorf("Restored conversation should appear in list, got total=%d", listResp.Total)
	}
}

func TestHandleDeleteConversation_NotFound(t *testing.T) {	t.Parallel()

	srv, _ := newTestServerWithConvStore(t)

	w := doRequest(t, srv, "DELETE", "/v1/conversations/nonexistent", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("Expected 404, got %d", w.Code)
	}
}

// =============================================================================
// BULK OPERATIONS TESTS
// =============================================================================

func TestHandleBulkOperations_Archive(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id1 := seedConversation(t, store, "Conv A", "test-model")
	id2 := seedConversation(t, store, "Conv B", "test-model")
	id3 := seedConversation(t, store, "Conv C", "test-model")

	// Bulk archive
	w := doRequest(t, srv, "POST", "/v1/conversations/bulk", BulkOperationRequest{
		Action: "archive",
		IDs:    []string{id1, id2, id3},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[BulkOperationResponse](t, w)
	if resp.Succeeded != 3 {
		t.Errorf("Expected 3 successes, got %d", resp.Succeeded)
	}
	if resp.Failed != 0 {
		t.Errorf("Expected 0 failures, got %d", resp.Failed)
	}

	// Verify all archived
	for _, id := range []string{id1, id2, id3} {
		conv, _ := store.Load(id)
		if !conv.Archived {
			t.Errorf("Conversation %s should be archived", id)
		}
	}
}

func TestHandleBulkOperations_Delete(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id1 := seedConversation(t, store, "Conv A", "test-model")
	id2 := seedConversation(t, store, "Conv B", "test-model")

	// Bulk soft-delete
	w := doRequest(t, srv, "POST", "/v1/conversations/bulk", BulkOperationRequest{
		Action: "delete",
		IDs:    []string{id1, id2},
	})
	resp := decodeJSON[BulkOperationResponse](t, w)
	if resp.Succeeded != 2 {
		t.Errorf("Expected 2 successes, got %d", resp.Succeeded)
	}

	// Bulk restore
	w = doRequest(t, srv, "POST", "/v1/conversations/bulk", BulkOperationRequest{
		Action: "restore",
		IDs:    []string{id1, id2},
	})
	resp = decodeJSON[BulkOperationResponse](t, w)
	if resp.Succeeded != 2 {
		t.Errorf("Expected 2 restores, got %d", resp.Succeeded)
	}
}

func TestHandleBulkOperations_InvalidAction(t *testing.T) {	t.Parallel()

	srv, _ := newTestServerWithConvStore(t)

	w := doRequest(t, srv, "POST", "/v1/conversations/bulk", BulkOperationRequest{
		Action: "invalid_action",
		IDs:    []string{"some-id"},
	})
	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected 400, got %d", w.Code)
	}
}

func TestHandleBulkOperations_EmptyIDs(t *testing.T) {	t.Parallel()

	srv, _ := newTestServerWithConvStore(t)

	w := doRequest(t, srv, "POST", "/v1/conversations/bulk", BulkOperationRequest{
		Action: "archive",
		IDs:    []string{},
	})
	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected 400, got %d", w.Code)
	}
}

// =============================================================================
// SORT OPTIONS TESTS
// =============================================================================

func TestHandleListConversations_SortAlpha(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	seedConversation(t, store, "Charlie", "test-model")
	time.Sleep(5 * time.Millisecond)
	seedConversation(t, store, "Alpha", "test-model")
	time.Sleep(5 * time.Millisecond)
	seedConversation(t, store, "Bravo", "test-model")

	w := doRequest(t, srv, "GET", "/v1/conversations?sort=alpha&direction=asc", nil)
	var resp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	itemsJSON, _ := json.Marshal(resp.Items)
	var items []ConversationResponse
	json.Unmarshal(itemsJSON, &items)

	if len(items) != 3 {
		t.Fatalf("Expected 3 items, got %d", len(items))
	}

	if items[0].Summary != "Alpha" {
		t.Errorf("First item should be 'Alpha', got %q", items[0].Summary)
	}
	if items[1].Summary != "Bravo" {
		t.Errorf("Second item should be 'Bravo', got %q", items[1].Summary)
	}
	if items[2].Summary != "Charlie" {
		t.Errorf("Third item should be 'Charlie', got %q", items[2].Summary)
	}
}

func TestHandleListConversations_SortRecent(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	seedConversation(t, store, "Oldest", "test-model")
	time.Sleep(15 * time.Millisecond)
	seedConversation(t, store, "Middle", "test-model")
	time.Sleep(15 * time.Millisecond)
	seedConversation(t, store, "Newest", "test-model")

	// Default sort is recent, desc
	w := doRequest(t, srv, "GET", "/v1/conversations?sort=recent&direction=desc", nil)
	var resp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	itemsJSON, _ := json.Marshal(resp.Items)
	var items []ConversationResponse
	json.Unmarshal(itemsJSON, &items)

	if len(items) != 3 {
		t.Fatalf("Expected 3, got %d", len(items))
	}

	if items[0].Summary != "Newest" {
		t.Errorf("First should be 'Newest', got %q", items[0].Summary)
	}
}

// =============================================================================
// FILTER COMBINATION TESTS
// =============================================================================

func TestHandleListConversations_FilterCombinations(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id1 := seedConversation(t, store, "Active Go project", "test-model")
	id2 := seedConversation(t, store, "Archived Rust project", "test-model")
	_ = seedConversation(t, store, "Active Python project", "test-model")

	// Archive one
	doRequest(t, srv, "POST", "/v1/conversations/"+id2+"/archive", nil)

	// Filter: archived=false + search=Go
	w := doRequest(t, srv, "GET", "/v1/conversations?archived=false&search=Go", nil)
	var resp PaginatedResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Total != 1 {
		t.Errorf("Expected 1 non-archived Go conversation, got %d", resp.Total)
	}

	// Filter: archived=false (should show 2 non-archived)
	w = doRequest(t, srv, "GET", "/v1/conversations?archived=false", nil)
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Total != 2 {
		t.Errorf("Expected 2 non-archived conversations, got %d", resp.Total)
	}

	// No filter (show all 3)
	w = doRequest(t, srv, "GET", "/v1/conversations", nil)
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Total != 3 {
		t.Errorf("Expected 3 total conversations, got %d", resp.Total)
	}

	_ = id1 // used above
}

// =============================================================================
// PATCH WITH TAGS TESTS
// =============================================================================

func TestHandlePatchConversation_Tags(t *testing.T) {	t.Parallel()

	srv, store := newTestServerWithConvStore(t)

	id := seedConversation(t, store, "Test conversation", "test-model")

	// Set tags
	w := doRequest(t, srv, "PATCH", "/v1/conversations/"+id, map[string]interface{}{
		"tags": []string{"go", "programming", "tutorial"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", w.Code, w.Body.String())
	}

	resp := decodeJSON[ConversationResponse](t, w)
	if len(resp.Tags) != 3 {
		t.Errorf("Expected 3 tags, got %d", len(resp.Tags))
	}

	// Verify persistence
	conv, _ := store.Load(id)
	if len(conv.Tags) != 3 {
		t.Errorf("Tags not persisted, got %d", len(conv.Tags))
	}
}

// =============================================================================
// NO STORE CONFIGURED TESTS
// =============================================================================

func TestHandlers_NoStoreConfigured(t *testing.T) {	t.Parallel()

	srv := NewServer(0)
	// No conversation store set

	endpoints := []struct {
		method string
		path   string
		body   interface{}
	}{
		{"GET", "/v1/conversations", nil},
		{"GET", "/v1/conversations/search?q=test", nil},
		{"DELETE", "/v1/conversations/some-id", nil},
		{"POST", "/v1/conversations/some-id/restore", nil},
		{"POST", "/v1/conversations/bulk", BulkOperationRequest{
			Action: "archive",
			IDs:    []string{"some-id"},
		}},
	}

	for _, ep := range endpoints {
		w := doRequest(t, srv, ep.method, ep.path, ep.body)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: expected 503, got %d", ep.method, ep.path, w.Code)
		}
	}
}

// =============================================================================
// PATCH NOT FOUND TEST
// =============================================================================

func TestHandlePatchConversation_NotFound(t *testing.T) {	t.Parallel()

	srv, _ := newTestServerWithConvStore(t)

	w := doRequest(t, srv, "PATCH", "/v1/conversations/nonexistent-id", map[string]interface{}{
		"summary": "New summary",
	})
	if w.Code != http.StatusNotFound {
		t.Errorf("Expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

// =============================================================================
// RESTORE NOT FOUND TEST
// =============================================================================

func TestHandleRestoreConversation_NotFound(t *testing.T) {	t.Parallel()

	srv, _ := newTestServerWithConvStore(t)

	w := doRequest(t, srv, "POST", "/v1/conversations/nonexistent-id/restore", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("Expected 404, got %d: %s", w.Code, w.Body.String())
	}
}
