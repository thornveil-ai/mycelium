// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"math"
	"strings"
	"time"
)

// =============================================================================
// RERANKER CONFIGURATION
// =============================================================================

// RerankConfig controls the weights for multi-signal re-ranking.
type RerankConfig struct {
	// SemanticWeight is the weight for cosine similarity score (default: 0.70).
	SemanticWeight float64

	// KeywordWeight is the weight for keyword overlap score (default: 0.15).
	KeywordWeight float64

	// RecencyWeight is the weight for recency decay score (default: 0.15).
	RecencyWeight float64

	// RecencyHalfLife is the duration after which recency score drops to 0.5 (default: 7 days).
	RecencyHalfLife time.Duration
}

// DefaultRerankConfig returns the default re-ranking configuration.
func DefaultRerankConfig() *RerankConfig {
	return &RerankConfig{
		SemanticWeight:  0.70,
		KeywordWeight:   0.15,
		RecencyWeight:   0.15,
		RecencyHalfLife: 7 * 24 * time.Hour,
	}
}

// =============================================================================
// RERANKING
// =============================================================================

// Rerank applies multi-signal re-ranking to search results.
// It combines semantic similarity, keyword overlap, and recency decay
// into a weighted final score and re-sorts the results.
func Rerank(results []SearchResult, queryText string, config *RerankConfig) []SearchResult {
	if config == nil {
		config = DefaultRerankConfig()
	}

	if len(results) == 0 {
		return results
	}

	queryKeywords := extractKeywords(queryText)
	now := time.Now()

	for i := range results {
		// Semantic score (already computed as Similarity)
		semanticScore := results[i].Similarity

		// Keyword overlap score
		recordKeywords := extractKeywords(results[i].Record.Text)
		keywordScore := jaccardSimilarity(queryKeywords, recordKeywords)

		// Recency decay score (exponential decay)
		age := now.Sub(results[i].Record.CreatedAt)
		recencyScore := math.Exp(-0.693147 * float64(age) / float64(config.RecencyHalfLife)) // ln(2) = 0.693147

		// Weighted combination
		finalScore := config.SemanticWeight*semanticScore +
			config.KeywordWeight*keywordScore +
			config.RecencyWeight*recencyScore

		results[i].Similarity = finalScore
	}

	// Re-sort by final score
	sortByScore(results)

	// Re-assign ranks
	for i := range results {
		results[i].Rank = i + 1
	}

	return results
}

// =============================================================================
// KEYWORD EXTRACTION
// =============================================================================

// extractKeywords splits text into lowercase words, filtering short words and stop words.
func extractKeywords(text string) map[string]bool {
	keywords := make(map[string]bool)
	words := strings.Fields(strings.ToLower(text))

	for _, word := range words {
		// Strip common punctuation
		word = strings.Trim(word, ".,;:!?\"'()[]{}/-")
		if len(word) > 2 && !isStopWord(word) {
			keywords[word] = true
		}
	}

	return keywords
}

// jaccardSimilarity computes the Jaccard similarity between two keyword sets.
func jaccardSimilarity(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 0.0
	}

	intersection := 0
	for word := range a {
		if b[word] {
			intersection++
		}
	}

	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0.0
	}

	return float64(intersection) / float64(union)
}

// stopWords is a package-level set of common English stop words.
// Allocated once at init to avoid per-call map allocation.
var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "are": true, "but": true,
	"not": true, "you": true, "all": true, "can": true, "had": true,
	"her": true, "was": true, "one": true, "our": true, "out": true,
	"has": true, "have": true, "been": true, "this": true, "that": true,
	"with": true, "from": true, "they": true, "will": true, "would": true,
	"there": true, "their": true, "what": true, "about": true, "which": true,
	"when": true, "make": true, "like": true, "just": true, "over": true,
	"such": true, "take": true, "than": true, "them": true, "very": true,
	"some": true, "could": true, "into": true, "other": true, "then": true,
	"also": true, "its": true, "only": true, "come": true, "more": true,
	"these": true, "does": true, "how": true, "each": true, "who": true,
}

// isStopWord returns true if the word is a common English stop word.
func isStopWord(word string) bool {
	return stopWords[word]
}

// sortByScore sorts results by Similarity descending using insertion sort.
// Insertion sort is efficient for small slices (typical search results).
func sortByScore(results []SearchResult) {
	for i := 1; i < len(results); i++ {
		key := results[i]
		j := i - 1
		for j >= 0 && results[j].Similarity < key.Similarity {
			results[j+1] = results[j]
			j--
		}
		results[j+1] = key
	}
}
