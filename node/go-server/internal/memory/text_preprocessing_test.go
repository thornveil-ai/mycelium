// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"strings"
	"testing"
)

func TestNormalizeWhitespace(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"hello  world", "hello world"},
		{"  leading spaces  ", "leading spaces"},
		{"tabs\t\there", "tabs here"},
		{"newlines\n\nhere", "newlines here"},
		{"mixed \t\n spaces", "mixed spaces"},
		{"", ""},
		{"no-change", "no-change"},
	}

	for _, tt := range tests {
		result := normalizeWhitespace(tt.input)
		if result != tt.expected {
			t.Errorf("normalizeWhitespace(%q) = %q, want %q", tt.input, result, tt.expected)
		}
	}
}

func TestPrepareForEmbedding(t *testing.T) {
	// Normal case
	result := PrepareForEmbedding("  hello   world  ", 100)
	if result != "hello world" {
		t.Errorf("expected 'hello world', got %q", result)
	}

	// Truncation
	result = PrepareForEmbedding("hello world this is a long string", 11)
	if result != "hello world" {
		t.Errorf("expected 'hello world', got %q", result)
	}

	// No truncation when maxChars is 0
	result = PrepareForEmbedding("hello world", 0)
	if result != "hello world" {
		t.Errorf("expected 'hello world', got %q", result)
	}
}

func TestPrepareMessageForEmbedding(t *testing.T) {
	tests := []struct {
		role     string
		content  string
		prefix   string
	}{
		{"user", "how do I code?", "User asked: "},
		{"assistant", "here is how", "Assistant answered: "},
		{"system", "be helpful", "System instruction: "},
		{"tool", "result data", "tool: "},
	}

	for _, tt := range tests {
		result := PrepareMessageForEmbedding(tt.role, tt.content)
		if !strings.HasPrefix(result, tt.prefix) {
			t.Errorf("role=%q: expected prefix %q, got %q", tt.role, tt.prefix, result)
		}
	}

	// Test truncation at 2048 chars
	longContent := strings.Repeat("x", 3000)
	result := PrepareMessageForEmbedding("user", longContent)
	if len(result) > 2048 {
		t.Errorf("expected max 2048 chars, got %d", len(result))
	}
}

func TestPrepareConversationChunk(t *testing.T) {
	pairs := []MessagePair{
		{UserContent: "What is Go?", AssistantContent: "Go is a programming language."},
		{UserContent: "Is it fast?", AssistantContent: "Yes, very fast."},
	}

	result := PrepareConversationChunk(pairs)

	if !strings.Contains(result, "Q: What is Go?") {
		t.Error("expected Q: prefix for user content")
	}
	if !strings.Contains(result, "A: Go is a programming language.") {
		t.Error("expected A: prefix for assistant content")
	}
	if !strings.Contains(result, "Q: Is it fast?") {
		t.Error("expected second question")
	}
}

func TestPrepareConversationChunk_Truncation(t *testing.T) {
	// Create pairs that exceed 4096 chars
	longContent := strings.Repeat("word ", 1000)
	pairs := []MessagePair{
		{UserContent: longContent, AssistantContent: longContent},
	}

	result := PrepareConversationChunk(pairs)
	if len(result) > 4096 {
		t.Errorf("expected max 4096 chars, got %d", len(result))
	}
}

func TestPrepareConversationChunk_Empty(t *testing.T) {
	result := PrepareConversationChunk([]MessagePair{})
	if result != "" {
		t.Errorf("expected empty string for no pairs, got %q", result)
	}
}
