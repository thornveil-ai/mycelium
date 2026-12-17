// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAgenticLoop_SimpleResponse(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	exec.SetPermissionCallback(AllowAllCallback())
	loop := NewAgenticLoop(exec, 10)
	loop.AddMessage(NewUserMessage("hello"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		return "Hello!", nil, nil
	}
	response, err := loop.Run(context.Background(), chatFunc)
	if err != nil { t.Fatalf("error: %v", err) }
	if !strings.Contains(response, "Hello") { t.Errorf("got: %s", response) }
}

func TestAgenticLoop_ToolExecution(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	exec.SetPermissionCallback(AllowAllCallback())
	loop := NewAgenticLoop(exec, 10)
	loop.AddMessage(NewUserMessage("use tool"))
	iter := 0
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		iter++
		if iter == 1 {
			return "", []ToolCallMessage{{ID: "c1", Name: "MockTool", Arguments: map[string]interface{}{"input": "test"}}}, nil
		}
		return "Done.", nil, nil
	}
	response, err := loop.Run(context.Background(), chatFunc)
	if err != nil { t.Fatalf("error: %v", err) }
	if !strings.Contains(response, "Done") { t.Errorf("got: %s", response) }
}

func TestAgenticLoop_MaxIterations(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	exec.SetPermissionCallback(AllowAllCallback())
	loop := NewAgenticLoop(exec, 3)
	loop.AddMessage(NewUserMessage("loop"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		return "", []ToolCallMessage{{ID: "c1", Name: "MockTool", Arguments: map[string]interface{}{"input": "x"}}}, nil
	}
	_, err := loop.Run(context.Background(), chatFunc)
	if err == nil { t.Error("expected error") }
	if !errors.Is(err, ErrMaxIterationsReached) { t.Errorf("expected ErrMaxIterationsReached, got: %v", err) }
}

func TestAgenticLoop_ContextCancellation(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 10)
	loop.AddMessage(NewUserMessage("cancel"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) { return "x", nil, nil }
	_, err := loop.Run(ctx, chatFunc)
	if err == nil { t.Error("expected error") }
}

func TestAgenticLoop_LoopTimeout(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	exec.SetPermissionCallback(AllowAllCallback())
	loop := NewAgenticLoop(exec, 100)
	loop.SetLoopTimeout(1 * time.Millisecond)
	loop.AddMessage(NewUserMessage("timeout"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		time.Sleep(10 * time.Millisecond)
		return "", []ToolCallMessage{{ID: "c1", Name: "MockTool", Arguments: map[string]interface{}{"input": "x"}}}, nil
	}
	_, err := loop.Run(context.Background(), chatFunc)
	if err == nil { t.Error("expected timeout") }
}

func TestAgenticLoop_ConsecutiveFailures(t *testing.T) {	t.Parallel()

	r := &Registry{tools: make(map[string]*Tool), overrides: make(map[string]PermissionLevel), alwaysAllow: make(map[string]bool)}
	r.Register(&Tool{
		Name: "FailTool", RiskLevel: RiskLow, Permission: PermissionAuto, Schema: Schema{},
		Executor: &mockToolExecutor{result: Result{Success: false, Error: "always fails"}},
	})
	exec := NewExecutor(r)
	exec.SetPermissionCallback(AllowAllCallback())
	loop := NewAgenticLoop(exec, 100)
	loop.SetMaxConsecutiveErrors(2)
	loop.AddMessage(NewUserMessage("fail"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		return "", []ToolCallMessage{{ID: "c1", Name: "FailTool", Arguments: map[string]interface{}{}}}, nil
	}
	_, err := loop.Run(context.Background(), chatFunc)
	if err == nil { t.Error("expected error") }
	if !errors.Is(err, ErrConsecutiveToolFailures) { t.Errorf("got: %v", err) }
}

func TestAgenticLoop_ChatFuncError(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 10)
	loop.AddMessage(NewUserMessage("error"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		return "", nil, errors.New("LLM error")
	}
	_, err := loop.Run(context.Background(), chatFunc)
	if err == nil { t.Error("expected error") }
}

func TestAgenticLoop_GetState(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 10)
	iter, errs, elapsed := loop.GetState()
	if iter != 0 || errs != 0 { t.Error("initial should be zero") }
	if elapsed != 0 { t.Error("elapsed should be 0") }
}

func TestAgenticLoop_Conversation(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 10)
	loop.AddMessage(NewUserMessage("hello"))
	if len(loop.GetConversation()) != 1 { t.Error("expected 1") }
	loop.ClearConversation()
	if len(loop.GetConversation()) != 0 { t.Error("expected 0") }
}

func TestAgenticLoop_SetMaxIterations(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 10)
	loop.SetMaxIterations(5)
	loop.AddMessage(NewUserMessage("loop"))
	chatFunc := func(msgs []Message) (string, []ToolCallMessage, error) {
		return "", []ToolCallMessage{{ID: "c1", Name: "MockTool", Arguments: map[string]interface{}{"input": "x"}}}, nil
	}
	_, err := loop.Run(context.Background(), chatFunc)
	if err == nil { t.Error("expected error") }
}

func TestNewUserMessage(t *testing.T) {	t.Parallel()

	m := NewUserMessage("hello")
	if m.Role != "user" || m.Content != "hello" { t.Errorf("got: %+v", m) }
}

func TestNewAssistantMessage(t *testing.T) {	t.Parallel()

	m := NewAssistantMessage("response")
	if m.Role != "assistant" || m.Content != "response" { t.Errorf("got: %+v", m) }
}

func TestFormatToolResult(t *testing.T) {	t.Parallel()

	call := ToolCallMessage{ID: "c1", Name: "TestTool"}
	result := Result{Success: true, Output: "output text"}
	formatted := FormatToolResult(call, result)
	if !strings.Contains(formatted, "successfully") { t.Error("expected successfully") }
	if !strings.Contains(formatted, "output text") { t.Error("expected output") }
}

func TestFormatToolResult_Failed(t *testing.T) {	t.Parallel()

	call := ToolCallMessage{ID: "c1", Name: "TestTool"}
	result := Result{Success: false, Error: "broke"}
	formatted := FormatToolResult(call, result)
	if !strings.Contains(formatted, "failed") { t.Error("expected failed") }
	if !strings.Contains(formatted, "broke") { t.Error("expected error msg") }
}

func TestParseToolCallsFromResponse(t *testing.T) {	t.Parallel()

	json := "{\"name\": \"Read\", \"arguments\": {\"file_path\": \"test.go\"}}"
	calls, err := ParseToolCallsFromResponse(json)
	if err != nil { t.Fatalf("error: %v", err) }
	if len(calls) == 0 { t.Error("expected calls") }
	if len(calls) > 0 && calls[0].Name != "Read" { t.Errorf("got %s", calls[0].Name) }
}

func TestFormatToolResultJSON(t *testing.T) {	t.Parallel()

	call := ToolCallMessage{ID: "c1", Name: "Test"}
	result := Result{Success: true, Output: "ok"}
	jsonStr, err := FormatToolResultJSON(call, result)
	if err != nil { t.Fatalf("error: %v", err) }
	if !strings.Contains(jsonStr, "c1") { t.Error("expected call ID") }
}

func TestDefaultMaxIterations(t *testing.T) {	t.Parallel()

	reg := newMockRegistry()
	exec := NewExecutor(reg)
	loop := NewAgenticLoop(exec, 0) // should use default
	if loop.maxIter != DefaultMaxIterations { t.Errorf("expected %d, got %d", DefaultMaxIterations, loop.maxIter) }
}
