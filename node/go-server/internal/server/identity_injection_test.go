// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package server provides an HTTP API server with OpenAI-compatible endpoints.
package server

import (
	"strings"
	"testing"
)

// =============================================================================
// injectIdentityForModel TESTS
// =============================================================================

func TestInjectIdentityForModel_EmptyMessages(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Model:    "qwen3:14b",
		Messages: []ChatMessage{},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if len(req.Messages) != 1 {
		t.Fatalf("len(Messages) = %d, want 1", len(req.Messages))
	}

	if req.Messages[0].Role != "system" {
		t.Errorf("Messages[0].Role = %q, want 'system'", req.Messages[0].Role)
	}

	if !strings.Contains(req.Messages[0].Content, "RigRun") {
		t.Error("injected system message should contain 'RigRun' identity")
	}
}

func TestInjectIdentityForModel_PrependsBeforeUserMessage(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Model: "qwen3:14b",
		Messages: []ChatMessage{
			{Role: "user", Content: "Hello, who are you?"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if len(req.Messages) != 2 {
		t.Fatalf("len(Messages) = %d, want 2", len(req.Messages))
	}

	if req.Messages[0].Role != "system" {
		t.Errorf("Messages[0].Role = %q, want 'system'", req.Messages[0].Role)
	}

	if req.Messages[1].Role != "user" {
		t.Errorf("Messages[1].Role = %q, want 'user'", req.Messages[1].Role)
	}
	if req.Messages[1].Content != "Hello, who are you?" {
		t.Errorf("Messages[1].Content = %q, want original user message", req.Messages[1].Content)
	}
}

func TestInjectIdentityForModel_PrependsBeforeExistingSystemMessage(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Model: "qwen3:14b",
		Messages: []ChatMessage{
			{Role: "system", Content: "You are a helpful coding assistant."},
			{Role: "user", Content: "Write a function."},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if len(req.Messages) != 3 {
		t.Fatalf("len(Messages) = %d, want 3", len(req.Messages))
	}

	if !strings.Contains(req.Messages[0].Content, "RigRun") {
		t.Error("Messages[0] should contain RigRun identity")
	}

	if req.Messages[1].Content != "You are a helpful coding assistant." {
		t.Errorf("Messages[1].Content = %q, want original system message", req.Messages[1].Content)
	}
}

func TestInjectIdentityForModel_LargeModelContainsBranding(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	systemContent := req.Messages[0].Content

	if !strings.Contains(systemContent, "RigRun") {
		t.Error("system prompt should mention 'RigRun'")
	}

	if !strings.Contains(systemContent, "Thornveil LLC") {
		t.Error("system prompt should mention 'Thornveil LLC' as creator")
	}
}

func TestInjectIdentityForModel_LargeModelContainsCapabilities(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	systemContent := req.Messages[0].Content

	// Large model prompt should have a capabilities section
	if !strings.Contains(systemContent, "<capabilities>") {
		t.Error("large model system prompt should contain <capabilities> section")
	}

	if !strings.Contains(systemContent, "File generation") {
		t.Error("large model system prompt should mention file generation capabilities")
	}
}

func TestInjectIdentityForModel_LargeModelDeniesOtherIdentities(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	systemContent := req.Messages[0].Content

	// New XML prompts use "You are not any other AI" instead of listing each name.
	if !strings.Contains(systemContent, "not any other AI") {
		t.Error("system prompt should deny being any other AI")
	}
}

func TestInjectIdentityForModel_PreservesMultiTurnConversation(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "What is 2+2?"},
			{Role: "assistant", Content: "4"},
			{Role: "user", Content: "And 3+3?"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if len(req.Messages) != 4 {
		t.Fatalf("len(Messages) = %d, want 4", len(req.Messages))
	}

	if req.Messages[0].Role != "system" {
		t.Errorf("Messages[0].Role = %q, want 'system' (injected)", req.Messages[0].Role)
	}
	if req.Messages[1].Content != "What is 2+2?" {
		t.Errorf("Messages[1].Content = %q, want first user message", req.Messages[1].Content)
	}
	if req.Messages[3].Content != "And 3+3?" {
		t.Errorf("Messages[3].Content = %q, want second user message", req.Messages[3].Content)
	}
}

func TestInjectIdentityForModel_NilMessages(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Model:    "qwen3:14b",
		Messages: nil,
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if len(req.Messages) != 1 {
		t.Fatalf("len(Messages) = %d, want 1", len(req.Messages))
	}

	if req.Messages[0].Role != "system" {
		t.Errorf("Messages[0].Role = %q, want 'system'", req.Messages[0].Role)
	}
}

func TestInjectIdentityForModel_DoesNotMutateOtherFields(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Model:       "qwen3:14b",
		Stream:      true,
		Temperature: 0.8,
		MaxTokens:   4096,
		Messages: []ChatMessage{
			{Role: "user", Content: "hello"},
		},
	}

	injectIdentityForModel(&req, "qwen3:14b")

	if req.Model != "qwen3:14b" {
		t.Errorf("Model = %q, should not be mutated", req.Model)
	}
	if !req.Stream {
		t.Error("Stream should remain true")
	}
	if req.Temperature != 0.8 {
		t.Errorf("Temperature = %f, should not be mutated", req.Temperature)
	}
	if req.MaxTokens != 4096 {
		t.Errorf("MaxTokens = %d, should not be mutated", req.MaxTokens)
	}
}

// =============================================================================
// TIERED PROMPT TESTS
// =============================================================================

func TestInjectIdentityForModel_SmallModelMinimalPrompt(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "Who are you?"},
		},
	}

	injectIdentityForModel(&req, "llama3.2:1b")

	systemContent := req.Messages[0].Content

	// Small model prompt should contain RigRun identity
	if !strings.Contains(systemContent, "RigRun") {
		t.Error("small model prompt should mention 'RigRun'")
	}

	if !strings.Contains(systemContent, "Thornveil LLC") {
		t.Error("small model prompt should mention 'Thornveil LLC'")
	}

	// Small model prompt should NOT contain the full verbose CodeInterpreter prompt
	if strings.Contains(systemContent, "CodeInterpreter") {
		t.Error("small model prompt should NOT contain full CodeInterpreter prompt")
	}

	// Small model prompt should contain compact codegen hint (one-liner)
	if !strings.Contains(systemContent, "<codegen>") {
		t.Error("small model prompt should contain compact <codegen> hint for file creation")
	}

	// Small model prompt should be compact (under 500 chars — identity + codegen one-liner)
	if len(systemContent) > 500 {
		t.Errorf("small model prompt too long: %d chars (want < 500)", len(systemContent))
	}
}

func TestInjectIdentityForModel_MediumModelMidPrompt(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
		},
	}

	injectIdentityForModel(&req, "llama3.1:7b")

	systemContent := req.Messages[0].Content

	// Medium model should have identity
	if !strings.Contains(systemContent, "RigRun") {
		t.Error("medium model prompt should mention 'RigRun'")
	}

	// Medium model should deny being other AIs
	if !strings.Contains(systemContent, "not any other AI") {
		t.Error("medium model prompt should deny being any other AI")
	}

	// Medium model prompt should use XML structure
	if !strings.Contains(systemContent, "<rules>") {
		t.Error("medium model prompt should use XML <rules> tags")
	}

	// Medium model prompt should have invariants block
	if !strings.Contains(systemContent, "<invariants>") {
		t.Error("medium model prompt should have <invariants> block")
	}
}

func TestInjectIdentityForModel_UnknownModelGetsFullPrompt(t *testing.T) {
	t.Parallel()
	req := ChatCompletionRequest{
		Messages: []ChatMessage{
			{Role: "user", Content: "test"},
		},
	}

	// Cloud model name or unknown format → sizeB = 0 → treated as large
	injectIdentityForModel(&req, "gpt-4")

	systemContent := req.Messages[0].Content

	// Should get full prompt with codegen capabilities
	if !strings.Contains(systemContent, "RigRun") {
		t.Error("unknown model should get full prompt with RigRun identity")
	}
}

// =============================================================================
// parseModelSizeB TESTS
// =============================================================================

func TestParseModelSizeB(t *testing.T) {
	t.Parallel()
	tests := []struct {
		model    string
		expected int
	}{
		{"llama3.2:1b", 1},
		{"llama3.2:3b", 3},
		{"llama3.1:7b", 7},
		{"qwen3:14b", 14},
		{"llama3.1:70b", 70},
		{"gemma2:2b", 2},
		{"llama3.2:1b-q4_0", 1},
		{"qwen2.5:14b-fp16", 14},
		{"gpt-4", 0},           // no colon → unknown
		{"custom-model", 0},    // no colon → unknown
		{"haiku", 0},           // cloud model → unknown
		{"", 0},                // empty → unknown
		{"model:latest", 0},    // no 'b' suffix → unknown
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			t.Parallel()
			result := parseModelSizeB(tt.model)
			if result != tt.expected {
				t.Errorf("parseModelSizeB(%q) = %d, want %d", tt.model, result, tt.expected)
			}
		})
	}
}
