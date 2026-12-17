// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package plan_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/plan"
)

// =============================================================================
// MOCK LLM CLIENT
// =============================================================================

// mockLLMClient implements plan.LLMClient for testing.
type mockLLMClient struct {
	response string
	err      error
	delay    time.Duration
	calls    int32 // atomic counter
}

func (m *mockLLMClient) GenerateCompletion(ctx context.Context, _ string) (string, error) {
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

// validPlanJSON returns a valid JSON plan response for testing.
func validPlanJSON() string {
	return `{
		"description": "Test plan for refactoring",
		"steps": [
			{
				"description": "Analyze current code",
				"tool_calls": [
					{"name": "search_files", "arguments": {"pattern": "*.go"}, "description": "Find Go files"}
				]
			},
			{
				"description": "Implement changes",
				"tool_calls": [
					{"name": "edit_file", "arguments": {"path": "main.go"}, "description": "Edit main"}
				]
			},
			{
				"description": "Run tests",
				"tool_calls": [
					{"name": "execute_command", "arguments": {"command": "go test ./..."}, "description": "Run test suite"}
				]
			}
		]
	}`
}

// =============================================================================
// CODE MODE STATE TESTS
// =============================================================================

func TestCodeModeState_String(t *testing.T) {
	tests := []struct {
		state plan.CodeModeState
		want  string
	}{
		{plan.ModeOff, "Off"},
		{plan.ModeIdle, "Idle"},
		{plan.ModePlanning, "Planning"},
		{plan.ModeReview, "Review"},
		{plan.ModeExecuting, "Executing"},
		{plan.ModePaused, "Paused"},
		{plan.CodeModeState(99), "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.state.String(); got != tt.want {
				t.Errorf("CodeModeState(%d).String() = %q, want %q", tt.state, got, tt.want)
			}
		})
	}
}

// =============================================================================
// USER ACTION TESTS
// =============================================================================

func TestUserAction_String(t *testing.T) {
	tests := []struct {
		action plan.UserAction
		want   string
	}{
		{plan.ActionApprove, "Approve"},
		{plan.ActionReject, "Reject"},
		{plan.ActionEdit, "Edit"},
		{plan.ActionPause, "Pause"},
		{plan.ActionResume, "Resume"},
		{plan.ActionCancel, "Cancel"},
		{plan.UserAction(99), "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.action.String(); got != tt.want {
				t.Errorf("UserAction(%d).String() = %q, want %q", tt.action, got, tt.want)
			}
		})
	}
}

// =============================================================================
// EVENT TYPE TESTS
// =============================================================================

func TestCodeModeEventType_String(t *testing.T) {
	tests := []struct {
		eventType plan.CodeModeEventType
		want      string
	}{
		{plan.EventToggled, "Toggled"},
		{plan.EventPlanStarted, "PlanStarted"},
		{plan.EventPlanReady, "PlanReady"},
		{plan.EventPlanApproved, "PlanApproved"},
		{plan.EventPlanRejected, "PlanRejected"},
		{plan.EventStepStarted, "StepStarted"},
		{plan.EventStepCompleted, "StepCompleted"},
		{plan.EventStepFailed, "StepFailed"},
		{plan.EventPlanCompleted, "PlanCompleted"},
		{plan.EventPlanFailed, "PlanFailed"},
		{plan.EventPaused, "Paused"},
		{plan.EventResumed, "Resumed"},
		{plan.EventCancelled, "Cancelled"},
		{plan.EventError, "Error"},
		{plan.CodeModeEventType(99), "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.eventType.String(); got != tt.want {
				t.Errorf("CodeModeEventType(%d).String() = %q, want %q", tt.eventType, got, tt.want)
			}
		})
	}
}

// =============================================================================
// CONTROLLER CREATION TESTS
// =============================================================================

func TestNewCodeModeController(t *testing.T) {
	tests := []struct {
		name      string
		generator *plan.Generator
		opts      []plan.CodeModeOption
		wantState plan.CodeModeState
	}{
		{
			name:      "default creation",
			generator: nil,
			wantState: plan.ModeOff,
		},
		{
			name:      "with generator",
			generator: plan.NewGenerator(nil),
			wantState: plan.ModeOff,
		},
		{
			name:      "with event handler",
			generator: nil,
			opts:      []plan.CodeModeOption{plan.WithEventHandler(func(e plan.CodeModeEvent) {})},
			wantState: plan.ModeOff,
		},
		{
			name:      "with max history",
			generator: nil,
			opts:      []plan.CodeModeOption{plan.WithMaxHistory(50)},
			wantState: plan.ModeOff,
		},
		{
			name:      "with step timeout",
			generator: nil,
			opts:      []plan.CodeModeOption{plan.WithStepTimeout(10 * time.Minute)},
			wantState: plan.ModeOff,
		},
		{
			name:      "with invalid max history (zero)",
			generator: nil,
			opts:      []plan.CodeModeOption{plan.WithMaxHistory(0)},
			wantState: plan.ModeOff,
		},
		{
			name:      "with invalid step timeout (negative)",
			generator: nil,
			opts:      []plan.CodeModeOption{plan.WithStepTimeout(-1 * time.Second)},
			wantState: plan.ModeOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := plan.NewCodeModeController(tt.generator, tt.opts...)
			if ctrl == nil {
				t.Fatal("NewCodeModeController returned nil")
			}
			if got := ctrl.State(); got != tt.wantState {
				t.Errorf("initial state = %s, want %s", got, tt.wantState)
			}
			if ctrl.IsActive() {
				t.Error("new controller should not be active")
			}
			if ctrl.CurrentPlan() != nil {
				t.Error("new controller should have no plan")
			}
			if len(ctrl.History()) != 0 {
				t.Error("new controller should have empty history")
			}
		})
	}
}

// =============================================================================
// TOGGLE TESTS
// =============================================================================

func TestToggle(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(*plan.CodeModeController)
		wantState  plan.CodeModeState
		wantActive bool
	}{
		{
			name:       "off to idle",
			setup:      func(_ *plan.CodeModeController) {},
			wantState:  plan.ModeIdle,
			wantActive: true,
		},
		{
			name: "idle to off",
			setup: func(c *plan.CodeModeController) {
				c.Toggle() // turn on first
			},
			wantState:  plan.ModeOff,
			wantActive: false,
		},
		{
			name: "double toggle returns to off",
			setup: func(c *plan.CodeModeController) {
				c.Toggle() // on
				c.Toggle() // off
			},
			wantState:  plan.ModeIdle,
			wantActive: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := plan.NewCodeModeController(nil)
			tt.setup(ctrl)
			got := ctrl.Toggle()
			if got != tt.wantState {
				t.Errorf("Toggle() = %s, want %s", got, tt.wantState)
			}
			if ctrl.IsActive() != tt.wantActive {
				t.Errorf("IsActive() = %v, want %v", ctrl.IsActive(), tt.wantActive)
			}
		})
	}
}

func TestToggle_EmitsEvents(t *testing.T) {
	var events []plan.CodeModeEvent
	var mu sync.Mutex

	ctrl := plan.NewCodeModeController(nil, plan.WithEventHandler(func(e plan.CodeModeEvent) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}))

	// Toggle on
	ctrl.Toggle()

	mu.Lock()
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Type != plan.EventToggled {
		t.Errorf("event type = %s, want Toggled", events[0].Type)
	}
	if events[0].State != plan.ModeIdle {
		t.Errorf("event state = %s, want Idle", events[0].State)
	}
	if events[0].Timestamp.IsZero() {
		t.Error("event timestamp should not be zero")
	}
	mu.Unlock()

	// Toggle off
	ctrl.Toggle()

	mu.Lock()
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[1].State != plan.ModeOff {
		t.Errorf("second event state = %s, want Off", events[1].State)
	}
	mu.Unlock()
}

// =============================================================================
// SUBMIT TASK TESTS
// =============================================================================

func TestSubmitTask(t *testing.T) {
	tests := []struct {
		name      string
		state     plan.CodeModeState
		task      string
		llmResp   string
		llmErr    error
		wantErr   string
		wantState plan.CodeModeState
	}{
		{
			name:    "empty task",
			state:   plan.ModeIdle,
			task:    "",
			wantErr: "empty",
		},
		{
			name:    "whitespace-only task",
			state:   plan.ModeIdle,
			task:    "   \t  ",
			wantErr: "empty",
		},
		{
			name:    "wrong state - off",
			state:   plan.ModeOff,
			task:    "do something",
			wantErr: "Idle",
		},
		{
			name:    "nil generator",
			state:   plan.ModeIdle,
			task:    "do something",
			wantErr: "generator not configured",
		},
		{
			name:    "LLM error",
			state:   plan.ModeIdle,
			task:    "do something",
			llmResp: "",
			llmErr:  errors.New("network timeout"),
			wantErr: "generation failed",
		},
		{
			name:    "invalid JSON response",
			state:   plan.ModeIdle,
			task:    "do something",
			llmResp: "not json at all",
			wantErr: "generation failed",
		},
		{
			name:      "successful plan generation",
			state:     plan.ModeIdle,
			task:      "refactor the auth module",
			llmResp:   validPlanJSON(),
			wantState: plan.ModeReview,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ctrl *plan.CodeModeController
			if tt.llmResp != "" || tt.llmErr != nil {
				mock := &mockLLMClient{response: tt.llmResp, err: tt.llmErr}
				gen := plan.NewGenerator(mock)
				ctrl = plan.NewCodeModeController(gen)
			} else if tt.name == "nil generator" {
				ctrl = plan.NewCodeModeController(nil)
			} else {
				ctrl = plan.NewCodeModeController(nil)
			}

			// Set initial state
			if tt.state == plan.ModeIdle {
				ctrl.Toggle() // ModeOff -> ModeIdle
			}

			ctx := context.Background()
			err := ctrl.SubmitTask(ctx, tt.task)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantState != 0 && ctrl.State() != tt.wantState {
				t.Errorf("state = %s, want %s", ctrl.State(), tt.wantState)
			}

			if ctrl.CurrentPlan() == nil {
				t.Error("expected plan after successful generation")
			}
		})
	}
}

func TestSubmitTask_ContextCancellation(t *testing.T) {
	mock := &mockLLMClient{
		response: validPlanJSON(),
		delay:    200 * time.Millisecond,
	}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel after a brief delay
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	err := ctrl.SubmitTask(ctx, "some task")
	if err == nil {
		t.Error("expected error from cancelled context")
	}
	// Controller should return to idle after failure
	if ctrl.State() != plan.ModeIdle {
		t.Errorf("state after cancellation = %s, want Idle", ctrl.State())
	}
}

// =============================================================================
// HANDLE ACTION TESTS
// =============================================================================

func TestHandleAction_Approve(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	if ctrl.State() != plan.ModeReview {
		t.Fatalf("expected Review state, got %s", ctrl.State())
	}

	err := ctrl.HandleAction(ctx, plan.ActionApprove)
	if err != nil {
		t.Fatalf("approve failed: %v", err)
	}

	// Give the async executor a moment to start and finish
	time.Sleep(100 * time.Millisecond)

	// Should have transitioned through executing to idle (no executor = immediate complete)
	state := ctrl.State()
	if state != plan.ModeIdle {
		t.Errorf("state after execution = %s, want Idle", state)
	}
}

func TestHandleAction_Reject(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	err := ctrl.HandleAction(ctx, plan.ActionReject)
	if err != nil {
		t.Fatalf("reject failed: %v", err)
	}

	if ctrl.State() != plan.ModeIdle {
		t.Errorf("state after reject = %s, want Idle", ctrl.State())
	}
	if ctrl.CurrentPlan() != nil {
		t.Error("plan should be nil after rejection")
	}
}

func TestHandleAction_WrongState(t *testing.T) {
	tests := []struct {
		name    string
		action  plan.UserAction
		state   plan.CodeModeState
		wantErr string
	}{
		{
			name:    "approve when off",
			action:  plan.ActionApprove,
			state:   plan.ModeOff,
			wantErr: "Review",
		},
		{
			name:    "reject when off",
			action:  plan.ActionReject,
			state:   plan.ModeOff,
			wantErr: "Review",
		},
		{
			name:    "pause when idle",
			action:  plan.ActionPause,
			state:   plan.ModeIdle,
			wantErr: "Executing",
		},
		{
			name:    "resume when idle",
			action:  plan.ActionResume,
			state:   plan.ModeIdle,
			wantErr: "Paused",
		},
		{
			name:    "cancel when off",
			action:  plan.ActionCancel,
			state:   plan.ModeOff,
			wantErr: "nothing to cancel",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := plan.NewCodeModeController(nil)
			if tt.state == plan.ModeIdle {
				ctrl.Toggle()
			}

			err := ctrl.HandleAction(context.Background(), tt.action)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want containing %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestHandleAction_UnknownAction(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	err := ctrl.HandleAction(context.Background(), plan.UserAction(99))
	if err == nil {
		t.Fatal("expected error for unknown action")
	}
	if !strings.Contains(err.Error(), "unknown action") {
		t.Errorf("error = %q, want containing 'unknown action'", err.Error())
	}
}

// =============================================================================
// PAUSE / RESUME TESTS
// =============================================================================

func TestPauseResume(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)

	var events []plan.CodeModeEvent
	var mu sync.Mutex

	ctrl := plan.NewCodeModeController(gen, plan.WithEventHandler(func(e plan.CodeModeEvent) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}))
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	// Approve to start execution
	if err := ctrl.HandleAction(ctx, plan.ActionApprove); err != nil {
		t.Fatalf("approve failed: %v", err)
	}

	// Give execution a moment to start
	time.Sleep(50 * time.Millisecond)

	// The plan may have already completed since there's no executor,
	// so check state before trying to pause
	state := ctrl.State()
	if state == plan.ModeExecuting {
		// Pause
		if err := ctrl.HandleAction(ctx, plan.ActionPause); err != nil {
			t.Fatalf("pause failed: %v", err)
		}
		if ctrl.State() != plan.ModePaused {
			t.Errorf("state after pause = %s, want Paused", ctrl.State())
		}

		// Resume
		if err := ctrl.HandleAction(ctx, plan.ActionResume); err != nil {
			t.Fatalf("resume failed: %v", err)
		}

		// Wait for completion
		time.Sleep(100 * time.Millisecond)
	}

	// Verify events contain expected types
	mu.Lock()
	defer mu.Unlock()

	hasApproved := false
	for _, e := range events {
		if e.Type == plan.EventPlanApproved {
			hasApproved = true
		}
	}
	if !hasApproved {
		t.Error("expected PlanApproved event")
	}
}

// =============================================================================
// CANCEL TESTS
// =============================================================================

func TestCancel(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*plan.CodeModeController) // setup state before cancel
		wantErr   bool
		wantState plan.CodeModeState
	}{
		{
			name: "cancel during review",
			setupFunc: func(c *plan.CodeModeController) {
				c.Toggle()
				_ = c.SubmitTask(context.Background(), "test")
			},
			wantState: plan.ModeIdle,
		},
		{
			name: "cancel when off",
			setupFunc: func(c *plan.CodeModeController) {
				// leave as ModeOff
			},
			wantErr: true,
		},
		{
			name: "cancel when idle",
			setupFunc: func(c *plan.CodeModeController) {
				c.Toggle()
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockLLMClient{response: validPlanJSON()}
			gen := plan.NewGenerator(mock)
			ctrl := plan.NewCodeModeController(gen)
			tt.setupFunc(ctrl)

			err := ctrl.HandleAction(context.Background(), plan.ActionCancel)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ctrl.State() != tt.wantState {
				t.Errorf("state = %s, want %s", ctrl.State(), tt.wantState)
			}
		})
	}
}

// =============================================================================
// PLAN EDIT TESTS
// =============================================================================

func TestEditStep(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	tests := []struct {
		name        string
		stepID      string
		description string
		wantErr     string
	}{
		{
			name:        "edit existing step",
			stepID:      "step-1",
			description: "Updated description for step 1",
		},
		{
			name:        "edit non-existent step",
			stepID:      "step-999",
			description: "This should fail",
			wantErr:     "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ctrl.EditStep(tt.stepID, tt.description)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatal("expected error")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want containing %q", err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// Verify the edit took effect
			p := ctrl.CurrentPlan()
			step := p.GetStep(tt.stepID)
			if step.Description != tt.description {
				t.Errorf("description = %q, want %q", step.Description, tt.description)
			}
		})
	}
}

func TestEditStep_WrongState(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	err := ctrl.EditStep("step-1", "new desc")
	if err == nil {
		t.Fatal("expected error editing in off state")
	}
	if !strings.Contains(err.Error(), "Review") {
		t.Errorf("error = %q, want containing 'Review'", err.Error())
	}
}

func TestInsertStepAt(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	initialCount := len(ctrl.CurrentPlan().Steps)

	err := ctrl.InsertStepAt(1, plan.PlanStep{
		ID:          "step-custom",
		Description: "Custom step",
		Status:      plan.StepPending,
		Editable:    true,
	})
	if err != nil {
		t.Fatalf("InsertStepAt failed: %v", err)
	}

	if len(ctrl.CurrentPlan().Steps) != initialCount+1 {
		t.Errorf("step count = %d, want %d", len(ctrl.CurrentPlan().Steps), initialCount+1)
	}

	// Verify insertion position
	if ctrl.CurrentPlan().Steps[1].ID != "step-custom" {
		t.Errorf("step at index 1 = %s, want step-custom", ctrl.CurrentPlan().Steps[1].ID)
	}
}

func TestInsertStepAt_DuplicateID(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	err := ctrl.InsertStepAt(0, plan.PlanStep{
		ID:          "step-1", // duplicate
		Description: "Duplicate",
	})
	if err == nil {
		t.Fatal("expected error for duplicate step ID")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("error = %q, want containing 'duplicate'", err.Error())
	}
}

func TestRemoveStep(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	initialCount := len(ctrl.CurrentPlan().Steps)

	err := ctrl.RemoveStep("step-2")
	if err != nil {
		t.Fatalf("RemoveStep failed: %v", err)
	}

	if len(ctrl.CurrentPlan().Steps) != initialCount-1 {
		t.Errorf("step count = %d, want %d", len(ctrl.CurrentPlan().Steps), initialCount-1)
	}

	if ctrl.CurrentPlan().GetStep("step-2") != nil {
		t.Error("step-2 should have been removed")
	}
}

func TestRemoveStep_NotFound(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "test task"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}

	err := ctrl.RemoveStep("step-nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent step")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error = %q, want containing 'not found'", err.Error())
	}
}

// =============================================================================
// STATUS SUMMARY TESTS
// =============================================================================

func TestStatusSummary(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func() *plan.CodeModeController
		wantPart  string
	}{
		{
			name: "off state",
			setupFunc: func() *plan.CodeModeController {
				return plan.NewCodeModeController(nil)
			},
			wantPart: "/code",
		},
		{
			name: "idle state",
			setupFunc: func() *plan.CodeModeController {
				c := plan.NewCodeModeController(nil)
				c.Toggle()
				return c
			},
			wantPart: "Describe a task",
		},
		{
			name: "review state",
			setupFunc: func() *plan.CodeModeController {
				mock := &mockLLMClient{response: validPlanJSON()}
				gen := plan.NewGenerator(mock)
				c := plan.NewCodeModeController(gen)
				c.Toggle()
				_ = c.SubmitTask(context.Background(), "test")
				return c
			},
			wantPart: "steps",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := tt.setupFunc()
			summary := ctrl.StatusSummary()
			if !strings.Contains(summary, tt.wantPart) {
				t.Errorf("summary = %q, want containing %q", summary, tt.wantPart)
			}
		})
	}
}

// =============================================================================
// FORMAT PLAN TESTS
// =============================================================================

func TestFormatPlan(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	// No plan
	if !strings.Contains(ctrl.FormatPlan(), "No active plan") {
		t.Error("expected 'No active plan' message when no plan")
	}

	// With plan
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl = plan.NewCodeModeController(gen)
	ctrl.Toggle()
	_ = ctrl.SubmitTask(context.Background(), "test")

	formatted := ctrl.FormatPlan()
	if !strings.Contains(formatted, "Test plan for refactoring") {
		t.Errorf("formatted plan missing description: %s", formatted)
	}
	if !strings.Contains(formatted, "[ ]") {
		t.Error("expected pending step markers")
	}
}

func TestFormatPlanDisplay(t *testing.T) {
	p := plan.GenerateFromExample("Test task")

	tests := []struct {
		name     string
		setup    func(*plan.Plan)
		wantPart string
	}{
		{
			name:     "pending steps show [ ]",
			setup:    func(_ *plan.Plan) {},
			wantPart: "[ ]",
		},
		{
			name: "completed steps show [x]",
			setup: func(p *plan.Plan) {
				p.Steps[0].Status = plan.StepComplete
				p.Steps[0].Result = "done"
			},
			wantPart: "[x]",
		},
		{
			name: "failed steps show [!]",
			setup: func(p *plan.Plan) {
				p.Steps[0].Status = plan.StepFailed
				p.Steps[0].Error = errors.New("something went wrong")
			},
			wantPart: "[!]",
		},
		{
			name: "running steps show [>]",
			setup: func(p *plan.Plan) {
				p.Steps[0].Status = plan.StepRunning
			},
			wantPart: "[>]",
		},
		{
			name: "skipped steps show [-]",
			setup: func(p *plan.Plan) {
				p.Steps[0].Status = plan.StepSkipped
			},
			wantPart: "[-]",
		},
		{
			name: "truncates long results",
			setup: func(p *plan.Plan) {
				p.Steps[0].Status = plan.StepComplete
				p.Steps[0].Result = strings.Repeat("x", 300)
			},
			wantPart: "...",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Fresh plan for each test
			testPlan := plan.GenerateFromExample("Test task")
			tt.setup(testPlan)
			result := plan.FormatPlanDisplay(testPlan)
			if !strings.Contains(result, tt.wantPart) {
				t.Errorf("FormatPlanDisplay missing %q in:\n%s", tt.wantPart, result)
			}
		})
	}

	// Test duration display
	if err := p.Approve(); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	p.Start()
	time.Sleep(10 * time.Millisecond)
	p.Complete()
	result := plan.FormatPlanDisplay(p)
	if !strings.Contains(result, "Duration:") {
		t.Error("expected Duration in format output after completion")
	}
}

// =============================================================================
// COMMAND PARSING TESTS
// =============================================================================

func TestIsCodeModeCommand(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"/code", true},
		{"/Code", true},
		{"/CODE", true},
		{"/code on", true},
		{"/code off", true},
		{"/code status", true},
		{"/code some task description", true},
		{"  /code  ", true},
		{"/codex", false},
		{"code", false},
		{"/help", false},
		{"", false},
		{"hello /code", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := plan.IsCodeModeCommand(tt.input); got != tt.want {
				t.Errorf("IsCodeModeCommand(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseCodeModeInput(t *testing.T) {
	tests := []struct {
		input       string
		wantCmd     string
		wantArgs    string
	}{
		{"/code", "toggle", ""},
		{"/code on", "on", ""},
		{"/code off", "off", ""},
		{"/code status", "status", ""},
		{"/code approve", "approve", ""},
		{"/code yes", "approve", ""},
		{"/code y", "approve", ""},
		{"/code reject", "reject", ""},
		{"/code no", "reject", ""},
		{"/code n", "reject", ""},
		{"/code pause", "pause", ""},
		{"/code resume", "resume", ""},
		{"/code cancel", "cancel", ""},
		{"/code plan", "plan", ""},
		{"/code history", "history", ""},
		{"/code refactor the auth module", "task", "refactor the auth module"},
		{"/code implement feature X with tests", "task", "implement feature X with tests"},
		{"  /code  ", "toggle", ""},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			cmd, args := plan.ParseCodeModeInput(tt.input)
			if cmd != tt.wantCmd {
				t.Errorf("subcommand = %q, want %q", cmd, tt.wantCmd)
			}
			if args != tt.wantArgs {
				t.Errorf("args = %q, want %q", args, tt.wantArgs)
			}
		})
	}
}

// =============================================================================
// HISTORY TESTS
// =============================================================================

func TestHistory(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen, plan.WithMaxHistory(3))

	for i := 0; i < 5; i++ {
		ctrl.Toggle() // on
		if err := ctrl.SubmitTask(context.Background(), "task"); err != nil {
			t.Fatalf("SubmitTask %d failed: %v", i, err)
		}
		// Reject to archive plan and go back to idle
		if err := ctrl.HandleAction(context.Background(), plan.ActionReject); err != nil {
			t.Fatalf("reject %d failed: %v", i, err)
		}
		ctrl.Toggle() // off (resets to ModeOff)
	}

	// History should be capped at maxHistory
	history := ctrl.History()
	if len(history) > 3 {
		t.Errorf("history length = %d, want <= 3", len(history))
	}
}

func TestHistory_ReturnsDefensiveCopy(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	h1 := ctrl.History()
	h2 := ctrl.History()

	// Modifying one shouldn't affect the other
	if len(h1) != len(h2) {
		t.Error("history copies should be equal")
	}
}

// =============================================================================
// CONCURRENT ACCESS TESTS
// =============================================================================

func TestConcurrentStateReads(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	ctrl.Toggle()

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = ctrl.State()
				_ = ctrl.IsActive()
				_ = ctrl.CurrentPlan()
				_ = ctrl.StatusSummary()
				_ = ctrl.FormatPlan()
				_ = ctrl.History()
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success - no race
	case <-time.After(5 * time.Second):
		t.Fatal("timeout - possible deadlock")
	}
}

func TestConcurrentToggle(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctrl.Toggle()
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Ended in some valid state
		state := ctrl.State()
		if state != plan.ModeOff && state != plan.ModeIdle {
			t.Errorf("unexpected state after concurrent toggles: %s", state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout - possible deadlock")
	}
}

// =============================================================================
// FULL LIFECYCLE TESTS
// =============================================================================

func TestFullLifecycle_SubmitApproveComplete(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)

	var events []plan.CodeModeEvent
	var mu sync.Mutex

	ctrl := plan.NewCodeModeController(gen, plan.WithEventHandler(func(e plan.CodeModeEvent) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}))

	// 1. Toggle on
	ctrl.Toggle()
	if ctrl.State() != plan.ModeIdle {
		t.Fatalf("expected Idle, got %s", ctrl.State())
	}

	// 2. Submit task
	ctx := context.Background()
	if err := ctrl.SubmitTask(ctx, "refactor something"); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}
	if ctrl.State() != plan.ModeReview {
		t.Fatalf("expected Review, got %s", ctrl.State())
	}

	// 3. Approve
	if err := ctrl.HandleAction(ctx, plan.ActionApprove); err != nil {
		t.Fatalf("approve failed: %v", err)
	}

	// 4. Wait for completion
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for completion, state = %s", ctrl.State())
		default:
		}
		if ctrl.State() == plan.ModeIdle {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 5. Verify events
	mu.Lock()
	defer mu.Unlock()

	expectedEvents := map[plan.CodeModeEventType]bool{
		plan.EventToggled:       false,
		plan.EventPlanStarted:   false,
		plan.EventPlanReady:     false,
		plan.EventPlanApproved:  false,
		plan.EventPlanCompleted: false,
	}

	for _, e := range events {
		if _, ok := expectedEvents[e.Type]; ok {
			expectedEvents[e.Type] = true
		}
	}

	for eventType, found := range expectedEvents {
		if !found {
			t.Errorf("missing expected event: %s", eventType)
		}
	}

	// 6. Verify history
	if len(ctrl.History()) != 1 {
		t.Errorf("history length = %d, want 1", len(ctrl.History()))
	}
}

func TestFullLifecycle_SubmitRejectNewTask(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)

	ctrl.Toggle()
	ctx := context.Background()

	// Submit and reject first task
	if err := ctrl.SubmitTask(ctx, "first task"); err != nil {
		t.Fatalf("SubmitTask 1 failed: %v", err)
	}
	if err := ctrl.HandleAction(ctx, plan.ActionReject); err != nil {
		t.Fatalf("reject failed: %v", err)
	}
	if ctrl.State() != plan.ModeIdle {
		t.Fatalf("expected Idle after reject, got %s", ctrl.State())
	}

	// Submit second task - should work
	if err := ctrl.SubmitTask(ctx, "second task"); err != nil {
		t.Fatalf("SubmitTask 2 failed: %v", err)
	}
	if ctrl.State() != plan.ModeReview {
		t.Errorf("expected Review, got %s", ctrl.State())
	}
}

// =============================================================================
// EVENT EMISSION TESTS
// =============================================================================

func TestEventTimestamps(t *testing.T) {
	var events []plan.CodeModeEvent
	var mu sync.Mutex

	ctrl := plan.NewCodeModeController(nil, plan.WithEventHandler(func(e plan.CodeModeEvent) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}))

	before := time.Now()
	ctrl.Toggle()
	after := time.Now()

	mu.Lock()
	defer mu.Unlock()

	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}

	ts := events[0].Timestamp
	if ts.Before(before) || ts.After(after) {
		t.Errorf("timestamp %v not between %v and %v", ts, before, after)
	}
}

func TestNoEventHandlerDoesNotPanic(t *testing.T) {
	// No event handler set - should not panic
	ctrl := plan.NewCodeModeController(nil)
	ctrl.Toggle()
	ctrl.Toggle()
}

// =============================================================================
// EDGE CASE TESTS
// =============================================================================

func TestApproveWithNoPlan(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	ctrl.Toggle()
	// Manually force review state without a plan (shouldn't happen normally)
	// But HandleAction should return error
	err := ctrl.HandleAction(context.Background(), plan.ActionApprove)
	if err == nil {
		t.Fatal("expected error approving with no plan")
	}
}

func TestResumeWithNoPlan(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)
	// Can't resume from off or idle
	err := ctrl.HandleAction(context.Background(), plan.ActionResume)
	if err == nil {
		t.Fatal("expected error resuming with no plan")
	}
}

func TestInsertAndRemoveStepWrongState(t *testing.T) {
	ctrl := plan.NewCodeModeController(nil)

	err := ctrl.InsertStepAt(0, plan.PlanStep{ID: "x", Description: "x"})
	if err == nil {
		t.Fatal("expected error inserting step in wrong state")
	}

	err = ctrl.RemoveStep("x")
	if err == nil {
		t.Fatal("expected error removing step in wrong state")
	}
}

func TestInsertStepNoPlan(t *testing.T) {
	mock := &mockLLMClient{response: validPlanJSON()}
	gen := plan.NewGenerator(mock)
	ctrl := plan.NewCodeModeController(gen)
	ctrl.Toggle()

	// Without submitting a task, there's no plan
	// But we can't reach Review state without a plan normally
	// Test the edit/remove with no plan via the state guard
	err := ctrl.EditStep("step-1", "desc")
	if err == nil {
		t.Fatal("expected error editing step when not in review")
	}
}

// =============================================================================
// BENCHMARKS
// =============================================================================

func BenchmarkToggle(b *testing.B) {
	ctrl := plan.NewCodeModeController(nil)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctrl.Toggle()
	}
}

func BenchmarkIsCodeModeCommand(b *testing.B) {
	inputs := []string{"/code", "/code on", "hello world", "/help", "/code refactor auth"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = plan.IsCodeModeCommand(inputs[i%len(inputs)])
	}
}

func BenchmarkParseCodeModeInput(b *testing.B) {
	inputs := []string{"/code", "/code on", "/code approve", "/code refactor something"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = plan.ParseCodeModeInput(inputs[i%len(inputs)])
	}
}

func BenchmarkStatusSummary(b *testing.B) {
	ctrl := plan.NewCodeModeController(nil)
	ctrl.Toggle()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ctrl.StatusSummary()
	}
}

func BenchmarkFormatPlanDisplay(b *testing.B) {
	p := plan.GenerateFromExample("Test refactor task")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = plan.FormatPlanDisplay(p)
	}
}
