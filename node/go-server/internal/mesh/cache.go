// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: short-lived response cache for tactical deployment tactical posture.
//
// Operators in DDIL conditions occasionally re-issue the same query
// (radio glitch, reissue from a paired team device, etc.). When the
// uplink is constrained, replaying a peer-forwarded inference from a
// local cache instead of round-tripping over SATCOM is a meaningful
// bandwidth save.
//
// Trade-off: cached LLM responses are technically stale (the model is
// non-deterministic; same prompt twice can produce different outputs).
// We cap the TTL at 60 seconds and key on the exact request payload, so
// the cache only fires for true repeats within a tight window. This is
// safe-by-default for tactical operators: a cached repeat is FAR better
// than a SATCOM-jammed timeout.
//
// Cache is opt-in via MeshConfig.EnableResponseCache. v1.0 default is
// off (preserves the strict-streaming contract); operators flip it on
// in their tactical bundle when bandwidth wins matter.
package mesh

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// ResponseCache is a thread-safe LRU + TTL cache of forwarded inference
// responses. Keys are SHA-256 hashes of the canonicalized request
// payload; values are the raw SSE response bytes (already decompressed
// at the relay layer).
type ResponseCache struct {
	mu       sync.Mutex
	items    map[string]*list.Element
	ll       *list.List
	maxItems int
	ttl      time.Duration
}

type cacheEntry struct {
	key       string
	value     []byte
	expiresAt time.Time
}

// NewResponseCache constructs a cache with the given capacity + TTL.
// maxItems caps memory; ttl caps freshness. Both must be positive.
func NewResponseCache(maxItems int, ttl time.Duration) *ResponseCache {
	if maxItems <= 0 {
		maxItems = 32
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &ResponseCache{
		items:    make(map[string]*list.Element, maxItems),
		ll:       list.New(),
		maxItems: maxItems,
		ttl:      ttl,
	}
}

// Get returns the cached value for key + true if present and unexpired,
// else nil + false. A hit promotes the entry to most-recently-used.
func (c *ResponseCache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*cacheEntry)
	if time.Now().After(entry.expiresAt) {
		c.ll.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.ll.MoveToFront(el)
	out := make([]byte, len(entry.value))
	copy(out, entry.value)
	return out, true
}

// Put inserts value at key. Evicts LRU entries when capacity exceeded.
// A nil/empty value is a no-op (no point caching empty SSE streams).
func (c *ResponseCache) Put(key string, value []byte) {
	if len(value) == 0 || len(value) > 1<<20 { // 1 MiB cap per entry
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[key]; ok {
		entry := el.Value.(*cacheEntry)
		entry.value = append([]byte(nil), value...)
		entry.expiresAt = time.Now().Add(c.ttl)
		c.ll.MoveToFront(el)
		return
	}

	entry := &cacheEntry{
		key:       key,
		value:     append([]byte(nil), value...),
		expiresAt: time.Now().Add(c.ttl),
	}
	el := c.ll.PushFront(entry)
	c.items[key] = el

	for c.ll.Len() > c.maxItems {
		victim := c.ll.Back()
		if victim == nil {
			break
		}
		c.ll.Remove(victim)
		delete(c.items, victim.Value.(*cacheEntry).key)
	}
}

// Len returns the current entry count.
func (c *ResponseCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// Clear evicts every entry. Used by Mesh.Zeroize so a captured device
// retains nothing useful.
func (c *ResponseCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.items {
		delete(c.items, k)
	}
	c.ll.Init()
}

// CacheKey produces a stable hash of a chat completion request. Equal
// keys imply identical model + messages + stream flag; different
// temperature, max_tokens, etc. yield different keys.
func CacheKey(req *ChatCompletionRequest) string {
	if req == nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(req.Model))
	h.Write([]byte{0})
	for _, m := range req.Messages {
		h.Write([]byte(m.Role))
		h.Write([]byte{0})
		h.Write([]byte(m.Content))
		h.Write([]byte{0})
	}
	if req.Stream {
		h.Write([]byte("stream=1"))
	}
	// Temperature + MaxTokens influence output; include them.
	if req.Temperature != 0 {
		h.Write([]byte("t="))
		h.Write([]byte(formatFloat(req.Temperature)))
	}
	if req.MaxTokens != 0 {
		h.Write([]byte("m="))
		h.Write([]byte(formatInt(req.MaxTokens)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// formatFloat renders a float64 with enough precision to distinguish
// typical sampler temperatures (0.0, 0.7, 1.0, etc.) without pulling
// in strconv.FormatFloat in this hot path. Inline to keep hash key
// generation allocation-free past the SHA buffer.
func formatFloat(v float64) string {
	if v == 0 {
		return "0"
	}
	// Coarsen to 4 decimal places for cache stability.
	cents := int64(v*10000 + 0.5)
	return formatInt(int(cents))
}

func formatInt(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	pos := len(buf)
	for v > 0 {
		pos--
		buf[pos] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
