// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCache_PutAndGet(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)

	key := CacheKey{Query: "what is Go", Classification: "lookup", SliderPosition: 0.5}
	decision := &CachedDecision{
		Tier:        TierHaiku,
		Explanation: "simple lookup",
		CachedAt:    time.Now(),
	}

	cache.Put(key, decision)

	got, ok := cache.Get(key)
	if !ok {
		t.Fatal("expected cache hit, got miss")
	}
	if got.Tier != TierHaiku {
		t.Fatalf("expected tier Haiku, got %s", got.Tier)
	}
	if got.Explanation != "simple lookup" {
		t.Fatalf("expected explanation 'simple lookup', got '%s'", got.Explanation)
	}
}

func TestCache_TTLExpiry(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 50*time.Millisecond)

	key := CacheKey{Query: "test", Classification: "general", SliderPosition: 0.5}
	decision := &CachedDecision{
		Tier:     TierSonnet,
		CachedAt: time.Now(),
	}

	cache.Put(key, decision)

	// Should hit immediately
	_, ok := cache.Get(key)
	if !ok {
		t.Fatal("expected cache hit before TTL")
	}

	// Poll until the TTL has expired.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for TTL expiry")
		default:
			_, ok = cache.Get(key)
			if !ok {
				return // pass - entry expired
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestCache_LRUEviction(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(3, 5*time.Minute)

	now := time.Now()
	keys := make([]CacheKey, 4)
	for i := 0; i < 4; i++ {
		keys[i] = CacheKey{
			Query:          fmt.Sprintf("query %d", i),
			Classification: "general",
			SliderPosition: 0.5,
		}
	}

	// Fill cache to capacity (3 entries)
	for i := 0; i < 3; i++ {
		cache.Put(keys[i], &CachedDecision{Tier: TierSonnet, CachedAt: now})
	}

	if cache.Size() != 3 {
		t.Fatalf("expected size 3, got %d", cache.Size())
	}

	// Add 4th entry — should evict keys[0] (LRU)
	cache.Put(keys[3], &CachedDecision{Tier: TierOpus, CachedAt: now})

	if cache.Size() != 3 {
		t.Fatalf("expected size 3 after eviction, got %d", cache.Size())
	}

	// keys[0] should be evicted
	_, ok := cache.Get(keys[0])
	if ok {
		t.Fatal("expected keys[0] to be evicted")
	}

	// keys[1], keys[2], keys[3] should still be present
	for i := 1; i <= 3; i++ {
		_, ok := cache.Get(keys[i])
		if !ok {
			t.Fatalf("expected keys[%d] to still be in cache", i)
		}
	}
}

func TestCache_Invalidate(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)

	now := time.Now()
	for i := 0; i < 5; i++ {
		key := CacheKey{Query: fmt.Sprintf("q%d", i), Classification: "gen", SliderPosition: 0.5}
		cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})
	}

	if cache.Size() != 5 {
		t.Fatalf("expected size 5, got %d", cache.Size())
	}

	cache.Invalidate()

	if cache.Size() != 0 {
		t.Fatalf("expected size 0 after invalidate, got %d", cache.Size())
	}
}

func TestCache_InvalidateForTier(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)

	now := time.Now()
	// 3 Sonnet entries, 2 Haiku entries
	for i := 0; i < 3; i++ {
		key := CacheKey{Query: fmt.Sprintf("sonnet%d", i), Classification: "gen", SliderPosition: 0.5}
		cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})
	}
	for i := 0; i < 2; i++ {
		key := CacheKey{Query: fmt.Sprintf("haiku%d", i), Classification: "gen", SliderPosition: 0.5}
		cache.Put(key, &CachedDecision{Tier: TierHaiku, CachedAt: now})
	}

	if cache.Size() != 5 {
		t.Fatalf("expected size 5, got %d", cache.Size())
	}

	cache.InvalidateForTier(TierSonnet)

	if cache.Size() != 2 {
		t.Fatalf("expected size 2 after invalidating Sonnet, got %d", cache.Size())
	}

	// Haiku entries should still exist
	for i := 0; i < 2; i++ {
		key := CacheKey{Query: fmt.Sprintf("haiku%d", i), Classification: "gen", SliderPosition: 0.5}
		_, ok := cache.Get(key)
		if !ok {
			t.Fatalf("expected haiku%d to still be in cache", i)
		}
	}
}

func TestCache_HitRate(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)

	now := time.Now()
	key := CacheKey{Query: "test", Classification: "gen", SliderPosition: 0.5}
	cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})

	// 3 hits
	for i := 0; i < 3; i++ {
		cache.Get(key)
	}
	// 1 miss
	cache.Get(CacheKey{Query: "missing", Classification: "gen", SliderPosition: 0.5})

	hitRate := cache.HitRate()
	expected := 0.75 // 3 hits / 4 total
	if hitRate < expected-0.01 || hitRate > expected+0.01 {
		t.Fatalf("expected hit rate ~%.2f, got %.4f", expected, hitRate)
	}
}

func TestCache_Miss(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)

	key := CacheKey{Query: "does not exist", Classification: "gen", SliderPosition: 0.5}
	_, ok := cache.Get(key)
	if ok {
		t.Fatal("expected cache miss for non-existent key")
	}
}

func TestCache_ConcurrentAccess(t *testing.T) {
	cache := NewRoutingCache(100, 5*time.Minute)
	now := time.Now()

	var wg sync.WaitGroup

	// 10 goroutines writing
	for g := 0; g < 10; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				key := CacheKey{
					Query:          fmt.Sprintf("g%d-q%d", id, i),
					Classification: "gen",
					SliderPosition: 0.5,
				}
				cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})
			}
		}(g)
	}

	// 5 goroutines reading
	for g := 0; g < 5; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				key := CacheKey{
					Query:          fmt.Sprintf("g%d-q%d", id, i%50),
					Classification: "gen",
					SliderPosition: 0.5,
				}
				cache.Get(key)
			}
		}(g)
	}

	// 2 goroutines invalidating
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				cache.InvalidateForTier(TierSonnet)
			}
		}()
	}

	wg.Wait()

	// Just verify no panics and size is valid
	if cache.Size() < 0 || cache.Size() > 100 {
		t.Fatalf("unexpected cache size: %d", cache.Size())
	}
}

func TestCache_SliderRounding(t *testing.T) {	t.Parallel()

	cache := NewRoutingCache(10, 5*time.Minute)
	now := time.Now()

	// 0.54 and 0.56 should round to 0.5 and 0.6 respectively
	key1 := CacheKey{Query: "test", Classification: "gen", SliderPosition: 0.54}
	key2 := CacheKey{Query: "test", Classification: "gen", SliderPosition: 0.46}

	cache.Put(key1, &CachedDecision{Tier: TierSonnet, CachedAt: now})
	cache.Put(key2, &CachedDecision{Tier: TierHaiku, CachedAt: now})

	// key1 rounds to 0.5, key2 rounds to 0.5 — should be same cache entry
	got, ok := cache.Get(key1)
	if !ok {
		t.Fatal("expected cache hit")
	}
	// key2 was put second with same normalized key, so it should overwrite
	if got.Tier != TierHaiku {
		t.Fatalf("expected Haiku (last write with same rounded key), got %s", got.Tier)
	}
}

func BenchmarkCacheGet(b *testing.B) {
	cache := NewRoutingCache(1000, 5*time.Minute)
	now := time.Now()

	// Pre-populate
	for i := 0; i < 1000; i++ {
		key := CacheKey{Query: fmt.Sprintf("query-%d", i), Classification: "gen", SliderPosition: 0.5}
		cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})
	}

	key := CacheKey{Query: "query-500", Classification: "gen", SliderPosition: 0.5}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(key)
	}
}

func BenchmarkCachePut(b *testing.B) {
	cache := NewRoutingCache(1000, 5*time.Minute)
	now := time.Now()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := CacheKey{Query: fmt.Sprintf("query-%d", i%2000), Classification: "gen", SliderPosition: 0.5}
		cache.Put(key, &CachedDecision{Tier: TierSonnet, CachedAt: now})
	}
}
