// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package memory provides vector-based semantic memory for conversations.
package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
)

// =============================================================================
// EMBEDDING CONFIGURATION
// =============================================================================

// EmbeddingConfig holds configuration for the embedding service.
type EmbeddingConfig struct {
	// Model is the Ollama embedding model to use (default: "nomic-embed-text").
	Model string

	// BatchSize is the maximum number of texts to embed in parallel (default: 32).
	BatchSize int

	// MaxConcurrent is the maximum number of concurrent embedding requests (default: 4).
	MaxConcurrent int

	// CacheTTL is how long cached embeddings remain valid (default: 1 hour).
	CacheTTL time.Duration

	// Dimensions is the expected embedding vector dimension (default: 768).
	Dimensions int
}

// DefaultEmbeddingConfig returns the default embedding configuration.
func DefaultEmbeddingConfig() *EmbeddingConfig {
	return &EmbeddingConfig{
		Model:         "nomic-embed-text",
		BatchSize:     32,
		MaxConcurrent: 4,
		CacheTTL:      1 * time.Hour,
		Dimensions:    768,
	}
}

// =============================================================================
// EMBEDDING SERVICE
// =============================================================================

// cachedEmbedding stores a cached embedding with expiry.
type cachedEmbedding struct {
	Embedding []float64
	ExpiresAt time.Time
}

// EmbeddingGenerator is the interface for generating embeddings.
// This allows mocking in tests without requiring a running Ollama server.
type EmbeddingGenerator interface {
	GenerateEmbedding(ctx context.Context, model string, text string) ([]float64, error)
	ModelExists(ctx context.Context, model string) bool
}

// EmbeddingService wraps an Ollama client to provide embedding generation
// with caching and concurrency control.
type EmbeddingService struct {
	client    EmbeddingGenerator
	config    *EmbeddingConfig
	cache     map[string]cachedEmbedding
	cacheMu   sync.RWMutex
	semaphore chan struct{}
}

// NewEmbeddingService creates a new EmbeddingService wrapping a backend.
// The backend must implement GenerateEmbedding and ModelExists (any
// backend.InferenceBackend satisfies EmbeddingGenerator).
func NewEmbeddingService(b backend.InferenceBackend, config *EmbeddingConfig) *EmbeddingService {
	if config == nil {
		config = DefaultEmbeddingConfig()
	}
	return newEmbeddingServiceInternal(b, config)
}

// NewEmbeddingServiceWithGenerator creates a new EmbeddingService with a custom generator.
// This is useful for testing with mock generators.
func NewEmbeddingServiceWithGenerator(generator EmbeddingGenerator, config *EmbeddingConfig) *EmbeddingService {
	if config == nil {
		config = DefaultEmbeddingConfig()
	}
	return newEmbeddingServiceInternal(generator, config)
}

func newEmbeddingServiceInternal(client EmbeddingGenerator, config *EmbeddingConfig) *EmbeddingService {
	return &EmbeddingService{
		client:    client,
		config:    config,
		cache:     make(map[string]cachedEmbedding),
		semaphore: make(chan struct{}, config.MaxConcurrent),
	}
}

// Embed generates an embedding vector for the given text.
// It checks the cache first, then falls back to the Ollama client.
func (s *EmbeddingService) Embed(ctx context.Context, text string) ([]float64, error) {
	if text == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}

	// Generate cache key from text hash
	cacheKey := hashText(text)

	// Check cache first
	s.cacheMu.RLock()
	if cached, ok := s.cache[cacheKey]; ok {
		if time.Now().Before(cached.ExpiresAt) {
			s.cacheMu.RUnlock()
			return cached.Embedding, nil
		}
	}
	s.cacheMu.RUnlock()

	// Acquire semaphore for concurrency control
	select {
	case s.semaphore <- struct{}{}:
		defer func() { <-s.semaphore }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// Generate embedding via client
	embedding, err := s.client.GenerateEmbedding(ctx, s.config.Model, text)
	if err != nil {
		return nil, fmt.Errorf("embedding generation failed: %w", err)
	}

	// Validate dimensions
	if len(embedding) != s.config.Dimensions {
		return nil, fmt.Errorf("unexpected embedding dimensions: got %d, expected %d", len(embedding), s.config.Dimensions)
	}

	// Cache the result (with size bound to prevent unbounded memory growth)
	s.cacheMu.Lock()
	// Evict expired entries if cache exceeds 1000 entries
	const maxCacheEntries = 1000
	if len(s.cache) >= maxCacheEntries {
		now := time.Now()
		for k, v := range s.cache {
			if now.After(v.ExpiresAt) {
				delete(s.cache, k)
			}
		}
		// If still over limit after evicting expired, drop oldest half
		if len(s.cache) >= maxCacheEntries {
			count := 0
			for k := range s.cache {
				if count >= len(s.cache)/2 {
					break
				}
				delete(s.cache, k)
				count++
			}
		}
	}
	s.cache[cacheKey] = cachedEmbedding{
		Embedding: embedding,
		ExpiresAt: time.Now().Add(s.config.CacheTTL),
	}
	s.cacheMu.Unlock()

	return embedding, nil
}

// EmbedBatch generates embeddings for multiple texts in parallel.
func (s *EmbeddingService) EmbedBatch(ctx context.Context, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return [][]float64{}, nil
	}

	results := make([][]float64, len(texts))
	errors := make([]error, len(texts))
	var wg sync.WaitGroup

	for i, text := range texts {
		wg.Add(1)
		go func(idx int, t string) {
			defer wg.Done()
			embedding, err := s.Embed(ctx, t)
			results[idx] = embedding
			errors[idx] = err
		}(i, text)
	}

	wg.Wait()

	// Return first error encountered
	for i, err := range errors {
		if err != nil {
			return nil, fmt.Errorf("batch embedding failed at index %d: %w", i, err)
		}
	}

	return results, nil
}

// embeddingModelFallbacks lists alternative embedding models to try if the
// configured model isn't available. Order matters: best quality first.
var embeddingModelFallbacks = []struct {
	name       string
	dimensions int
}{
	{"nomic-embed-text", 768},
	{"mxbai-embed-large", 1024},
	{"all-minilm", 384},
	{"snowflake-arctic-embed", 1024},
}

// EnsureModel checks if the embedding model is available via the client.
// If the configured model is missing, it tries known fallback embedding models.
// IMPORTANT: Only falls back to models with the SAME dimensionality to avoid
// corrupting existing stored vectors. If no same-dimension fallback is available,
// tries any available embedding model (new vectors will be incompatible with old ones,
// but this is better than failing entirely — the vector store will rebuild over time).
func (s *EmbeddingService) EnsureModel(ctx context.Context) error {
	if s.client.ModelExists(ctx, s.config.Model) {
		return nil
	}
	// First pass: try fallback models with the SAME dimensions (safe for existing vectors)
	for _, fb := range embeddingModelFallbacks {
		if fb.name == s.config.Model {
			continue
		}
		if fb.dimensions == s.config.Dimensions && s.client.ModelExists(ctx, fb.name) {
			log.Printf("[embedding] fallback to %s (same %d-dim, compatible with stored vectors)", fb.name, fb.dimensions)
			s.config.Model = fb.name
			return nil
		}
	}
	// Second pass: try ANY available embedding model (dimension mismatch warning)
	for _, fb := range embeddingModelFallbacks {
		if fb.name == s.config.Model {
			continue
		}
		if s.client.ModelExists(ctx, fb.name) {
			log.Printf("[embedding] WARNING: falling back to %s (%d-dim) — stored vectors are %d-dim and will be incompatible until re-indexed",
				fb.name, fb.dimensions, s.config.Dimensions)
			s.config.Model = fb.name
			s.config.Dimensions = fb.dimensions
			return nil
		}
	}
	return fmt.Errorf("no embedding model found; please run: ollama pull nomic-embed-text")
}

// hashText creates a SHA-256 hash of the text for use as a cache key.
func hashText(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}
