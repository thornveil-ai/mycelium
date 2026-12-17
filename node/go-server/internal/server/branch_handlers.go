// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// GET /api/v1/conversations/{id}/branches — Get branch tree
// ============================================================================

func (s *Server) handleGetBranches(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	userID := getUserID(r)

	conv, messages, err := svc.GetConversation(userID, convID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	nodes := chat.BuildBranchTree(conv, messages)

	type branchTreeResponse struct {
		ConversationID string            `json:"conversation_id"`
		Nodes          []chat.BranchNode `json:"nodes"`
		ActivePath     []string          `json:"active_path"`
		BranchPoints   int               `json:"branch_points"`
	}

	activePath := chat.GetActivePath(conv, messages)
	branchPoints := chat.CountBranchPoints(conv, messages)

	s.writeJSON(w, http.StatusOK, branchTreeResponse{
		ConversationID: convID,
		Nodes:          nodes,
		ActivePath:     activePath,
		BranchPoints:   branchPoints,
	})
}

// ============================================================================
// POST /api/v1/conversations/{id}/branches/navigate — Navigate branch
// ============================================================================

func (s *Server) handleNavigateBranch(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	userID := getUserID(r)

	var req struct {
		MessageID string `json:"message_id"`
		Direction int    `json:"direction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.MessageID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("message_id", "message_id is required"))
		return
	}

	conv, messages, err := svc.GetConversation(userID, convID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	newActiveID, err := chat.NavigateBranch(conv, messages, req.MessageID, req.Direction)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	// Persist the updated active path
	conv.ActivePath = chat.GetActivePath(conv, messages)
	if _, err := svc.UpdateConversationFull(userID, conv, messages); err != nil {
		s.writeChatError(w, r, err)
		return
	}

	log.Printf("AUDIT | action=navigate_branch user=%s conv=%s msg=%s direction=%d new_active=%s",
		userID, convID, req.MessageID, req.Direction, newActiveID)

	type navigateResponse struct {
		NewActiveID string   `json:"new_active_id"`
		ActivePath  []string `json:"active_path"`
	}

	s.writeJSON(w, http.StatusOK, navigateResponse{
		NewActiveID: newActiveID,
		ActivePath:  conv.ActivePath,
	})
}

// ============================================================================
// POST /api/v1/conversations/{id}/fork — Fork conversation
// ============================================================================

func (s *Server) handleChatForkConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	userID := getUserID(r)

	var req struct {
		AtMessageID string `json:"at_message_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.AtMessageID == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("at_message_id", "at_message_id is required"))
		return
	}

	conv, messages, err := svc.GetConversation(userID, convID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	newConv, newMessages, err := chat.ForkConversation(conv, messages, req.AtMessageID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	// Persist the forked conversation
	if err := svc.SaveForkedConversation(newConv, newMessages); err != nil {
		s.writeChatError(w, r, err)
		return
	}

	log.Printf("AUDIT | action=fork_conversation user=%s source_conv=%s new_conv=%s at_msg=%s",
		userID, convID, newConv.ID, req.AtMessageID)

	s.writeJSON(w, http.StatusCreated, newConv)
}
