// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"context"
	"fmt"
	"math"
	"testing"
)

// =============================================================================
// MOCK EMBEDDING GENERATOR
// =============================================================================

// mockEmbeddingGenerator returns deterministic embeddings for testing.
type mockEmbeddingGenerator struct {
	dimensions int
	callCount  int
	shouldFail bool
	modelName  string
}

func (m *mockEmbeddingGenerator) GenerateEmbedding(_ context.Context, model string, text string) ([]float64, error) {
	m.callCount++
	if m.shouldFail {
		return nil, fmt.Errorf("mock embedding error")
	}

	// Generate deterministic embedding based on text hash
	embedding := make([]float64, m.dimensions)
	for i := range embedding {
		// Simple deterministic value based on text and index
		val := float64(i+1) / float64(m.dimensions)
		for _, r := range text {
			val += float64(r) * 0.0001
		}
		embedding[i] = math.Sin(val)
	}
	return embedding, nil
}

func (m *mockEmbeddingGenerator) ModelExists(_ context.Context, model string) bool {
	return model == m.modelName
}

// =============================================================================
// TESTS
// =============================================================================

func TestDefaultEmbeddingConfig(t *testing.T) {
	config := DefaultEmbeddingConfig()

	if config.Model != "nomic-embed-text" {
		t.Errorf("expected model 'nomic-embed-text', got %q", config.Model)
	}
	if config.BatchSize != 32 {
		t.Errorf("expected batch size 32, got %d", config.BatchSize)
	}
	if config.MaxConcurrent != 4 {
		t.Errorf("expected max concurrent 4, got %d", config.MaxConcurrent)
	}
	if config.Dimensions != 768 {
		t.Errorf("expected dimensions 768, got %d", config.Dimensions)
	}
}

func TestEmbed_Basic(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	config := DefaultEmbeddingConfig()
	svc := NewEmbeddingServiceWithGenerator(mock, config)

	ctx := context.Background()
	embedding, err := svc.Embed(ctx, "hello world")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(embedding) != 768 {
		t.Errorf("expected 768 dimensions, got %d", len(embedding))
	}
	if mock.callCount != 1 {
		t.Errorf("expected 1 call, got %d", mock.callCount)
	}
}

func TestEmbed_EmptyText(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	_, err := svc.Embed(context.Background(), "")
	if err == nil {
		t.Fatal("expected error for empty text")
	}
}

func TestEmbed_CacheBehavior(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	ctx := context.Background()

	// First call should hit the generator
	_, err := svc.Embed(ctx, "test text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mock.callCount != 1 {
		t.Errorf("expected 1 call, got %d", mock.callCount)
	}

	// Second call with same text should use cache
	_, err = svc.Embed(ctx, "test text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mock.callCount != 1 {
		t.Errorf("expected 1 call (cached), got %d", mock.callCount)
	}

	// Different text should make a new call
	_, err = svc.Embed(ctx, "different text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mock.callCount != 2 {
		t.Errorf("expected 2 calls, got %d", mock.callCount)
	}
}

func TestEmbed_DimensionValidation(t *testing.T) {
	// Generator returns wrong number of dimensions
	mock := &mockEmbeddingGenerator{dimensions: 384, modelName: "nomic-embed-text"}
	config := DefaultEmbeddingConfig()
	config.Dimensions = 768 // Expect 768 but mock returns 384
	svc := NewEmbeddingServiceWithGenerator(mock, config)

	_, err := svc.Embed(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected dimension mismatch error")
	}
}

func TestEmbed_GeneratorError(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, shouldFail: true, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	_, err := svc.Embed(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected error from failed generator")
	}
}

func TestEmbedBatch(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	texts := []string{"hello", "world", "foo"}
	results, err := svc.EmbedBatch(context.Background(), texts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 3 {
		t.Errorf("expected 3 results, got %d", len(results))
	}
}

func TestEmbedBatch_Empty(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	results, err := svc.EmbedBatch(context.Background(), []string{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestEnsureModel_Exists(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "nomic-embed-text"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	err := svc.EnsureModel(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureModel_NotFound(t *testing.T) {
	mock := &mockEmbeddingGenerator{dimensions: 768, modelName: "different-model"}
	svc := NewEmbeddingServiceWithGenerator(mock, DefaultEmbeddingConfig())

	err := svc.EnsureModel(context.Background())
	if err == nil {
		t.Fatal("expected error for missing model")
	}
}
