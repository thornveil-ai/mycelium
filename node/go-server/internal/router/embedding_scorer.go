// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"context"
	"math"
	"sync"
	"time"
)

// EmbeddingScorer uses cosine similarity against reference complexity anchors
// to classify query complexity. Falls back to the heuristic ClassifyComplexity
// when the embedding service is unavailable.
type EmbeddingScorer struct {
	embedder Embedder
	anchors  map[QueryComplexity][]float64 // pre-embedded anchor vectors
	mu       sync.RWMutex
	ready    bool
}

// Embedder is the interface for generating embedding vectors.
// Satisfied by memory.EmbeddingService.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float64, error)
}

// complexityAnchors maps each complexity level to representative queries.
// These are embedded once at initialization and used for cosine scoring.
var complexityAnchors = map[QueryComplexity][]string{
	ComplexityTrivial: {
		"hi",
		"hello",
		"thanks",
		"yes",
		"no",
		"ok",
	},
	ComplexitySimple: {
		"what is a goroutine",
		"list the http status codes",
		"where is the main function",
		"how do I print hello world",
	},
	ComplexityModerate: {
		"how does garbage collection work in Go",
		"why does my server return 502 errors",
		"compare slices and arrays in Go",
		"debug this connection timeout issue",
	},
	ComplexityComplex: {
		"explain how the Go scheduler multiplexes goroutines onto OS threads",
		"implement a concurrent rate limiter with token bucket algorithm",
		"refactor this monolithic handler into clean architecture layers",
		"review this authentication middleware for security vulnerabilities",
	},
	ComplexityExpert: {
		"design a distributed consensus protocol for our microservices with trade-offs between consistency and availability",
		"architect a real-time event sourcing system with CQRS pattern considering pros and cons of each approach",
		"should I use gRPC or REST for inter-service communication given our latency and throughput requirements",
		"design pattern for handling distributed transactions across multiple databases with eventual consistency",
	},
}

// NewEmbeddingScorer creates a new scorer. Call Initialize() to pre-embed anchors.
func NewEmbeddingScorer(embedder Embedder) *EmbeddingScorer {
	return &EmbeddingScorer{
		embedder: embedder,
		anchors:  make(map[QueryComplexity][]float64),
	}
}

// Initialize pre-embeds the complexity anchor texts. This should be called
// once during startup. If it fails, the scorer falls back to heuristic mode.
func (s *EmbeddingScorer) Initialize(ctx context.Context) error {
	if s.embedder == nil {
		return nil // no embedder, heuristic fallback
	}

	anchors := make(map[QueryComplexity][]float64)

	for complexity, texts := range complexityAnchors {
		// Embed each anchor text and average the vectors to get a centroid.
		var centroid []float64
		count := 0
		for _, text := range texts {
			vec, err := s.embedder.Embed(ctx, text)
			if err != nil {
				continue // skip failed embeddings
			}
			if centroid == nil {
				centroid = make([]float64, len(vec))
			}
			if len(vec) == len(centroid) {
				for i := range vec {
					centroid[i] += vec[i]
				}
				count++
			}
		}
		if count == 0 {
			return nil // can't embed anchors; stay in heuristic mode
		}
		// Average
		for i := range centroid {
			centroid[i] /= float64(count)
		}
		anchors[complexity] = centroid
	}

	s.mu.Lock()
	s.anchors = anchors
	s.ready = true
	s.mu.Unlock()

	return nil
}

// IsReady returns true if the embedding anchors have been initialized.
func (s *EmbeddingScorer) IsReady() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ready
}

// ScoreComplexity returns a complexity score using embeddings.
// Falls back to the heuristic classifier if embeddings are unavailable.
func (s *EmbeddingScorer) ScoreComplexity(query string) (QueryComplexity, float64) {
	s.mu.RLock()
	ready := s.ready
	anchors := s.anchors
	s.mu.RUnlock()

	if !ready || s.embedder == nil {
		// Fallback to heuristic
		c := ClassifyComplexity(query)
		return c, 0.0
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	queryVec, err := s.embedder.Embed(ctx, query)
	if err != nil {
		c := ClassifyComplexity(query)
		return c, 0.0
	}

	// Find best matching complexity level by cosine similarity
	bestComplexity := ComplexityTrivial
	bestScore := -1.0

	for complexity, anchorVec := range anchors {
		sim := cosineSimilarity(queryVec, anchorVec)
		if sim > bestScore {
			bestScore = sim
			bestComplexity = complexity
		}
	}

	return bestComplexity, bestScore
}

// cosineSimilarity computes cosine similarity between two vectors.
// Returns 0 for empty or mismatched-length vectors.
func cosineSimilarity(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0.0
	}

	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}

	mag := math.Sqrt(normA * normB)
	if mag == 0 {
		return 0.0
	}

	return dot / mag
}
