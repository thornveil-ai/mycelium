// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package cache provides caching functionality for the rigrun TUI application.
// This file implements semantic caching with cosine similarity for query matching.
package cache

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"sync"
	"time"
)

// ollamaHTTPClient is the shared HTTP client for Ollama embedding requests.
var ollamaHTTPClient = &http.Client{Timeout: 30 * time.Second}

// SemanticEntry represents a cached entry with its embedding vector.
type SemanticEntry struct {
	Query     string        `json:"query"`
	Response  string        `json:"response"`
	Embedding []float64     `json:"embedding"`
	Tier      string        `json:"tier"`
	CreatedAt time.Time     `json:"created_at"`
	ExpiresAt time.Time     `json:"expires_at"` // When entry expires
	TTL       time.Duration `json:"ttl"`        // TTL for this entry
}

// SemanticCache provides embedding-based similarity matching for query caching.
// It stores query-response pairs along with their embedding vectors and uses
// cosine similarity to find semantically similar queries.
type SemanticCache struct {
	entries     []*SemanticEntry
	mu          sync.RWMutex
	threshold   float64       // Minimum cosine similarity for a match (default 0.92)
	maxSize     int           // Maximum number of entries before eviction (default 500)
	stopCleanup chan struct{} // Channel to stop cleanup goroutine
}

// SemanticDefaultThreshold is the default similarity threshold for semantic matching.
// A value of 0.92 provides a good balance between hit rate and accuracy.
const SemanticDefaultThreshold = 0.92

// SemanticDefaultMaxSize is the default maximum number of entries in the semantic cache.
const SemanticDefaultMaxSize = 500

// EmbeddingDimension is the dimension of the placeholder hash-based embedding.
//
// LIMITATION: The current "embedding" implementation uses deterministic hash
// functions (FNV-based) to project query strings into a fixed-dimension vector
// space. This is NOT a true semantic embedding — it captures lexical/character
// similarity rather than meaning. Two semantically equivalent queries with
// different wording (e.g., "How to deploy?" vs "What are the deployment
// steps?") will produce distant vectors and miss the cache.
//
// TODO(semantic): Integrate a real embedding model (e.g., Ollama's
// nomic-embed-text, or OpenAI text-embedding-3-small via the cloud client)
// to generate true semantic vectors. The CosineSimilarity math and cache
// lookup logic can remain unchanged — only the embedding generation needs
// to be swapped. See the ollamaHTTPClient at the top of this file for the
// existing plumbing toward Ollama-based embeddings.
const EmbeddingDimension = 128

// TTL constants for semantic cache entries
const (
	// SemanticDefaultTTL is the default time-to-live for semantic cache entries (1 hour)
	SemanticDefaultTTL = 1 * time.Hour
	// SemanticSecurityTTL is the TTL for security-sensitive queries (5 minutes)
	SemanticSecurityTTL = 5 * time.Minute
	// SemanticStaticTTL is the TTL for static content that rarely changes (24 hours)
	SemanticStaticTTL = 24 * time.Hour
)

// NewSemanticCache creates a new semantic cache with the given threshold and max size.
// If threshold <= 0, SemanticDefaultThreshold (0.92) is used.
// If maxSize <= 0, SemanticDefaultMaxSize (500) is used.
func NewSemanticCache(threshold float64, maxSize int) *SemanticCache {
	if threshold <= 0 {
		threshold = SemanticDefaultThreshold
	}
	if maxSize <= 0 {
		maxSize = SemanticDefaultMaxSize
	}

	// Clamp threshold to valid range
	if threshold > 1.0 {
		threshold = 1.0
	}

	return &SemanticCache{
		entries:   make([]*SemanticEntry, 0, maxSize),
		threshold: threshold,
		maxSize:   maxSize,
	}
}

// CosineSimilarity computes the cosine similarity between two embedding vectors.
// Returns a value between -1 and 1, where 1 means identical direction,
// 0 means orthogonal, and -1 means opposite direction.
// Returns 0 if either vector has zero magnitude or if lengths don't match.
func CosineSimilarity(a, b []float64) float64 {
	if len(a) != len(b) {
		return 0.0
	}

	if len(a) == 0 {
		return 0.0
	}

	var dotProduct float64
	var normA float64
	var normB float64

	for i := 0; i < len(a); i++ {
		dotProduct += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}

	magnitude := math.Sqrt(normA * normB)

	if magnitude == 0.0 {
		return 0.0
	}

	return dotProduct / magnitude
}

// highMatchThreshold defines the similarity score for early termination.
// When a match exceeds this threshold, we consider it good enough and stop searching.
const highMatchThreshold = 0.95

// FindSimilar searches for the most similar entry above the threshold.
// Returns the entry, similarity score, and a boolean indicating if a match was found.
// If no match is found above threshold, returns (nil, 0, false).
// Expired entries are skipped and will be cleaned up by the background goroutine.
// PERFORMANCE: Uses early termination for very high similarity matches (>0.95).
func (c *SemanticCache) FindSimilar(embedding []float64) (*SemanticEntry, float64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if len(c.entries) == 0 {
		return nil, 0, false
	}

	now := time.Now()
	var bestEntry *SemanticEntry
	var bestSimilarity float64 = c.threshold

	for _, entry := range c.entries {
		// Skip expired entries
		if now.After(entry.ExpiresAt) {
			continue
		}

		if len(entry.Embedding) != len(embedding) {
			continue
		}

		similarity := CosineSimilarity(embedding, entry.Embedding)

		if similarity > bestSimilarity {
			bestSimilarity = similarity
			bestEntry = entry

			// PERFORMANCE: Early termination for very high similarity matches.
			// If we find a near-perfect match, no need to continue searching.
			if similarity > highMatchThreshold {
				break
			}
		}
	}

	if bestEntry == nil {
		return nil, 0, false
	}

	return bestEntry, bestSimilarity, true
}

// Add adds a new entry to the cache with default TTL.
// If the cache is at max size, the oldest entry is evicted.
func (c *SemanticCache) Add(query, response, tier string, embedding []float64) {
	c.AddWithTTL(query, response, tier, embedding, SemanticDefaultTTL)
}

// AddWithTTL adds a new entry to the cache with a specified TTL.
// If the cache is at max size, the oldest entry is evicted.
func (c *SemanticCache) AddWithTTL(query, response, tier string, embedding []float64, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	entry := &SemanticEntry{
		Query:     query,
		Response:  response,
		Embedding: embedding,
		Tier:      tier,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
		TTL:       ttl,
	}

	// Evict oldest if at max size
	if len(c.entries) >= c.maxSize {
		// Remove first (oldest) entry
		c.entries = c.entries[1:]
	}

	c.entries = append(c.entries, entry)
}

// Len returns the number of entries in the cache.
func (c *SemanticCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Clear removes all entries from the cache.
func (c *SemanticCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make([]*SemanticEntry, 0, c.maxSize)
}

// SetThreshold sets the similarity threshold.
// The threshold is clamped to the range [0.0, 1.0].
func (c *SemanticCache) SetThreshold(t float64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if t < 0.0 {
		t = 0.0
	} else if t > 1.0 {
		t = 1.0
	}
	c.threshold = t
}

// Threshold returns the current similarity threshold.
func (c *SemanticCache) Threshold() float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.threshold
}

// Entries returns a copy of all entries (for serialization/testing).
func (c *SemanticCache) Entries() []*SemanticEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*SemanticEntry, len(c.entries))
	copy(result, c.entries)
	return result
}

// IsExpired returns true if the entry has expired.
func (e *SemanticEntry) IsExpired() bool {
	return time.Now().After(e.ExpiresAt)
}

// removeExpired removes all expired entries from the cache.
// This method is called by the cleanup goroutine.
func (c *SemanticCache) removeExpired() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	removed := 0
	validEntries := make([]*SemanticEntry, 0, len(c.entries))

	for _, entry := range c.entries {
		if now.After(entry.ExpiresAt) {
			removed++
		} else {
			validEntries = append(validEntries, entry)
		}
	}

	c.entries = validEntries
	return removed
}

// StartCleanup starts a background goroutine that periodically removes expired entries.
// The cleanup runs at the specified interval. Call StopCleanup to stop the goroutine.
func (c *SemanticCache) StartCleanup(interval time.Duration) {
	c.mu.Lock()
	if c.stopCleanup != nil {
		c.mu.Unlock()
		return // Already running
	}
	c.stopCleanup = make(chan struct{})
	c.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				c.removeExpired()
			case <-c.stopCleanup:
				return
			}
		}
	}()
}

// StopCleanup stops the background cleanup goroutine.
func (c *SemanticCache) StopCleanup() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.stopCleanup != nil {
		close(c.stopCleanup)
		c.stopCleanup = nil
	}
}

// GetSemanticTTLForTier returns the appropriate TTL for a given tier in semantic cache.
// - "security" tier: SemanticSecurityTTL (5 minutes)
// - "static" tier: SemanticStaticTTL (24 hours)
// - Default: SemanticDefaultTTL (1 hour)
func GetSemanticTTLForTier(tier string) time.Duration {
	switch tier {
	case "security":
		return SemanticSecurityTTL
	case "static":
		return SemanticStaticTTL
	default:
		return SemanticDefaultTTL
	}
}

// EmbeddingFunc is a function type that generates embeddings for text.
// It takes a text string and returns an embedding vector or an error.
type EmbeddingFunc func(text string) ([]float64, error)

// EmbeddingProvider is an interface for embedding generation.
// Implementations should generate embedding vectors for the given text.
type EmbeddingProvider interface {
	// Embed generates an embedding vector for the given text.
	Embed(text string) ([]float64, error)

	// Name returns the provider name for logging/config.
	Name() string
}

// EmbeddingProviderConfig holds configuration for selecting embedding providers.
type EmbeddingProviderConfig struct {
	// Provider selects the embedding provider: "ollama", "hash" (test-only).
	// Default: "hash" (will use SimpleHashEmbedding as fallback).
	Provider string `json:"provider" toml:"provider"`

	// Model is the model name for the selected provider (e.g., "nomic-embed-text").
	Model string `json:"model" toml:"model"`

	// OllamaURL is the Ollama API base URL (default: "http://localhost:11434").
	OllamaURL string `json:"ollama_url" toml:"ollama_url"`
}

// hashEmbeddingProvider wraps SimpleHashEmbedding as an EmbeddingProvider.
// WARNING: Test-only. Do not use in production.
type hashEmbeddingProvider struct{}

func (h *hashEmbeddingProvider) Embed(text string) ([]float64, error) {
	return SimpleHashEmbedding(text)
}

func (h *hashEmbeddingProvider) Name() string {
	return "hash (test-only)"
}

// NewHashEmbeddingProvider returns a test-only hash-based embedding provider.
// WARNING: Produces low-quality embeddings. Use OllamaEmbeddingProvider for production.
func NewHashEmbeddingProvider() EmbeddingProvider {
	return &hashEmbeddingProvider{}
}

// OllamaEmbeddingProvider generates embeddings using the local Ollama API.
type OllamaEmbeddingProvider struct {
	baseURL string
	model   string
}

// NewOllamaEmbeddingProvider creates an embedding provider that calls the Ollama API.
// model should be an embedding model like "nomic-embed-text" or "all-minilm".
func NewOllamaEmbeddingProvider(baseURL, model string) *OllamaEmbeddingProvider {
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}
	if model == "" {
		model = "nomic-embed-text"
	}
	return &OllamaEmbeddingProvider{baseURL: baseURL, model: model}
}

// Embed calls the Ollama /api/embeddings endpoint.
func (o *OllamaEmbeddingProvider) Embed(text string) ([]float64, error) {
	// Prepare request body
	reqBody := struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
	}{
		Model:  o.model,
		Prompt: text,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal embedding request: %w", err)
	}

	resp, err := ollamaHTTPClient.Post(o.baseURL+"/api/embeddings", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("ollama embedding request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("ollama embedding API returned status %d", resp.StatusCode)
	}

	var result struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode ollama embedding response: %w", err)
	}

	return result.Embedding, nil
}

// Name returns "ollama".
func (o *OllamaEmbeddingProvider) Name() string {
	return "ollama:" + o.model
}

// NewEmbeddingProvider creates an EmbeddingProvider based on configuration.
// Falls back to hash-based provider if the requested provider is unavailable.
func NewEmbeddingProvider(cfg EmbeddingProviderConfig) EmbeddingProvider {
	switch cfg.Provider {
	case "ollama":
		return NewOllamaEmbeddingProvider(cfg.OllamaURL, cfg.Model)
	default:
		return NewHashEmbeddingProvider()
	}
}

// SimpleHashEmbedding creates a basic embedding from text using hashing.
// WARNING: This is a TEST-ONLY implementation that produces low-quality embeddings.
// For production use, configure an OllamaEmbeddingProvider with a real embedding model.
//
// The function generates a 128-dimensional vector by:
// 1. Hashing overlapping character n-grams
// 2. Using the hash values to populate vector dimensions
// 3. Normalizing the result to unit length
func SimpleHashEmbedding(text string) ([]float64, error) {
	embedding := make([]float64, EmbeddingDimension)

	if len(text) == 0 {
		return embedding, nil
	}

	// Use character n-grams with hashing to populate the embedding
	ngramSize := 3
	for i := 0; i <= len(text)-ngramSize; i++ {
		ngram := text[i : i+ngramSize]
		h := fnv.New64a()
		h.Write([]byte(ngram))
		hash := h.Sum64()

		// Use hash to determine which dimension and add contribution
		dim := int(hash % uint64(EmbeddingDimension))
		// Use upper bits for the value, scaled to [-1, 1]
		value := float64(int64(hash>>32)) / float64(1<<31)
		embedding[dim] += value
	}

	// Also hash individual words for better coverage
	wordStart := 0
	for i := 0; i <= len(text); i++ {
		if i == len(text) || text[i] == ' ' || text[i] == '\t' || text[i] == '\n' {
			if i > wordStart {
				word := text[wordStart:i]
				h := fnv.New64a()
				h.Write([]byte(word))
				hash := h.Sum64()

				dim := int(hash % uint64(EmbeddingDimension))
				value := float64(int64(hash>>32)) / float64(1<<31)
				embedding[dim] += value * 2.0 // Words get more weight
			}
			wordStart = i + 1
		}
	}

	// Normalize to unit length
	normalize(embedding)

	return embedding, nil
}

// normalize normalizes a vector to unit length (L2 normalization).
func normalize(v []float64) {
	var magnitude float64
	for _, x := range v {
		magnitude += x * x
	}
	magnitude = math.Sqrt(magnitude)

	if magnitude > 0 {
		for i := range v {
			v[i] /= magnitude
		}
	}
}
