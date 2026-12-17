// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/plan"
)

// =============================================================================
// CODE MODE TYPES
// =============================================================================

// CodeModeCommandRequest is the request body for POST /v1/code/mode.
type CodeModeCommandRequest struct {
	// Command is the code mode command (e.g., "toggle", "on", "off", "status",
	// "approve", "reject", "pause", "resume", "cancel", "plan", "history").
	// If empty and Task is set, treated as "task".
	Command string `json:"command"`

	// Task is the task description for plan generation (used with "task" command).
	Task string `json:"task,omitempty"`
}

// CodeModeStatusResponse is the response for code mode status queries.
type CodeModeStatusResponse struct {
	State   string `json:"state"`
	Active  bool   `json:"active"`
	Summary string `json:"summary"`
}

// CodeModePlanResponse is the response when a plan is available.
type CodeModePlanResponse struct {
	State       string              `json:"state"`
	Active      bool                `json:"active"`
	Summary     string              `json:"summary"`
	Plan        *CodeModePlanDetail `json:"plan,omitempty"`
	FormattedPlan string            `json:"formatted_plan,omitempty"`
}

// CodeModePlanDetail is the JSON-friendly representation of a plan.
type CodeModePlanDetail struct {
	ID          string               `json:"id"`
	Description string               `json:"description"`
	Status      string               `json:"status"`
	Progress    string               `json:"progress"`
	Steps       []CodeModeStepDetail `json:"steps"`
	Duration    string               `json:"duration,omitempty"`
}

// CodeModeStepDetail is the JSON-friendly representation of a plan step.
type CodeModeStepDetail struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Result      string `json:"result,omitempty"`
	Error       string `json:"error,omitempty"`
}

// CodeModeHistoryResponse is the response for the history command.
type CodeModeHistoryResponse struct {
	State   string               `json:"state"`
	Active  bool                 `json:"active"`
	Plans   []CodeModePlanDetail `json:"plans"`
}

// =============================================================================
// GET /v1/code/mode — Get code mode status
// =============================================================================

// handleCodeModeStatus returns the current code mode state and status summary.
func (s *Server) handleCodeModeStatus(w http.ResponseWriter, r *http.Request) {
	ctrl := s.getCodeModeController(w)
	if ctrl == nil {
		return
	}

	log.Printf("AUDIT | action=code_mode_status state=%s", ctrl.State())

	resp := CodeModeStatusResponse{
		State:   ctrl.State().String(),
		Active:  ctrl.IsActive(),
		Summary: ctrl.StatusSummary(),
	}
	s.writeJSON(w, http.StatusOK, resp)
}

// =============================================================================
// POST /v1/code/mode — Execute code mode command
// =============================================================================

// handleCodeModeCommand processes code mode commands: toggle, on, off, status,
// approve, reject, pause, resume, cancel, plan, history, task.
// NIST AU-3: All commands are audit-logged.
func (s *Server) handleCodeModeCommand(w http.ResponseWriter, r *http.Request) {
	ctrl := s.getCodeModeController(w)
	if ctrl == nil {
		return
	}

	var req CodeModeCommandRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxRequestBodySize)).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	// Infer command from task if command is empty
	cmd := req.Command
	if cmd == "" && req.Task != "" {
		cmd = "task"
	}
	if cmd == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("command", "command or task required"))
		return
	}

	log.Printf("AUDIT | action=code_mode_command command=%s state=%s", cmd, ctrl.State())

	switch cmd {
	case "toggle":
		s.handleCodeModeToggle(w, ctrl)
	case "on":
		s.handleCodeModeOn(w, ctrl)
	case "off":
		s.handleCodeModeOff(w, ctrl)
	case "status":
		s.writeCodeModeStatus(w, ctrl)
	case "approve", "yes", "y":
		s.handleCodeModeAction(w, r, ctrl, plan.ActionApprove)
	case "reject", "no", "n":
		s.handleCodeModeAction(w, r, ctrl, plan.ActionReject)
	case "pause":
		s.handleCodeModeAction(w, r, ctrl, plan.ActionPause)
	case "resume":
		s.handleCodeModeAction(w, r, ctrl, plan.ActionResume)
	case "cancel":
		s.handleCodeModeAction(w, r, ctrl, plan.ActionCancel)
	case "plan":
		s.handleCodeModePlan(w, ctrl)
	case "history":
		s.handleCodeModeHistory(w, ctrl)
	case "task":
		s.handleCodeModeTask(w, r, ctrl, req.Task)
	default:
		s.writeProblem(w, ProblemValidationInvalidParameter("command",
			"must be one of: toggle, on, off, status, approve, reject, pause, resume, cancel, plan, history, task"))
	}
}

// =============================================================================
// COMMAND IMPLEMENTATIONS
// =============================================================================

// handleCodeModeToggle toggles code mode on/off.
func (s *Server) handleCodeModeToggle(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	newState := ctrl.Toggle()
	log.Printf("AUDIT | action=code_mode_toggle new_state=%s", newState)
	s.writeCodeModeStatus(w, ctrl)
}

// handleCodeModeOn ensures code mode is enabled.
func (s *Server) handleCodeModeOn(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	if !ctrl.IsActive() {
		ctrl.Toggle()
	}
	log.Printf("AUDIT | action=code_mode_on state=%s", ctrl.State())
	s.writeCodeModeStatus(w, ctrl)
}

// handleCodeModeOff ensures code mode is disabled.
func (s *Server) handleCodeModeOff(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	if ctrl.IsActive() {
		ctrl.Toggle()
	}
	log.Printf("AUDIT | action=code_mode_off state=%s", ctrl.State())
	s.writeCodeModeStatus(w, ctrl)
}

// handleCodeModeAction dispatches a user action (approve, reject, pause, resume, cancel).
func (s *Server) handleCodeModeAction(w http.ResponseWriter, r *http.Request, ctrl *plan.CodeModeController, action plan.UserAction) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	if err := ctrl.HandleAction(ctx, action); err != nil {
		log.Printf("AUDIT | action=code_mode_action type=%s error=%v", action, err)
		s.writeProblem(w, ProblemValidationInvalidParameter("command",
			err.Error()))
		return
	}

	log.Printf("AUDIT | action=code_mode_action type=%s new_state=%s", action, ctrl.State())

	// For actions that trigger async execution (approve, resume), return
	// status-only to avoid reading plan fields concurrently with the executor.
	if action == plan.ActionApprove || action == plan.ActionResume {
		s.writeCodeModeStatus(w, ctrl)
		return
	}
	s.writeCodeModePlanResponse(w, ctrl)
}

// handleCodeModePlan returns the formatted plan.
func (s *Server) handleCodeModePlan(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	s.writeCodeModePlanResponse(w, ctrl)
}

// handleCodeModeHistory returns plan history.
func (s *Server) handleCodeModeHistory(w http.ResponseWriter, ctrl *plan.CodeModeController) {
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
}

// handleCodeModeTask submits a task for plan generation.
func (s *Server) handleCodeModeTask(w http.ResponseWriter, r *http.Request, ctrl *plan.CodeModeController, task string) {
	if task == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("task", "task description required"))
		return
	}

	// Auto-enable code mode if off
	if !ctrl.IsActive() {
		ctrl.Toggle()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	if err := ctrl.SubmitTask(ctx, task); err != nil {
		log.Printf("AUDIT | action=code_mode_task error=%v", err)
		s.writeProblem(w, ProblemValidationInvalidParameter("task", err.Error()))
		return
	}

	log.Printf("AUDIT | action=code_mode_task state=%s", ctrl.State())
	s.writeCodeModePlanResponse(w, ctrl)
}

// =============================================================================
// RESPONSE HELPERS
// =============================================================================

// writeCodeModeStatus writes a status-only response.
func (s *Server) writeCodeModeStatus(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	s.writeJSON(w, http.StatusOK, CodeModeStatusResponse{
		State:   ctrl.State().String(),
		Active:  ctrl.IsActive(),
		Summary: ctrl.StatusSummary(),
	})
}

// writeCodeModePlanResponse writes a response including plan details if available.
func (s *Server) writeCodeModePlanResponse(w http.ResponseWriter, ctrl *plan.CodeModeController) {
	resp := CodeModePlanResponse{
		State:         ctrl.State().String(),
		Active:        ctrl.IsActive(),
		Summary:       ctrl.StatusSummary(),
		FormattedPlan: ctrl.FormatPlan(),
	}

	if p := ctrl.CurrentPlan(); p != nil {
		detail := planToDetail(p)
		resp.Plan = &detail
	}

	s.writeJSON(w, http.StatusOK, resp)
}

// planToDetail converts a Plan to a JSON-friendly CodeModePlanDetail.
func planToDetail(p *plan.Plan) CodeModePlanDetail {
	steps := make([]CodeModeStepDetail, 0, len(p.Steps))
	for _, step := range p.Steps {
		sd := CodeModeStepDetail{
			ID:          step.ID,
			Description: step.Description,
			Status:      step.Status.String(),
			Result:      step.Result,
		}
		if step.Error != nil {
			sd.Error = step.Error.Error()
		}
		steps = append(steps, sd)
	}

	d := CodeModePlanDetail{
		ID:          p.ID,
		Description: p.Description,
		Status:      p.Status.String(),
		Progress:    p.Progress(),
		Steps:       steps,
	}

	if !p.StartedAt.IsZero() {
		d.Duration = p.Duration().Round(time.Millisecond).String()
	}

	return d
}

// getCodeModeController returns the code mode controller or writes a 503.
func (s *Server) getCodeModeController(w http.ResponseWriter) *plan.CodeModeController {
	s.mu.RLock()
	ctrl := s.codeModeController
	s.mu.RUnlock()

	if ctrl == nil {
		s.writeProblem(w, ProblemServerUnavailable("code mode controller not configured"))
		return nil
	}
	return ctrl
}
