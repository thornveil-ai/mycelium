// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package cache provides query caching with exact match and semantic similarity support.
//
// The CacheManager combines two caching strategies:
//   - Exact cache: Fast hash-based lookups for identical queries
//   - Semantic cache: Embedding-based similarity search for semantically equivalent queries
//
// This allows the system to avoid redundant LLM calls by returning cached responses
// for both exact matches and semantically similar queries.
package cache

import (
	"log"
	"sync"
	"time"
)

// =============================================================================
// CACHE HIT TYPE
// =============================================================================

// CacheHitType indicates the type of cache hit that occurred.
type CacheHitType int

const (
	// CacheHitNone indicates no cache hit (miss).
	CacheHitNone CacheHitType = iota
	// CacheHitExact indicates an exact hash match.
	CacheHitExact
	// CacheHitSemantic indicates a semantic similarity match.
	CacheHitSemantic
)

// String returns the human-readable name of the cache hit type.
func (c CacheHitType) String() string {
	switch c {
	case CacheHitNone:
		return "None"
	case CacheHitExact:
		return "Exact"
	case CacheHitSemantic:
		return "Semantic"
	default:
		return "Unknown"
	}
}

// =============================================================================
// MANAGER STATS
// =============================================================================

// ManagerStats contains statistics for the cache manager.
type ManagerStats struct {
	// ExactHits is the number of exact cache hits.
	ExactHits int `json:"exact_hits"`
	// SemanticHits is the number of semantic cache hits.
	SemanticHits int `json:"semantic_hits"`
	// Misses is the number of cache misses.
	Misses int `json:"misses"`
	// TotalLookups is the total number of cache lookups.
	TotalLookups int `json:"total_lookups"`
}

// =============================================================================
// CACHE MANAGER
// =============================================================================

// CacheManager provides unified cache management combining exact and semantic caching.
// Thread-safe with RWMutex protection.
type CacheManager struct {
	exact     *ExactCache
	semantic  *SemanticCache
	embedFunc EmbeddingFunc
	stats     ManagerStats
	mu        sync.RWMutex
	enabled   bool
	verbose   bool
}

// NewCacheManager creates a new cache manager with the given caches.
// If nil is passed for either cache, defaults are created.
func NewCacheManager(exactCache *ExactCache, semanticCache *SemanticCache) *CacheManager {
	if exactCache == nil {
		exactCache = NewDefaultExactCache()
	}
	if semanticCache == nil {
		semanticCache = NewSemanticCache(0.92, 500)
	}

	return &CacheManager{
		exact:    exactCache,
		semantic: semanticCache,
		enabled:  true,
		verbose:  false,
	}
}

// SetEmbeddingFunc sets the embedding function used for semantic caching.
// If not set, semantic caching is disabled.
func (m *CacheManager) SetEmbeddingFunc(fn EmbeddingFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.embedFunc = fn
}

// SetVerbose enables or disables verbose logging.
func (m *CacheManager) SetVerbose(verbose bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.verbose = verbose
}

// Lookup attempts to find a cached response for the given query.
// First tries exact cache, then semantic cache if embedding function is available.
// Returns the cached response and the type of hit (or CacheHitNone for miss).
// PERFORMANCE: Embedding computation is done outside the lock to avoid blocking.
func (m *CacheManager) Lookup(query string) (string, CacheHitType) {
	// Get config state under read lock first
	m.mu.RLock()
	enabled := m.enabled
	embedFunc := m.embedFunc
	semantic := m.semantic
	verbose := m.verbose
	m.mu.RUnlock()

	if !enabled {
		m.mu.Lock()
		m.stats.TotalLookups++
		m.stats.Misses++
		m.mu.Unlock()
		return "", CacheHitNone
	}

	// Try exact cache first (fast path) - exact cache has its own lock
	if entry, ok := m.exact.Get(query); ok {
		m.mu.Lock()
		m.stats.TotalLookups++
		m.stats.ExactHits++
		m.mu.Unlock()
		if verbose {
			log.Printf("[cache] Exact hit for query: %s", truncateQuery(query))
		}
		return entry.Response, CacheHitExact
	}

	// PERFORMANCE: Compute embedding OUTSIDE lock to avoid blocking other operations
	var embedding []float64
	var embedErr error
	if embedFunc != nil && semantic != nil {
		embedding, embedErr = embedFunc(query)
		if embedErr != nil {
			if verbose {
				log.Printf("[cache] Embedding generation failed: %v", embedErr)
			}
			m.mu.Lock()
			m.stats.TotalLookups++
			m.stats.Misses++
			m.mu.Unlock()
			return "", CacheHitNone
		}

		// Try semantic cache - semantic cache has its own lock
		if entry, similarity, found := semantic.FindSimilar(embedding); found {
			m.mu.Lock()
			m.stats.TotalLookups++
			m.stats.SemanticHits++
			m.mu.Unlock()
			if verbose {
				log.Printf("[cache] Semantic hit (%.2f similarity) for query: %s", similarity, truncateQuery(query))
			}
			return entry.Response, CacheHitSemantic
		}
	}

	m.mu.Lock()
	m.stats.TotalLookups++
	m.stats.Misses++
	m.mu.Unlock()
	if verbose {
		log.Printf("[cache] Miss for query: %s", truncateQuery(query))
	}
	return "", CacheHitNone
}

// Store stores a query-response pair in the cache.
// Stores in exact cache and, if embedding function is available, in semantic cache.
// PERFORMANCE: Embedding computation is done outside the lock to avoid blocking.
func (m *CacheManager) Store(query, response, tier string) {
	// Get config state under read lock first
	m.mu.RLock()
	enabled := m.enabled
	embedFunc := m.embedFunc
	semantic := m.semantic
	verbose := m.verbose
	m.mu.RUnlock()

	if !enabled {
		return
	}

	// PERFORMANCE: Compute embedding OUTSIDE lock to avoid blocking other operations
	var embedding []float64
	var embedErr error
	if embedFunc != nil && semantic != nil {
		embedding, embedErr = embedFunc(query)
		if embedErr != nil {
			if verbose {
				log.Printf("[cache] Failed to generate embedding for storage: %v", embedErr)
			}
			// Still store in exact cache even if embedding fails
		}
	}

	// Always store in exact cache - exact cache has its own lock
	m.exact.Set(query, response, tier)

	// Store in semantic cache if embedding was computed successfully
	if embedding != nil && semantic != nil {
		semantic.Add(query, response, tier, embedding)
	}

	if verbose {
		log.Printf("[cache] Stored response for query: %s", truncateQuery(query))
	}
}

// Stats returns the current cache statistics.
func (m *CacheManager) Stats() ManagerStats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stats
}

// HitRate returns the overall cache hit rate as a value between 0.0 and 1.0.
func (m *CacheManager) HitRate() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.stats.TotalLookups == 0 {
		return 0.0
	}

	totalHits := m.stats.ExactHits + m.stats.SemanticHits
	return float64(totalHits) / float64(m.stats.TotalLookups)
}

// Enable enables the cache manager.
func (m *CacheManager) Enable() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = true
}

// Disable disables the cache manager.
// Lookups will always return CacheHitNone, stores will be ignored.
func (m *CacheManager) Disable() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = false
}

// IsEnabled returns whether the cache manager is enabled.
func (m *CacheManager) IsEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled
}

// Clear removes all entries from both caches and resets statistics.
func (m *CacheManager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.exact.Clear()
	if m.semantic != nil {
		m.semantic.Clear()
	}
	m.stats = ManagerStats{}

	if m.verbose {
		log.Printf("[cache] Cache cleared")
	}
}

// StartCleanup starts a background goroutine that periodically removes expired entries.
// Returns a stop function that should be called to stop the cleanup goroutine.
func (m *CacheManager) StartCleanup(interval time.Duration) func() {
	ticker := time.NewTicker(interval)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				m.mu.Lock()
				removed := m.exact.CleanupExpired()
				if m.verbose && removed > 0 {
					log.Printf("[cache] Cleanup removed %d expired entries", removed)
				}
				m.mu.Unlock()
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	return func() {
		close(done)
	}
}

// ExactCacheSize returns the number of entries in the exact cache.
func (m *CacheManager) ExactCacheSize() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.exact.Len()
}

// SemanticCacheSize returns the number of entries in the semantic cache.
func (m *CacheManager) SemanticCacheSize() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.semantic == nil {
		return 0
	}
	return m.semantic.Len()
}

// truncateQuery truncates a query string for logging purposes.
func truncateQuery(query string) string {
	const maxLen = 50
	if len(query) <= maxLen {
		return query
	}
	return query[:maxLen] + "..."
}

// =============================================================================
// DEFAULT SINGLETON
// =============================================================================

var (
	defaultManager *CacheManager
	managerOnce    sync.Once
)

// Default returns the default singleton cache manager.
// Creates the manager on first access using sync.Once for thread safety.
func Default() *CacheManager {
	managerOnce.Do(func() {
		defaultManager = NewCacheManager(nil, nil)
	})
	return defaultManager
}
