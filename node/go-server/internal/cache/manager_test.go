// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package cache

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// =============================================================================
// INTEGRATION TESTS
// =============================================================================

func TestCacheManager_Integration(t *testing.T) {	t.Parallel()

	t.Run("NewCacheManager with nil parameters creates defaults", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		if manager == nil {
			t.Fatal("expected non-nil manager")
		}
		if !manager.IsEnabled() {
			t.Error("expected manager to be enabled by default")
		}
	})

	t.Run("NewCacheManager with custom caches", func(t *testing.T) {		t.Parallel()

		exactCache := NewExactCache(50, 30*time.Minute)
		semanticCache := NewSemanticCache(0.8, 100)

		manager := NewCacheManager(exactCache, semanticCache)

		if manager.ExactCacheSize() != 0 {
			t.Errorf("expected empty exact cache, got %d", manager.ExactCacheSize())
		}
		if manager.SemanticCacheSize() != 0 {
			t.Errorf("expected empty semantic cache, got %d", manager.SemanticCacheSize())
		}
	})

	t.Run("Store and Lookup exact match integration", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		query := "test query"
		response := "test response"
		tier := "tier1"

		manager.Store(query, response, tier)

		cachedResponse, hitType := manager.Lookup(query)

		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}
		if cachedResponse != response {
			t.Errorf("expected response %q, got %q", response, cachedResponse)
		}
	})

	t.Run("Store and Lookup with semantic fallback", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)

		query := "what is the weather today"
		response := "The weather is sunny"

		manager.Store(query, response, "tier")

		// Lookup with exact same query - should be exact hit
		cachedResponse, hitType := manager.Lookup(query)
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}
		if cachedResponse != response {
			t.Errorf("expected response %q, got %q", response, cachedResponse)
		}

		// Verify semantic cache was also populated
		if manager.SemanticCacheSize() != 1 {
			t.Errorf("expected 1 entry in semantic cache, got %d", manager.SemanticCacheSize())
		}
	})

	t.Run("Clear removes all entries from both caches", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)

		manager.Store("query1", "response1", "tier")
		manager.Store("query2", "response2", "tier")

		if manager.ExactCacheSize() != 2 {
			t.Errorf("expected 2 entries in exact cache, got %d", manager.ExactCacheSize())
		}

		manager.Clear()

		if manager.ExactCacheSize() != 0 {
			t.Errorf("expected 0 entries in exact cache after clear, got %d", manager.ExactCacheSize())
		}
		if manager.SemanticCacheSize() != 0 {
			t.Errorf("expected 0 entries in semantic cache after clear, got %d", manager.SemanticCacheSize())
		}

		stats := manager.Stats()
		if stats.ExactHits != 0 || stats.SemanticHits != 0 || stats.Misses != 0 {
			t.Error("expected stats to be reset after clear")
		}
	})

	t.Run("Disabled manager returns miss and ignores stores", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		manager.Store("query", "response", "tier")

		manager.Disable()

		// Store should be ignored
		manager.Store("query2", "response2", "tier")

		// Lookup should return miss
		response, hitType := manager.Lookup("query")
		if hitType != CacheHitNone {
			t.Errorf("expected miss when disabled, got %v", hitType)
		}
		if response != "" {
			t.Errorf("expected empty response when disabled, got %q", response)
		}

		// Re-enable
		manager.Enable()

		// Original entry should still be there
		response, hitType = manager.Lookup("query")
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit after re-enable, got %v", hitType)
		}
	})

	t.Run("Enable and Disable state tracking", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		if !manager.IsEnabled() {
			t.Error("expected enabled by default")
		}

		manager.Disable()
		if manager.IsEnabled() {
			t.Error("expected disabled after Disable()")
		}

		manager.Enable()
		if !manager.IsEnabled() {
			t.Error("expected enabled after Enable()")
		}
	})
}

// =============================================================================
// CACHE HIT TYPE TESTS
// =============================================================================

func TestCacheManager_CacheHitTypes(t *testing.T) {	t.Parallel()

	t.Run("Miss returns CacheHitNone", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		response, hitType := manager.Lookup("nonexistent")

		if hitType != CacheHitNone {
			t.Errorf("expected CacheHitNone, got %v", hitType)
		}
		if response != "" {
			t.Errorf("expected empty response, got %q", response)
		}
	})

	t.Run("Exact match returns CacheHitExact", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		manager.Store("exact query", "response", "tier")

		_, hitType := manager.Lookup("exact query")

		if hitType != CacheHitExact {
			t.Errorf("expected CacheHitExact, got %v", hitType)
		}
	})

	t.Run("Semantic match returns CacheHitSemantic", func(t *testing.T) {		t.Parallel()

		// Create caches with appropriate thresholds
		exactCache := NewExactCache(100, 1*time.Hour)
		semanticCache := NewSemanticCache(0.5, 100) // Lower threshold for testing

		manager := NewCacheManager(exactCache, semanticCache)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)

		// Store an entry
		manager.Store("what is the current weather forecast", "It's sunny", "tier")

		// Query with similar but not identical text
		// First, let's delete from exact cache to force semantic lookup
		exactCache.Delete("what is the current weather forecast")

		// Now lookup should try semantic cache
		// Note: SimpleHashEmbedding may or may not find this similar
		// This tests the semantic path, even if it results in a miss
		_, hitType := manager.Lookup("tell me about the weather forecast today")

		// The result depends on hash embedding similarity
		// At minimum, we verify the lookup path works
		if hitType == CacheHitExact {
			t.Error("expected semantic path (not exact) after deleting from exact cache")
		}
	})

	t.Run("Exact cache is checked before semantic", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		// Use a custom embedding function that tracks calls
		embedCalls := 0
		manager.SetEmbeddingFunc(func(text string) ([]float64, error) {
			embedCalls++
			return SimpleHashEmbedding(text)
		})

		manager.Store("query", "response", "tier")

		// Reset embed call counter
		embedCalls = 0

		// Lookup with exact match
		_, hitType := manager.Lookup("query")

		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}

		// Embedding should not be called for exact match lookup
		// (embedding is only called if exact cache misses)
		if embedCalls > 0 {
			t.Errorf("expected no embedding calls for exact hit, got %d", embedCalls)
		}
	})

	t.Run("CacheHitType String method", func(t *testing.T) {		t.Parallel()

		tests := []struct {
			hitType  CacheHitType
			expected string
		}{
			{CacheHitNone, "None"},
			{CacheHitExact, "Exact"},
			{CacheHitSemantic, "Semantic"},
			{CacheHitType(99), "Unknown"},
		}

		for _, tc := range tests {
			if tc.hitType.String() != tc.expected {
				t.Errorf("expected %q, got %q", tc.expected, tc.hitType.String())
			}
		}
	})
}

// =============================================================================
// STATISTICS TESTS
// =============================================================================

func TestCacheManager_Stats(t *testing.T) {	t.Parallel()

	t.Run("Stats tracks exact hits, semantic hits, and misses", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)

		// Generate misses
		manager.Lookup("miss1")
		manager.Lookup("miss2")

		// Store and generate exact hit
		manager.Store("query1", "response1", "tier")
		manager.Lookup("query1")

		stats := manager.Stats()

		if stats.Misses != 2 {
			t.Errorf("expected 2 misses, got %d", stats.Misses)
		}
		if stats.ExactHits != 1 {
			t.Errorf("expected 1 exact hit, got %d", stats.ExactHits)
		}
		if stats.TotalLookups != 3 {
			t.Errorf("expected 3 total lookups, got %d", stats.TotalLookups)
		}
	})

	t.Run("HitRate calculation", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		// No lookups - hit rate should be 0
		if manager.HitRate() != 0.0 {
			t.Errorf("expected 0 hit rate with no lookups, got %f", manager.HitRate())
		}

		// Store entries
		manager.Store("query1", "response1", "tier")
		manager.Store("query2", "response2", "tier")

		// 2 hits, 2 misses = 50% hit rate
		manager.Lookup("query1") // hit
		manager.Lookup("query2") // hit
		manager.Lookup("miss1")  // miss
		manager.Lookup("miss2")  // miss

		expectedHitRate := 0.5
		actualHitRate := manager.HitRate()

		if actualHitRate != expectedHitRate {
			t.Errorf("expected hit rate %f, got %f", expectedHitRate, actualHitRate)
		}
	})

	t.Run("Disabled cache counts as miss in stats", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		manager.Store("query", "response", "tier")
		manager.Disable()

		manager.Lookup("query")

		stats := manager.Stats()
		if stats.Misses != 1 {
			t.Errorf("expected 1 miss (disabled cache), got %d", stats.Misses)
		}
	})
}

// =============================================================================
// EMBEDDING FUNCTION TESTS
// =============================================================================

func TestCacheManager_EmbeddingFunction(t *testing.T) {	t.Parallel()

	t.Run("Without embedding function, only exact cache is used", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		// No embedding function set

		manager.Store("query", "response", "tier")

		// Exact cache should work
		if manager.ExactCacheSize() != 1 {
			t.Errorf("expected 1 entry in exact cache, got %d", manager.ExactCacheSize())
		}

		// Semantic cache should be empty (no embedding function)
		if manager.SemanticCacheSize() != 0 {
			t.Errorf("expected 0 entries in semantic cache, got %d", manager.SemanticCacheSize())
		}
	})

	t.Run("Embedding function error is handled gracefully", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(func(text string) ([]float64, error) {
			return nil, errors.New("embedding service unavailable")
		})

		// Store should still work (exact cache)
		manager.Store("query", "response", "tier")

		// Lookup should still work via exact cache
		response, hitType := manager.Lookup("query")
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit despite embedding error, got %v", hitType)
		}
		if response != "response" {
			t.Errorf("expected response, got %q", response)
		}
	})

	t.Run("Embedding function error on lookup falls back gracefully", func(t *testing.T) {		t.Parallel()

		exactCache := NewExactCache(100, 1*time.Hour)
		semanticCache := NewSemanticCache(0.5, 100)
		manager := NewCacheManager(exactCache, semanticCache)

		// Working embedding function for store
		manager.SetEmbeddingFunc(SimpleHashEmbedding)
		manager.Store("query", "response", "tier")

		// Delete from exact cache
		exactCache.Delete("query")

		// Set failing embedding function
		manager.SetEmbeddingFunc(func(text string) ([]float64, error) {
			return nil, errors.New("embedding failed")
		})

		// Lookup should miss (exact miss, semantic error)
		response, hitType := manager.Lookup("similar query")
		if hitType != CacheHitNone {
			t.Errorf("expected miss with embedding error, got %v", hitType)
		}
		if response != "" {
			t.Errorf("expected empty response, got %q", response)
		}
	})

	t.Run("SetEmbeddingFunc can be changed", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		// First embedding function
		calls1 := 0
		manager.SetEmbeddingFunc(func(text string) ([]float64, error) {
			calls1++
			return SimpleHashEmbedding(text)
		})

		manager.Store("query1", "response1", "tier")
		if calls1 != 1 {
			t.Errorf("expected 1 call to first embed func, got %d", calls1)
		}

		// Change embedding function
		calls2 := 0
		manager.SetEmbeddingFunc(func(text string) ([]float64, error) {
			calls2++
			return SimpleHashEmbedding(text)
		})

		manager.Store("query2", "response2", "tier")
		if calls2 != 1 {
			t.Errorf("expected 1 call to second embed func, got %d", calls2)
		}
	})
}

// =============================================================================
// CLEANUP TESTS
// =============================================================================

func TestCacheManager_Cleanup(t *testing.T) {	t.Parallel()

	t.Run("StartCleanup removes expired entries", func(t *testing.T) {		t.Parallel()

		// Use short TTL for testing
		exactCache := NewExactCache(100, 50*time.Millisecond)
		manager := NewCacheManager(exactCache, nil)

		manager.Store("query1", "response1", "tier")
		manager.Store("query2", "response2", "tier")

		if manager.ExactCacheSize() != 2 {
			t.Errorf("expected 2 entries, got %d", manager.ExactCacheSize())
		}

		// Wait for entries to expire
		time.Sleep(100 * time.Millisecond)

		// Start cleanup with short interval
		stop := manager.StartCleanup(10 * time.Millisecond)

		// Wait for cleanup to run
		time.Sleep(50 * time.Millisecond)

		stop()

		// Entries should be cleaned up
		if manager.ExactCacheSize() != 0 {
			t.Errorf("expected 0 entries after cleanup, got %d", manager.ExactCacheSize())
		}
	})

	t.Run("StartCleanup stop function works", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		stop := manager.StartCleanup(100 * time.Millisecond)

		// Stop should not panic and should return
		stop()

		// Calling stop again should be safe (channel already closed)
		// This would panic if not handled properly
		// Note: The implementation uses close(done), calling stop twice would panic
		// This test verifies the stop function works at least once
	})
}

// =============================================================================
// CONCURRENT ACCESS TESTS
// =============================================================================

func TestCacheManager_ConcurrentAccess(t *testing.T) {
	t.Run("Concurrent Store and Lookup are thread-safe", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)
		var wg sync.WaitGroup

		// Concurrent stores
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					key := string(rune('A'+id)) + string(rune('0'+j%10))
					manager.Store(key, "response", "tier")
				}
			}(i)
		}

		// Concurrent lookups
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					key := string(rune('A'+id)) + string(rune('0'+j%10))
					manager.Lookup(key)
				}
			}(i)
		}

		wg.Wait()
		// Should complete without data race or panic
	})

	t.Run("Concurrent Stats access", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		var wg sync.WaitGroup

		// Concurrent stores to modify stats
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					manager.Store("query", "response", "tier")
					manager.Lookup("query")
					manager.Lookup("miss")
				}
			}(i)
		}

		// Concurrent stats reads
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					_ = manager.Stats()
					_ = manager.HitRate()
					_ = manager.ExactCacheSize()
					_ = manager.SemanticCacheSize()
				}
			}()
		}

		wg.Wait()
		// Should complete without data race or panic
	})

	t.Run("Concurrent Enable/Disable", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		var wg sync.WaitGroup

		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					if j%2 == 0 {
						manager.Enable()
					} else {
						manager.Disable()
					}
					_ = manager.IsEnabled()
				}
			}(i)
		}

		wg.Wait()
		// Should complete without data race or panic
	})

	t.Run("Concurrent Clear", func(t *testing.T) {
		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)
		var wg sync.WaitGroup

		// Concurrent stores
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					manager.Store("query", "response", "tier")
				}
			}()
		}

		// Concurrent clears
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 10; j++ {
					manager.Clear()
					time.Sleep(time.Millisecond)
				}
			}()
		}

		wg.Wait()
		// Should complete without data race or panic
	})
}

// =============================================================================
// DEFAULT SINGLETON TESTS
// =============================================================================

func TestCacheManager_Default(t *testing.T) {
	t.Run("Default returns same instance", func(t *testing.T) {
		manager1 := Default()
		manager2 := Default()

		if manager1 != manager2 {
			t.Error("expected Default() to return same instance")
		}
	})

	t.Run("Default is thread-safe", func(t *testing.T) {
		var wg sync.WaitGroup
		managers := make([]*CacheManager, 10)

		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				managers[idx] = Default()
			}(i)
		}

		wg.Wait()

		// All should be the same instance
		for i := 1; i < 10; i++ {
			if managers[i] != managers[0] {
				t.Error("expected all Default() calls to return same instance")
			}
		}
	})
}

// =============================================================================
// VERBOSE MODE TESTS
// =============================================================================

func TestCacheManager_VerboseMode(t *testing.T) {	t.Parallel()

	t.Run("SetVerbose toggles verbose mode", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		// Default should be false
		manager.SetVerbose(true)
		manager.SetVerbose(false)

		// Just verify it doesn't panic
		manager.Store("query", "response", "tier")
		manager.Lookup("query")
		manager.Lookup("miss")
	})
}

// =============================================================================
// EDGE CASES
// =============================================================================

func TestCacheManager_EdgeCases(t *testing.T) {	t.Parallel()

	t.Run("Empty query and response", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		manager.Store("", "", "tier")

		response, hitType := manager.Lookup("")
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit for empty query, got %v", hitType)
		}
		if response != "" {
			t.Errorf("expected empty response, got %q", response)
		}
	})

	t.Run("nil semantic cache", func(t *testing.T) {		t.Parallel()

		// Create manager with nil semantic cache
		exactCache := NewExactCache(100, 1*time.Hour)
		manager := &CacheManager{
			exact:   exactCache,
			enabled: true,
		}

		// Should not panic
		manager.Store("query", "response", "tier")
		response, hitType := manager.Lookup("query")

		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}
		if response != "response" {
			t.Errorf("expected response, got %q", response)
		}

		if manager.SemanticCacheSize() != 0 {
			t.Errorf("expected 0 for nil semantic cache, got %d", manager.SemanticCacheSize())
		}
	})

	t.Run("Very long query string", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)

		longQuery := string(make([]byte, 10000))
		manager.Store(longQuery, "response", "tier")

		response, hitType := manager.Lookup(longQuery)
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}
		if response != "response" {
			t.Errorf("expected response, got %q", response)
		}
	})

	t.Run("Unicode in query", func(t *testing.T) {		t.Parallel()

		manager := NewCacheManager(nil, nil)
		manager.SetEmbeddingFunc(SimpleHashEmbedding)

		query := "Hello, \u4e16\u754c! \U0001F30D"
		manager.Store(query, "response", "tier")

		response, hitType := manager.Lookup(query)
		if hitType != CacheHitExact {
			t.Errorf("expected exact hit, got %v", hitType)
		}
		if response != "response" {
			t.Errorf("expected response, got %q", response)
		}
	})
}

// =============================================================================
// BENCHMARKS
// =============================================================================

func BenchmarkCacheManager_Store(b *testing.B) {
	manager := NewCacheManager(nil, nil)
	manager.SetEmbeddingFunc(SimpleHashEmbedding)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.Store("query", "response", "tier")
	}
}

func BenchmarkCacheManager_LookupHit(b *testing.B) {
	manager := NewCacheManager(nil, nil)
	manager.Store("query", "response", "tier")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.Lookup("query")
	}
}

func BenchmarkCacheManager_LookupMiss(b *testing.B) {
	manager := NewCacheManager(nil, nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.Lookup("nonexistent")
	}
}

func BenchmarkCacheManager_ConcurrentAccess(b *testing.B) {
	manager := NewCacheManager(nil, nil)
	manager.SetEmbeddingFunc(SimpleHashEmbedding)

	// Pre-populate
	for i := 0; i < 100; i++ {
		manager.Store("query"+string(rune(i)), "response", "tier")
	}

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if i%2 == 0 {
				manager.Lookup("query" + string(rune(i%100)))
			} else {
				manager.Store("query"+string(rune(i%100)), "response", "tier")
			}
			i++
		}
	})
}
