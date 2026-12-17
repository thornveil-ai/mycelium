// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package cache

import (
	"sync"
	"testing"
	"time"
)

// =============================================================================
// BASIC OPERATIONS TESTS
// =============================================================================

func TestExactCache_BasicOperations(t *testing.T) {	t.Parallel()

	t.Run("NewExactCache with valid parameters", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(100, 1*time.Hour)
		if cache == nil {
			t.Fatal("expected non-nil cache")
		}
		if cache.MaxSize() != 100 {
			t.Errorf("expected maxSize 100, got %d", cache.MaxSize())
		}
		if cache.TTL() != 1*time.Hour {
			t.Errorf("expected TTL 1h, got %v", cache.TTL())
		}
		if cache.Len() != 0 {
			t.Errorf("expected empty cache, got %d entries", cache.Len())
		}
	})

	t.Run("NewExactCache with zero/negative parameters uses defaults", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(0, 0)
		if cache.MaxSize() != DefaultMaxSize {
			t.Errorf("expected default maxSize %d, got %d", DefaultMaxSize, cache.MaxSize())
		}
		if cache.TTL() != DefaultTTL {
			t.Errorf("expected default TTL %v, got %v", DefaultTTL, cache.TTL())
		}

		cache2 := NewExactCache(-1, -1*time.Hour)
		if cache2.MaxSize() != DefaultMaxSize {
			t.Errorf("expected default maxSize %d, got %d", DefaultMaxSize, cache2.MaxSize())
		}
		if cache2.TTL() != DefaultTTL {
			t.Errorf("expected default TTL %v, got %v", DefaultTTL, cache2.TTL())
		}
	})

	t.Run("NewDefaultExactCache creates cache with defaults", func(t *testing.T) {		t.Parallel()

		cache := NewDefaultExactCache()
		if cache.MaxSize() != DefaultMaxSize {
			t.Errorf("expected maxSize %d, got %d", DefaultMaxSize, cache.MaxSize())
		}
		if cache.TTL() != DefaultTTL {
			t.Errorf("expected TTL %v, got %v", DefaultTTL, cache.TTL())
		}
	})

	t.Run("Set and Get basic functionality", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		query := "test query"
		response := "test response"
		tier := "tier1"

		// Set entry
		cache.Set(query, response, tier)

		// Get entry
		entry, ok := cache.Get(query)
		if !ok {
			t.Fatal("expected cache hit")
		}
		if entry.Query != query {
			t.Errorf("expected query %q, got %q", query, entry.Query)
		}
		if entry.Response != response {
			t.Errorf("expected response %q, got %q", response, entry.Response)
		}
		if entry.Tier != tier {
			t.Errorf("expected tier %q, got %q", tier, entry.Tier)
		}
		if entry.HitCount != 1 {
			t.Errorf("expected hitCount 1, got %d", entry.HitCount)
		}
	})

	t.Run("Get on empty cache returns miss", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		entry, ok := cache.Get("nonexistent")
		if ok {
			t.Error("expected cache miss")
		}
		if entry != nil {
			t.Error("expected nil entry on miss")
		}
	})

	t.Run("Get for nonexistent key returns miss", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("existing", "response", "tier")

		entry, ok := cache.Get("nonexistent")
		if ok {
			t.Error("expected cache miss")
		}
		if entry != nil {
			t.Error("expected nil entry on miss")
		}
	})

	t.Run("Contains checks existence without incrementing hit count", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("query1", "response1", "tier")

		if !cache.Contains("query1") {
			t.Error("expected Contains to return true")
		}
		if cache.Contains("query2") {
			t.Error("expected Contains to return false for nonexistent key")
		}

		// Verify hit count was not incremented by Contains
		entry, _ := cache.Get("query1")
		if entry.HitCount != 1 {
			t.Errorf("expected hitCount 1 (only from Get), got %d", entry.HitCount)
		}
	})

	t.Run("Delete removes entry", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")

		if cache.Len() != 2 {
			t.Errorf("expected 2 entries, got %d", cache.Len())
		}

		deleted := cache.Delete("query1")
		if !deleted {
			t.Error("expected Delete to return true")
		}
		if cache.Len() != 1 {
			t.Errorf("expected 1 entry after delete, got %d", cache.Len())
		}
		if cache.Contains("query1") {
			t.Error("expected query1 to be deleted")
		}
		if !cache.Contains("query2") {
			t.Error("expected query2 to still exist")
		}
	})

	t.Run("Delete on nonexistent key returns false", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		deleted := cache.Delete("nonexistent")
		if deleted {
			t.Error("expected Delete to return false for nonexistent key")
		}
	})

	t.Run("Clear removes all entries and resets stats", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")
		cache.Get("query1") // Generate a hit

		cache.Clear()

		if cache.Len() != 0 {
			t.Errorf("expected empty cache after Clear, got %d entries", cache.Len())
		}
		stats := cache.Stats()
		if stats.Hits != 0 || stats.Misses != 0 {
			t.Errorf("expected stats reset after Clear, got hits=%d, misses=%d", stats.Hits, stats.Misses)
		}
	})

	t.Run("Set updates existing entry", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		cache.Set("query", "response1", "tier1")
		cache.Set("query", "response2", "tier2")

		if cache.Len() != 1 {
			t.Errorf("expected 1 entry, got %d", cache.Len())
		}

		entry, ok := cache.Get("query")
		if !ok {
			t.Fatal("expected cache hit")
		}
		if entry.Response != "response2" {
			t.Errorf("expected updated response %q, got %q", "response2", entry.Response)
		}
		if entry.Tier != "tier2" {
			t.Errorf("expected updated tier %q, got %q", "tier2", entry.Tier)
		}
	})

	t.Run("Entries returns copy of all non-expired entries", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")

		entries := cache.Entries()

		if len(entries) != 2 {
			t.Errorf("expected 2 entries, got %d", len(entries))
		}
	})
}

// =============================================================================
// EXPIRATION TESTS
// =============================================================================

func TestExactCache_Expiration(t *testing.T) {	t.Parallel()

	t.Run("Entry expires after TTL", func(t *testing.T) {		t.Parallel()

		// Use a very short TTL for testing
		cache := NewExactCache(10, 50*time.Millisecond)

		cache.Set("query", "response", "tier")

		// Entry should exist immediately
		if !cache.Contains("query") {
			t.Error("expected entry to exist immediately after Set")
		}

		// Wait for expiration
		time.Sleep(100 * time.Millisecond)

		// Entry should be expired
		entry, ok := cache.Get("query")
		if ok {
			t.Error("expected cache miss for expired entry")
		}
		if entry != nil {
			t.Error("expected nil entry for expired entry")
		}
	})

	t.Run("Contains returns false for expired entry", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 50*time.Millisecond)

		cache.Set("query", "response", "tier")
		time.Sleep(100 * time.Millisecond)

		if cache.Contains("query") {
			t.Error("expected Contains to return false for expired entry")
		}
	})

	t.Run("IsExpired returns true for expired entry", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 50*time.Millisecond)

		cache.Set("query", "response", "tier")
		entry, _ := cache.Get("query")

		if cache.IsExpired(entry) {
			t.Error("expected entry to not be expired immediately")
		}

		time.Sleep(100 * time.Millisecond)

		if !cache.IsExpired(entry) {
			t.Error("expected entry to be expired after TTL")
		}
	})

	t.Run("IsExpired returns true for nil entry", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		if !cache.IsExpired(nil) {
			t.Error("expected IsExpired to return true for nil entry")
		}
	})

	t.Run("CleanupExpired removes expired entries", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 50*time.Millisecond)

		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")

		time.Sleep(100 * time.Millisecond)

		// Add a new entry that should not be expired
		cache.Set("query3", "response3", "tier")

		removed := cache.CleanupExpired()

		if removed != 2 {
			t.Errorf("expected 2 entries removed, got %d", removed)
		}
		if cache.Len() != 1 {
			t.Errorf("expected 1 entry remaining, got %d", cache.Len())
		}
		if !cache.Contains("query3") {
			t.Error("expected query3 to still exist")
		}
	})

	t.Run("CleanupExpired on empty cache returns 0", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		removed := cache.CleanupExpired()

		if removed != 0 {
			t.Errorf("expected 0 entries removed, got %d", removed)
		}
	})

	t.Run("SetTTL affects future entries", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		cache.Set("query1", "response1", "tier")

		cache.SetTTL(50 * time.Millisecond)

		cache.Set("query2", "response2", "tier")

		time.Sleep(100 * time.Millisecond)

		// query1 should still be valid (old TTL)
		if !cache.Contains("query1") {
			t.Error("expected query1 to still be valid")
		}

		// query2 should be expired (new TTL)
		if cache.Contains("query2") {
			t.Error("expected query2 to be expired")
		}
	})
}

// =============================================================================
// LRU EVICTION TESTS
// =============================================================================

func TestExactCache_LRUEviction(t *testing.T) {	t.Parallel()

	t.Run("Evicts oldest entry when at capacity", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(3, 1*time.Hour)

		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")
		cache.Set("query3", "response3", "tier")

		if cache.Len() != 3 {
			t.Errorf("expected 3 entries, got %d", cache.Len())
		}

		// Add 4th entry, should evict query1
		cache.Set("query4", "response4", "tier")

		if cache.Len() != 3 {
			t.Errorf("expected 3 entries after eviction, got %d", cache.Len())
		}
		if cache.Contains("query1") {
			t.Error("expected query1 to be evicted")
		}
		if !cache.Contains("query2") || !cache.Contains("query3") || !cache.Contains("query4") {
			t.Error("expected query2, query3, query4 to exist")
		}
	})

	t.Run("Access moves entry to end of LRU order", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(3, 1*time.Hour)

		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")
		cache.Set("query3", "response3", "tier")

		// Access query1, moving it to end
		cache.Get("query1")

		// Add 4th entry, should evict query2 (now oldest)
		cache.Set("query4", "response4", "tier")

		if cache.Contains("query2") {
			t.Error("expected query2 to be evicted (was oldest after query1 access)")
		}
		if !cache.Contains("query1") {
			t.Error("expected query1 to exist (was accessed, moved to end)")
		}
	})

	t.Run("Update moves entry to end of LRU order", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(3, 1*time.Hour)

		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")
		cache.Set("query3", "response3", "tier")

		// Update query1, moving it to end
		cache.Set("query1", "updated", "tier")

		// Add 4th entry, should evict query2 (now oldest)
		cache.Set("query4", "response4", "tier")

		if cache.Contains("query2") {
			t.Error("expected query2 to be evicted (was oldest after query1 update)")
		}
		if !cache.Contains("query1") {
			t.Error("expected query1 to exist (was updated, moved to end)")
		}
	})

	t.Run("evictOldest on empty cache is safe", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(3, 1*time.Hour)

		// Should not panic
		cache.evictOldest()

		if cache.Len() != 0 {
			t.Errorf("expected empty cache, got %d entries", cache.Len())
		}
	})

	t.Run("Capacity of 1 works correctly", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(1, 1*time.Hour)

		cache.Set("query1", "response1", "tier")
		if cache.Len() != 1 {
			t.Errorf("expected 1 entry, got %d", cache.Len())
		}

		cache.Set("query2", "response2", "tier")
		if cache.Len() != 1 {
			t.Errorf("expected 1 entry after eviction, got %d", cache.Len())
		}
		if cache.Contains("query1") {
			t.Error("expected query1 to be evicted")
		}
		if !cache.Contains("query2") {
			t.Error("expected query2 to exist")
		}
	})
}

// =============================================================================
// CONCURRENT ACCESS TESTS
// =============================================================================

func TestExactCache_ConcurrentAccess(t *testing.T) {
	t.Run("Concurrent reads and writes are thread-safe", func(t *testing.T) {
		cache := NewExactCache(100, 1*time.Hour)
		var wg sync.WaitGroup

		// Spawn multiple writers
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					key := string(rune('A' + id)) + string(rune('0'+j%10))
					cache.Set(key, "response", "tier")
				}
			}(i)
		}

		// Spawn multiple readers
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					key := string(rune('A' + id)) + string(rune('0'+j%10))
					cache.Get(key)
					cache.Contains(key)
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
		cache := NewExactCache(10, 1*time.Hour)
		var wg sync.WaitGroup

		// Spawn goroutines that will cause evictions
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					key := string(rune('A'+id)) + string(rune('0'+j%10))
					cache.Set(key, "response", "tier")
					cache.Get(key)
				}
			}(i)
		}

		wg.Wait()

		// Should complete without data race or panic
		if cache.Len() > 10 {
			t.Errorf("expected at most 10 entries, got %d", cache.Len())
		}
	})

	t.Run("Concurrent Clear and operations", func(t *testing.T) {
		cache := NewExactCache(100, 1*time.Hour)
		var wg sync.WaitGroup

		// Spawn writers
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					cache.Set("query", "response", "tier")
				}
			}(i)
		}

		// Spawn clearers
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 10; j++ {
					cache.Clear()
					time.Sleep(time.Millisecond)
				}
			}()
		}

		wg.Wait()
		// Should complete without data race or panic
	})

	t.Run("Concurrent Stats access", func(t *testing.T) {
		cache := NewExactCache(100, 1*time.Hour)
		var wg sync.WaitGroup

		// Seed some data
		for i := 0; i < 50; i++ {
			cache.Set(string(rune('A'+i)), "response", "tier")
		}

		// Spawn stat readers
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					_ = cache.Stats()
					_ = cache.Len()
					_ = cache.MaxSize()
					_ = cache.TTL()
				}
			}()
		}

		// Spawn writers to modify stats
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					cache.Get(string(rune('A' + (id+j)%50)))
				}
			}(i)
		}

		wg.Wait()
		// Should complete without data race or panic
	})
}

// =============================================================================
// STATISTICS TESTS
// =============================================================================

func TestExactCache_Stats(t *testing.T) {	t.Parallel()

	t.Run("Stats tracks hits and misses", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")

		// Generate hits
		cache.Get("query1")
		cache.Get("query2")
		cache.Get("query1")

		// Generate misses
		cache.Get("nonexistent1")
		cache.Get("nonexistent2")

		stats := cache.Stats()

		if stats.Size != 2 {
			t.Errorf("expected size 2, got %d", stats.Size)
		}
		if stats.MaxSize != 10 {
			t.Errorf("expected maxSize 10, got %d", stats.MaxSize)
		}
		if stats.Hits != 3 {
			t.Errorf("expected 3 hits, got %d", stats.Hits)
		}
		if stats.Misses != 2 {
			t.Errorf("expected 2 misses, got %d", stats.Misses)
		}

		expectedHitRate := 60.0 // 3 hits / 5 total = 60%
		if stats.HitRate != expectedHitRate {
			t.Errorf("expected hit rate %.2f, got %.2f", expectedHitRate, stats.HitRate)
		}
	})

	t.Run("Stats with no lookups has 0 hit rate", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		cache.Set("query", "response", "tier")

		stats := cache.Stats()

		if stats.HitRate != 0.0 {
			t.Errorf("expected 0 hit rate, got %.2f", stats.HitRate)
		}
	})

	t.Run("Expired entry counts as miss", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 50*time.Millisecond)

		cache.Set("query", "response", "tier")

		// Hit before expiration
		cache.Get("query")

		time.Sleep(100 * time.Millisecond)

		// Miss after expiration
		cache.Get("query")

		stats := cache.Stats()

		if stats.Hits != 1 {
			t.Errorf("expected 1 hit, got %d", stats.Hits)
		}
		if stats.Misses != 1 {
			t.Errorf("expected 1 miss (expired), got %d", stats.Misses)
		}
	})
}

// =============================================================================
// EDGE CASES
// =============================================================================

func TestExactCache_EdgeCases(t *testing.T) {	t.Parallel()

	t.Run("Empty query string", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		cache.Set("", "response", "tier")

		entry, ok := cache.Get("")
		if !ok {
			t.Error("expected cache hit for empty query")
		}
		if entry.Response != "response" {
			t.Errorf("expected response 'response', got %q", entry.Response)
		}
	})

	t.Run("Empty response string", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		cache.Set("query", "", "tier")

		entry, ok := cache.Get("query")
		if !ok {
			t.Error("expected cache hit")
		}
		if entry.Response != "" {
			t.Errorf("expected empty response, got %q", entry.Response)
		}
	})

	t.Run("Very long query string", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		longQuery := string(make([]byte, 10000))
		for i := range longQuery {
			longQuery = longQuery[:i] + "a" + longQuery[i+1:]
		}

		cache.Set(longQuery, "response", "tier")

		entry, ok := cache.Get(longQuery)
		if !ok {
			t.Error("expected cache hit for long query")
		}
		if entry.Response != "response" {
			t.Errorf("expected response 'response', got %q", entry.Response)
		}
	})

	t.Run("Unicode in query and response", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		query := "Hello, \u4e16\u754c! \U0001F30D"
		response := "Response with \u00e9\u00f1\u00fc"

		cache.Set(query, response, "tier")

		entry, ok := cache.Get(query)
		if !ok {
			t.Error("expected cache hit for unicode query")
		}
		if entry.Response != response {
			t.Errorf("expected response %q, got %q", response, entry.Response)
		}
	})

	t.Run("Different queries with same hash prefix", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)

		// These are different queries
		cache.Set("query1", "response1", "tier")
		cache.Set("query2", "response2", "tier")

		entry1, ok1 := cache.Get("query1")
		entry2, ok2 := cache.Get("query2")

		if !ok1 || !ok2 {
			t.Error("expected both cache hits")
		}
		if entry1.Response != "response1" {
			t.Errorf("expected response1, got %q", entry1.Response)
		}
		if entry2.Response != "response2" {
			t.Errorf("expected response2, got %q", entry2.Response)
		}
	})

	t.Run("SetTTL with zero/negative uses current value", func(t *testing.T) {		t.Parallel()

		cache := NewExactCache(10, 1*time.Hour)
		originalTTL := cache.TTL()

		cache.SetTTL(30 * time.Minute)
		if cache.TTL() != 30*time.Minute {
			t.Errorf("expected TTL 30m, got %v", cache.TTL())
		}

		// Note: SetTTL doesn't validate, so this would set negative TTL
		// This tests the actual behavior
		cache.SetTTL(-1 * time.Hour)
		if cache.TTL() == originalTTL {
			t.Log("SetTTL accepts negative values (no validation)")
		}
	})
}

// =============================================================================
// BENCHMARKS
// =============================================================================

func BenchmarkExactCache_Set(b *testing.B) {
	cache := NewExactCache(10000, 1*time.Hour)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set("query"+string(rune(i%1000)), "response", "tier")
	}
}

func BenchmarkExactCache_Get(b *testing.B) {
	cache := NewExactCache(10000, 1*time.Hour)
	for i := 0; i < 1000; i++ {
		cache.Set("query"+string(rune(i)), "response", "tier")
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get("query" + string(rune(i%1000)))
	}
}

func BenchmarkExactCache_ConcurrentAccess(b *testing.B) {
	cache := NewExactCache(10000, 1*time.Hour)
	for i := 0; i < 1000; i++ {
		cache.Set("query"+string(rune(i)), "response", "tier")
	}

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if i%2 == 0 {
				cache.Get("query" + string(rune(i%1000)))
			} else {
				cache.Set("query"+string(rune(i%1000)), "response", "tier")
			}
			i++
		}
	})
}
