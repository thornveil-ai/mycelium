// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"strings"
	"sync"
	"time"
)

// classificationCacheEntry holds a cached LLM classification with expiry.
type classificationCacheEntry struct {
	classification *LLMClassification
	expiresAt      time.Time
	lastAccess     time.Time
}

// ClassificationCache is a thread-safe TTL+LRU cache for query classifications.
type ClassificationCache struct {
	mu      sync.RWMutex
	entries map[string]*classificationCacheEntry
	maxSize int
	ttl     time.Duration
}

// NewClassificationCache creates a new classification cache.
func NewClassificationCache(maxSize int, ttl time.Duration) *ClassificationCache {
	if maxSize <= 0 {
		maxSize = 1000
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &ClassificationCache{
		entries: make(map[string]*classificationCacheEntry, maxSize),
		maxSize: maxSize,
		ttl:     ttl,
	}
}

// normalizeKey produces a consistent cache key from a query string.
func normalizeKey(query string) string {
	return strings.ToLower(strings.TrimSpace(query))
}

// Get retrieves a cached classification. Returns nil if not found or expired.
func (c *ClassificationCache) Get(query string) *LLMClassification {
	key := normalizeKey(query)

	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()

	if !ok {
		return nil
	}

	now := time.Now()
	if now.After(entry.expiresAt) {
		// Expired — remove lazily
		c.mu.Lock()
		delete(c.entries, key)
		c.mu.Unlock()
		return nil
	}

	// Update last access for LRU
	c.mu.Lock()
	entry.lastAccess = now
	c.mu.Unlock()

	return entry.classification
}

// Put stores a classification in the cache, evicting LRU if full.
func (c *ClassificationCache) Put(query string, classification *LLMClassification) {
	if classification == nil {
		return
	}

	key := normalizeKey(query)
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	// If key already exists, just update
	if existing, ok := c.entries[key]; ok {
		existing.classification = classification
		existing.expiresAt = now.Add(c.ttl)
		existing.lastAccess = now
		return
	}

	// Evict LRU if at capacity
	if len(c.entries) >= c.maxSize {
		c.evictLRU()
	}

	c.entries[key] = &classificationCacheEntry{
		classification: classification,
		expiresAt:      now.Add(c.ttl),
		lastAccess:     now,
	}
}

// evictLRU removes the least recently accessed entry. Must be called with lock held.
func (c *ClassificationCache) evictLRU() {
	var oldestKey string
	var oldestTime time.Time
	first := true

	for key, entry := range c.entries {
		if first || entry.lastAccess.Before(oldestTime) {
			oldestKey = key
			oldestTime = entry.lastAccess
			first = false
		}
	}

	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

// Len returns the number of entries in the cache.
func (c *ClassificationCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}
