// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package plan provides plan creation and execution for multi-step tasks.
package plan

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// =============================================================================
// CODE MODE STATES
// =============================================================================

// CodeModeState represents the current state of code mode.
type CodeModeState int

const (
	// ModeOff - Code mode is disabled (normal chat)
	ModeOff CodeModeState = iota

	// ModeIdle - Code mode enabled, waiting for a task
	ModeIdle

	// ModePlanning - AI is generating a plan for the task
	ModePlanning

	// ModeReview - Plan generated, waiting for user approval
	ModeReview

	// ModeExecuting - Plan approved, executing steps autonomously
	ModeExecuting

	// ModePaused - Execution paused by user
	ModePaused
)

// String returns the string representation of a code mode state.
func (s CodeModeState) String() string {
	switch s {
	case ModeOff:
		return "Off"
	case ModeIdle:
		return "Idle"
	case ModePlanning:
		return "Planning"
	case ModeReview:
		return "Review"
	case ModeExecuting:
		return "Executing"
	case ModePaused:
		return "Paused"
	default:
		return "Unknown"
	}
}

// =============================================================================
// USER ACTION
// =============================================================================

// UserAction represents a user's response to a plan review.
type UserAction int

const (
	// ActionApprove - User approves the plan as-is
	ActionApprove UserAction = iota

	// ActionReject - User rejects the plan entirely
	ActionReject

	// ActionEdit - User wants to modify the plan
	ActionEdit

	// ActionPause - User wants to pause execution
	ActionPause

	// ActionResume - User wants to resume execution
	ActionResume

	// ActionCancel - User wants to cancel the current operation
	ActionCancel
)

// String returns the string representation of a user action.
func (a UserAction) String() string {
	switch a {
	case ActionApprove:
		return "Approve"
	case ActionReject:
		return "Reject"
	case ActionEdit:
		return "Edit"
	case ActionPause:
		return "Pause"
	case ActionResume:
		return "Resume"
	case ActionCancel:
		return "Cancel"
	default:
		return "Unknown"
	}
}

// =============================================================================
// CODE MODE EVENT
// =============================================================================

// CodeModeEvent represents a state change or notification from code mode.
type CodeModeEvent struct {
	// Type identifies the kind of event
	Type CodeModeEventType

	// State is the current code mode state after this event
	State CodeModeState

	// Plan is the current plan (nil if no plan active)
	Plan *Plan

	// StepIndex is the index of the step this event relates to (-1 if N/A)
	StepIndex int

	// Message is a human-readable description of the event
	Message string

	// Error is set if the event represents an error
	Error error

	// Timestamp is when this event occurred
	Timestamp time.Time
}

// CodeModeEventType identifies the kind of code mode event.
type CodeModeEventType int

const (
	// EventToggled - Code mode was toggled on or off
	EventToggled CodeModeEventType = iota

	// EventPlanStarted - Plan generation has started
	EventPlanStarted

	// EventPlanReady - Plan is ready for review
	EventPlanReady

	// EventPlanApproved - Plan was approved by user
	EventPlanApproved

	// EventPlanRejected - Plan was rejected by user
	EventPlanRejected

	// EventStepStarted - A step started executing
	EventStepStarted

	// EventStepCompleted - A step completed successfully
	EventStepCompleted

	// EventStepFailed - A step failed
	EventStepFailed

	// EventPlanCompleted - Entire plan completed
	EventPlanCompleted

	// EventPlanFailed - Plan execution failed
	EventPlanFailed

	// EventPaused - Execution was paused
	EventPaused

	// EventResumed - Execution was resumed
	EventResumed

	// EventCancelled - Operation was cancelled
	EventCancelled

	// EventError - An error occurred
	EventError
)

// String returns the string representation of a code mode event type.
func (t CodeModeEventType) String() string {
	switch t {
	case EventToggled:
		return "Toggled"
	case EventPlanStarted:
		return "PlanStarted"
	case EventPlanReady:
		return "PlanReady"
	case EventPlanApproved:
		return "PlanApproved"
	case EventPlanRejected:
		return "PlanRejected"
	case EventStepStarted:
		return "StepStarted"
	case EventStepCompleted:
		return "StepCompleted"
	case EventStepFailed:
		return "StepFailed"
	case EventPlanCompleted:
		return "PlanCompleted"
	case EventPlanFailed:
		return "PlanFailed"
	case EventPaused:
		return "Paused"
	case EventResumed:
		return "Resumed"
	case EventCancelled:
		return "Cancelled"
	case EventError:
		return "Error"
	default:
		return "Unknown"
	}
}

// =============================================================================
// EVENT HANDLER
// =============================================================================

// EventHandler is called when a code mode event occurs.
type EventHandler func(event CodeModeEvent)

// =============================================================================
// CODE MODE CONTROLLER
// =============================================================================

// CodeModeController manages the code mode lifecycle: toggling, planning,
// review, and autonomous execution of multi-step plans.
type CodeModeController struct {
	mu sync.RWMutex

	// state is the current code mode state
	state CodeModeState

	// generator creates plans from task descriptions
	generator *Generator

	// currentPlan is the active plan (nil when no plan)
	currentPlan *Plan

	// executor runs the current plan
	executor *PlanExecutor

	// eventHandler receives state change notifications
	eventHandler EventHandler

	// history stores completed plans for the session
	history []*Plan

	// maxHistory limits how many plans to keep in history
	maxHistory int

	// stepTimeout is the maximum duration for a single step
	stepTimeout time.Duration

	// cancel cancels the current planning or execution context
	cancel context.CancelFunc
}

// CodeModeOption is a functional option for configuring CodeModeController.
type CodeModeOption func(*CodeModeController)

// WithEventHandler sets the event handler for code mode events.
func WithEventHandler(handler EventHandler) CodeModeOption {
	return func(c *CodeModeController) {
		c.eventHandler = handler
	}
}

// WithMaxHistory sets the maximum number of plans to keep in history.
func WithMaxHistory(max int) CodeModeOption {
	return func(c *CodeModeController) {
		if max > 0 {
			c.maxHistory = max
		}
	}
}

// WithStepTimeout sets the maximum duration for executing a single step.
func WithStepTimeout(d time.Duration) CodeModeOption {
	return func(c *CodeModeController) {
		if d > 0 {
			c.stepTimeout = d
		}
	}
}

// NewCodeModeController creates a new code mode controller.
func NewCodeModeController(generator *Generator, opts ...CodeModeOption) *CodeModeController {
	c := &CodeModeController{
		state:       ModeOff,
		generator:   generator,
		maxHistory:  20,
		stepTimeout: 5 * time.Minute,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// =============================================================================
// STATE QUERIES
// =============================================================================

// State returns the current code mode state.
func (c *CodeModeController) State() CodeModeState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// IsActive returns true if code mode is enabled (any state except Off).
func (c *CodeModeController) IsActive() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state != ModeOff
}

// CurrentPlan returns the active plan, or nil.
func (c *CodeModeController) CurrentPlan() *Plan {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.currentPlan
}

// History returns completed plans from this session.
func (c *CodeModeController) History() []*Plan {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]*Plan, len(c.history))
	copy(result, c.history)
	return result
}

// =============================================================================
// TOGGLE
// =============================================================================

// Toggle switches code mode on or off. Returns the new state.
func (c *CodeModeController) Toggle() CodeModeState {
	c.mu.Lock()

	if c.state == ModeOff {
		c.state = ModeIdle
		c.mu.Unlock()
		c.emit(CodeModeEvent{
			Type:    EventToggled,
			State:   ModeIdle,
			Message: "Code mode enabled",
		})
		return ModeIdle
	}

	// Cancel any in-progress work
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}

	// Archive current plan if present
	c.archivePlan()

	c.state = ModeOff
	c.mu.Unlock()
	c.emit(CodeModeEvent{
		Type:    EventToggled,
		State:   ModeOff,
		Message: "Code mode disabled",
	})
	return ModeOff
}

// =============================================================================
// PLANNING
// =============================================================================

// SubmitTask submits a task for plan generation. Code mode must be active.
func (c *CodeModeController) SubmitTask(ctx context.Context, task string) error {
	c.mu.Lock()

	if c.state != ModeIdle {
		c.mu.Unlock()
		return fmt.Errorf("cannot submit task in state %s (expected Idle)", c.state)
	}

	if strings.TrimSpace(task) == "" {
		c.mu.Unlock()
		return fmt.Errorf("task description cannot be empty")
	}

	if c.generator == nil {
		c.mu.Unlock()
		return fmt.Errorf("plan generator not configured")
	}

	// Transition to planning state
	c.state = ModePlanning
	planCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	generator := c.generator
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPlanStarted,
		State:   ModePlanning,
		Message: fmt.Sprintf("Generating plan for: %s", task),
	})

	// Generate plan (may take time for LLM call)
	plan, err := generator.Generate(planCtx, task)
	if err != nil {
		c.mu.Lock()
		// Only transition back if we're still in planning state
		// (user may have toggled off while we were generating)
		if c.state == ModePlanning {
			c.state = ModeIdle
		}
		c.mu.Unlock()

		c.emit(CodeModeEvent{
			Type:    EventError,
			State:   c.State(),
			Message: fmt.Sprintf("Plan generation failed: %s", err),
			Error:   err,
		})
		return fmt.Errorf("plan generation failed: %w", err)
	}

	c.mu.Lock()
	// Verify we're still in planning state
	if c.state != ModePlanning {
		c.mu.Unlock()
		return fmt.Errorf("code mode state changed during planning (now %s)", c.state)
	}
	c.currentPlan = plan
	c.state = ModeReview
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPlanReady,
		State:   ModeReview,
		Plan:    plan,
		Message: fmt.Sprintf("Plan ready with %d steps", len(plan.Steps)),
	})

	return nil
}

// =============================================================================
// USER ACTIONS
// =============================================================================

// HandleAction processes a user action on the current plan.
func (c *CodeModeController) HandleAction(ctx context.Context, action UserAction) error {
	switch action {
	case ActionApprove:
		return c.approvePlan(ctx)
	case ActionReject:
		return c.rejectPlan()
	case ActionPause:
		return c.pauseExecution()
	case ActionResume:
		return c.resumeExecution(ctx)
	case ActionCancel:
		return c.cancelOperation()
	default:
		return fmt.Errorf("unknown action: %d", action)
	}
}

// approvePlan approves the current plan and starts execution.
func (c *CodeModeController) approvePlan(ctx context.Context) error {
	c.mu.Lock()

	if c.state != ModeReview {
		c.mu.Unlock()
		return fmt.Errorf("cannot approve in state %s (expected Review)", c.state)
	}

	if c.currentPlan == nil {
		c.mu.Unlock()
		return fmt.Errorf("no plan to approve")
	}

	if err := c.currentPlan.Approve(); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("approval failed: %w", err)
	}

	c.state = ModeExecuting
	plan := c.currentPlan
	stepTimeout := c.stepTimeout
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPlanApproved,
		State:   ModeExecuting,
		Plan:    plan,
		Message: "Plan approved, starting execution",
	})

	// Execute asynchronously
	go c.executePlan(ctx, plan, stepTimeout)

	return nil
}

// rejectPlan rejects the current plan and returns to idle.
func (c *CodeModeController) rejectPlan() error {
	c.mu.Lock()

	if c.state != ModeReview {
		c.mu.Unlock()
		return fmt.Errorf("cannot reject in state %s (expected Review)", c.state)
	}

	plan := c.currentPlan
	c.currentPlan = nil
	c.state = ModeIdle
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPlanRejected,
		State:   ModeIdle,
		Plan:    plan,
		Message: "Plan rejected",
	})

	return nil
}

// pauseExecution pauses the currently executing plan.
func (c *CodeModeController) pauseExecution() error {
	c.mu.Lock()

	if c.state != ModeExecuting {
		c.mu.Unlock()
		return fmt.Errorf("cannot pause in state %s (expected Executing)", c.state)
	}

	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}

	c.state = ModePaused
	if c.currentPlan != nil {
		c.currentPlan.Pause()
	}
	plan := c.currentPlan
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPaused,
		State:   ModePaused,
		Plan:    plan,
		Message: "Execution paused",
	})

	return nil
}

// resumeExecution resumes a paused plan.
func (c *CodeModeController) resumeExecution(ctx context.Context) error {
	c.mu.Lock()

	if c.state != ModePaused {
		c.mu.Unlock()
		return fmt.Errorf("cannot resume in state %s (expected Paused)", c.state)
	}

	if c.currentPlan == nil {
		c.mu.Unlock()
		return fmt.Errorf("no plan to resume")
	}

	c.state = ModeExecuting
	plan := c.currentPlan
	stepTimeout := c.stepTimeout
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventResumed,
		State:   ModeExecuting,
		Plan:    plan,
		Message: "Execution resumed",
	})

	go c.executePlan(ctx, plan, stepTimeout)

	return nil
}

// cancelOperation cancels any in-progress operation.
func (c *CodeModeController) cancelOperation() error {
	c.mu.Lock()

	if c.state == ModeOff || c.state == ModeIdle {
		c.mu.Unlock()
		return fmt.Errorf("nothing to cancel in state %s", c.state)
	}

	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}

	if c.currentPlan != nil {
		c.currentPlan.Cancel()
	}

	c.archivePlan()
	c.state = ModeIdle
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventCancelled,
		State:   ModeIdle,
		Message: "Operation cancelled",
	})

	return nil
}

// =============================================================================
// PLAN MODIFICATION
// =============================================================================

// EditStep modifies a step in the current plan. Only allowed during review.
func (c *CodeModeController) EditStep(stepID string, description string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != ModeReview {
		return fmt.Errorf("can only edit steps in Review state (current: %s)", c.state)
	}

	if c.currentPlan == nil {
		return fmt.Errorf("no plan to edit")
	}

	step := c.currentPlan.GetStep(stepID)
	if step == nil {
		return fmt.Errorf("step not found: %s", stepID)
	}

	if !step.Editable {
		return fmt.Errorf("step %s is not editable", stepID)
	}

	step.Description = description
	return nil
}

// InsertStepAt adds a new step to the plan at the given index. Review state only.
func (c *CodeModeController) InsertStepAt(index int, step PlanStep) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != ModeReview {
		return fmt.Errorf("can only insert steps in Review state (current: %s)", c.state)
	}

	if c.currentPlan == nil {
		return fmt.Errorf("no plan to modify")
	}

	return c.currentPlan.InsertStep(index, step)
}

// RemoveStep removes a step from the plan by ID. Review state only.
func (c *CodeModeController) RemoveStep(stepID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != ModeReview {
		return fmt.Errorf("can only remove steps in Review state (current: %s)", c.state)
	}

	if c.currentPlan == nil {
		return fmt.Errorf("no plan to modify")
	}

	if c.currentPlan.GetStep(stepID) == nil {
		return fmt.Errorf("step not found: %s", stepID)
	}

	c.currentPlan.DeleteStep(stepID)
	return nil
}

// =============================================================================
// STATUS
// =============================================================================

// StatusSummary returns a human-readable summary of the current code mode state.
func (c *CodeModeController) StatusSummary() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	switch c.state {
	case ModeOff:
		return "Code mode is off. Type /code to enable."
	case ModeIdle:
		return "Code mode active. Describe a task to get started."
	case ModePlanning:
		return "Generating plan..."
	case ModeReview:
		if c.currentPlan == nil {
			return "Review mode (no plan)"
		}
		return fmt.Sprintf("Plan ready: %d steps. Approve, reject, or edit.",
			len(c.currentPlan.Steps))
	case ModeExecuting:
		if c.currentPlan == nil {
			return "Executing (no plan)"
		}
		return fmt.Sprintf("Executing step %s: %s",
			c.currentPlan.Progress(),
			c.currentPlan.CurrentStepDescription())
	case ModePaused:
		if c.currentPlan == nil {
			return "Paused (no plan)"
		}
		return fmt.Sprintf("Paused at step %s. Resume or cancel.",
			c.currentPlan.Progress())
	default:
		return "Unknown state"
	}
}

// FormatPlan returns a formatted string representation of the current plan.
func (c *CodeModeController) FormatPlan() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.currentPlan == nil {
		return "No active plan."
	}

	return FormatPlanDisplay(c.currentPlan)
}

// FormatPlanDisplay formats a plan for display to the user.
func FormatPlanDisplay(p *Plan) string {
	var b strings.Builder

	b.WriteString(fmt.Sprintf("Plan: %s\n", p.Description))
	b.WriteString(fmt.Sprintf("Status: %s | Progress: %s\n", p.Status, p.Progress()))
	b.WriteString(strings.Repeat("-", 50))
	b.WriteString("\n")

	for i, step := range p.Steps {
		var marker string
		switch step.Status {
		case StepPending:
			marker = "[ ]"
		case StepRunning:
			marker = "[>]"
		case StepComplete:
			marker = "[x]"
		case StepFailed:
			marker = "[!]"
		case StepSkipped:
			marker = "[-]"
		default:
			marker = "[?]"
		}

		b.WriteString(fmt.Sprintf("%s %d. %s\n", marker, i+1, step.Description))

		if step.Status == StepFailed && step.Error != nil {
			b.WriteString(fmt.Sprintf("     Error: %s\n", step.Error))
		}

		if step.Status == StepComplete && step.Result != "" {
			// Truncate long results
			result := step.Result
			if len(result) > 200 {
				result = result[:200] + "..."
			}
			b.WriteString(fmt.Sprintf("     Result: %s\n", result))
		}
	}

	if !p.StartedAt.IsZero() {
		b.WriteString(fmt.Sprintf("\nDuration: %s\n", p.Duration().Round(time.Millisecond)))
	}

	return b.String()
}

// =============================================================================
// COMMAND PARSING
// =============================================================================

// IsCodeModeCommand returns true if the input is a code mode command.
func IsCodeModeCommand(input string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(input))
	return trimmed == "/code" || strings.HasPrefix(trimmed, "/code ")
}

// ParseCodeModeInput parses a code mode input and returns the action.
// Returns the subcommand and any arguments.
func ParseCodeModeInput(input string) (subcommand string, args string) {
	trimmed := strings.TrimSpace(input)

	// Handle plain /code toggle
	if strings.EqualFold(trimmed, "/code") {
		return "toggle", ""
	}

	// Strip /code prefix
	rest := strings.TrimSpace(trimmed[len("/code"):])
	if rest == "" {
		return "toggle", ""
	}

	// Parse subcommands
	lower := strings.ToLower(rest)

	switch {
	case lower == "on":
		return "on", ""
	case lower == "off":
		return "off", ""
	case lower == "status":
		return "status", ""
	case lower == "approve" || lower == "yes" || lower == "y":
		return "approve", ""
	case lower == "reject" || lower == "no" || lower == "n":
		return "reject", ""
	case lower == "pause":
		return "pause", ""
	case lower == "resume":
		return "resume", ""
	case lower == "cancel":
		return "cancel", ""
	case lower == "plan":
		return "plan", ""
	case lower == "history":
		return "history", ""
	default:
		// Anything else is treated as a task description
		return "task", rest
	}
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// executePlan runs the plan steps with per-step event notifications.
func (c *CodeModeController) executePlan(ctx context.Context, plan *Plan, stepTimeout time.Duration) {
	execCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()

	defer cancel()

	// Mark plan as running
	c.mu.Lock()
	plan.Start()
	c.mu.Unlock()

	for {
		c.mu.RLock()
		currentIdx := plan.CurrentStep
		totalSteps := len(plan.Steps)
		state := c.state
		c.mu.RUnlock()

		// Check if we've finished all steps
		if currentIdx >= totalSteps {
			break
		}

		// Check if we're still in executing state
		if state != ModeExecuting {
			return
		}

		// Check context
		select {
		case <-execCtx.Done():
			c.mu.Lock()
			if c.state == ModeExecuting {
				c.state = ModePaused
				plan.Pause()
			}
			c.mu.Unlock()
			return
		default:
		}

		step := &plan.Steps[currentIdx]

		// Emit step started
		c.emit(CodeModeEvent{
			Type:      EventStepStarted,
			State:     ModeExecuting,
			Plan:      plan,
			StepIndex: currentIdx,
			Message:   fmt.Sprintf("Starting step %d: %s", currentIdx+1, step.Description),
		})

		// Execute step with timeout
		stepCtx, stepCancel := context.WithTimeout(execCtx, stepTimeout)
		err := c.executeStepInContext(stepCtx, step)
		stepCancel()

		if err != nil {
			c.emit(CodeModeEvent{
				Type:      EventStepFailed,
				State:     ModeExecuting,
				Plan:      plan,
				StepIndex: currentIdx,
				Message:   fmt.Sprintf("Step %d failed: %s", currentIdx+1, err),
				Error:     err,
			})

			// Fail the plan on step failure
			c.mu.Lock()
			plan.Fail(err)
			c.archivePlan()
			c.state = ModeIdle
			c.mu.Unlock()

			c.emit(CodeModeEvent{
				Type:    EventPlanFailed,
				State:   ModeIdle,
				Plan:    plan,
				Message: fmt.Sprintf("Plan failed at step %d: %s", currentIdx+1, err),
				Error:   err,
			})
			return
		}

		// Emit step completed
		c.emit(CodeModeEvent{
			Type:      EventStepCompleted,
			State:     ModeExecuting,
			Plan:      plan,
			StepIndex: currentIdx,
			Message:   fmt.Sprintf("Step %d completed", currentIdx+1),
		})

		// Advance to next step
		c.mu.Lock()
		plan.CurrentStep++
		c.mu.Unlock()
	}

	// All steps complete
	c.mu.Lock()
	plan.Complete()
	c.archivePlan()
	c.state = ModeIdle
	c.mu.Unlock()

	c.emit(CodeModeEvent{
		Type:    EventPlanCompleted,
		State:   ModeIdle,
		Plan:    plan,
		Message: "Plan completed successfully",
	})
}

// executeStepInContext executes a single step. The step's tool calls
// are processed through the executor if one is available, otherwise
// the step is marked complete with a simulated result.
func (c *CodeModeController) executeStepInContext(ctx context.Context, step *PlanStep) error {
	c.mu.Lock()
	step.Status = StepRunning
	step.StartTime = time.Now()
	executor := c.executor
	c.mu.Unlock()

	// Check context before execution
	select {
	case <-ctx.Done():
		c.mu.Lock()
		step.Status = StepFailed
		step.Error = ctx.Err()
		step.EndTime = time.Now()
		c.mu.Unlock()
		return ctx.Err()
	default:
	}

	if executor != nil {
		// Delegate to PlanExecutor for actual tool execution
		err := c.executeStepWithExecutor(ctx, executor, step)
		if err != nil {
			return err
		}
	} else {
		// No executor configured - mark step complete with note
		c.mu.Lock()
		step.Result = "Completed (no tool executor configured)"
		c.mu.Unlock()
	}

	c.mu.Lock()
	step.Status = StepComplete
	step.EndTime = time.Now()
	c.mu.Unlock()

	return nil
}

// executeStepWithExecutor delegates step execution to the PlanExecutor.
func (c *CodeModeController) executeStepWithExecutor(ctx context.Context, executor *PlanExecutor, step *PlanStep) error {
	for i := range step.ToolCalls {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		tc := &step.ToolCalls[i]
		result, err := executor.executeToolCall(tc)
		if err != nil {
			c.mu.Lock()
			step.Status = StepFailed
			step.Error = err
			step.EndTime = time.Now()
			c.mu.Unlock()
			return err
		}

		c.mu.Lock()
		if step.Result != "" {
			step.Result += "\n\n"
		}
		step.Result += fmt.Sprintf("[%s] %s", tc.Name, result)
		c.mu.Unlock()
	}
	return nil
}

// SetExecutor sets the plan executor for running tool calls.
func (c *CodeModeController) SetExecutor(executor *PlanExecutor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.executor = executor
}

// archivePlan moves the current plan to history. Must be called with lock held.
func (c *CodeModeController) archivePlan() {
	if c.currentPlan != nil {
		c.history = append(c.history, c.currentPlan)
		// Trim history to max
		if len(c.history) > c.maxHistory {
			c.history = c.history[len(c.history)-c.maxHistory:]
		}
		c.currentPlan = nil
	}
}

// emit sends an event to the handler if one is registered.
func (c *CodeModeController) emit(event CodeModeEvent) {
	event.Timestamp = time.Now()

	c.mu.RLock()
	handler := c.eventHandler
	c.mu.RUnlock()

	if handler != nil {
		handler(event)
	}
}
