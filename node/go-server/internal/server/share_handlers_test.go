// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/chat"
	"github.com/jeranaias/mycelium/internal/storage"
)

func setupShareTestServer(t *testing.T) (*Server, *storage.ShareStore, *chat.ChatStore, string) {
	t.Helper()

	shareDir := filepath.Join(t.TempDir(), "shares")
	shareStore, err := storage.NewShareStoreWithDir(shareDir)
	if err != nil {
		t.Fatalf("failed to create share store: %v", err)
	}

	chatDir := filepath.Join(t.TempDir(), "chat")
	chatStore, err := chat.NewChatStoreWithDir(chatDir)
	if err != nil {
		t.Fatalf("failed to create chat store: %v", err)
	}

	chatSvc := chat.NewService(chatStore)

	s := NewServer(0)
	s.shareStore = shareStore
	s.chatService = chatSvc

	// Create test conversation via chat store
	now := time.Now()
	conv := &chat.Conversation{
		ID:             "conv_test123",
		UserID:         "",
		Title:          "Test Conversation",
		Model:          "test-model",
		Classification: "unclassified",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	messages := []*chat.Message{
		{
			ID:             "msg1",
			ConversationID: conv.ID,
			Role:           chat.RoleUser,
			Content:        chat.MessageContent{Type: "text", Text: "Hello"},
			CreatedAt:      now,
			Status:         chat.StatusDelivered,
		},
	}
	if err := chatStore.SaveConversation(conv, messages); err != nil {
		t.Fatalf("save conversation failed: %v", err)
	}

	return s, shareStore, chatStore, conv.ID
}

func TestHandleCreateShare(t *testing.T) {	t.Parallel()

	s, _, _, convID := setupShareTestServer(t)

	body := `{"expires_in": "24h"}`
	req := httptest.NewRequest("POST", "/v1/conversations/"+convID+"/share", bytes.NewBufferString(body))
	req.SetPathValue("id", convID)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleCreateShare(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", w.Code, w.Body.String())
	}

	var resp ShareLinkResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if resp.ID == "" {
		t.Error("expected share ID to be set")
	}
	if resp.ConversationID != convID {
		t.Errorf("expected conversation_id '%s', got '%s'", convID, resp.ConversationID)
	}
	if resp.URL == "" {
		t.Error("expected share URL to be set")
	}
	if resp.HasPassword {
		t.Error("expected no password")
	}
	if resp.ExpiresAt == nil {
		t.Error("expected expiry to be set")
	}
	if resp.Permission != "view" {
		t.Errorf("expected permission 'view', got '%s'", resp.Permission)
	}
}

func TestHandleCreateShareWithPassword(t *testing.T) {	t.Parallel()

	s, _, _, convID := setupShareTestServer(t)

	body := `{"password": "secret123"}`
	req := httptest.NewRequest("POST", "/v1/conversations/"+convID+"/share", bytes.NewBufferString(body))
	req.SetPathValue("id", convID)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleCreateShare(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", w.Code, w.Body.String())
	}

	var resp ShareLinkResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if !resp.HasPassword {
		t.Error("expected has_password to be true")
	}
}

func TestHandleCreateShareWithFrontendFieldNames(t *testing.T) {	t.Parallel()

	s, _, _, convID := setupShareTestServer(t)

	// Frontend sends "expiry" and "permission" (singular)
	body := `{"expiry": "7d", "permission": "view"}`
	req := httptest.NewRequest("POST", "/v1/conversations/"+convID+"/share", bytes.NewBufferString(body))
	req.SetPathValue("id", convID)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleCreateShare(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", w.Code, w.Body.String())
	}

	var resp ShareLinkResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.ExpiresAt == nil {
		t.Error("expected expiry to be set from 'expiry' field")
	}
	if resp.Permission != "view" {
		t.Errorf("expected permission 'view', got '%s'", resp.Permission)
	}
}

func TestHandleCreateShareClassificationBlock(t *testing.T) {	t.Parallel()

	s, _, chatStore, _ := setupShareTestServer(t)

	// Create a classified conversation via chat store
	now := time.Now()
	conv := &chat.Conversation{
		ID:             "conv_classified",
		Title:          "Classified Conv",
		Classification: "cui",
		Tags:           []string{"CUI"},
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	messages := []*chat.Message{
		{
			ID:             "msg1",
			ConversationID: conv.ID,
			Role:           chat.RoleUser,
			Content:        chat.MessageContent{Type: "text", Text: "Classified data"},
			CreatedAt:      now,
			Status:         chat.StatusDelivered,
		},
	}
	chatStore.SaveConversation(conv, messages)

	body := `{}`
	req := httptest.NewRequest("POST", "/v1/conversations/"+conv.ID+"/share", bytes.NewBufferString(body))
	req.SetPathValue("id", conv.ID)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleCreateShare(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("expected status 403 for CUI conversation, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateShareConversationNotFound(t *testing.T) {	t.Parallel()

	s, _, _, _ := setupShareTestServer(t)

	body := `{}`
	req := httptest.NewRequest("POST", "/v1/conversations/nonexistent/share", bytes.NewBufferString(body))
	req.SetPathValue("id", "nonexistent")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleCreateShare(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", w.Code)
	}
}

func TestHandleDeleteShare(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	// Create a share first
	share := &storage.Share{
		ConversationID: convID,
		UserID:         "user1",
	}
	shareStore.Create(share, "")

	req := httptest.NewRequest("DELETE", "/v1/conversations/"+convID+"/share/"+share.ID, nil)
	req.SetPathValue("id", convID)
	req.SetPathValue("shareId", share.ID)
	w := httptest.NewRecorder()

	s.handleDeleteShare(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("expected status 204, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleDeleteShareNotFound(t *testing.T) {	t.Parallel()

	s, _, _, convID := setupShareTestServer(t)

	req := httptest.NewRequest("DELETE", "/v1/conversations/"+convID+"/share/nonexistent", nil)
	req.SetPathValue("id", convID)
	req.SetPathValue("shareId", "nonexistent")
	w := httptest.NewRecorder()

	s.handleDeleteShare(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", w.Code)
	}
}

func TestHandleGetShareStatus(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	// No share yet
	req := httptest.NewRequest("GET", "/v1/conversations/"+convID+"/share", nil)
	req.SetPathValue("id", convID)
	w := httptest.NewRecorder()

	s.handleGetShareStatus(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp ShareStatusResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.IsShared {
		t.Error("expected is_shared=false when no share exists")
	}
	if len(resp.ShareLinks) != 0 {
		t.Errorf("expected empty share_links, got %d", len(resp.ShareLinks))
	}

	// Create a share
	share := &storage.Share{ConversationID: convID, UserID: "user1"}
	shareStore.Create(share, "")

	req = httptest.NewRequest("GET", "/v1/conversations/"+convID+"/share", nil)
	req.SetPathValue("id", convID)
	w = httptest.NewRecorder()

	s.handleGetShareStatus(w, req)

	json.Unmarshal(w.Body.Bytes(), &resp)
	if !resp.IsShared {
		t.Error("expected is_shared=true when share exists")
	}
	if len(resp.ShareLinks) != 1 {
		t.Errorf("expected 1 share_link, got %d", len(resp.ShareLinks))
	}
}

func TestHandlePublicShareView(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	share := &storage.Share{ConversationID: convID, UserID: "user1"}
	shareStore.Create(share, "")

	req := httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	w := httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp PublicShareResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if resp.Conversation == nil {
		t.Fatal("expected conversation to be set")
	}
	if resp.Permissions != "view_only" {
		t.Errorf("expected permissions 'view_only', got '%s'", resp.Permissions)
	}

	// Verify access count incremented
	updated, _ := shareStore.Get(share.ID)
	if updated.AccessCount != 1 {
		t.Errorf("expected access_count 1, got %d", updated.AccessCount)
	}
}

func TestHandlePublicShareViewExpired(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	past := time.Now().Add(-24 * time.Hour)
	share := &storage.Share{
		ConversationID: convID,
		UserID:         "user1",
		ExpiresAt:      &past,
	}
	shareStore.Create(share, "")

	req := httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	w := httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusGone {
		t.Errorf("expected status 410 for expired share, got %d", w.Code)
	}
}

func TestHandlePublicShareViewPasswordRequired(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	share := &storage.Share{ConversationID: convID, UserID: "user1"}
	shareStore.Create(share, "mypassword")

	// Without password
	req := httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	w := httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected status 401 without password, got %d", w.Code)
	}

	// With wrong password (via header — query string no longer supported)
	req = httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	req.Header.Set("X-Share-Password", "wrong")
	w = httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected status 401 with wrong password, got %d", w.Code)
	}

	// With correct password (via header)
	req = httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	req.Header.Set("X-Share-Password", "mypassword")
	w = httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200 with correct password, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandlePublicShareViewPasswordViaHeader(t *testing.T) {	t.Parallel()

	s, shareStore, _, convID := setupShareTestServer(t)

	share := &storage.Share{ConversationID: convID, UserID: "user1"}
	shareStore.Create(share, "headerpass")

	req := httptest.NewRequest("GET", "/share/"+share.ID, nil)
	req.SetPathValue("shareId", share.ID)
	req.Header.Set("X-Share-Password", "headerpass")
	w := httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200 with header password, got %d", w.Code)
	}
}

func TestHandlePublicShareNotFound(t *testing.T) {	t.Parallel()

	s, _, _, _ := setupShareTestServer(t)

	req := httptest.NewRequest("GET", "/share/nonexistent", nil)
	req.SetPathValue("shareId", "nonexistent")
	w := httptest.NewRecorder()

	s.handlePublicShareView(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", w.Code)
	}
}
