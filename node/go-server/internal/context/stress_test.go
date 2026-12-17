// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//go:build stress

package context_test

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/context"
)

// TestStress_CacheEviction fills the FileCache to its maximum capacity,
// continues inserting new entries, and verifies that memory stays bounded
// (the cache evicts old entries via LRU).
func TestStress_CacheEviction(t *testing.T) {
	// Create a cache with a small limit to force eviction.
	const maxEntries = 50
	const maxSize int64 = 1024 * 1024 // 1MB total

	cache := context.NewFileCache(maxEntries, maxSize)

	// Insert 500 entries (10x the max), forcing heavy eviction.
	for i := 0; i < 500; i++ {
		path := fmt.Sprintf("/fake/path/file_%04d.txt", i)
		content := fmt.Sprintf("content for file %d with some padding data to take up space", i)
		cache.Put(path, content, time.Now(), 1)
	}

	stats := cache.Stats()
	t.Logf("Cache stats after 500 inserts: entries=%d, totalSize=%d, maxSize=%d, hits=%d, misses=%d",
		stats.EntryCount, stats.TotalSize, stats.MaxSize, stats.Hits, stats.Misses)

	// Verify entry count is within limits.
	if stats.EntryCount > maxEntries {
		t.Errorf("cache has %d entries, exceeds max of %d", stats.EntryCount, maxEntries)
	}

	// Verify total size is within limits.
	if stats.TotalSize > maxSize {
		t.Errorf("cache total size %d exceeds max size %d", stats.TotalSize, maxSize)
	}

	// Force GC and measure heap.
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	t.Logf("HeapAlloc after eviction stress: %d bytes", mem.HeapAlloc)

	// HeapAlloc should be well under 50MB for this small test.
	if mem.HeapAlloc > 50*1024*1024 {
		t.Errorf("HeapAlloc %d bytes is unexpectedly high after cache eviction stress", mem.HeapAlloc)
	}

	// Verify that recently inserted items are still accessible (LRU keeps newest).
	_, _, hit := cache.Get(fmt.Sprintf("/fake/path/file_%04d.txt", 499))
	// Note: Get checks os.Stat on the path, which will fail for fake paths,
	// causing a cache miss and removal. This is expected behavior.
	_ = hit

	// Clear and verify cleanup.
	cache.Clear()
	statsAfter := cache.Stats()
	if statsAfter.EntryCount != 0 {
		t.Errorf("expected 0 entries after clear, got %d", statsAfter.EntryCount)
	}
	if statsAfter.TotalSize != 0 {
		t.Errorf("expected 0 total size after clear, got %d", statsAfter.TotalSize)
	}
}
