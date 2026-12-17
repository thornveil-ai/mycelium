// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/chat"
	"github.com/jeranaias/mycelium/internal/security/audit"
	"github.com/jeranaias/mycelium/internal/storage"
)

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateShareRequest represents the request to create a share link.
// Accepts both backend field names (expires_in, permissions) and frontend
// field names (expiry, permission) for maximum compatibility.
type CreateShareRequest struct {
	Password    string `json:"password,omitempty"`
	ExpiresIn   string `json:"expires_in,omitempty"` // e.g. "24h", "7d", "30d"
	Expiry      string `json:"expiry,omitempty"`     // frontend sends this instead of expires_in
	Permissions string `json:"permissions,omitempty"` // "view_only" (default)
	Permission  string `json:"permission,omitempty"`  // frontend sends singular form
}

// ShareLinkResponse represents a share link in API responses.
// Field names match what the frontend ShareLink type expects.
type ShareLinkResponse struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	URL            string     `json:"url"`
	HasPassword    bool       `json:"has_password"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Permission     string     `json:"permission"`
	CreatedAt      time.Time  `json:"created_at"`
	ViewCount      int        `json:"view_count"`
}

// ShareStatusResponse represents the share status for a conversation.
// Matches the frontend ShareStatus interface: { is_shared, share_links }.
type ShareStatusResponse struct {
	IsShared   bool                `json:"is_shared"`
	ShareLinks []ShareLinkResponse `json:"share_links"`
}

// PublicShareResponse represents a shared conversation for public access.
type PublicShareResponse struct {
	Conversation *chat.Conversation `json:"conversation"`
	Messages     []*chat.Message    `json:"messages"`
	SharedAt     time.Time          `json:"shared_at"`
	Permissions  string             `json:"permissions"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getShareStore safely returns the share store or writes an error.
func (s *Server) getShareStore(w http.ResponseWriter, r *http.Request) *storage.ShareStore {
	s.mu.RLock()
	store := s.shareStore
	s.mu.RUnlock()

	if store == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Share storage not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return store
}

func shareToResponse(share *storage.Share, baseURL string) ShareLinkResponse {
	// Map backend "view_only" to frontend "view" permission string
	permission := share.Permissions
	if permission == "view_only" {
		permission = "view"
	}

	return ShareLinkResponse{
		ID:             share.ID,
		ConversationID: share.ConversationID,
		URL:            baseURL + "/share/" + share.ID,
		HasPassword:    share.PasswordHash != "",
		ExpiresAt:      share.ExpiresAt,
		Permission:     permission,
		CreatedAt:      share.CreatedAt,
		ViewCount:      share.AccessCount,
	}
}

// getBaseURL extracts the base URL from the request for generating share URLs.
func getBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if fwd := r.Header.Get("X-Forwarded-Proto"); fwd != "" {
		scheme = fwd
	}
	return scheme + "://" + r.Host
}

// parseExpiresIn parses a duration string like "1h", "24h", "7d", "30d", or "never".
func parseExpiresIn(s string) (*time.Time, error) {
	if s == "" || s == "never" {
		return nil, nil
	}

	var d time.Duration

	if strings.HasSuffix(s, "d") {
		days := strings.TrimSuffix(s, "d")
		var n int
		for _, c := range days {
			if c < '0' || c > '9' {
				return nil, &storage.ShareError{Message: "invalid expires_in format: use e.g. '24h', '7d', '30d'"}
			}
			n = n*10 + int(c-'0')
			// Prevent integer overflow: cap at 365 days (1 year).
			if n > 365 {
				return nil, &storage.ShareError{Message: "expires_in days must not exceed 365"}
			}
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		d, err = time.ParseDuration(s)
		if err != nil {
			return nil, &storage.ShareError{Message: "invalid expires_in format: use e.g. '24h', '7d', '30d'"}
		}
	}

	if d <= 0 {
		return nil, &storage.ShareError{Message: "expires_in must be positive"}
	}

	t := time.Now().Add(d)
	return &t, nil
}

// isClassificationBlocked returns true if the classification level should block sharing.
func isClassificationBlocked(classification string) bool {
	switch strings.ToLower(classification) {
	case "cui", "confidential", "secret", "top_secret", "classified":
		return true
	}
	return false
}

// =============================================================================
// POST /v1/conversations/{id}/share - Create share link
// =============================================================================

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	if convID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "conversation ID is required"))
		return
	}

	shareStore := s.getShareStore(w, r)
	if shareStore == nil {
		return
	}

	// Use chat service to verify conversation exists (conversations live in ~/.rigrun/chat/)
	chatSvc := s.getChatService(w, r)
	if chatSvc == nil {
		return
	}

	userID := getUserID(r)

	// Load conversation via chat store (bypassing user-scoping since we do the
	// classification check ourselves, and the user might not match when using
	// dev/anonymous auth). Use the store directly for flexibility.
	chatStore := chatSvc.Store()
	conv, _, err := chatStore.LoadConversation(convID)
	if err != nil {
		if errors.Is(err, chat.ErrConversationNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Conversation", convID))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Ownership check: verify the requesting user owns the conversation.
	if userID != "" && userID != "anonymous" && conv.UserID != "" && conv.UserID != userID {
		s.writeProblem(w, &ProblemDetails{
			Type:     "urn:rigrun:error:authorization:forbidden",
			Title:    "Forbidden",
			Status:   http.StatusForbidden,
			Detail:   "You can only share conversations that you own.",
			Instance: r.URL.Path,
		})
		return
	}

	// Classification guard: reject sharing of classified conversations.
	// Check the conversation's Classification field (chat.Conversation uses this).
	if isClassificationBlocked(conv.Classification) {
		s.writeProblem(w, &ProblemDetails{
			Type:     "urn:rigrun:error:authorization:classification_block",
			Title:    "Classification Block",
			Status:   http.StatusForbidden,
			Detail:   "Conversations with classification level CUI or above cannot be shared.",
			Instance: r.URL.Path,
		})

		audit.LogEvent("", "conversation.share.blocked", map[string]string{
			"conversation_id": convID,
			"reason":          "classification_block",
			"classification":  conv.Classification,
		})
		return
	}

	// Also check tags for backward compatibility with legacy conversations
	for _, tag := range conv.Tags {
		if isClassificationBlocked(tag) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "urn:rigrun:error:authorization:classification_block",
				Title:    "Classification Block",
				Status:   http.StatusForbidden,
				Detail:   "Conversations with classification level CUI or above cannot be shared.",
				Instance: r.URL.Path,
			})

			audit.LogEvent("", "conversation.share.blocked", map[string]string{
				"conversation_id": convID,
				"reason":          "classification_block",
				"tag":             tag,
			})
			return
		}
	}

	var req CreateShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// Allow empty body (no password, no expiry)
		req = CreateShareRequest{}
	}

	// Normalize frontend field names to backend field names:
	// Frontend sends "expiry" (e.g. "7d"), backend expects "expires_in"
	expiresInValue := req.ExpiresIn
	if expiresInValue == "" && req.Expiry != "" {
		expiresInValue = req.Expiry
	}

	// Frontend sends "permission" (singular), backend expects "permissions" (plural)
	permissionsValue := req.Permissions
	if permissionsValue == "" && req.Permission != "" {
		permissionsValue = req.Permission
	}

	// Parse expiry
	expiresAt, err := parseExpiresIn(expiresInValue)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Bad Request",
			Status:   http.StatusBadRequest,
			Detail:   err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	// Map frontend "view" to backend "view_only"
	permissions := permissionsValue
	if permissions == "" || permissions == "view" {
		permissions = "view_only"
	}

	share := &storage.Share{
		ConversationID: convID,
		UserID:         userID,
		ExpiresAt:      expiresAt,
		Permissions:    permissions,
	}

	if err := shareStore.Create(share, req.Password); err != nil {
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Audit log
	audit.LogEvent("", "conversation.share", map[string]string{
		"conversation_id": convID,
		"share_id":        share.ID,
		"has_password":    boolStr(req.Password != ""),
		"has_expiry":      boolStr(expiresAt != nil),
	})

	baseURL := getBaseURL(r)
	s.writeJSON(w, http.StatusCreated, shareToResponse(share, baseURL))
}

// =============================================================================
// DELETE /v1/conversations/{id}/share/{shareId} - Revoke share
// =============================================================================

func (s *Server) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("shareId")
	if shareID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("shareId", "share ID is required"))
		return
	}

	shareStore := s.getShareStore(w, r)
	if shareStore == nil {
		return
	}

	// Ownership check: verify the share belongs to the requesting user.
	share, err := shareStore.Get(shareID)
	if err != nil {
		if errors.Is(err, storage.ErrShareNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Share", shareID))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	userID := getUserID(r)
	if userID != "anonymous" && share.UserID != "" && share.UserID != userID {
		// Return 404 to avoid leaking share existence to other users.
		s.writeProblem(w, ProblemResourceNotFound("Share", shareID))
		return
	}

	if err := shareStore.Delete(shareID); err != nil {
		if errors.Is(err, storage.ErrShareNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Share", shareID))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Audit log
	audit.LogEvent(userID, "conversation.share.revoke", map[string]string{
		"share_id": shareID,
	})

	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// GET /v1/conversations/{id}/share - Get share status
// =============================================================================

func (s *Server) handleGetShareStatus(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	if convID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "conversation ID is required"))
		return
	}

	shareStore := s.getShareStore(w, r)
	if shareStore == nil {
		return
	}

	// Get all active (non-expired) shares for this conversation
	shares, err := shareStore.ListByConversationID(convID)
	if err != nil {
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	baseURL := getBaseURL(r)

	// Build response matching frontend's ShareStatus interface:
	// { is_shared: boolean, share_links: ShareLink[] }
	shareLinks := make([]ShareLinkResponse, 0, len(shares))
	for _, share := range shares {
		shareLinks = append(shareLinks, shareToResponse(share, baseURL))
	}

	s.writeJSON(w, http.StatusOK, ShareStatusResponse{
		IsShared:   len(shareLinks) > 0,
		ShareLinks: shareLinks,
	})
}

// =============================================================================
// GET /share/{shareId} - Public viewer (no auth required)
// =============================================================================

func (s *Server) handlePublicShareView(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("shareId")
	if shareID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("shareId", "share ID is required"))
		return
	}

	shareStore := s.getShareStore(w, r)
	if shareStore == nil {
		return
	}

	share, err := shareStore.Get(shareID)
	if err != nil {
		if errors.Is(err, storage.ErrShareNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Share", shareID))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Check expiry
	if shareStore.IsExpired(share) {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Gone",
			Status:   http.StatusGone,
			Detail:   "This share link has expired.",
			Instance: r.URL.Path,
		})
		return
	}

	// Check password (header only — never accept passwords in URL query strings
	// as they leak into server logs, browser history, and Referer headers).
	if share.PasswordHash != "" {
		password := r.Header.Get("X-Share-Password")

		if !shareStore.VerifyPassword(share, password) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Unauthorized",
				Status:   http.StatusUnauthorized,
				Detail:   "This share is password-protected. Provide the password via the X-Share-Password header.",
				Instance: r.URL.Path,
			})
			return
		}
	}

	// Load conversation via chat store (public access, no user scoping)
	chatSvc := s.getChatService(w, r)
	if chatSvc == nil {
		return
	}

	chatStore := chatSvc.Store()
	conv, messages, err := chatStore.LoadConversation(share.ConversationID)
	if err != nil {
		if errors.Is(err, chat.ErrConversationNotFound) {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Not Found",
				Status:   http.StatusNotFound,
				Detail:   "The shared conversation no longer exists.",
				Instance: r.URL.Path,
			})
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Increment access count
	shareStore.IncrementAccess(share.ID)

	// Audit log
	audit.LogEvent("", "conversation.share.access", map[string]string{
		"share_id":        share.ID,
		"conversation_id": share.ConversationID,
	})

	s.writeJSON(w, http.StatusOK, PublicShareResponse{
		Conversation: conv,
		Messages:     messages,
		SharedAt:     share.CreatedAt,
		Permissions:  share.Permissions,
	})
}

// =============================================================================
// HELPERS
// =============================================================================

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
