// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package rag

// ContextBudget defines the token allocation for each section of the context
// window. The goal is to never exceed 70% fill — small models need room to
// generate, and exceeding capacity causes truncation or OOM.
//
// Budget allocations (as % of model context window):
//   - SystemPrompt:     ~6% (fixed, never cut)
//   - RAGContext:        30% (first to cut on overflow)
//   - ConversationHist: 18% (second to cut)
//   - UserMessage:       6% (never cut)
//   - ReservedForGen:   40% (never cut — generation quality depends on this)
type ContextBudget struct {
	SystemPrompt     int // tokens for system prompt
	RAGContext       int // tokens for RAG-injected context
	ConversationHist int // tokens for conversation history
	UserMessage      int // tokens for current user message
	ReservedForGen   int // tokens reserved for generation
}

// CalculateBudget returns a context budget for a given model context window size.
// All values are in tokens (approximate — assumes ~4 chars/token for estimation).
func CalculateBudget(modelContextSize int) ContextBudget {
	return ContextBudget{
		SystemPrompt:     min(600, modelContextSize/10),
		RAGContext:       modelContextSize * 30 / 100,
		ConversationHist: modelContextSize * 18 / 100,
		UserMessage:      modelContextSize * 6 / 100,
		ReservedForGen:   modelContextSize * 40 / 100,
	}
}

// MaxRAGTokens returns the maximum number of tokens available for RAG context,
// accounting for the actual sizes of other context sections.
//
// Priority on overflow: cut RAG first → reduce history → never cut system/user/gen.
func (b ContextBudget) MaxRAGTokens(systemTokens, historyTokens, userTokens int) int {
	// Fixed allocations that can't be cut
	fixed := systemTokens + userTokens + b.ReservedForGen

	// Total available for RAG + history
	totalAvailable := (b.SystemPrompt + b.RAGContext + b.ConversationHist + b.UserMessage + b.ReservedForGen) - fixed

	// History takes its share first (up to budget)
	historyShare := historyTokens
	if historyShare > b.ConversationHist {
		historyShare = b.ConversationHist
	}

	remaining := totalAvailable - historyShare
	if remaining < 0 {
		return 0
	}

	// Cap at RAG budget
	if remaining > b.RAGContext {
		return b.RAGContext
	}
	return remaining
}

// EstimateTokens provides a rough token count for a string.
// Uses the ~4 chars/token heuristic (conservative for English text).
func EstimateTokens(text string) int {
	return (len(text) + 3) / 4
}
