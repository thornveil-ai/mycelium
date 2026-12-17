// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// ROUTER: Accurate cost estimation and complexity analysis
package router

import (
	"strings"
)

// ============================================================================
// CLASSIFICATION FUNCTIONS
// ============================================================================

// wordCount returns the number of words in a string.
// Uses strings.Fields which splits on whitespace.
func wordCount(s string) int {
	return len(strings.Fields(s))
}

// ClassifyComplexity analyzes query text to determine complexity level.
// This drives tier selection for cost optimization.
//
// Classification rules (in order of priority):
//  1. Expert: architectural decisions, trade-offs, best approach questions
//  2. Complex: deep analysis, explanations, comparisons, multi-step implementation,
//     or very long queries (40+ words)
//  3. Moderate: how/why questions, debugging, or longer queries (20+ words)
//  4. Simple: basic lookups (what is, where is, find, list)
//  5. Trivial: very short queries (< 5 words) with no keywords
//
// NOTE: Local-first philosophy. Most conversational queries stay local.
// Cloud is reserved for genuinely complex tasks that need reasoning.
func ClassifyComplexity(query string) QueryComplexity {
	q := strings.ToLower(query)
	wc := wordCount(query)

	// Conversational/identity queries need instruction-following ability.
	// Small models hallucinate badly on these (regurgitating user profile
	// data, generating Harry Potter quotes, etc.). Route to Moderate so
	// they get a capable model (7B+) instead of a 1B speculative model.
	conversationalPatterns := []string{
		"tell me about yourself", "who are you", "what are you",
		"what can you do", "what's your name", "what is your name",
		"introduce yourself", "describe yourself", "about yourself",
		"your capabilities", "your purpose",
		"what model are you", "what llm are you",
		"are you chatgpt", "are you gpt", "are you claude",
		"are you llama", "are you qwen", "are you mistral",
		"who made you", "who created you", "who built you",
	}
	for _, pattern := range conversationalPatterns {
		if strings.Contains(q, pattern) {
			return ComplexityModerate
		}
	}

	// Expert-level indicators (architectural decisions, trade-offs)
	if strings.Contains(q, "architect") ||
		strings.Contains(q, "design pattern") ||
		strings.Contains(q, "trade-off") ||
		strings.Contains(q, "best approach") ||
		strings.Contains(q, "should i") ||
		strings.Contains(q, "pros and cons") {
		return ComplexityExpert
	}

	// Complex indicators (deep analysis, multi-step implementation)
	// Only genuinely complex tasks need cloud models
	if strings.Contains(q, "explain in detail") ||
		strings.Contains(q, "explain how") ||
		strings.Contains(q, "explain why") ||
		strings.Contains(q, "compare and contrast") ||
		strings.Contains(q, "analyze") ||
		strings.Contains(q, "implement") ||
		strings.Contains(q, "refactor") ||
		strings.Contains(q, "review this") ||
		strings.Contains(q, "difference between") ||
		wc > 40 {
		return ComplexityComplex
	}

	// Moderate indicators (reasoning questions, debugging)
	if strings.Contains(q, "how does") ||
		strings.Contains(q, "why does") ||
		strings.Contains(q, "debug") ||
		strings.Contains(q, "compare") ||
		wc > 20 {
		return ComplexityModerate
	}

	// Simple indicators - basic lookups
	if strings.Contains(q, "what is") ||
		strings.Contains(q, "where is") ||
		strings.Contains(q, "find") ||
		strings.Contains(q, "list") ||
		strings.Contains(q, "how") ||
		strings.Contains(q, "why") {
		return ComplexitySimple
	}

	// Default: short queries are trivial, longer ones are simple
	if wc >= 5 {
		return ComplexitySimple
	}

	return ComplexityTrivial
}

// ClassifyType categorizes a query based on text heuristics.
// This uses keyword matching to quickly categorize queries.
// More sophisticated classification could use embeddings.
//
// Classification rules (in order of priority):
//  1. Lookup: "what is", "syntax", starts with "list " or "first "
//  2. Explanation: "explain", "how does", "why "
//  3. CodeGeneration: "write", "create", "implement", "generate"
//  4. Refactoring: "refactor", "improve", "optimize"
//  5. Architecture: "architect", "design", "should i", "trade-off"
//  6. Debugging: "bug", "fix", "debug", "error"
//  7. Review: "review", "check"
//  8. Planning: "plan", "roadmap"
//  9. General: default fallback
func ClassifyType(query string) QueryType {
	q := strings.ToLower(query)

	// Simple lookups
	if strings.Contains(q, "what is") ||
		strings.Contains(q, "syntax") ||
		strings.HasPrefix(q, "list ") ||
		strings.Contains(q, "first ") {
		return QueryTypeLookup
	}

	// Explanations
	if strings.Contains(q, "explain") ||
		strings.Contains(q, "how does") ||
		strings.Contains(q, "why ") {
		return QueryTypeExplanation
	}

	// Code generation
	if strings.Contains(q, "write") ||
		strings.Contains(q, "create") ||
		strings.Contains(q, "implement") ||
		strings.Contains(q, "generate") {
		return QueryTypeCodeGeneration
	}

	// Refactoring
	if strings.Contains(q, "refactor") ||
		strings.Contains(q, "improve") ||
		strings.Contains(q, "optimize") {
		return QueryTypeRefactoring
	}

	// Architecture
	if strings.Contains(q, "architect") ||
		strings.Contains(q, "design") ||
		strings.Contains(q, "should i") ||
		strings.Contains(q, "trade-off") {
		return QueryTypeArchitecture
	}

	// Debugging
	if strings.Contains(q, "bug") ||
		strings.Contains(q, "fix") ||
		strings.Contains(q, "debug") ||
		strings.Contains(q, "error") {
		return QueryTypeDebugging
	}

	// Review
	if strings.Contains(q, "review") ||
		strings.Contains(q, "check") {
		return QueryTypeReview
	}

	// Planning
	if strings.Contains(q, "plan") ||
		strings.Contains(q, "roadmap") {
		return QueryTypePlanning
	}

	return QueryTypeGeneral
}

// ============================================================================
// QUERY ANALYSIS
// ============================================================================

// Complexity represents the estimated complexity level for query analysis.
type Complexity int

const (
	// ComplexityLow represents simple queries that can be handled quickly.
	ComplexityLow Complexity = iota
	// ComplexityMedium represents moderate queries requiring some processing.
	ComplexityMedium
	// ComplexityHigh represents complex queries requiring significant reasoning.
	ComplexityHigh
)

// String returns the human-readable name of the complexity level.
func (c Complexity) String() string {
	switch c {
	case ComplexityLow:
		return "Low"
	case ComplexityMedium:
		return "Medium"
	case ComplexityHigh:
		return "High"
	default:
		return "Unknown"
	}
}

// QueryAnalysis contains detailed analysis of a query for routing decisions.
type QueryAnalysis struct {
	// TokenCount is the estimated number of tokens in the query.
	TokenCount int
	// HasCode indicates if the query contains code snippets.
	HasCode bool
	// HasMath indicates if the query contains mathematical expressions.
	HasMath bool
	// RequiresReasoning indicates if the query requires multi-step reasoning.
	RequiresReasoning bool
	// EstimatedComplexity is the overall complexity assessment.
	EstimatedComplexity Complexity
}

// AnalyzeQuery performs detailed analysis of a query for routing decisions.
// Examines the query for code, math, reasoning requirements, and overall complexity.
func AnalyzeQuery(query string) QueryAnalysis {
	analysis := QueryAnalysis{
		TokenCount: EstimateTokens(query),
	}

	// Detect code indicators
	codeIndicators := []string{"```", "function", "def ", "class ", "import ", "func ", "var ", "const ", "let "}
	for _, indicator := range codeIndicators {
		if strings.Contains(query, indicator) {
			analysis.HasCode = true
			break
		}
	}

	// Detect math indicators
	mathIndicators := []string{"=", "+", "-", "*", "/", "^", "sqrt", "sum", "integral", "derivative", "equation"}
	queryLower := strings.ToLower(query)
	for _, indicator := range mathIndicators {
		if strings.Contains(queryLower, indicator) {
			analysis.HasMath = true
			break
		}
	}

	// Detect reasoning requirements
	reasoningWords := []string{"why", "how", "explain", "analyze", "compare", "evaluate", "consider", "reason"}
	for _, word := range reasoningWords {
		if strings.Contains(queryLower, word) {
			analysis.RequiresReasoning = true
			break
		}
	}

	// Set complexity based on analysis
	if analysis.TokenCount > 500 || analysis.RequiresReasoning {
		analysis.EstimatedComplexity = ComplexityHigh
	} else if analysis.TokenCount > 100 || analysis.HasCode {
		analysis.EstimatedComplexity = ComplexityMedium
	} else {
		analysis.EstimatedComplexity = ComplexityLow
	}

	return analysis
}

// RecommendedTier returns the recommended tier based on query analysis.
func (a QueryAnalysis) RecommendedTier() Tier {
	switch a.EstimatedComplexity {
	case ComplexityHigh:
		return TierCloud // Let OpenRouter auto-route for complex queries
	case ComplexityMedium:
		if a.HasCode {
			return TierCloud // Code tasks benefit from better models
		}
		return TierLocal
	default:
		return TierLocal
	}
}
