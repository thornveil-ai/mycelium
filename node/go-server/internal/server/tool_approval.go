// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// =============================================================================
// TOOL APPROVAL HANDLER
//
// Feature 2: Agentic Tool Use — Tool Approval Endpoint
//
// For tools with Permission: PermissionAsk, the backend pauses and waits
// for approval from the user before execution.  The agentic loop calls
// ToolApprovalRegistry.RequestApproval() which blocks for up to 60 seconds.
// POST /v1/tools/approve delivers the approve/reject decision and unblocks
// the waiting goroutine.
// =============================================================================

// ToolApprovalRequest represents a tool approval/denial from the frontend.
type ToolApprovalRequest struct {
	// ToolCallID is the unique identifier for the pending tool call
	ToolCallID string `json:"tool_call_id"`

	// ToolName is the name of the tool being approved/denied
	ToolName string `json:"tool_name"`

	// Approved indicates whether the user approved the tool execution
	Approved bool `json:"approved"`

	// AlwaysAllow if true, marks this tool as always allowed for the session
	AlwaysAllow bool `json:"always_allow,omitempty"`
}

// ToolApprovalResponse confirms the approval was received.
type ToolApprovalResponse struct {
	// Status is "accepted" or "rejected"
	Status string `json:"status"`

	// ToolCallID echoes back the tool call ID
	ToolCallID string `json:"tool_call_id"`

	// Message provides additional context
	Message string `json:"message,omitempty"`
}

// approvalDecision carries the user's approve/reject decision to a waiting
// agentic goroutine.
type approvalDecision struct {
	Approved    bool
	AlwaysAllow bool
}

// ToolApprovalRegistry is a thread-safe registry of pending tool call approvals.
// The agentic loop calls RequestApproval to pause; the HTTP handler calls
// Deliver to unblock it.
type ToolApprovalRegistry struct {
	mu      sync.Mutex
	pending map[string]chan approvalDecision
}

// NewToolApprovalRegistry returns an initialized registry.
func NewToolApprovalRegistry() *ToolApprovalRegistry {
	return &ToolApprovalRegistry{
		pending: make(map[string]chan approvalDecision),
	}
}

// RequestApproval blocks until the user delivers a decision for toolCallID,
// or until the 60-second timeout expires (auto-reject).
// Returns true if approved, false if rejected or timed out.
func (r *ToolApprovalRegistry) RequestApproval(toolCallID string) (approved bool, alwaysAllow bool) {
	ch := make(chan approvalDecision, 1)

	r.mu.Lock()
	r.pending[toolCallID] = ch
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.pending, toolCallID)
		r.mu.Unlock()
	}()

	select {
	case decision := <-ch:
		return decision.Approved, decision.AlwaysAllow
	case <-time.After(60 * time.Second):
		// Auto-reject on timeout to prevent the agentic loop from hanging.
		return false, false
	}
}

// Deliver sends the user's decision to a waiting RequestApproval call.
// Returns true if the decision was successfully delivered, false if no
// goroutine is waiting for toolCallID.
func (r *ToolApprovalRegistry) Deliver(toolCallID string, decision approvalDecision) bool {
	r.mu.Lock()
	ch, ok := r.pending[toolCallID]
	r.mu.Unlock()

	if !ok {
		return false
	}

	select {
	case ch <- decision:
		return true
	default:
		// Channel already has a decision (race between timeout and delivery).
		return false
	}
}

// PendingCount returns the number of tool calls currently awaiting approval.
// Exposed for observability/testing.
func (r *ToolApprovalRegistry) PendingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// =============================================================================
// CHANNEL REGISTRY (Wave 9 T9-2)
//
// A general-purpose registry that maps string IDs to boolean result channels.
// Provides blocking Wait/Deliver semantics with a 60-second timeout and
// automatic cleanup on completion.
// =============================================================================

// ChannelRegistry is a thread-safe registry mapping string IDs to boolean
// result channels. It provides blocking request/deliver semantics with
// automatic 60-second timeout and cleanup on completion.
type ChannelRegistry struct {
	mu      sync.Mutex
	pending map[string]chan bool
}

// NewChannelRegistry returns an initialized ChannelRegistry.
func NewChannelRegistry() *ChannelRegistry {
	return &ChannelRegistry{
		pending: make(map[string]chan bool),
	}
}

// Wait registers a channel for the given ID and blocks until a result is
// delivered or the 60-second timeout expires. Returns false on timeout.
// The channel is cleaned up after completion regardless of outcome.
func (r *ChannelRegistry) Wait(id string) bool {
	ch := make(chan bool, 1)

	r.mu.Lock()
	r.pending[id] = ch
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
	}()

	select {
	case result := <-ch:
		return result
	case <-time.After(60 * time.Second):
		return false
	}
}

// Deliver sends a result to a waiting goroutine for the given ID.
// Returns true if the result was delivered, false if no goroutine is waiting.
func (r *ChannelRegistry) Deliver(id string, result bool) bool {
	r.mu.Lock()
	ch, ok := r.pending[id]
	r.mu.Unlock()

	if !ok {
		return false
	}

	select {
	case ch <- result:
		return true
	default:
		return false
	}
}

// PendingCount returns the number of IDs currently awaiting results.
func (r *ChannelRegistry) PendingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// handleToolApprove handles POST /v1/tools/approve.
func (s *Server) handleToolApprove(w http.ResponseWriter, r *http.Request) {
	// IL5: Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req ToolApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON: " + err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	// If AlwaysAllow, update the tool registry first.
	if req.AlwaysAllow && req.ToolName != "" {
		s.mu.RLock()
		registry := s.toolRegistry
		s.mu.RUnlock()

		if registry != nil {
			registry.SetAlwaysAllow(req.ToolName, true)
		}
	}

	status := "accepted"
	message := "Approval delivered"
	if !req.Approved {
		status = "rejected"
		message = "Rejection delivered"
	}

	// Deliver the decision to any waiting agentic goroutine.
	delivered := false
	if req.ToolCallID != "" {
		s.mu.RLock()
		reg := s.toolApprovalRegistry
		s.mu.RUnlock()

		if reg != nil {
			delivered = reg.Deliver(req.ToolCallID, approvalDecision{
				Approved:    req.Approved,
				AlwaysAllow: req.AlwaysAllow,
			})
		}
	}

	if !delivered && req.ToolCallID != "" {
		message += " (no pending tool call found — may have timed out)"
	}

	s.writeJSON(w, http.StatusOK, ToolApprovalResponse{
		Status:     status,
		ToolCallID: req.ToolCallID,
		Message:    message,
	})
}
