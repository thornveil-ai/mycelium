// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package rag

import (
	"testing"
)

func TestNewPipeline_NilEmbedder(t *testing.T) {
	p := NewPipeline(nil, nil)
	if p != nil {
		t.Fatal("expected nil pipeline when embedder is nil")
	}
}

func TestRetrieveContext_NilPipeline(t *testing.T) {
	var p *Pipeline
	chunks, err := p.RetrieveContext(nil, "test query", "conv-1", "unclassified", 0)
	if err != nil {
		t.Fatalf("expected nil error for nil pipeline, got %v", err)
	}
	if chunks != nil {
		t.Fatal("expected nil chunks for nil pipeline")
	}
}

func TestFormatForInjection_Empty(t *testing.T) {
	result := FormatForInjection(nil)
	if result != "" {
		t.Fatalf("expected empty string for nil chunks, got %q", result)
	}

	result = FormatForInjection([]RetrievedChunk{})
	if result != "" {
		t.Fatalf("expected empty string for empty chunks, got %q", result)
	}
}

func TestFormatForInjection_WithChunks(t *testing.T) {
	chunks := []RetrievedChunk{
		{Text: "The capital of France is Paris.", SourceType: "conversation", Score: 0.92},
		{Text: "Python is a programming language.", SourceType: "message", Score: 0.85},
	}

	result := FormatForInjection(chunks)

	if result == "" {
		t.Fatal("expected non-empty result")
	}

	// Should contain both chunks
	if !contains(result, "capital of France") {
		t.Error("missing first chunk text")
	}
	if !contains(result, "Python is a programming") {
		t.Error("missing second chunk text")
	}

	// Should contain context numbering
	if !contains(result, "Context 1") {
		t.Error("missing Context 1 header")
	}
	if !contains(result, "Context 2") {
		t.Error("missing Context 2 header")
	}

	// Should use XML memory tags for structure
	if !contains(result, "<memory>") {
		t.Error("injection prompt should use <memory> XML tag")
	}
	if !contains(result, "</memory>") {
		t.Error("injection prompt should close </memory> XML tag")
	}
}

func TestContextBudget_CalculateBudget(t *testing.T) {
	budget := CalculateBudget(32768)

	if budget.ReservedForGen != 32768*40/100 {
		t.Errorf("expected 40%% reserved for gen, got %d", budget.ReservedForGen)
	}
	if budget.RAGContext != 32768*30/100 {
		t.Errorf("expected 30%% for RAG, got %d", budget.RAGContext)
	}
	if budget.ConversationHist != 32768*18/100 {
		t.Errorf("expected 18%% for history, got %d", budget.ConversationHist)
	}
	if budget.SystemPrompt > 600 {
		t.Errorf("system prompt should be capped at 600, got %d", budget.SystemPrompt)
	}
}

func TestContextBudget_SmallModel(t *testing.T) {
	budget := CalculateBudget(4096)

	// System prompt should be model_size/10 = 409, not 600
	if budget.SystemPrompt != 409 {
		t.Errorf("expected 409 for small model system prompt, got %d", budget.SystemPrompt)
	}
}

func TestContextBudget_MaxRAGTokens(t *testing.T) {
	budget := CalculateBudget(32768)

	// With small system/history/user, RAG should get its full budget
	maxRAG := budget.MaxRAGTokens(200, 1000, 100)
	if maxRAG > budget.RAGContext {
		t.Errorf("RAG tokens %d should not exceed budget %d", maxRAG, budget.RAGContext)
	}
	if maxRAG <= 0 {
		t.Error("expected positive RAG token budget")
	}
}

func TestContextBudget_MaxRAGTokens_Overflow(t *testing.T) {
	budget := CalculateBudget(4096)

	// When system + user + gen consume most of the context, RAG gets squeezed
	maxRAG := budget.MaxRAGTokens(400, 2000, 400)
	if maxRAG < 0 {
		t.Error("RAG tokens should never be negative")
	}
}

func TestEstimateTokens(t *testing.T) {
	tests := []struct {
		text     string
		expected int
	}{
		{"", 0},
		{"hi", 1},
		{"hello world", 3},
		{"The quick brown fox jumps over the lazy dog.", 12},
	}

	for _, tt := range tests {
		got := EstimateTokens(tt.text)
		// Allow ±1 token variance since this is a heuristic
		if got < tt.expected-1 || got > tt.expected+1 {
			t.Errorf("EstimateTokens(%q) = %d, expected ~%d", tt.text, got, tt.expected)
		}
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsSubstring(s, substr))
}

func containsSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
