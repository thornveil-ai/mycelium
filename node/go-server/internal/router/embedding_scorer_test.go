// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"context"
	"fmt"
	"math"
	"testing"
)

// mockEmbedder returns a deterministic embedding based on text length.
type mockEmbedder struct {
	dim     int
	failAll bool
}

func (m *mockEmbedder) Embed(_ context.Context, text string) ([]float64, error) {
	if m.failAll {
		return nil, fmt.Errorf("embedding unavailable")
	}
	vec := make([]float64, m.dim)
	// Simple deterministic embedding: use character values spread across dims
	for i, ch := range text {
		vec[i%m.dim] += float64(ch) / 256.0
	}
	// Normalize
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	if norm > 0 {
		for i := range vec {
			vec[i] /= norm
		}
	}
	return vec, nil
}

func TestNewEmbeddingScorer(t *testing.T) {	t.Parallel()

	scorer := NewEmbeddingScorer(nil)
	if scorer == nil {
		t.Fatal("NewEmbeddingScorer returned nil")
	}
	if scorer.IsReady() {
		t.Error("scorer should not be ready before initialization")
	}
}

func TestEmbeddingScorer_NilEmbedder_FallsBackToHeuristic(t *testing.T) {	t.Parallel()

	scorer := NewEmbeddingScorer(nil)
	c, score := scorer.ScoreComplexity("hello")
	if score != 0.0 {
		t.Errorf("expected score 0.0 for nil embedder, got %f", score)
	}
	// Should fall back to heuristic
	expected := ClassifyComplexity("hello")
	if c != expected {
		t.Errorf("expected heuristic complexity %s, got %s", expected, c)
	}
}

func TestEmbeddingScorer_FailingEmbedder_FallsBackToHeuristic(t *testing.T) {	t.Parallel()

	embedder := &mockEmbedder{dim: 32, failAll: true}
	scorer := NewEmbeddingScorer(embedder)

	// Initialize will fail to embed anchors, scorer stays in heuristic mode
	_ = scorer.Initialize(context.Background())
	if scorer.IsReady() {
		t.Error("scorer should not be ready when embedder fails")
	}

	c, score := scorer.ScoreComplexity("what is a goroutine")
	if score != 0.0 {
		t.Errorf("expected score 0.0 for failing embedder, got %f", score)
	}
	expected := ClassifyComplexity("what is a goroutine")
	if c != expected {
		t.Errorf("expected heuristic complexity %s, got %s", expected, c)
	}
}

func TestEmbeddingScorer_Initialize_Success(t *testing.T) {	t.Parallel()

	embedder := &mockEmbedder{dim: 32}
	scorer := NewEmbeddingScorer(embedder)

	err := scorer.Initialize(context.Background())
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if !scorer.IsReady() {
		t.Error("scorer should be ready after successful initialization")
	}
}

func TestEmbeddingScorer_ScoreComplexity_ReturnsValid(t *testing.T) {	t.Parallel()

	embedder := &mockEmbedder{dim: 32}
	scorer := NewEmbeddingScorer(embedder)

	err := scorer.Initialize(context.Background())
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	tests := []struct {
		query string
	}{
		{"hi"},
		{"what is Go"},
		{"how does garbage collection work"},
		{"implement a rate limiter with token bucket algorithm"},
		{"design a distributed consensus protocol with trade-offs"},
	}

	for _, tc := range tests {
		c, score := scorer.ScoreComplexity(tc.query)
		if c < ComplexityTrivial || c > ComplexityExpert {
			t.Errorf("ScoreComplexity(%q) returned invalid complexity %d", tc.query, c)
		}
		if score < 0 || score > 1.0 {
			t.Errorf("ScoreComplexity(%q) returned score %f outside [0, 1]", tc.query, score)
		}
	}
}

func TestCosineSimilarity_Identical(t *testing.T) {	t.Parallel()

	a := []float64{1, 0, 0}
	sim := cosineSimilarity(a, a)
	if math.Abs(sim-1.0) > 1e-9 {
		t.Errorf("cosineSimilarity(a, a) = %f, want 1.0", sim)
	}
}

func TestCosineSimilarity_Orthogonal(t *testing.T) {	t.Parallel()

	a := []float64{1, 0, 0}
	b := []float64{0, 1, 0}
	sim := cosineSimilarity(a, b)
	if math.Abs(sim) > 1e-9 {
		t.Errorf("cosineSimilarity(orthogonal) = %f, want 0.0", sim)
	}
}

func TestCosineSimilarity_Empty(t *testing.T) {	t.Parallel()

	sim := cosineSimilarity(nil, nil)
	if sim != 0.0 {
		t.Errorf("cosineSimilarity(nil, nil) = %f, want 0.0", sim)
	}
}

func TestCosineSimilarity_MismatchedLength(t *testing.T) {	t.Parallel()

	a := []float64{1, 0}
	b := []float64{1, 0, 0}
	sim := cosineSimilarity(a, b)
	if sim != 0.0 {
		t.Errorf("cosineSimilarity(mismatched) = %f, want 0.0", sim)
	}
}

func TestComplexityAnchors_AllLevelsPresent(t *testing.T) {	t.Parallel()

	expected := []QueryComplexity{
		ComplexityTrivial,
		ComplexitySimple,
		ComplexityModerate,
		ComplexityComplex,
		ComplexityExpert,
	}
	for _, c := range expected {
		if _, ok := complexityAnchors[c]; !ok {
			t.Errorf("missing anchor for complexity level %s", c)
		}
	}
}
