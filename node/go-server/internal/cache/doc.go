// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package cache provides query caching with exact match and semantic similarity support.
//
// This package implements a two-tier caching system to reduce redundant LLM calls
// by caching responses for both identical and semantically similar queries.
//
// # Caching Strategies
//
//   - Exact Cache: Fast hash-based lookups for identical queries with LRU eviction
//   - Semantic Cache: Embedding-based similarity search for semantically equivalent queries
//
// # Key Types
//
//   - CacheManager: Unified interface for both caching strategies
//   - CacheManagerOptimized: High-performance variant with atomic stats
//   - ExactCache: Hash-based exact match cache with TTL and LRU eviction
//   - SemanticCache: Embedding-based similarity cache with cosine similarity
//
// # Features
//
//   - Thread-safe operations with RWMutex protection
//   - TTL-based expiration
//   - LRU eviction when max size is reached
//   - Persistence to disk with versioned file format
//   - Hit counting for analytics
//
// # Usage
//
//	mgr := cache.NewCacheManager(cache.CacheConfig{
//		MaxSize:    1000,
//		DefaultTTL: 24 * time.Hour,
//	})
//
//	// Store a response
//	mgr.Set("What is Go?", "Go is a programming language...", "local")
//
//	// Retrieve exact match
//	if response, ok := mgr.Get("What is Go?"); ok {
//		fmt.Println(response)
//	}
package cache
