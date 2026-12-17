// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/plan"
)

// =============================================================================
// MOCK LLM CLIENT (for test plan generation)
// =============================================================================

type testLLMClient struct {
	response string
	err      error
	delay    time.Duration
	calls    int32
}

func (m *testLLMClient) GenerateCompletion(ctx context.Context, _ string) (string, error) {
	atomic.AddInt32(&m.calls, 1)
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return m.response, m.err
}

func testPlanJSON() string {
	return `{
		"description": "Test plan",
		"steps": [
			{"description": "Step one", "tool_calls": [{"name": "read", "arguments": {}, "description": "Read file"}]},
			{"description": "Step two", "tool_calls": [{"name": "write", "arguments": {}, "description": "Write file"}]}
		]
	}`
}

// newTestServerWithCodeMode creates a server with a CodeModeController wired up.
func newTestServerWithCodeMode(llmClient plan.LLMClient) *Server {
	s := NewServer(0)
	gen := plan.NewGenerator(llmClient)
	ctrl := plan.NewCodeModeController(gen)
	s.mu.Lock()
	s.codeModeController = ctrl
	s.mu.Unlock()
	return s
}

// =============================================================================
// GET /v1/code/mode — STATUS ENDPOINT TESTS
// =============================================================================

func TestHandleCodeModeStatus(t *testing.T) {	t.Parallel()

	tests := []struct {
		name       string
		setup      func(*plan.CodeModeController)
		wantState  string
		wantActive bool
	}{
		{
			name:       "off state",
			setup:      func(_ *plan.CodeModeController) {},
			wantState:  "Off",
			wantActive: false,
		},
		{
			name: "idle state",
			setup: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			wantState:  "Idle",
			wantActive: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			s := newTestServerWithCodeMode(nil)
			tt.setup(s.codeModeController)

			req := httptest.NewRequest(http.MethodGet, "/v1/code/mode", nil)
			w := httptest.NewRecorder()
			s.handleCodeModeStatus(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
			}

			var resp CodeModeStatusResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode error: %v", err)
			}

			if resp.State != tt.wantState {
				t.Errorf("state = %q, want %q", resp.State, tt.wantState)
			}
			if resp.Active != tt.wantActive {
				t.Errorf("active = %v, want %v", resp.Active, tt.wantActive)
			}
			if resp.Summary == "" {
				t.Error("summary should not be empty")
			}
		})
	}
}

func TestHandleCodeModeStatus_NoController(t *testing.T) {	t.Parallel()

	s := NewServer(0) // no code mode controller

	req := httptest.NewRequest(http.MethodGet, "/v1/code/mode", nil)
	w := httptest.NewRecorder()
	s.handleCodeModeStatus(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

// =============================================================================
// POST /v1/code/mode — COMMAND ENDPOINT TESTS
// =============================================================================

func TestHandleCodeModeCommand(t *testing.T) {	t.Parallel()

	tests := []struct {
		name       string
		setup      func(*plan.CodeModeController)
		body       CodeModeCommandRequest
		wantStatus int
		wantState  string
		wantActive *bool // nil = don't check
	}{
		{
			name:       "toggle on",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "toggle"},
			wantStatus: http.StatusOK,
			wantState:  "Idle",
		},
		{
			name: "toggle off",
			setup: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			body:       CodeModeCommandRequest{Command: "toggle"},
			wantStatus: http.StatusOK,
			wantState:  "Off",
		},
		{
			name:       "on command",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "on"},
			wantStatus: http.StatusOK,
			wantState:  "Idle",
		},
		{
			name: "on command when already on",
			setup: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			body:       CodeModeCommandRequest{Command: "on"},
			wantStatus: http.StatusOK,
			wantState:  "Idle",
		},
		{
			name:       "off command when already off",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "off"},
			wantStatus: http.StatusOK,
			wantState:  "Off",
		},
		{
			name: "off command when on",
			setup: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			body:       CodeModeCommandRequest{Command: "off"},
			wantStatus: http.StatusOK,
			wantState:  "Off",
		},
		{
			name:       "status command",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "status"},
			wantStatus: http.StatusOK,
			wantState:  "Off",
		},
		{
			name:       "empty command and task",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid command",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "invalid_xyz"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "approve in wrong state",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "approve"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "reject in wrong state",
			setup: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			body:       CodeModeCommandRequest{Command: "reject"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "pause in wrong state",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "pause"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "resume in wrong state",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "resume"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "cancel in wrong state",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "cancel"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "task with empty description",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "task", Task: ""},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "plan command when off",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "plan"},
			wantStatus: http.StatusOK,
		},
		{
			name:       "history command",
			setup:      func(_ *plan.CodeModeController) {},
			body:       CodeModeCommandRequest{Command: "history"},
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			s := newTestServerWithCodeMode(nil)
			tt.setup(s.codeModeController)

			body, _ := json.Marshal(tt.body)
			req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.handleCodeModeCommand(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d; body = %s", w.Code, tt.wantStatus, w.Body.String())
			}

			if tt.wantState != "" && w.Code == http.StatusOK {
				// Parse response to check state
				var raw map[string]interface{}
				if err := json.NewDecoder(w.Body).Decode(&raw); err != nil {
					t.Fatalf("decode error: %v", err)
				}
				if got, _ := raw["state"].(string); got != tt.wantState {
					t.Errorf("state = %q, want %q", got, tt.wantState)
				}
			}
		})
	}
}

func TestHandleCodeModeCommand_NoController(t *testing.T) {	t.Parallel()

	s := NewServer(0) // no code mode controller

	body, _ := json.Marshal(CodeModeCommandRequest{Command: "toggle"})
	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

// =============================================================================
// TASK SUBMISSION TESTS
// =============================================================================

func TestHandleCodeModeCommand_TaskSubmit(t *testing.T) {	t.Parallel()

	mock := &testLLMClient{response: testPlanJSON()}
	s := newTestServerWithCodeMode(mock)

	body, _ := json.Marshal(CodeModeCommandRequest{Task: "refactor auth module"})
	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp CodeModePlanResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}

	if resp.State != "Review" {
		t.Errorf("state = %q, want Review", resp.State)
	}
	if !resp.Active {
		t.Error("expected active=true after task submit")
	}
	if resp.Plan == nil {
		t.Fatal("expected plan in response")
	}
	if resp.Plan.Description != "Test plan" {
		t.Errorf("plan description = %q, want %q", resp.Plan.Description, "Test plan")
	}
	if len(resp.Plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2", len(resp.Plan.Steps))
	}
}

func TestHandleCodeModeCommand_TaskInferredFromBody(t *testing.T) {	t.Parallel()

	mock := &testLLMClient{response: testPlanJSON()}
	s := newTestServerWithCodeMode(mock)

	// Command empty, task set → should infer "task" command
	body, _ := json.Marshal(CodeModeCommandRequest{Task: "add tests"})
	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp CodeModePlanResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if resp.State != "Review" {
		t.Errorf("state = %q, want Review", resp.State)
	}
}

// =============================================================================
// APPROVE / REJECT LIFECYCLE TESTS
// =============================================================================

func TestHandleCodeModeCommand_ApproveRejectLifecycle(t *testing.T) {	t.Parallel()

	tests := []struct {
		name       string
		command    string
		wantState  string
		wantStatus int
	}{
		{
			name:       "approve plan",
			command:    "approve",
			wantState:  "Idle", // no executor = immediate completion
			wantStatus: http.StatusOK,
		},
		{
			name:       "reject plan",
			command:    "reject",
			wantState:  "Idle",
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			mock := &testLLMClient{response: testPlanJSON()}
			s := newTestServerWithCodeMode(mock)

			// Submit task to get into Review state
			s.codeModeController.Toggle()
			if err := s.codeModeController.SubmitTask(context.Background(), "test task"); err != nil {
				t.Fatalf("setup SubmitTask failed: %v", err)
			}
			if s.codeModeController.State() != plan.ModeReview {
				t.Fatalf("expected Review state, got %s", s.codeModeController.State())
			}

			// For approve, use a background context since the async executor
			// inherits the request context and httptest cancels it on return.
			if tt.command == "approve" {
				ctx := context.Background()
				err := s.codeModeController.HandleAction(ctx, plan.ActionApprove)
				if err != nil {
					t.Fatalf("approve via controller failed: %v", err)
				}
				// Wait for async execution to complete
				deadline := time.After(2 * time.Second)
				for s.codeModeController.State() != plan.ModeIdle {
					select {
					case <-deadline:
						t.Fatalf("timeout waiting for completion, state = %s",
							s.codeModeController.State())
					default:
						time.Sleep(10 * time.Millisecond)
					}
				}
			} else {
				body, _ := json.Marshal(CodeModeCommandRequest{Command: tt.command})
				req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				s.handleCodeModeCommand(w, req)

				if w.Code != tt.wantStatus {
					t.Errorf("status = %d, want %d; body = %s", w.Code, tt.wantStatus, w.Body.String())
				}
			}

			if got := s.codeModeController.State().String(); got != tt.wantState {
				t.Errorf("state = %q, want %q", got, tt.wantState)
			}
		})
	}
}

func TestHandleCodeModeCommand_ApproveHTTPResponse(t *testing.T) {	t.Parallel()

	mock := &testLLMClient{response: testPlanJSON()}
	s := newTestServerWithCodeMode(mock)

	// Submit task to get into Review state
	s.codeModeController.Toggle()
	if err := s.codeModeController.SubmitTask(context.Background(), "test task"); err != nil {
		t.Fatalf("setup SubmitTask failed: %v", err)
	}

	body, _ := json.Marshal(CodeModeCommandRequest{Command: "approve"})
	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	// The HTTP response should be 200 with Executing state (async execution starts)
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp CodeModeStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	// Approve triggers async execution. With no executor configured, the goroutine
	// may complete before the response is written, so accept either state.
	if resp.State != "Executing" && resp.State != "Idle" {
		t.Errorf("state = %q, want Executing or Idle", resp.State)
	}
}

// =============================================================================
// HISTORY TESTS
// =============================================================================

func TestHandleCodeModeCommand_History(t *testing.T) {	t.Parallel()

	mock := &testLLMClient{response: testPlanJSON()}
	s := newTestServerWithCodeMode(mock)

	// Generate and reject a plan to create history
	s.codeModeController.Toggle()
	_ = s.codeModeController.SubmitTask(context.Background(), "task 1")
	_ = s.codeModeController.HandleAction(context.Background(), plan.ActionReject)

	body, _ := json.Marshal(CodeModeCommandRequest{Command: "history"})
	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp CodeModeHistoryResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}

	// History has no entries because reject doesn't archive—check that plans field exists
	if resp.Plans == nil {
		t.Error("plans should not be nil")
	}
}

// =============================================================================
// PLAN DETAIL CONVERSION TESTS
// =============================================================================

func TestPlanToDetail(t *testing.T) {	t.Parallel()

	tests := []struct {
		name      string
		plan      *plan.Plan
		wantSteps int
		wantDesc  string
	}{
		{
			name:      "example plan",
			plan:      plan.GenerateFromExample("test task"),
			wantSteps: 4,
			wantDesc:  "Complete task: test task",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			detail := planToDetail(tt.plan)

			if detail.Description != tt.wantDesc {
				t.Errorf("description = %q, want %q", detail.Description, tt.wantDesc)
			}
			if len(detail.Steps) != tt.wantSteps {
				t.Errorf("steps = %d, want %d", len(detail.Steps), tt.wantSteps)
			}
			if detail.Progress == "" {
				t.Error("progress should not be empty")
			}
		})
	}
}

func TestPlanToDetail_WithFailedStep(t *testing.T) {	t.Parallel()

	p := plan.GenerateFromExample("test")
	p.Steps[0].Status = plan.StepFailed
	p.Steps[0].Error = context.DeadlineExceeded

	detail := planToDetail(p)
	if detail.Steps[0].Error == "" {
		t.Error("expected error string for failed step")
	}
	if !strings.Contains(detail.Steps[0].Error, "deadline") {
		t.Errorf("error = %q, want containing 'deadline'", detail.Steps[0].Error)
	}
}

func TestPlanToDetail_Duration(t *testing.T) {	t.Parallel()

	p := plan.GenerateFromExample("test")
	_ = p.Approve()
	p.Start()
	time.Sleep(5 * time.Millisecond)
	p.Complete()

	detail := planToDetail(p)
	if detail.Duration == "" {
		t.Error("expected non-empty duration for completed plan")
	}
}

// =============================================================================
// GET CONTROLLER HELPER TESTS
// =============================================================================

func TestGetCodeModeController_Nil(t *testing.T) {	t.Parallel()

	s := NewServer(0) // no controller

	w := httptest.NewRecorder()
	got := s.getCodeModeController(w)

	if got != nil {
		t.Error("expected nil controller")
	}
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

func TestGetCodeModeController_OK(t *testing.T) {	t.Parallel()

	s := newTestServerWithCodeMode(nil)

	w := httptest.NewRecorder()
	got := s.getCodeModeController(w)

	if got == nil {
		t.Error("expected non-nil controller")
	}
}

// =============================================================================
// MALFORMED REQUEST BODY TESTS
// =============================================================================

func TestHandleCodeModeCommand_MalformedJSON(t *testing.T) {	t.Parallel()

	s := newTestServerWithCodeMode(nil)

	req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", strings.NewReader("{invalid json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleCodeModeCommand(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

// =============================================================================
// YES/NO ALIASES TESTS
// =============================================================================

func TestHandleCodeModeCommand_Aliases(t *testing.T) {	t.Parallel()

	aliases := []struct {
		command    string
		wantError  bool // These should fail because we're not in Review state
	}{
		{"yes", true},
		{"y", true},
		{"no", true},
		{"n", true},
	}

	for _, tt := range aliases {
		t.Run(tt.command, func(t *testing.T) {			t.Parallel()

			s := newTestServerWithCodeMode(nil)

			body, _ := json.Marshal(CodeModeCommandRequest{Command: tt.command})
			req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.handleCodeModeCommand(w, req)

			if tt.wantError && w.Code == http.StatusOK {
				t.Errorf("expected error status for %q in wrong state, got %d", tt.command, w.Code)
			}
		})
	}
}

// =============================================================================
// CONCURRENT ACCESS TESTS
// =============================================================================

func TestHandleCodeModeStatus_ConcurrentSafe(t *testing.T) {
	s := newTestServerWithCodeMode(nil)
	s.codeModeController.Toggle()

	done := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 20; j++ {
				req := httptest.NewRequest(http.MethodGet, "/v1/code/mode", nil)
				w := httptest.NewRecorder()
				s.handleCodeModeStatus(w, req)
				if w.Code != http.StatusOK {
					t.Errorf("status = %d during concurrent access", w.Code)
				}
			}
		}()
	}

	for i := 0; i < 10; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout — possible deadlock")
		}
	}
}

// =============================================================================
// BENCHMARKS
// =============================================================================

func BenchmarkHandleCodeModeStatus(b *testing.B) {
	s := newTestServerWithCodeMode(nil)
	s.codeModeController.Toggle()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/code/mode", nil)
		w := httptest.NewRecorder()
		s.handleCodeModeStatus(w, req)
	}
}

func BenchmarkHandleCodeModeCommand_Toggle(b *testing.B) {
	s := newTestServerWithCodeMode(nil)

	body, _ := json.Marshal(CodeModeCommandRequest{Command: "toggle"})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/code/mode", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.handleCodeModeCommand(w, req)
	}
}
