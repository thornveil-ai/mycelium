// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package rag

import (
	"fmt"
	"strings"
)

// AssembledContext holds the ordered pieces of context ready for injection
// into the LLM prompt. The streaming handler uses this to build the final
// message list.
type AssembledContext struct {
	// SystemPrompt is the base system prompt (identity + instructions).
	SystemPrompt string

	// Facts are top-K relevant facts from semantic memory (Tier 3).
	Facts []string

	// Summary is the rolling conversation summary (Tier 1).
	Summary string

	// EpisodicChunks are retrieved Q+A pairs from episodic memory (Tier 2).
	EpisodicChunks []RetrievedChunk

	// RecentMessages are the last N verbatim turns kept in context.
	RecentMessages []AssembledMessage
}

// AssembledMessage is a simplified message for context assembly.
type AssembledMessage struct {
	Role    string
	Content string
}

// FormatSystemContext builds a single system message string from the assembled
// context components. The order follows the plan:
//
//  1. System prompt (fixed, never cut)
//  2. Retrieved facts from Tier 3 (top-5 relevant)
//  3. Rolling summary of older conversation (Tier 1)
//  4. Retrieved Q+A pairs from Tier 2 (top-3 relevant)
//
// Recent messages and the current user message are NOT included here —
// they go as separate messages in the conversation array.
func (ac *AssembledContext) FormatSystemContext() string {
	var sb strings.Builder

	// 1. System prompt (always first)
	if ac.SystemPrompt != "" {
		sb.WriteString(ac.SystemPrompt)
	}

	// 2. Semantic memory facts
	if len(ac.Facts) > 0 {
		sb.WriteString("\n\n--- Things you know about this user ---\n")
		for _, fact := range ac.Facts {
			sb.WriteString(fmt.Sprintf("- %s\n", fact))
		}
	}

	// 3. Rolling conversation summary
	if ac.Summary != "" {
		sb.WriteString("\n\n--- Earlier conversation summary ---\n")
		sb.WriteString(ac.Summary)
		sb.WriteString("\n")
	}

	// 4. Episodic memory (retrieved Q+A pairs)
	if len(ac.EpisodicChunks) > 0 {
		sb.WriteString("\n\n--- Relevant context from previous conversations ---\n")
		for i, chunk := range ac.EpisodicChunks {
			sb.WriteString(fmt.Sprintf("Context %d: %s\n\n", i+1, chunk.Text))
		}
	}

	return sb.String()
}

// TrimToFit trims the assembled context to fit within maxTokens using the
// plan's priority rules: cut RAG first → reduce summary → reduce recent turns.
// Never cuts system prompt or current message.
func (ac *AssembledContext) TrimToFit(maxTokens int) {
	current := EstimateTokens(ac.FormatSystemContext())

	// If we're already within budget, nothing to do
	if current <= maxTokens {
		return
	}

	// Priority 1: Remove episodic chunks (RAG) from the end
	for len(ac.EpisodicChunks) > 0 && current > maxTokens {
		ac.EpisodicChunks = ac.EpisodicChunks[:len(ac.EpisodicChunks)-1]
		current = EstimateTokens(ac.FormatSystemContext())
	}

	// Priority 2: Truncate summary to half
	if current > maxTokens && ac.Summary != "" {
		runes := []rune(ac.Summary)
		ac.Summary = string(runes[:len(runes)/2]) + "..."
		current = EstimateTokens(ac.FormatSystemContext())
	}

	// Priority 3: Remove facts from the end
	for len(ac.Facts) > 0 && current > maxTokens {
		ac.Facts = ac.Facts[:len(ac.Facts)-1]
		current = EstimateTokens(ac.FormatSystemContext())
	}

	// Priority 4: Clear summary entirely
	if current > maxTokens {
		ac.Summary = ""
	}
}
