// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"container/list"
	"crypto/sha256"
	"fmt"
	"math"
	"sync"
	"time"
)

// ============================================================================
// CACHE KEY & CACHED DECISION
// ============================================================================

// CacheKey identifies a unique routing decision in the cache.
type CacheKey struct {
	// Query is the normalized/hashed query string.
	Query string
	// Classification is the query classification label.
	Classification string
	// SliderPosition is the cost-quality slider value, rounded to 0.1.
	SliderPosition float64
}

// normalize returns a canonical string key for map lookups.
func (k CacheKey) normalize() string {
	// Round slider to nearest 0.1
	rounded := math.Round(k.SliderPosition*10) / 10
	// Hash the query for consistent key length
	h := sha256.Sum256([]byte(k.Query))
	return fmt.Sprintf("%x:%s:%.1f", h[:16], k.Classification, rounded)
}

// CachedDecision stores a cached routing decision.
type CachedDecision struct {
	// Tier is the cached routing tier.
	Tier Tier
	// Explanation describes why this tier was selected.
	Explanation string
	// CachedAt is when this decision was cached.
	CachedAt time.Time
}

// ============================================================================
// LRU ROUTING CACHE
// ============================================================================

// cacheEntry wraps a cached decision with its key for LRU list.
type cacheEntry struct {
	key      string
	decision *CachedDecision
	rawKey   CacheKey
}

// RoutingCache is an LRU cache for routing decisions with TTL expiry.
// Thread-safe for concurrent access.
type RoutingCache struct {
	mu         sync.RWMutex
	maxEntries int
	ttl        time.Duration
	items      map[string]*list.Element // normalized key -> list element
	order      *list.List               // front = most recently used
	hits       uint64
	misses     uint64
}

// NewRoutingCache creates a new LRU routing cache.
func NewRoutingCache(maxEntries int, ttl time.Duration) *RoutingCache {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	return &RoutingCache{
		maxEntries: maxEntries,
		ttl:        ttl,
		items:      make(map[string]*list.Element, maxEntries),
		order:      list.New(),
	}
}

// Get retrieves a cached decision by key. Returns nil and false on miss or expiry.
func (rc *RoutingCache) Get(key CacheKey) (*CachedDecision, bool) {
	nk := key.normalize()

	rc.mu.Lock()
	defer rc.mu.Unlock()

	elem, ok := rc.items[nk]
	if !ok {
		rc.misses++
		return nil, false
	}

	entry := elem.Value.(*cacheEntry)

	// Check TTL expiry
	if time.Since(entry.decision.CachedAt) > rc.ttl {
		// Expired — remove it
		rc.removeLocked(elem)
		rc.misses++
		return nil, false
	}

	// Move to front (most recently used)
	rc.order.MoveToFront(elem)
	rc.hits++
	return entry.decision, true
}

// Put stores a routing decision in the cache. Evicts the LRU entry if full.
func (rc *RoutingCache) Put(key CacheKey, decision *CachedDecision) {
	if decision == nil {
		return
	}

	nk := key.normalize()

	rc.mu.Lock()
	defer rc.mu.Unlock()

	// If key already exists, update it
	if elem, ok := rc.items[nk]; ok {
		entry := elem.Value.(*cacheEntry)
		entry.decision = decision
		rc.order.MoveToFront(elem)
		return
	}

	// Evict LRU if at capacity
	if rc.order.Len() >= rc.maxEntries {
		rc.evictLocked()
	}

	// Insert new entry at front
	entry := &cacheEntry{
		key:      nk,
		decision: decision,
		rawKey:   key,
	}
	elem := rc.order.PushFront(entry)
	rc.items[nk] = elem
}

// Invalidate clears all entries from the cache.
// Called on health/preference change.
func (rc *RoutingCache) Invalidate() {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	rc.items = make(map[string]*list.Element, rc.maxEntries)
	rc.order.Init()
}

// InvalidateForTier clears all cached entries that route to the given tier.
func (rc *RoutingCache) InvalidateForTier(tier Tier) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	// Collect elements to remove (can't modify list while iterating safely)
	var toRemove []*list.Element
	for e := rc.order.Front(); e != nil; e = e.Next() {
		entry := e.Value.(*cacheEntry)
		if entry.decision.Tier == tier {
			toRemove = append(toRemove, e)
		}
	}

	for _, e := range toRemove {
		rc.removeLocked(e)
	}
}

// Size returns the number of entries currently in the cache.
func (rc *RoutingCache) Size() int {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.order.Len()
}

// HitRate returns the cache hit rate as a ratio (0.0 to 1.0).
// Returns 0 if no lookups have been performed.
func (rc *RoutingCache) HitRate() float64 {
	rc.mu.RLock()
	defer rc.mu.RUnlock()

	total := rc.hits + rc.misses
	if total == 0 {
		return 0.0
	}
	return float64(rc.hits) / float64(total)
}

// removeLocked removes an element from the cache (caller must hold write lock).
func (rc *RoutingCache) removeLocked(elem *list.Element) {
	entry := elem.Value.(*cacheEntry)
	delete(rc.items, entry.key)
	rc.order.Remove(elem)
}

// evictLocked removes the least recently used entry (caller must hold write lock).
func (rc *RoutingCache) evictLocked() {
	back := rc.order.Back()
	if back == nil {
		return
	}
	rc.removeLocked(back)
}
