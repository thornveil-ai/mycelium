// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"context"
	"errors"
	"strings"
)

// ============================================================================
// CONSTANTS
// ============================================================================

// DefaultMaxTokens is the fallback context window size when the model is unknown.
const DefaultMaxTokens = 8192

// ============================================================================
// ERRORS
// ============================================================================

var (
	// ErrUnknownModel is returned when a model is not in the context window map.
	ErrUnknownModel = errors.New("unknown model: using default context window")

	// ErrContextExceeded is returned when messages exceed the context budget.
	ErrContextExceeded = errors.New("messages exceed context window budget")
)

// ============================================================================
// MODEL CONTEXT WINDOWS
// ============================================================================

// ModelContextWindow maps model names to their maximum context window sizes in tokens.
var ModelContextWindow = map[string]int{
	// Cloud models
	"gpt-4":          128000,
	"gpt-4o":         128000,
	"gpt-3.5-turbo":  16384,
	"claude-3-opus":   200000,
	"claude-3-sonnet": 200000,
	"claude-3-haiku":  200000,

	// Local models — Qwen3 family (recommended)
	"qwen3:0.6b":              32768,
	"qwen3:1.7b":              32768,
	"qwen3:4b":                32768,
	"qwen3:8b":                32768,
	"qwen3:14b":               32768,
	"qwen3:32b":               32768,
	"qwen3:30b-a3b":           32768,
	"qwen3.5:35b-a3b":         32768,
	"qwen3-coder:14b":         65536,
	"qwen3-coder:32b":         65536,
	"qwen3-coder-next:3b":     65536,
	"phi4-mini-reasoning":     16384,

	// Local models — legacy
	"llama-3-8b":    8192,
	"llama-3-70b":   8192,
	"llama3.1:8b":   32768,
	"llama3.2:1b":   32768,
	"llama3.2:3b":   32768,
	"mistral-7b":    32768,
	"mixtral-8x7b":  32768,
	"qwen2.5:7b":    32768,
	"qwen2.5:14b":   32768,
	"deepseek-r1:7b":  32768,
	"deepseek-r1:14b": 32768,
}

// ============================================================================
// CONTEXT CONFIG
// ============================================================================

// ContextConfig controls how context window management behaves.
type ContextConfig struct {
	// MaxTokens overrides the model's default context window (0 = use model default).
	MaxTokens int `json:"max_tokens"`

	// ThresholdPercent is the fraction of context window to use before truncation (0.0-1.0).
	ThresholdPercent float64 `json:"threshold_percent"`

	// KeepSystemPrompt ensures system messages are always retained.
	KeepSystemPrompt bool `json:"keep_system_prompt"`

	// KeepRecentPairs is the number of recent user/assistant message pairs to always keep.
	KeepRecentPairs int `json:"keep_recent_pairs"`

	// Strategy is the truncation strategy: "drop_oldest" or "smart".
	Strategy string `json:"strategy"`
}

// DefaultContextConfig returns a sensible default configuration.
func DefaultContextConfig() ContextConfig {
	return ContextConfig{
		MaxTokens:        0,
		ThresholdPercent: 0.80,
		KeepSystemPrompt: true,
		KeepRecentPairs:  5,
		Strategy:         "drop_oldest",
	}
}

// ============================================================================
// CONTEXT BUDGET
// ============================================================================

// ContextBudget represents the token budget analysis for a conversation.
type ContextBudget struct {
	TotalTokens     int  `json:"total_tokens"`
	UsedTokens      int  `json:"used_tokens"`
	RemainingTokens int  `json:"remaining_tokens"`
	ThresholdTokens int  `json:"threshold_tokens"`
	NeedsTruncation bool `json:"needs_truncation"`
}

// ============================================================================
// SUMMARIZER INTERFACE
// ============================================================================

// Summarizer produces a summary of a set of messages for context window management.
type Summarizer interface {
	Summarize(ctx context.Context, messages []Message) (string, error)
}

// ============================================================================
// CONTEXT BUDGET CALCULATION
// ============================================================================

// CalculateContextBudget computes the token budget for a conversation given
// a model and configuration. It estimates token usage from message text lengths.
func CalculateContextBudget(messages []*Message, model string, config ContextConfig) ContextBudget {
	totalTokens := resolveMaxTokens(model, config)
	thresholdTokens := int(float64(totalTokens) * config.ThresholdPercent)

	usedTokens := estimateTokens(messages)
	remainingTokens := totalTokens - usedTokens
	if remainingTokens < 0 {
		remainingTokens = 0
	}

	return ContextBudget{
		TotalTokens:     totalTokens,
		UsedTokens:      usedTokens,
		RemainingTokens: remainingTokens,
		ThresholdTokens: thresholdTokens,
		NeedsTruncation: usedTokens > thresholdTokens,
	}
}

// ============================================================================
// TRUNCATION
// ============================================================================

// TruncateForContext returns messages that fit within the context budget using
// the configured truncation strategy. The returned slice is ordered for prompt construction.
func TruncateForContext(ctx context.Context, messages []*Message, model string, config ContextConfig, summarizer Summarizer) ([]Message, error) {
	budget := CalculateContextBudget(messages, model, config)
	if !budget.NeedsTruncation {
		// No truncation needed; return all messages as values.
		result := make([]Message, len(messages))
		for i, m := range messages {
			result[i] = *m
		}
		return result, nil
	}

	switch config.Strategy {
	case "smart":
		return truncateSmart(ctx, messages, model, config, summarizer)
	default:
		return truncateDropOldest(messages, model, config)
	}
}

// truncateDropOldest keeps the system prompt and the last N user/assistant pairs,
// dropping the oldest messages in between.
func truncateDropOldest(messages []*Message, model string, config ContextConfig) ([]Message, error) {
	maxTokens := resolveMaxTokens(model, config)
	thresholdTokens := int(float64(maxTokens) * config.ThresholdPercent)

	var systemMsgs []Message
	var nonSystemMsgs []Message

	for _, m := range messages {
		if config.KeepSystemPrompt && m.Role == RoleSystem {
			systemMsgs = append(systemMsgs, *m)
		} else {
			nonSystemMsgs = append(nonSystemMsgs, *m)
		}
	}

	// Keep the last N pairs (2 * KeepRecentPairs messages) from non-system messages.
	keepCount := config.KeepRecentPairs * 2
	if keepCount > len(nonSystemMsgs) {
		keepCount = len(nonSystemMsgs)
	}

	recentMsgs := nonSystemMsgs[len(nonSystemMsgs)-keepCount:]

	// Start with system messages + recent messages
	result := append(systemMsgs, recentMsgs...)

	// Verify we fit within the budget
	tokens := estimateTokensFromValues(result)
	if tokens > thresholdTokens {
		// Even the minimum set exceeds budget; trim recent messages from the front
		for tokens > thresholdTokens && len(result) > len(systemMsgs)+1 {
			result = append(systemMsgs, result[len(systemMsgs)+1:]...)
			tokens = estimateTokensFromValues(result)
		}
	}

	return result, nil
}

// truncateSmart keeps system prompt + a summary of old messages + recent pairs.
func truncateSmart(ctx context.Context, messages []*Message, model string, config ContextConfig, summarizer Summarizer) ([]Message, error) {
	maxTokens := resolveMaxTokens(model, config)
	thresholdTokens := int(float64(maxTokens) * config.ThresholdPercent)

	var systemMsgs []Message
	var nonSystemMsgs []Message

	for _, m := range messages {
		if config.KeepSystemPrompt && m.Role == RoleSystem {
			systemMsgs = append(systemMsgs, *m)
		} else {
			nonSystemMsgs = append(nonSystemMsgs, *m)
		}
	}

	// Keep the last N pairs
	keepCount := config.KeepRecentPairs * 2
	if keepCount > len(nonSystemMsgs) {
		keepCount = len(nonSystemMsgs)
	}

	oldMsgs := nonSystemMsgs[:len(nonSystemMsgs)-keepCount]
	recentMsgs := nonSystemMsgs[len(nonSystemMsgs)-keepCount:]

	// Summarize old messages if we have a summarizer and old messages
	var summaryMsg *Message
	if summarizer != nil && len(oldMsgs) > 0 {
		summary, err := summarizer.Summarize(ctx, oldMsgs)
		if err != nil {
			// Fall back to drop_oldest on summarization failure
			return truncateDropOldest(messages, model, config)
		}
		summaryMsg = &Message{
			Role:    RoleSystem,
			Content: MessageContent{Type: "text", Text: "[Summary of earlier conversation]: " + summary},
			Status:  StatusDelivered,
		}
	}

	// Build result: system + summary + recent
	var result []Message
	result = append(result, systemMsgs...)
	if summaryMsg != nil {
		result = append(result, *summaryMsg)
	}
	result = append(result, recentMsgs...)

	// Verify token budget
	tokens := estimateTokensFromValues(result)
	if tokens > thresholdTokens {
		// Trim recent messages from front if still over budget
		for tokens > thresholdTokens && len(result) > len(systemMsgs)+2 {
			startIdx := len(systemMsgs)
			if summaryMsg != nil {
				startIdx++
			}
			result = append(result[:startIdx], result[startIdx+1:]...)
			tokens = estimateTokensFromValues(result)
		}
	}

	return result, nil
}

// ============================================================================
// HELPERS
// ============================================================================

// resolveMaxTokens returns the effective max token count for a model/config.
// Falls back to prefix matching for quantized variants (e.g., "qwen3:8b-q4_0" matches "qwen3:8b").
func resolveMaxTokens(model string, config ContextConfig) int {
	if config.MaxTokens > 0 {
		return config.MaxTokens
	}
	// Exact match first
	if maxTokens, ok := ModelContextWindow[model]; ok {
		return maxTokens
	}
	// Prefix-based fallback for quantized variants (e.g., "qwen3:8b-q4_0" -> "qwen3:8b")
	lower := strings.ToLower(model)
	bestMatch := ""
	bestTokens := 0
	for k, v := range ModelContextWindow {
		if strings.HasPrefix(lower, strings.ToLower(k)) && len(k) > len(bestMatch) {
			bestMatch = k
			bestTokens = v
		}
	}
	if bestTokens > 0 {
		return bestTokens
	}
	return DefaultMaxTokens
}

// estimateTokens provides a rough token estimate for a slice of message pointers.
// Uses the approximation of ~4 characters per token.
func estimateTokens(messages []*Message) int {
	total := 0
	for _, m := range messages {
		total += estimateSingleMessageTokens(m.Content.Text)
	}
	return total
}

// estimateTokensFromValues provides a rough token estimate for a slice of message values.
func estimateTokensFromValues(messages []Message) int {
	total := 0
	for _, m := range messages {
		total += estimateSingleMessageTokens(m.Content.Text)
	}
	return total
}

// estimateSingleMessageTokens estimates tokens for a single text string.
// Approximation: 1 token per ~4 characters, plus overhead for message framing.
func estimateSingleMessageTokens(text string) int {
	if text == "" {
		return 4 // message overhead
	}
	return len(text)/4 + 4
}
