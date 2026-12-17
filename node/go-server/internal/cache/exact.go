// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package cache provides query caching with TTL for RAG queries.
//
// Features:
//   - In-memory map storage with thread-safe access
//   - TTL-based expiration
//   - Hit counting for analytics
//   - LRU eviction when max size is reached
package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// Default cache configuration values.
const (
	DefaultMaxSize = 1000
	DefaultTTL     = 24 * time.Hour
)

// CacheEntry represents a single cached response entry.
type CacheEntry struct {
	Response  string    `json:"response"`
	Query     string    `json:"query"`
	Tier      string    `json:"tier"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	HitCount  int       `json:"hit_count"`
}

// CacheStats holds cache performance statistics.
type CacheStats struct {
	Size     int     // Current number of entries
	MaxSize  int     // Maximum allowed entries
	Hits     int     // Total cache hits
	Misses   int     // Total cache misses
	HitRate  float64 // Hit rate as percentage (0.0 - 100.0)
}

// cacheElement wraps a CacheEntry with its key for the linked list.
type cacheElement struct {
	key   string
	entry *CacheEntry
}

// ExactCache provides an in-memory cache with TTL expiration and LRU eviction.
// It uses exact string matching on query hashes.
// PERFORMANCE: O(1) LRU operations with linked list (container/list).
type ExactCache struct {
	entries map[string]*list.Element // Maps key to list element for O(1) lookup
	order   *list.List               // Front = most recent, Back = oldest (LRU order)
	mu      sync.RWMutex
	maxSize int
	ttl     time.Duration
	hits    int
	misses  int
}

// NewExactCache creates a new ExactCache with the specified max size and TTL.
// If maxSize <= 0, DefaultMaxSize (1000) is used.
// If ttl <= 0, DefaultTTL (24 hours) is used.
func NewExactCache(maxSize int, ttl time.Duration) *ExactCache {
	if maxSize <= 0 {
		maxSize = DefaultMaxSize
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}

	return &ExactCache{
		entries: make(map[string]*list.Element),
		order:   list.New(),
		maxSize: maxSize,
		ttl:     ttl,
		hits:    0,
		misses:  0,
	}
}

// NewDefaultExactCache creates an ExactCache with default settings.
// MaxSize: 1000 entries, TTL: 24 hours.
func NewDefaultExactCache() *ExactCache {
	return NewExactCache(DefaultMaxSize, DefaultTTL)
}

// Get retrieves a cache entry by query string.
// Returns the entry and true if found and not expired, nil and false otherwise.
// Increments hit count on successful retrieval.
// PERFORMANCE: O(1) lookup and LRU update with linked list.
func (c *ExactCache) Get(query string) (*CacheEntry, bool) {
	key := c.hashQuery(query)

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, exists := c.entries[key]
	if !exists {
		c.misses++
		return nil, false
	}

	ce := elem.Value.(*cacheElement)
	entry := ce.entry

	// Check if expired
	if c.isExpiredEntry(entry) {
		c.misses++
		// Remove expired entry - O(1) operation
		c.removeElementLocked(elem)
		return nil, false
	}

	// Record hit
	entry.HitCount++
	c.hits++

	// Move to front for LRU (most recently used) - O(1) operation
	c.order.MoveToFront(elem)

	return entry, true
}

// Set stores a response in the cache for the given query.
// If the cache is at max capacity, the oldest entry (LRU) is evicted.
// PERFORMANCE: O(1) insertion and eviction with linked list.
func (c *ExactCache) Set(query, response, tier string) {
	key := c.hashQuery(query)
	now := time.Now()

	entry := &CacheEntry{
		Response:  response,
		Query:     query,
		Tier:      tier,
		CreatedAt: now,
		ExpiresAt: now.Add(c.ttl),
		HitCount:  0,
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// If key already exists, update it and move to front - O(1)
	if elem, exists := c.entries[key]; exists {
		ce := elem.Value.(*cacheElement)
		ce.entry = entry
		c.order.MoveToFront(elem)
		return
	}

	// Evict oldest if at max capacity - O(1)
	if len(c.entries) >= c.maxSize {
		c.evictOldestLocked()
	}

	// Store new entry at front (most recently used) - O(1)
	ce := &cacheElement{key: key, entry: entry}
	elem := c.order.PushFront(ce)
	c.entries[key] = elem
}

// hashQuery creates a SHA256 hash of the query string for use as cache key.
func (c *ExactCache) hashQuery(query string) string {
	hash := sha256.Sum256([]byte(query))
	return hex.EncodeToString(hash[:])
}

// evictOldestLocked removes the oldest entry from the cache (LRU eviction).
// Must be called with lock held.
// PERFORMANCE: O(1) eviction with linked list.
func (c *ExactCache) evictOldestLocked() {
	elem := c.order.Back()
	if elem == nil {
		return
	}
	c.removeElementLocked(elem)
}

// evictOldest is the public wrapper that acquires the lock.
func (c *ExactCache) evictOldest() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictOldestLocked()
}

// removeElementLocked removes a list element from both the map and list.
// Must be called with lock held.
// PERFORMANCE: O(1) removal with linked list.
func (c *ExactCache) removeElementLocked(elem *list.Element) {
	ce := elem.Value.(*cacheElement)
	delete(c.entries, ce.key)
	c.order.Remove(elem)
}

// removeEntryLocked removes an entry by key. Must be called with lock held.
// PERFORMANCE: O(1) removal with linked list.
func (c *ExactCache) removeEntryLocked(key string) {
	if elem, exists := c.entries[key]; exists {
		c.removeElementLocked(elem)
	}
}

// isExpiredEntry checks if a cache entry has expired.
func (c *ExactCache) isExpiredEntry(entry *CacheEntry) bool {
	return time.Now().After(entry.ExpiresAt)
}

// IsExpired checks if a given cache entry has expired.
func (c *ExactCache) IsExpired(entry *CacheEntry) bool {
	if entry == nil {
		return true
	}
	return time.Now().After(entry.ExpiresAt)
}

// Len returns the current number of entries in the cache.
func (c *ExactCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Clear removes all entries from the cache and resets statistics.
func (c *ExactCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.entries = make(map[string]*list.Element)
	c.order = list.New()
	c.hits = 0
	c.misses = 0
}

// Stats returns current cache statistics.
func (c *ExactCache) Stats() CacheStats {
	c.mu.RLock()
	defer c.mu.RUnlock()

	totalLookups := c.hits + c.misses
	var hitRate float64
	if totalLookups > 0 {
		hitRate = (float64(c.hits) / float64(totalLookups)) * 100.0
	}

	return CacheStats{
		Size:    len(c.entries),
		MaxSize: c.maxSize,
		Hits:    c.hits,
		Misses:  c.misses,
		HitRate: hitRate,
	}
}

// CleanupExpired removes all expired entries from the cache.
// Returns the number of entries removed.
func (c *ExactCache) CleanupExpired() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	removed := 0
	now := time.Now()

	// Iterate through the list and remove expired entries
	var next *list.Element
	for elem := c.order.Front(); elem != nil; elem = next {
		next = elem.Next() // Save next before potential removal
		ce := elem.Value.(*cacheElement)

		if now.After(ce.entry.ExpiresAt) {
			c.removeElementLocked(elem)
			removed++
		}
	}

	return removed
}

// TTL returns the configured time-to-live duration.
func (c *ExactCache) TTL() time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ttl
}

// SetTTL updates the TTL for future entries.
// Does not affect existing entries.
func (c *ExactCache) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ttl = ttl
}

// MaxSize returns the maximum cache size.
func (c *ExactCache) MaxSize() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.maxSize
}

// Contains checks if a query exists in the cache (and is not expired).
// Does not increment hit count.
func (c *ExactCache) Contains(query string) bool {
	key := c.hashQuery(query)

	c.mu.RLock()
	defer c.mu.RUnlock()

	elem, exists := c.entries[key]
	if !exists {
		return false
	}

	ce := elem.Value.(*cacheElement)
	return !c.isExpiredEntry(ce.entry)
}

// Delete removes a specific entry from the cache.
// PERFORMANCE: O(1) deletion with linked list.
func (c *ExactCache) Delete(query string) bool {
	key := c.hashQuery(query)

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, exists := c.entries[key]
	if !exists {
		return false
	}

	c.removeElementLocked(elem)
	return true
}

// Entries returns a copy of all non-expired cache entries.
// This is useful for persistence or debugging.
func (c *ExactCache) Entries() map[string]*CacheEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make(map[string]*CacheEntry, len(c.entries))
	now := time.Now()

	for key, elem := range c.entries {
		ce := elem.Value.(*cacheElement)
		if now.Before(ce.entry.ExpiresAt) {
			// Create a copy to avoid race conditions
			entryCopy := *ce.entry
			result[key] = &entryCopy
		}
	}

	return result
}
