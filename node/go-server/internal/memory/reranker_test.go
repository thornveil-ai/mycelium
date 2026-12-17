// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"math"
	"testing"
	"time"
)

func TestExtractKeywords(t *testing.T) {
	keywords := extractKeywords("The quick brown fox jumps over the lazy dog")

	// "the" and "over" should be filtered as stop words
	if keywords["the"] {
		t.Error("'the' should be filtered as stop word")
	}
	if keywords["over"] {
		t.Error("'over' should be filtered as stop word")
	}

	// Content words should be present
	if !keywords["quick"] {
		t.Error("'quick' should be a keyword")
	}
	if !keywords["brown"] {
		t.Error("'brown' should be a keyword")
	}
	if !keywords["fox"] {
		t.Error("'fox' should be a keyword")
	}

	// Short words (<= 2 chars) should be filtered
	keywords2 := extractKeywords("I am OK to go")
	if keywords2["am"] {
		t.Error("'am' (2 chars) should be filtered")
	}
}

func TestExtractKeywords_Empty(t *testing.T) {
	keywords := extractKeywords("")
	if len(keywords) != 0 {
		t.Errorf("expected 0 keywords for empty string, got %d", len(keywords))
	}
}

func TestJaccardSimilarity(t *testing.T) {
	tests := []struct {
		name     string
		a, b     map[string]bool
		expected float64
	}{
		{
			name:     "identical sets",
			a:        map[string]bool{"foo": true, "bar": true},
			b:        map[string]bool{"foo": true, "bar": true},
			expected: 1.0,
		},
		{
			name:     "disjoint sets",
			a:        map[string]bool{"foo": true},
			b:        map[string]bool{"bar": true},
			expected: 0.0,
		},
		{
			name:     "partial overlap",
			a:        map[string]bool{"foo": true, "bar": true},
			b:        map[string]bool{"bar": true, "baz": true},
			expected: 1.0 / 3.0,
		},
		{
			name:     "empty sets",
			a:        map[string]bool{},
			b:        map[string]bool{},
			expected: 0.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := jaccardSimilarity(tt.a, tt.b)
			if math.Abs(result-tt.expected) > 0.001 {
				t.Errorf("jaccardSimilarity = %f, expected %f", result, tt.expected)
			}
		})
	}
}

func TestRecencyDecay(t *testing.T) {
	config := DefaultRerankConfig()
	now := time.Now()

	// Create results at different ages
	results := []SearchResult{
		{
			Record:     VectorRecord{Text: "old record", CreatedAt: now.Add(-30 * 24 * time.Hour)},
			Similarity: 0.9,
		},
		{
			Record:     VectorRecord{Text: "new record", CreatedAt: now.Add(-1 * time.Hour)},
			Similarity: 0.85,
		},
	}

	reranked := Rerank(results, "test query", config)

	// The newer record should get a boost from recency
	// Even though its semantic score is lower, combined score may differ
	if len(reranked) != 2 {
		t.Fatalf("expected 2 results, got %d", len(reranked))
	}

	// Verify ranks are assigned
	if reranked[0].Rank != 1 || reranked[1].Rank != 2 {
		t.Errorf("unexpected ranks: %d, %d", reranked[0].Rank, reranked[1].Rank)
	}
}

func TestRerank_EmptyResults(t *testing.T) {
	results := Rerank([]SearchResult{}, "query", nil)
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestRerank_DefaultConfig(t *testing.T) {
	config := DefaultRerankConfig()

	if config.SemanticWeight != 0.70 {
		t.Errorf("expected semantic weight 0.70, got %f", config.SemanticWeight)
	}
	if config.KeywordWeight != 0.15 {
		t.Errorf("expected keyword weight 0.15, got %f", config.KeywordWeight)
	}
	if config.RecencyWeight != 0.15 {
		t.Errorf("expected recency weight 0.15, got %f", config.RecencyWeight)
	}
	if config.RecencyHalfLife != 7*24*time.Hour {
		t.Errorf("expected 7 day half life, got %v", config.RecencyHalfLife)
	}
}

func TestRerank_KeywordBoost(t *testing.T) {
	now := time.Now()

	// Two results with same semantic score and age, but different keyword overlap
	results := []SearchResult{
		{
			Record:     VectorRecord{Text: "machine learning algorithms", CreatedAt: now},
			Similarity: 0.85,
		},
		{
			Record:     VectorRecord{Text: "cooking recipes pasta", CreatedAt: now},
			Similarity: 0.85,
		},
	}

	reranked := Rerank(results, "machine learning neural networks", nil)

	// The first result should rank higher due to keyword overlap
	if len(reranked) != 2 {
		t.Fatalf("expected 2 results")
	}
	if reranked[0].Record.Text != "machine learning algorithms" {
		t.Errorf("expected keyword-matching result first, got %q", reranked[0].Record.Text)
	}
}

func TestIsStopWord(t *testing.T) {
	if !isStopWord("the") {
		t.Error("'the' should be a stop word")
	}
	if !isStopWord("and") {
		t.Error("'and' should be a stop word")
	}
	if isStopWord("machine") {
		t.Error("'machine' should not be a stop word")
	}
	if isStopWord("learning") {
		t.Error("'learning' should not be a stop word")
	}
}

func TestSortByScore(t *testing.T) {
	results := []SearchResult{
		{Similarity: 0.5},
		{Similarity: 0.9},
		{Similarity: 0.3},
		{Similarity: 0.7},
	}

	sortByScore(results)

	for i := 1; i < len(results); i++ {
		if results[i].Similarity > results[i-1].Similarity {
			t.Errorf("results not sorted: %f > %f at index %d", results[i].Similarity, results[i-1].Similarity, i)
		}
	}
}
