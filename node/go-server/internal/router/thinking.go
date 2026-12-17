// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"strings"

	"github.com/jeranaias/mycelium/internal/tools"
)

// ThinkingDecision represents the router's decision on whether to enable
// native thinking for a given query.
type ThinkingDecision struct {
	// EnableThinking indicates whether to use native thinking (Ollama think:true)
	EnableThinking bool

	// ThinkingBudget is the max thinking tokens to allow (0 = use model default)
	ThinkingBudget int

	// Reason explains why thinking was enabled or disabled (for logging)
	Reason string
}

// reasoningKeywords are terms that indicate a query benefits from step-by-step reasoning,
// even at moderate complexity levels.
var reasoningKeywords = []string{
	"why", "explain", "compare", "analyze", "prove", "derive",
	"debug", "trace", "diagnose", "root cause",
	"trade-off", "tradeoff", "pros and cons", "advantages",
	"step by step", "walkthrough", "how does",
	"difference between", "relationship between",
	"optimize", "improve", "refactor",
	"what would happen if", "what if",
}

// ShouldEnableThinking determines whether native thinking should be enabled
// for a given query based on the model's capability and query complexity.
//
// Logic:
//   - Model not thinking-capable -> false (no point)
//   - Trivial/Simple queries -> false (thinking wastes tokens on "hi" or "what is X")
//   - Moderate+ with reasoning keywords -> true (the 5x quality boost matters here)
//   - Complex/Expert -> true (these genuinely benefit from chain-of-thought)
func ShouldEnableThinking(query string, complexity QueryComplexity, model string) ThinkingDecision {
	// Models without native thinking -> always false
	if !tools.IsThinkingCapable(model) {
		return ThinkingDecision{
			EnableThinking: false,
			Reason:         "model_no_thinking",
		}
	}

	// Trivial queries -> no thinking (waste of tokens for "hi", "thanks")
	if complexity <= ComplexityTrivial {
		return ThinkingDecision{
			EnableThinking: false,
			Reason:         "trivial_query",
		}
	}

	// Simple queries -> no thinking (factual lookups don't benefit)
	if complexity == ComplexitySimple {
		return ThinkingDecision{
			EnableThinking: false,
			Reason:         "simple_query",
		}
	}

	// Complex/Expert -> always think (these genuinely benefit from reasoning)
	if complexity >= ComplexityComplex {
		return ThinkingDecision{
			EnableThinking: true,
			ThinkingBudget: thinkingBudgetForComplexity(complexity),
			Reason:         "complex_query",
		}
	}

	// Moderate: check for reasoning keywords that indicate thinking would help
	if hasReasoningKeywords(query) {
		return ThinkingDecision{
			EnableThinking: true,
			ThinkingBudget: thinkingBudgetForComplexity(complexity),
			Reason:         "reasoning_keywords",
		}
	}

	// Moderate without reasoning keywords -> no thinking (standard chat)
	return ThinkingDecision{
		EnableThinking: false,
		Reason:         "moderate_no_reasoning",
	}
}

// InjectSyntheticCoT appends a chain-of-thought instruction to the system prompt
// for models that don't support native thinking. This costs ~30 tokens of system
// prompt but dramatically improves output quality on complex queries.
//
// Only injects for Complex+ queries on models >= 3B — tiny models (0.6B-1.7B)
// can't effectively use CoT and the extra tokens just waste context.
func InjectSyntheticCoT(systemPrompt string, complexity QueryComplexity, model string) string {
	// If model has native thinking, don't inject synthetic CoT
	if tools.IsThinkingCapable(model) {
		return systemPrompt
	}

	// Skip CoT for tiny models — they lack the capacity for chain-of-thought
	lm := strings.ToLower(model)
	if strings.Contains(lm, ":0.5b") || strings.Contains(lm, ":0.6b") ||
		strings.Contains(lm, ":1b") || strings.Contains(lm, ":1.7b") {
		return systemPrompt
	}

	// Only inject for Complex+ queries
	if complexity >= ComplexityComplex {
		return systemPrompt + "\n\nIMPORTANT: Think through your reasoning step by step before giving your final answer."
	}

	return systemPrompt
}

// hasReasoningKeywords checks if the query contains terms that indicate
// step-by-step reasoning would improve the response.
func hasReasoningKeywords(query string) bool {
	q := strings.ToLower(query)
	for _, kw := range reasoningKeywords {
		if strings.Contains(q, kw) {
			return true
		}
	}
	return false
}

// thinkingBudgetForComplexity returns the max thinking tokens for a given complexity.
// Higher complexity = more thinking budget.
func thinkingBudgetForComplexity(complexity QueryComplexity) int {
	switch complexity {
	case ComplexityModerate:
		return 512
	case ComplexityComplex:
		return 2048
	case ComplexityExpert:
		return 4096
	default:
		return 256
	}
}

// ThinkingBudgetForModel adjusts the thinking budget based on model size.
// Tiny models (0.6B-1.7B) get reduced budgets to avoid consuming their
// limited context window with thinking tokens.
func ThinkingBudgetForModel(baseBudget int, model string) int {
	sizeStr := strings.ToLower(model)
	if strings.Contains(sizeStr, ":0.6b") || strings.Contains(sizeStr, ":0.5b") {
		// Tiny models: cap at 128 tokens of thinking
		if baseBudget > 128 {
			return 128
		}
	} else if strings.Contains(sizeStr, ":1.7b") || strings.Contains(sizeStr, ":1b") {
		// Small models: cap at 256 tokens of thinking
		if baseBudget > 256 {
			return 256
		}
	} else if strings.Contains(sizeStr, ":3b") || strings.Contains(sizeStr, ":4b") {
		// Medium-small models: cap at 512 tokens
		if baseBudget > 512 {
			return 512
		}
	}
	return baseBudget
}
