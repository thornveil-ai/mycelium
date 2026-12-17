// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

type mockToolExecutor struct {
	result Result
	err    error
	delay  time.Duration
}

func (m *mockToolExecutor) Execute(ctx context.Context, params map[string]interface{}) (Result, error) {
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return Result{Success: false, Error: "cancelled"}, nil
		}
	}
	return m.result, m.err
}

func newMockRegistry() *Registry {
	r := &Registry{tools: make(map[string]*Tool), overrides: make(map[string]PermissionLevel), alwaysAllow: make(map[string]bool)}
	r.Register(&Tool{
		Name: "MockTool", RiskLevel: RiskLow, Permission: PermissionAuto,
		Schema:   Schema{Parameters: []Parameter{{Name: "input", Type: "string", Required: true}}},
		Executor: &mockToolExecutor{result: Result{Success: true, Output: "mock output"}},
	})
	r.Register(&Tool{
		Name: "HighRiskTool", RiskLevel: RiskCritical, Permission: PermissionNever,
		Schema:   Schema{Parameters: []Parameter{{Name: "cmd", Type: "string", Required: true}}},
		Executor: &mockToolExecutor{result: Result{Success: true, Output: "high risk"}},
	})
	return r
}

func TestExecutor_ExecuteUnknownTool(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	result := exec.Execute(context.Background(), ToolCall{Name: "Unknown", Params: map[string]interface{}{}})
	if result.Success { t.Error("expected failure") }
	if !strings.Contains(result.Error, "unknown tool") { t.Errorf("got: %s", result.Error) }
}

func TestExecutor_ExecuteSuccess(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	result := exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.Output != "mock output" { t.Errorf("got: %s", result.Output) }
}

func TestExecutor_PermissionDenied(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(DenyAllCallback())
	result := exec.Execute(context.Background(), ToolCall{Name: "HighRiskTool", Params: map[string]interface{}{"cmd": "test"}})
	if result.Success { t.Error("expected denied") }
	if !strings.Contains(result.Error, "permission denied") { t.Errorf("got: %s", result.Error) }
}

func TestExecutor_ConfirmHighRiskCallback(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(ConfirmHighRiskCallback())
	result := exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	if !result.Success { t.Errorf("low risk should pass: %s", result.Error) }
	result = exec.Execute(context.Background(), ToolCall{Name: "HighRiskTool", Params: map[string]interface{}{"cmd": "test"}})
	if result.Success { t.Error("high risk should be denied") }
}

func TestExecutor_History(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	h := exec.History()
	if len(h) != 1 { t.Errorf("expected 1, got %d", len(h)) }
	if h[0].ToolName != "MockTool" { t.Error("expected MockTool") }
}

func TestExecutor_ClearHistory(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	exec.ClearHistory()
	if len(exec.History()) != 0 { t.Error("expected empty") }
}

func TestExecutor_Stats(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	stats := exec.Stats()
	if stats.TotalExecutions != 1 { t.Errorf("expected 1, got %d", stats.TotalExecutions) }
	if stats.Successful != 1 { t.Errorf("expected 1 successful, got %d", stats.Successful) }
}

func TestExecutor_ValidationFailure(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	result := exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{}})
	if result.Success { t.Error("expected failure for missing required param") }
}

func TestExecutor_SetWorkDir(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetWorkDir("/tmp/test")
	if exec.GetWorkDir() != "/tmp/test" { t.Errorf("got %s", exec.GetWorkDir()) }
}

func TestExecutor_SetAutoApproveLevel(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetAutoApproveLevel(PermissionAuto)
	result := exec.Execute(context.Background(), ToolCall{Name: "MockTool", Params: map[string]interface{}{"input": "test"}})
	if !result.Success { t.Errorf("should succeed with auto-approve: %s", result.Error) }
}

func TestExecutor_OutputTruncation(t *testing.T) {	t.Parallel()

	r := &Registry{tools: make(map[string]*Tool), overrides: make(map[string]PermissionLevel), alwaysAllow: make(map[string]bool)}
	r.Register(&Tool{
		Name: "BigOutput", RiskLevel: RiskLow, Permission: PermissionAuto, Schema: Schema{},
		Executor: &mockToolExecutor{result: Result{Success: true, Output: strings.Repeat("x", 50000)}},
	})
	exec := NewExecutor(r)
	exec.SetPermissionCallback(AllowAllCallback())
	result := exec.Execute(context.Background(), ToolCall{Name: "BigOutput", Params: map[string]interface{}{}})
	if !result.Truncated { t.Error("expected truncated") }
}

func TestExecutor_ExecuteBatch(t *testing.T) {	t.Parallel()

	exec := NewExecutor(newMockRegistry())
	exec.SetPermissionCallback(AllowAllCallback())
	calls := []ToolCall{
		{Name: "MockTool", Params: map[string]interface{}{"input": "a"}},
		{Name: "MockTool", Params: map[string]interface{}{"input": "b"}},
	}
	results := exec.ExecuteBatch(context.Background(), calls)
	if len(results) != 2 { t.Errorf("expected 2, got %d", len(results)) }
}

func TestParseToolCalls(t *testing.T) {	t.Parallel()

	text := "Read(file_path=\"test.go\")"
	calls := ParseToolCalls(text)
	if len(calls) == 0 { t.Error("expected calls") }
}

func TestValidateToolArgs(t *testing.T) {	t.Parallel()

	schema := &Schema{Parameters: []Parameter{
		{Name: "required_str", Type: "string", Required: true},
		{Name: "optional_num", Type: "number", Required: false},
	}}
	if err := ValidateToolArgs(schema, map[string]interface{}{}); err == nil { t.Error("should fail missing required") }
	if err := ValidateToolArgs(schema, map[string]interface{}{"required_str": "hello"}); err != nil { t.Errorf("unexpected: %v", err) }
	if err := ValidateToolArgs(schema, map[string]interface{}{"required_str": 123}); err == nil { t.Error("should fail wrong type") }
}

func TestValidationError(t *testing.T) {	t.Parallel()

	e := &ValidationError{Param: "x", Message: "missing"}
	if !strings.Contains(e.Error(), "x") { t.Error("should contain param") }
}

func TestExecutor_Registry(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	if exec.Registry() != reg { t.Error("should return same registry") }
}
