// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/chat"
	"github.com/jeranaias/mycelium/internal/plan"
)

// ============================================================================
// POST /api/v1/conversations/{id}/messages — Add message
// ============================================================================

func (s *Server) handleChatAddMessage(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")

	var req chat.AddMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	// Intercept /code commands from user messages (Task #214)
	if req.Content.Type == "text" && plan.IsCodeModeCommand(req.Content.Text) {
		s.handleCodeCommandInChat(w, r, convID, req.Content.Text)
		return
	}

	msg, err := svc.AddMessage(getUserID(r), convID, req)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusCreated, msg)
}

// handleCodeCommandInChat processes /code commands embedded in chat messages.
// NIST AU-3: Audit logs the command and user context.
func (s *Server) handleCodeCommandInChat(w http.ResponseWriter, r *http.Request, convID string, input string) {
	s.mu.RLock()
	ctrl := s.codeModeController
	s.mu.RUnlock()

	if ctrl == nil {
		s.writeProblem(w, ProblemServerUnavailable("code mode controller not configured"))
		return
	}

	subcommand, args := plan.ParseCodeModeInput(input)
	log.Printf("AUDIT | action=chat_code_command conv=%s subcommand=%s state=%s",
		convID, subcommand, ctrl.State())

	switch subcommand {
	case "toggle":
		ctrl.Toggle()
		s.writeCodeModeStatus(w, ctrl)
	case "on":
		if !ctrl.IsActive() {
			ctrl.Toggle()
		}
		s.writeCodeModeStatus(w, ctrl)
	case "off":
		if ctrl.IsActive() {
			ctrl.Toggle()
		}
		s.writeCodeModeStatus(w, ctrl)
	case "status":
		s.writeCodeModeStatus(w, ctrl)
	case "approve":
		s.dispatchChatCodeAction(w, r, ctrl, plan.ActionApprove)
	case "reject":
		s.dispatchChatCodeAction(w, r, ctrl, plan.ActionReject)
	case "pause":
		s.dispatchChatCodeAction(w, r, ctrl, plan.ActionPause)
	case "resume":
		s.dispatchChatCodeAction(w, r, ctrl, plan.ActionResume)
	case "cancel":
		s.dispatchChatCodeAction(w, r, ctrl, plan.ActionCancel)
	case "plan":
		s.writeCodeModePlanResponse(w, ctrl)
	case "history":
		history := ctrl.History()
		plans := make([]CodeModePlanDetail, 0, len(history))
		for _, p := range history {
			plans = append(plans, planToDetail(p))
		}
		s.writeJSON(w, http.StatusOK, CodeModeHistoryResponse{
			State:  ctrl.State().String(),
			Active: ctrl.IsActive(),
			Plans:  plans,
		})
	case "task":
		if !ctrl.IsActive() {
			ctrl.Toggle()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		if err := ctrl.SubmitTask(ctx, args); err != nil {
			s.writeProblem(w, ProblemValidationInvalidParameter("task", err.Error()))
			return
		}
		s.writeCodeModePlanResponse(w, ctrl)
	default:
		s.writeProblem(w, ProblemValidationInvalidParameter("command",
			"unrecognized /code subcommand: "+subcommand))
	}
}

// dispatchChatCodeAction dispatches a user action from a chat /code command.
func (s *Server) dispatchChatCodeAction(w http.ResponseWriter, r *http.Request, ctrl *plan.CodeModeController, action plan.UserAction) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	if err := ctrl.HandleAction(ctx, action); err != nil {
		s.writeProblem(w, ProblemValidationInvalidParameter("command", err.Error()))
		return
	}
	s.writeCodeModePlanResponse(w, ctrl)
}

// ============================================================================
// GET /api/v1/conversations/{id}/messages/{msgId} — Get message
// ============================================================================

func (s *Server) handleChatGetMessage(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	msg, err := svc.GetMessage(getUserID(r), convID, msgID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, msg)
}

// ============================================================================
// PUT /api/v1/conversations/{id}/messages/{msgId} — Edit message (creates branch)
// ============================================================================

func (s *Server) handleChatEditMessage(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	var content chat.MessageContent
	if err := json.NewDecoder(r.Body).Decode(&content); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	msg, err := svc.EditMessage(getUserID(r), convID, msgID, content)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, msg)
}

// ============================================================================
// DELETE /api/v1/conversations/{id}/messages/{msgId} — Delete message
// ============================================================================

func (s *Server) handleChatDeleteMessage(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	if err := svc.DeleteMessage(getUserID(r), convID, msgID); err != nil {
		s.writeChatError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// ============================================================================
// POST /api/v1/conversations/{id}/messages/{msgId}/regenerate — Regenerate
// ============================================================================

func (s *Server) handleChatRegenerateMessage(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	msg, err := svc.RegenerateMessage(getUserID(r), convID, msgID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusCreated, msg)
}
