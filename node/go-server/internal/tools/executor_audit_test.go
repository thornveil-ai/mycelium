// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

type mockAuditEntry struct {
	Timestamp time.Time
	ToolName  string
	SessionID string
	UserID    string
	Approved  bool
	Success   bool
	ErrMsg    string
	Duration  time.Duration
	RiskLevel string
	ParamKeys []string
}

type mockAuditLogger struct {
	mu      sync.Mutex
	entries []mockAuditEntry
}

func newMockAuditLogger() *mockAuditLogger {
	return &mockAuditLogger{entries: make([]mockAuditEntry, 0)}
}

func (m *mockAuditLogger) LogToolExecution(
	timestamp time.Time, toolName string, sessionID string, userID string,
	approved bool, success bool, errMsg string, duration time.Duration,
	riskLevel string, paramKeys []string,
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, mockAuditEntry{
		Timestamp: timestamp, ToolName: toolName, SessionID: sessionID, UserID: userID,
		Approved: approved, Success: success, ErrMsg: errMsg, Duration: duration,
		RiskLevel: riskLevel, ParamKeys: paramKeys,
	})
}

func (m *mockAuditLogger) getEntries() []mockAuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mockAuditEntry, len(m.entries))
	copy(out, m.entries)
	return out
}

type panicAuditLogger struct{}

func (p *panicAuditLogger) LogToolExecution(
	_ time.Time, _ string, _ string, _ string, _ bool, _ bool, _ string, _ time.Duration, _ string, _ []string,
) {
	panic("audit logging panicked intentionally")
}

type echoExecutor struct{}

func (e *echoExecutor) Execute(_ context.Context, params map[string]interface{}) (Result, error) {
	msg, _ := params["message"].(string)
	return Result{Success: true, Output: msg}, nil
}

type failingExecutor struct{}

func (f *failingExecutor) Execute(_ context.Context, _ map[string]interface{}) (Result, error) {
	return Result{}, fmt.Errorf("simulated execution failure")
}

func newTestRegistry() *Registry {
	r := &Registry{
		tools:       make(map[string]*Tool),
		overrides:   make(map[string]PermissionLevel),
		alwaysAllow: make(map[string]bool),
	}
	r.Register(&Tool{
		Name: "Echo", Description: "Echo tool for testing",
		Schema: Schema{Parameters: []Parameter{
			{Name: "message", Type: "string", Required: false, Description: "message to echo"},
		}},
		RiskLevel: RiskLow, Permission: PermissionAuto, Executor: &echoExecutor{},
	})
	r.Register(&Tool{
		Name: "FailTool", Description: "Tool that always fails",
		Schema:    Schema{Parameters: []Parameter{}},
		RiskLevel: RiskHigh, Permission: PermissionAuto, Executor: &failingExecutor{},
	})
	return r
}

func TestAuditLog_SuccessfulExecution(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	exec.SetSessionID("sess-001")
	exec.SetUserID("user-42")
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": "hello"}})
	if !result.Success { t.Fatalf("expected success, got error: %s", result.Error) }
	entries := logger.getEntries()
	if len(entries) != 1 { t.Fatalf("expected 1 audit entry, got %d", len(entries)) }
	e := entries[0]
	if e.ToolName != "Echo" { t.Errorf("ToolName: got %s", e.ToolName) }
	if e.SessionID != "sess-001" { t.Errorf("SessionID: got %s", e.SessionID) }
	if e.UserID != "user-42" { t.Errorf("UserID: got %s", e.UserID) }
	if !e.Approved { t.Error("expected Approved=true") }
	if !e.Success { t.Error("expected Success=true") }
	if e.ErrMsg != "" { t.Errorf("expected empty ErrMsg, got %s", e.ErrMsg) }
	if e.Duration < 0 { t.Error("expected non-negative Duration") }
	if e.RiskLevel != "Low" { t.Errorf("RiskLevel: got %s", e.RiskLevel) }
	if len(e.ParamKeys) != 1 || e.ParamKeys[0] != "message" {
		t.Errorf("ParamKeys: got %v", e.ParamKeys)
	}
	if e.Timestamp.IsZero() { t.Error("expected non-zero Timestamp") }
}

func TestAuditLog_DeniedExecution(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetPermissionCallback(DenyAllCallback())
	exec.SetAutoApproveLevel(PermissionAuto)
	reg.SetPermissionOverride("Echo", PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": "denied"}})
	if result.Success { t.Fatal("expected denied execution to fail") }
	entries := logger.getEntries()
	if len(entries) != 1 { t.Fatalf("expected 1 entry, got %d", len(entries)) }
	e := entries[0]
	if e.Approved { t.Error("expected Approved=false") }
	if e.Success { t.Error("expected Success=false") }
	if e.ToolName != "Echo" { t.Errorf("ToolName: got %s", e.ToolName) }
}

func TestAuditLog_FailedExecution(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "FailTool", Params: map[string]interface{}{}})
	if result.Success { t.Fatal("expected FailTool to fail") }
	entries := logger.getEntries()
	if len(entries) != 1 { t.Fatalf("expected 1 entry, got %d", len(entries)) }
	e := entries[0]
	if e.Success { t.Error("expected Success=false") }
	if e.ErrMsg == "" { t.Error("expected non-empty ErrMsg") }
	if e.RiskLevel != "High" { t.Errorf("RiskLevel: got %s", e.RiskLevel) }
}

func TestAuditLog_AU5_PanicDoesNotBlockExecution(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	exec.SetAuditLogger(&panicAuditLogger{})
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": "AU-5 test"}})
	if !result.Success { t.Fatalf("expected success despite panic, got: %s", result.Error) }
	if result.Output != "AU-5 test" { t.Errorf("output: got %s", result.Output) }
}

func TestAuditLog_NilLoggerDoesNotCrash(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": "no logger"}})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
}

func TestAuditLog_MetadataCapture(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	exec.SetSessionID("meta-session")
	exec.SetUserID("meta-user")
	ctx := context.Background()
	before := time.Now()
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": "hello", "extra": "param"}})
	after := time.Now()
	entries := logger.getEntries()
	if len(entries) != 1 { t.Fatalf("expected 1 entry, got %d", len(entries)) }
	e := entries[0]
	if e.Timestamp.Before(before) || e.Timestamp.After(after) { t.Errorf("timestamp out of range") }
	if e.ToolName != "Echo" { t.Errorf("ToolName: got %s", e.ToolName) }
	if e.SessionID != "meta-session" { t.Errorf("SessionID: got %s", e.SessionID) }
	if e.UserID != "meta-user" { t.Errorf("UserID: got %s", e.UserID) }
	if !e.Approved { t.Error("expected Approved=true") }
	if !e.Success { t.Error("expected Success=true") }
	if e.Duration < 0 { t.Errorf("expected non-negative duration") }
	if e.RiskLevel != "Low" { t.Errorf("RiskLevel: got %s", e.RiskLevel) }
	paramMap := make(map[string]bool)
	for _, k := range e.ParamKeys { paramMap[k] = true }
	if !paramMap["message"] { t.Error("missing param key: message") }
	if !paramMap["extra"] { t.Error("missing param key: extra") }
}

func TestAuditLog_SetAuditLogger(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	ctx := context.Background()
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	if len(logger.getEntries()) != 1 { t.Errorf("expected 1 entry, got %d", len(logger.getEntries())) }
}

func TestAuditLog_SetSessionID(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	exec.SetSessionID("first-session")
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	exec.SetSessionID("second-session")
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	entries := logger.getEntries()
	if len(entries) != 2 { t.Fatalf("expected 2, got %d", len(entries)) }
	if entries[0].SessionID != "first-session" { t.Errorf("got %s", entries[0].SessionID) }
	if entries[1].SessionID != "second-session" { t.Errorf("got %s", entries[1].SessionID) }
}

func TestAuditLog_SetUserID(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	exec.SetUserID("alice")
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	exec.SetUserID("bob")
	exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{}})
	entries := logger.getEntries()
	if len(entries) != 2 { t.Fatalf("expected 2, got %d", len(entries)) }
	if entries[0].UserID != "alice" { t.Errorf("got %s", entries[0].UserID) }
	if entries[1].UserID != "bob" { t.Errorf("got %s", entries[1].UserID) }
}

func TestAuditLog_UnknownToolNoLog(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	result := exec.Execute(ctx, ToolCall{Name: "NonExistent", Params: map[string]interface{}{}})
	if result.Success { t.Fatal("expected failure") }
	if len(logger.getEntries()) != 0 { t.Errorf("expected 0 entries, got %d", len(logger.getEntries())) }
}

func TestAuditLog_MultipleExecutions(t *testing.T) {	t.Parallel()

	reg := newTestRegistry()
	exec := NewExecutor(reg)
	exec.SetAutoApproveLevel(PermissionAsk)
	logger := newMockAuditLogger()
	exec.SetAuditLogger(logger)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		exec.Execute(ctx, ToolCall{Name: "Echo", Params: map[string]interface{}{"message": fmt.Sprintf("msg-%d", i)}})
	}
	if len(logger.getEntries()) != 5 { t.Errorf("expected 5, got %d", len(logger.getEntries())) }
}
