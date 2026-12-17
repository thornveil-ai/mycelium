// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"context"
	"fmt"
	"strings"
)

// ============================================================================
// CONSTANTS
// ============================================================================

// MaxSummaryTokens is the target maximum token count for generated summaries.
const MaxSummaryTokens = 500

// ============================================================================
// LLM CLIENT INTERFACE
// ============================================================================

// LLMClient is a minimal interface for calling a language model to generate text.
type LLMClient interface {
	Complete(ctx context.Context, prompt string) (string, error)
}

// ============================================================================
// MESSAGE SUMMARIZER
// ============================================================================

// MessageSummarizer implements the Summarizer interface using an LLM client.
type MessageSummarizer struct {
	llmClient LLMClient
}

// NewMessageSummarizer creates a new MessageSummarizer backed by the given LLM client.
func NewMessageSummarizer(llmClient LLMClient) *MessageSummarizer {
	return &MessageSummarizer{llmClient: llmClient}
}

// Summarize generates a summary of the provided messages using the LLM.
func (s *MessageSummarizer) Summarize(ctx context.Context, messages []Message) (string, error) {
	if len(messages) == 0 {
		return "", nil
	}

	prompt := buildSummaryPrompt(messages)
	summary, err := s.llmClient.Complete(ctx, prompt)
	if err != nil {
		return "", fmt.Errorf("summarization failed: %w", err)
	}

	return summary, nil
}

// ============================================================================
// DEFAULT SUMMARIZER (NO LLM)
// ============================================================================

// DefaultSummarizer is a no-op summarizer that concatenates message previews
// when no LLM client is available. Each message is truncated to 100 characters.
type DefaultSummarizer struct{}

// Summarize returns a simple concatenation of message previews (first 100 chars each).
func (d *DefaultSummarizer) Summarize(_ context.Context, messages []Message) (string, error) {
	if len(messages) == 0 {
		return "", nil
	}

	var parts []string
	for _, m := range messages {
		text := m.Content.Text
		if text == "" {
			continue
		}
		runes := []rune(text)
		if len(runes) > 100 {
			text = string(runes[:100]) + "..."
		}
		parts = append(parts, fmt.Sprintf("[%s]: %s", m.Role, text))
	}

	return strings.Join(parts, "\n"), nil
}

// ============================================================================
// PROMPT BUILDER
// ============================================================================

// buildSummaryPrompt formats messages into a summarization prompt for the LLM.
func buildSummaryPrompt(messages []Message) string {
	var sb strings.Builder

	sb.WriteString("Summarize the following conversation in a concise paragraph. ")
	sb.WriteString("Focus on the key topics discussed, decisions made, and any important context. ")
	sb.WriteString(fmt.Sprintf("Keep the summary under %d tokens.\n\n", MaxSummaryTokens))
	sb.WriteString("--- Conversation ---\n")

	for _, m := range messages {
		text := m.Content.Text
		if text == "" {
			continue
		}
		sb.WriteString(fmt.Sprintf("%s: %s\n", m.Role, text))
	}

	sb.WriteString("\n--- End of Conversation ---\n")
	sb.WriteString("Summary:")

	return sb.String()
}
