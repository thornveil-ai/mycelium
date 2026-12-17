// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"context"
	"strings"
	"testing"
)

// ============================================================================
// HELPERS
// ============================================================================

func makeTestMessages(count int, charsPerMsg int) []*Message {
	msgs := make([]*Message, count)
	for i := 0; i < count; i++ {
		role := RoleUser
		if i%2 == 1 {
			role = RoleAssistant
		}
		if i == 0 {
			role = RoleSystem
		}
		msgs[i] = &Message{
			ID:   "msg_" + string(rune('a'+i)),
			Role: role,
			Content: MessageContent{
				Type: "text",
				Text: strings.Repeat("x", charsPerMsg),
			},
			Status: StatusDelivered,
		}
	}
	return msgs
}

// mockSummarizer implements Summarizer for testing.
type mockSummarizer struct {
	result string
	err    error
}

func (m *mockSummarizer) Summarize(_ context.Context, messages []Message) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.result, nil
}

// ============================================================================
// TESTS: ModelContextWindow
// ============================================================================

func TestModelContextWindow(t *testing.T) {	t.Parallel()

	tests := []struct {
		model    string
		expected int
	}{
		{"gpt-4", 128000},
		{"gpt-4o", 128000},
		{"gpt-3.5-turbo", 16384},
		{"claude-3-opus", 200000},
		{"claude-3-sonnet", 200000},
		{"claude-3-haiku", 200000},
		{"llama-3-8b", 8192},
		{"llama-3-70b", 8192},
		{"mistral-7b", 32768},
		{"mixtral-8x7b", 32768},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {			t.Parallel()

			got, ok := ModelContextWindow[tt.model]
			if !ok {
				t.Fatalf("model %s not found in ModelContextWindow", tt.model)
			}
			if got != tt.expected {
				t.Errorf("expected %d, got %d", tt.expected, got)
			}
		})
	}
}

// ============================================================================
// TESTS: CalculateContextBudget
// ============================================================================

func TestCalculateContextBudget_Basic(t *testing.T) {	t.Parallel()

	messages := makeTestMessages(5, 100) // ~5*(100/4+4) = ~5*29 = 145 tokens
	config := DefaultContextConfig()

	budget := CalculateContextBudget(messages, "gpt-4", config)

	if budget.TotalTokens != 128000 {
		t.Errorf("expected total 128000, got %d", budget.TotalTokens)
	}
	if budget.ThresholdTokens != 102400 { // 128000 * 0.80
		t.Errorf("expected threshold 102400, got %d", budget.ThresholdTokens)
	}
	if budget.NeedsTruncation {
		t.Error("should not need truncation for 5 small messages")
	}
	if budget.UsedTokens <= 0 {
		t.Error("used tokens should be positive")
	}
}

func TestCalculateContextBudget_NeedsTruncation(t *testing.T) {	t.Parallel()

	// Create messages that exceed 80% of a small context window
	config := ContextConfig{
		MaxTokens:        100,
		ThresholdPercent: 0.80,
		KeepSystemPrompt: true,
		KeepRecentPairs:  2,
		Strategy:         "drop_oldest",
	}

	// 10 messages of 100 chars each ~ 10 * 29 = 290 tokens > 80 threshold
	messages := makeTestMessages(10, 100)

	budget := CalculateContextBudget(messages, "unknown-model", config)

	if budget.TotalTokens != 100 {
		t.Errorf("expected total 100 (from config), got %d", budget.TotalTokens)
	}
	if !budget.NeedsTruncation {
		t.Error("should need truncation")
	}
}

func TestCalculateContextBudget_UnknownModel(t *testing.T) {	t.Parallel()

	messages := makeTestMessages(1, 10)
	config := DefaultContextConfig()

	budget := CalculateContextBudget(messages, "unknown-model-xyz", config)

	if budget.TotalTokens != DefaultMaxTokens {
		t.Errorf("expected default max tokens %d, got %d", DefaultMaxTokens, budget.TotalTokens)
	}
}

func TestCalculateContextBudget_ConfigOverride(t *testing.T) {	t.Parallel()

	messages := makeTestMessages(1, 10)
	config := ContextConfig{
		MaxTokens:        50000,
		ThresholdPercent: 0.90,
	}

	budget := CalculateContextBudget(messages, "gpt-4", config)

	if budget.TotalTokens != 50000 {
		t.Errorf("expected 50000 from config override, got %d", budget.TotalTokens)
	}
	if budget.ThresholdTokens != 45000 {
		t.Errorf("expected threshold 45000, got %d", budget.ThresholdTokens)
	}
}

// ============================================================================
// TESTS: TruncateForContext — drop_oldest strategy
// ============================================================================

func TestTruncateDropOldest_NoTruncation(t *testing.T) {	t.Parallel()

	messages := makeTestMessages(3, 10)
	config := DefaultContextConfig()

	result, err := TruncateForContext(context.Background(), messages, "gpt-4", config, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) != 3 {
		t.Errorf("expected 3 messages (no truncation), got %d", len(result))
	}
}

func TestTruncateDropOldest_DropsOldMessages(t *testing.T) {	t.Parallel()

	config := ContextConfig{
		MaxTokens:        100,
		ThresholdPercent: 0.80,
		KeepSystemPrompt: true,
		KeepRecentPairs:  1,
		Strategy:         "drop_oldest",
	}

	// 10 messages of 100 chars each
	messages := makeTestMessages(10, 100)

	result, err := TruncateForContext(context.Background(), messages, "unknown", config, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should keep system prompt + last 2 messages (1 pair)
	// But even that may exceed budget, so it keeps at minimum system + 1
	if len(result) == 0 {
		t.Error("result should not be empty")
	}

	// The first message should be system
	if result[0].Role != RoleSystem {
		t.Errorf("expected first message to be system, got %s", result[0].Role)
	}
}

// ============================================================================
// TESTS: TruncateForContext — smart strategy
// ============================================================================

func TestTruncateSmart_WithSummarizer(t *testing.T) {	t.Parallel()

	config := ContextConfig{
		MaxTokens:        100,
		ThresholdPercent: 0.80,
		KeepSystemPrompt: true,
		KeepRecentPairs:  1,
		Strategy:         "smart",
	}

	// Create enough messages to trigger truncation: 20 msgs of 100 chars each
	// ~20*(100/4+4) = ~20*29 = 580 tokens > 80 threshold
	messages := makeTestMessages(20, 100)

	summarizer := &mockSummarizer{result: "Summary of old conversation."}

	result, err := TruncateForContext(context.Background(), messages, "unknown", config, summarizer)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) == 0 {
		t.Error("result should not be empty")
	}

	// Should contain a summary message
	hasSummary := false
	for _, m := range result {
		if strings.Contains(m.Content.Text, "Summary of earlier conversation") {
			hasSummary = true
			break
		}
	}
	if !hasSummary {
		t.Error("expected a summary message in smart truncation result")
	}
}

func TestTruncateSmart_FallsBackOnSummarizerError(t *testing.T) {	t.Parallel()

	config := ContextConfig{
		MaxTokens:        100,
		ThresholdPercent: 0.80,
		KeepSystemPrompt: true,
		KeepRecentPairs:  1,
		Strategy:         "smart",
	}

	messages := makeTestMessages(10, 100)
	summarizer := &mockSummarizer{err: context.DeadlineExceeded}

	result, err := TruncateForContext(context.Background(), messages, "unknown", config, summarizer)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should fall back to drop_oldest behavior
	if len(result) == 0 {
		t.Error("result should not be empty after fallback")
	}
}

// ============================================================================
// TESTS: DefaultContextConfig
// ============================================================================

func TestDefaultContextConfig(t *testing.T) {	t.Parallel()

	config := DefaultContextConfig()

	if config.ThresholdPercent != 0.80 {
		t.Errorf("expected threshold 0.80, got %f", config.ThresholdPercent)
	}
	if config.KeepRecentPairs != 5 {
		t.Errorf("expected keep_recent_pairs 5, got %d", config.KeepRecentPairs)
	}
	if config.Strategy != "drop_oldest" {
		t.Errorf("expected strategy drop_oldest, got %s", config.Strategy)
	}
	if !config.KeepSystemPrompt {
		t.Error("expected keep_system_prompt true")
	}
}
