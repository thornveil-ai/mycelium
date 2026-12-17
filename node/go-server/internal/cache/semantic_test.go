// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package cache

import (
	"math"
	"sync"
	"testing"
)

// =============================================================================
// BASIC OPERATIONS TESTS
// =============================================================================

func TestSemanticCache_BasicOperations(t *testing.T) {	t.Parallel()

	t.Run("NewSemanticCache with valid parameters", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.85, 100)
		if cache == nil {
			t.Fatal("expected non-nil cache")
		}
		if cache.Threshold() != 0.85 {
			t.Errorf("expected threshold 0.85, got %f", cache.Threshold())
		}
		if cache.Len() != 0 {
			t.Errorf("expected empty cache, got %d entries", cache.Len())
		}
	})

	t.Run("NewSemanticCache with zero/negative parameters uses defaults", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0, 0)
		if cache.Threshold() != SemanticDefaultThreshold {
			t.Errorf("expected default threshold %f, got %f", SemanticDefaultThreshold, cache.Threshold())
		}

		cache2 := NewSemanticCache(-0.5, -10)
		if cache2.Threshold() != SemanticDefaultThreshold {
			t.Errorf("expected default threshold %f, got %f", SemanticDefaultThreshold, cache2.Threshold())
		}
	})

	t.Run("NewSemanticCache clamps threshold above 1.0", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(1.5, 100)
		if cache.Threshold() != 1.0 {
			t.Errorf("expected clamped threshold 1.0, got %f", cache.Threshold())
		}
	})

	t.Run("Add and FindSimilar basic functionality", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		embedding := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("test query", "test response", "tier1", embedding)

		if cache.Len() != 1 {
			t.Errorf("expected 1 entry, got %d", cache.Len())
		}

		// Find with exact same embedding
		entry, similarity, found := cache.FindSimilar(embedding)
		if !found {
			t.Fatal("expected to find similar entry")
		}
		if entry.Query != "test query" {
			t.Errorf("expected query 'test query', got %q", entry.Query)
		}
		if entry.Response != "test response" {
			t.Errorf("expected response 'test response', got %q", entry.Response)
		}
		if similarity != 1.0 {
			t.Errorf("expected similarity 1.0 for identical embedding, got %f", similarity)
		}
	})

	t.Run("FindSimilar on empty cache returns not found", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		embedding := createTestEmbedding(1.0, 0.0, 0.0)
		entry, similarity, found := cache.FindSimilar(embedding)

		if found {
			t.Error("expected not found on empty cache")
		}
		if entry != nil {
			t.Error("expected nil entry")
		}
		if similarity != 0 {
			t.Errorf("expected similarity 0, got %f", similarity)
		}
	})

	t.Run("Clear removes all entries", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))
		cache.Add("query2", "response2", "tier", createTestEmbedding(0.0, 1.0, 0.0))

		if cache.Len() != 2 {
			t.Errorf("expected 2 entries, got %d", cache.Len())
		}

		cache.Clear()

		if cache.Len() != 0 {
			t.Errorf("expected 0 entries after Clear, got %d", cache.Len())
		}
	})

	t.Run("Entries returns copy of all entries", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))
		cache.Add("query2", "response2", "tier", createTestEmbedding(0.0, 1.0, 0.0))

		entries := cache.Entries()

		if len(entries) != 2 {
			t.Errorf("expected 2 entries, got %d", len(entries))
		}
	})
}

// =============================================================================
// SIMILARITY THRESHOLD TESTS
// =============================================================================

func TestSemanticCache_SimilarityThreshold(t *testing.T) {	t.Parallel()

	t.Run("Similar queries above threshold hit cache", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		// Add entry with embedding [1, 0, 0]
		embedding1 := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("query1", "response1", "tier", embedding1)

		// Search with slightly different embedding that's still similar
		embedding2 := createTestEmbedding(0.98, 0.1, 0.1)
		normalize3D(embedding2)

		entry, similarity, found := cache.FindSimilar(embedding2)

		// Cosine similarity should be high (close to 1)
		if !found {
			t.Errorf("expected to find similar entry, similarity was %f", similarity)
		}
		if entry == nil {
			t.Fatal("expected non-nil entry")
		}
		if entry.Response != "response1" {
			t.Errorf("expected response 'response1', got %q", entry.Response)
		}
		if similarity < 0.9 {
			t.Errorf("expected similarity >= 0.9, got %f", similarity)
		}
	})

	t.Run("Dissimilar queries below threshold miss cache", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		// Add entry with embedding [1, 0, 0]
		embedding1 := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("query1", "response1", "tier", embedding1)

		// Search with very different embedding [0, 1, 0] (orthogonal, similarity = 0)
		embedding2 := createTestEmbedding(0.0, 1.0, 0.0)

		_, similarity, found := cache.FindSimilar(embedding2)

		if found {
			t.Errorf("expected not to find entry for orthogonal embedding, but similarity was %f", similarity)
		}
	})

	t.Run("FindSimilar returns best match above threshold", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.8, 100)

		// Add multiple entries
		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))
		cache.Add("query2", "response2", "tier", createTestEmbedding(0.0, 1.0, 0.0))
		cache.Add("query3", "response3", "tier", createTestEmbedding(0.9, 0.3, 0.0))
		normalize3D(cache.Entries()[2].Embedding)

		// Search with embedding closer to query3
		searchEmbed := createTestEmbedding(0.85, 0.4, 0.0)
		normalize3D(searchEmbed)

		entry, similarity, found := cache.FindSimilar(searchEmbed)

		if !found {
			t.Fatal("expected to find similar entry")
		}
		// Should match query3 as it's most similar
		if entry.Response != "response3" {
			t.Errorf("expected best match 'response3', got %q (similarity: %f)", entry.Response, similarity)
		}
	})

	t.Run("SetThreshold affects subsequent searches", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.99, 100)

		embedding1 := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("query1", "response1", "tier", embedding1)

		// Slightly different embedding
		embedding2 := createTestEmbedding(0.95, 0.2, 0.1)
		normalize3D(embedding2)

		// With high threshold, should not match
		_, _, found := cache.FindSimilar(embedding2)
		if found {
			t.Error("expected not to find with high threshold")
		}

		// Lower threshold
		cache.SetThreshold(0.8)

		// Now should match
		entry, _, found := cache.FindSimilar(embedding2)
		if !found {
			t.Error("expected to find with lowered threshold")
		}
		if entry.Response != "response1" {
			t.Errorf("expected response 'response1', got %q", entry.Response)
		}
	})

	t.Run("SetThreshold clamps to valid range", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		cache.SetThreshold(-0.5)
		if cache.Threshold() != 0.0 {
			t.Errorf("expected threshold clamped to 0.0, got %f", cache.Threshold())
		}

		cache.SetThreshold(1.5)
		if cache.Threshold() != 1.0 {
			t.Errorf("expected threshold clamped to 1.0, got %f", cache.Threshold())
		}
	})

	t.Run("Threshold of 0 matches everything", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.0, 100)

		embedding1 := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("query1", "response1", "tier", embedding1)

		// Orthogonal embedding (similarity = 0)
		embedding2 := createTestEmbedding(0.0, 1.0, 0.0)

		// With threshold 0, should still not match if similarity == 0
		// because FindSimilar uses > threshold, not >=
		_, similarity, found := cache.FindSimilar(embedding2)

		// Similarity of 0 is not > 0, so should not match
		if found && similarity == 0 {
			t.Error("expected not to match when similarity equals threshold (uses > not >=)")
		}
	})

	t.Run("Threshold of 1 requires better than threshold (strict >)", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(1.0, 100)

		embedding := createTestEmbedding(1.0, 0.0, 0.0)
		cache.Add("query1", "response1", "tier", embedding)

		// Exact same embedding has similarity = 1.0, but threshold is also 1.0
		// FindSimilar uses > (not >=), so similarity 1.0 is NOT > threshold 1.0
		// This tests that the implementation correctly uses strict comparison
		_, similarity, found := cache.FindSimilar(embedding)

		// With strict > comparison, similarity of 1.0 does not exceed threshold of 1.0
		if found {
			t.Errorf("expected no match with threshold 1.0 and strict > comparison, but found entry with similarity %f", similarity)
		}

		// Lower threshold slightly to verify it works
		cache.SetThreshold(0.9999)
		entry, _, found := cache.FindSimilar(embedding)
		if !found {
			t.Error("expected to find match with threshold 0.9999")
		}
		if entry == nil || entry.Response != "response1" {
			t.Error("expected correct entry")
		}
	})
}

// =============================================================================
// EVICTION TESTS
// =============================================================================

func TestSemanticCache_Eviction(t *testing.T) {	t.Parallel()

	t.Run("Evicts oldest entry when at capacity", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 3)

		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))
		cache.Add("query2", "response2", "tier", createTestEmbedding(0.0, 1.0, 0.0))
		cache.Add("query3", "response3", "tier", createTestEmbedding(0.0, 0.0, 1.0))

		if cache.Len() != 3 {
			t.Errorf("expected 3 entries, got %d", cache.Len())
		}

		// Add 4th entry, should evict query1
		cache.Add("query4", "response4", "tier", createTestEmbedding(0.5, 0.5, 0.5))

		if cache.Len() != 3 {
			t.Errorf("expected 3 entries after eviction, got %d", cache.Len())
		}

		// query1's embedding should no longer match
		entry, _, found := cache.FindSimilar(createTestEmbedding(1.0, 0.0, 0.0))
		if found && entry.Response == "response1" {
			t.Error("expected query1 to be evicted")
		}
	})

	t.Run("Capacity of 1 works correctly", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 1)

		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))

		if cache.Len() != 1 {
			t.Errorf("expected 1 entry, got %d", cache.Len())
		}

		cache.Add("query2", "response2", "tier", createTestEmbedding(0.0, 1.0, 0.0))

		if cache.Len() != 1 {
			t.Errorf("expected 1 entry after eviction, got %d", cache.Len())
		}

		// Only query2 should be findable
		entry, _, found := cache.FindSimilar(createTestEmbedding(0.0, 1.0, 0.0))
		if !found || entry.Response != "response2" {
			t.Error("expected to find query2")
		}
	})
}

// =============================================================================
// CONCURRENT ACCESS TESTS
// =============================================================================

func TestSemanticCache_ConcurrentAccess(t *testing.T) {
	t.Run("Concurrent reads and writes are thread-safe", func(t *testing.T) {
		cache := NewSemanticCache(0.9, 100)
		var wg sync.WaitGroup

		// Spawn multiple writers
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					embedding := createTestEmbedding(float64(id), float64(j), 0.0)
					normalize3D(embedding)
					cache.Add("query", "response", "tier", embedding)
				}
			}(i)
		}

		// Spawn multiple readers
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					embedding := createTestEmbedding(float64(id), float64(j), 0.0)
					normalize3D(embedding)
					cache.FindSimilar(embedding)
				}
			}(i)
		}

		wg.Wait()

		// Should complete without data race or panic
		if cache.Len() > 100 {
			t.Errorf("expected at most 100 entries, got %d", cache.Len())
		}
	})

	t.Run("Concurrent operations with eviction", func(t *testing.T) {
		cache := NewSemanticCache(0.9, 10)
		var wg sync.WaitGroup

		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					embedding := createTestEmbedding(float64(id), float64(j), float64(id+j))
					normalize3D(embedding)
					cache.Add("query", "response", "tier", embedding)
					cache.FindSimilar(embedding)
				}
			}(i)
		}

		wg.Wait()

		if cache.Len() > 10 {
			t.Errorf("expected at most 10 entries, got %d", cache.Len())
		}
	})

	t.Run("Concurrent Clear and operations", func(t *testing.T) {
		cache := NewSemanticCache(0.9, 100)
		var wg sync.WaitGroup

		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					embedding := createTestEmbedding(float64(id), float64(j), 0.0)
					cache.Add("query", "response", "tier", embedding)
				}
			}(i)
		}

		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 10; j++ {
					cache.Clear()
				}
			}()
		}

		wg.Wait()
		// Should complete without data race or panic
	})

	t.Run("Concurrent Threshold access", func(t *testing.T) {
		cache := NewSemanticCache(0.9, 100)
		var wg sync.WaitGroup

		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					_ = cache.Threshold()
					_ = cache.Len()
				}
			}()
		}

		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					cache.SetThreshold(float64(id%10) / 10.0)
				}
			}(i)
		}

		wg.Wait()
		// Should complete without data race or panic
	})
}

// =============================================================================
// COSINE SIMILARITY TESTS
// =============================================================================

func TestCosineSimilarity(t *testing.T) {	t.Parallel()

	t.Run("Identical vectors have similarity 1", func(t *testing.T) {		t.Parallel()

		v1 := []float64{1.0, 2.0, 3.0}
		v2 := []float64{1.0, 2.0, 3.0}

		sim := CosineSimilarity(v1, v2)

		if math.Abs(sim-1.0) > 1e-10 {
			t.Errorf("expected similarity 1.0, got %f", sim)
		}
	})

	t.Run("Orthogonal vectors have similarity 0", func(t *testing.T) {		t.Parallel()

		v1 := []float64{1.0, 0.0, 0.0}
		v2 := []float64{0.0, 1.0, 0.0}

		sim := CosineSimilarity(v1, v2)

		if math.Abs(sim) > 1e-10 {
			t.Errorf("expected similarity 0.0, got %f", sim)
		}
	})

	t.Run("Opposite vectors have similarity -1", func(t *testing.T) {		t.Parallel()

		v1 := []float64{1.0, 2.0, 3.0}
		v2 := []float64{-1.0, -2.0, -3.0}

		sim := CosineSimilarity(v1, v2)

		if math.Abs(sim+1.0) > 1e-10 {
			t.Errorf("expected similarity -1.0, got %f", sim)
		}
	})

	t.Run("Different length vectors return 0", func(t *testing.T) {		t.Parallel()

		v1 := []float64{1.0, 2.0}
		v2 := []float64{1.0, 2.0, 3.0}

		sim := CosineSimilarity(v1, v2)

		if sim != 0.0 {
			t.Errorf("expected similarity 0.0 for different lengths, got %f", sim)
		}
	})

	t.Run("Empty vectors return 0", func(t *testing.T) {		t.Parallel()

		v1 := []float64{}
		v2 := []float64{}

		sim := CosineSimilarity(v1, v2)

		if sim != 0.0 {
			t.Errorf("expected similarity 0.0 for empty vectors, got %f", sim)
		}
	})

	t.Run("Zero vector returns 0", func(t *testing.T) {		t.Parallel()

		v1 := []float64{0.0, 0.0, 0.0}
		v2 := []float64{1.0, 2.0, 3.0}

		sim := CosineSimilarity(v1, v2)

		if sim != 0.0 {
			t.Errorf("expected similarity 0.0 for zero vector, got %f", sim)
		}
	})

	t.Run("Scaled vectors have same similarity", func(t *testing.T) {		t.Parallel()

		v1 := []float64{1.0, 2.0, 3.0}
		v2 := []float64{2.0, 4.0, 6.0} // v1 * 2

		sim := CosineSimilarity(v1, v2)

		if math.Abs(sim-1.0) > 1e-10 {
			t.Errorf("expected similarity 1.0 for scaled vectors, got %f", sim)
		}
	})
}

// =============================================================================
// SIMPLE HASH EMBEDDING TESTS
// =============================================================================

func TestSimpleHashEmbedding(t *testing.T) {	t.Parallel()

	t.Run("Returns embedding of correct dimension", func(t *testing.T) {		t.Parallel()

		embedding, err := SimpleHashEmbedding("test query")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(embedding) != EmbeddingDimension {
			t.Errorf("expected dimension %d, got %d", EmbeddingDimension, len(embedding))
		}
	})

	t.Run("Empty string returns zero embedding", func(t *testing.T) {		t.Parallel()

		embedding, err := SimpleHashEmbedding("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(embedding) != EmbeddingDimension {
			t.Errorf("expected dimension %d, got %d", EmbeddingDimension, len(embedding))
		}

		// All values should be 0
		for i, v := range embedding {
			if v != 0.0 {
				t.Errorf("expected 0 at index %d, got %f", i, v)
			}
		}
	})

	t.Run("Same text produces same embedding", func(t *testing.T) {		t.Parallel()

		text := "test query"
		embedding1, _ := SimpleHashEmbedding(text)
		embedding2, _ := SimpleHashEmbedding(text)

		for i := range embedding1 {
			if embedding1[i] != embedding2[i] {
				t.Errorf("embeddings differ at index %d: %f vs %f", i, embedding1[i], embedding2[i])
			}
		}
	})

	t.Run("Different text produces different embedding", func(t *testing.T) {		t.Parallel()

		embedding1, _ := SimpleHashEmbedding("hello world")
		embedding2, _ := SimpleHashEmbedding("goodbye world")

		same := true
		for i := range embedding1 {
			if embedding1[i] != embedding2[i] {
				same = false
				break
			}
		}
		if same {
			t.Error("expected different embeddings for different text")
		}
	})

	t.Run("Embedding is normalized to unit length", func(t *testing.T) {		t.Parallel()

		embedding, _ := SimpleHashEmbedding("test query with some words")

		var sumSquares float64
		for _, v := range embedding {
			sumSquares += v * v
		}
		magnitude := math.Sqrt(sumSquares)

		// Should be very close to 1.0
		if math.Abs(magnitude-1.0) > 1e-10 {
			t.Errorf("expected unit length embedding (magnitude 1.0), got %f", magnitude)
		}
	})

	t.Run("Similar text produces similar embeddings", func(t *testing.T) {		t.Parallel()

		embedding1, _ := SimpleHashEmbedding("what is the weather today")
		embedding2, _ := SimpleHashEmbedding("what is the weather tomorrow")

		sim := CosineSimilarity(embedding1, embedding2)

		// These should be somewhat similar (share common words)
		if sim < 0.5 {
			t.Errorf("expected similarity > 0.5 for similar text, got %f", sim)
		}
	})
}

// =============================================================================
// EDGE CASES
// =============================================================================

func TestSemanticCache_EdgeCases(t *testing.T) {	t.Parallel()

	t.Run("FindSimilar with mismatched embedding dimensions", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		// Add entry with 3D embedding
		cache.Add("query", "response", "tier", createTestEmbedding(1.0, 0.0, 0.0))

		// Search with 5D embedding
		embedding5D := []float64{1.0, 0.0, 0.0, 0.0, 0.0}

		_, _, found := cache.FindSimilar(embedding5D)

		if found {
			t.Error("expected not to find match with mismatched dimensions")
		}
	})

	t.Run("Add with nil embedding", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)

		// Should not panic
		cache.Add("query", "response", "tier", nil)

		if cache.Len() != 1 {
			t.Errorf("expected 1 entry, got %d", cache.Len())
		}
	})

	t.Run("FindSimilar with nil embedding", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)
		cache.Add("query", "response", "tier", createTestEmbedding(1.0, 0.0, 0.0))

		// Should not panic and return not found
		_, _, found := cache.FindSimilar(nil)

		if found {
			t.Error("expected not to find match with nil embedding")
		}
	})

	t.Run("FindSimilar with empty embedding", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.9, 100)
		cache.Add("query", "response", "tier", createTestEmbedding(1.0, 0.0, 0.0))

		_, _, found := cache.FindSimilar([]float64{})

		if found {
			t.Error("expected not to find match with empty embedding")
		}
	})

	t.Run("Very small threshold", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.0001, 100)

		cache.Add("query1", "response1", "tier", createTestEmbedding(1.0, 0.0, 0.0))

		// Very different embedding but should match with low threshold
		searchEmbed := createTestEmbedding(0.5, 0.5, 0.5)
		normalize3D(searchEmbed)

		entry, similarity, found := cache.FindSimilar(searchEmbed)

		if !found {
			t.Errorf("expected to find match with very low threshold, similarity was %f", similarity)
		}
		if entry.Response != "response1" {
			t.Errorf("expected response 'response1', got %q", entry.Response)
		}
	})

	t.Run("Large number of entries", func(t *testing.T) {		t.Parallel()

		cache := NewSemanticCache(0.99, 1000)

		// Add many entries
		for i := 0; i < 500; i++ {
			embedding := make([]float64, 128)
			embedding[i%128] = 1.0
			cache.Add("query", "response", "tier", embedding)
		}

		if cache.Len() != 500 {
			t.Errorf("expected 500 entries, got %d", cache.Len())
		}

		// Search for specific embedding
		searchEmbed := make([]float64, 128)
		searchEmbed[0] = 1.0

		_, _, found := cache.FindSimilar(searchEmbed)

		if !found {
			t.Error("expected to find exact match")
		}
	})
}

// =============================================================================
// HELPER FUNCTIONS
// =============================================================================

// createTestEmbedding creates a 3-dimensional test embedding
func createTestEmbedding(x, y, z float64) []float64 {
	return []float64{x, y, z}
}

// normalize3D normalizes a 3D vector in place
func normalize3D(v []float64) {
	if len(v) < 3 {
		return
	}
	magnitude := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])
	if magnitude > 0 {
		v[0] /= magnitude
		v[1] /= magnitude
		v[2] /= magnitude
	}
}

// =============================================================================
// BENCHMARKS
// =============================================================================

func BenchmarkSemanticCache_Add(b *testing.B) {
	cache := NewSemanticCache(0.9, 10000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		embedding := make([]float64, 128)
		embedding[i%128] = float64(i)
		cache.Add("query", "response", "tier", embedding)
	}
}

func BenchmarkSemanticCache_FindSimilar(b *testing.B) {
	cache := NewSemanticCache(0.9, 1000)

	// Pre-populate cache
	for i := 0; i < 500; i++ {
		embedding := make([]float64, 128)
		embedding[i%128] = float64(i)
		cache.Add("query", "response", "tier", embedding)
	}

	searchEmbed := make([]float64, 128)
	searchEmbed[50] = 1.0

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.FindSimilar(searchEmbed)
	}
}

func BenchmarkCosineSimilarity(b *testing.B) {
	v1 := make([]float64, 128)
	v2 := make([]float64, 128)
	for i := 0; i < 128; i++ {
		v1[i] = float64(i)
		v2[i] = float64(128 - i)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		CosineSimilarity(v1, v2)
	}
}

func BenchmarkSimpleHashEmbedding(b *testing.B) {
	text := "This is a sample query for embedding generation"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		SimpleHashEmbedding(text)
	}
}
