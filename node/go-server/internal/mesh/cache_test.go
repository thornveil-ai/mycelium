// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

func TestCache_PutGetRoundTrip(t *testing.T) {
	c := NewResponseCache(8, time.Minute)
	c.Put("k1", []byte("v1"))
	got, ok := c.Get("k1")
	if !ok {
		t.Fatal("expected hit, got miss")
	}
	if !bytes.Equal(got, []byte("v1")) {
		t.Errorf("value=%q want v1", got)
	}
}

func TestCache_MissReturnsNotOk(t *testing.T) {
	c := NewResponseCache(8, time.Minute)
	if _, ok := c.Get("nope"); ok {
		t.Fatal("expected miss")
	}
}

func TestCache_TTLExpiry(t *testing.T) {
	c := NewResponseCache(8, 10*time.Millisecond)
	c.Put("k1", []byte("v1"))
	if _, ok := c.Get("k1"); !ok {
		t.Fatal("immediate get should hit")
	}
	time.Sleep(20 * time.Millisecond)
	if _, ok := c.Get("k1"); ok {
		t.Errorf("expected miss after TTL, got hit")
	}
	if c.Len() != 0 {
		t.Errorf("expired entry should be reaped, len=%d", c.Len())
	}
}

func TestCache_LRUEviction(t *testing.T) {
	c := NewResponseCache(3, time.Minute)
	c.Put("a", []byte("1"))
	c.Put("b", []byte("2"))
	c.Put("c", []byte("3"))
	// Touch "a" to make it MRU.
	c.Get("a")
	// Insert "d" -> should evict the LRU which is "b" now.
	c.Put("d", []byte("4"))

	if _, ok := c.Get("b"); ok {
		t.Errorf("b should have been evicted (it was LRU)")
	}
	if _, ok := c.Get("a"); !ok {
		t.Errorf("a should still be cached (touched recently)")
	}
}

func TestCache_PutOverwriteRefreshesTTL(t *testing.T) {
	c := NewResponseCache(8, 50*time.Millisecond)
	c.Put("k", []byte("v1"))
	time.Sleep(30 * time.Millisecond)
	c.Put("k", []byte("v2")) // refresh
	time.Sleep(30 * time.Millisecond)
	got, ok := c.Get("k")
	if !ok {
		t.Fatal("expected hit after refresh")
	}
	if !bytes.Equal(got, []byte("v2")) {
		t.Errorf("got %q, want v2", got)
	}
}

func TestCache_RejectsEmptyValue(t *testing.T) {
	c := NewResponseCache(8, time.Minute)
	c.Put("k", nil)
	c.Put("k", []byte{})
	if c.Len() != 0 {
		t.Errorf("empty values should be no-op, len=%d", c.Len())
	}
}

func TestCache_RejectsTooLargeValue(t *testing.T) {
	c := NewResponseCache(8, time.Minute)
	huge := make([]byte, 2*(1<<20)) // 2 MiB
	c.Put("k", huge)
	if c.Len() != 0 {
		t.Errorf("oversized value should be rejected, len=%d", c.Len())
	}
}

func TestCache_Clear(t *testing.T) {
	c := NewResponseCache(8, time.Minute)
	c.Put("a", []byte("1"))
	c.Put("b", []byte("2"))
	if c.Len() != 2 {
		t.Fatalf("setup len=%d want 2", c.Len())
	}
	c.Clear()
	if c.Len() != 0 {
		t.Errorf("after Clear, len=%d want 0", c.Len())
	}
	if _, ok := c.Get("a"); ok {
		t.Error("a should be gone after Clear")
	}
}

func TestCache_ConcurrentPutGet(t *testing.T) {
	c := NewResponseCache(64, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			key := []byte{byte(i % 32)}
			c.Put(string(key), key)
		}(i)
		go func(i int) {
			defer wg.Done()
			key := []byte{byte(i % 32)}
			_, _ = c.Get(string(key))
		}(i)
	}
	wg.Wait()
}

func TestCache_KeyDistinguishesByContent(t *testing.T) {
	a := &ChatCompletionRequest{Model: "m", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}
	b := &ChatCompletionRequest{Model: "m", Messages: []ChatMessage{{Role: "user", Content: "hello"}}}
	if CacheKey(a) == CacheKey(b) {
		t.Error("different message content should produce different keys")
	}
}

func TestCache_KeyStableAcrossCalls(t *testing.T) {
	a := &ChatCompletionRequest{Model: "m", Messages: []ChatMessage{{Role: "user", Content: "hi"}}, Stream: true}
	if CacheKey(a) != CacheKey(a) {
		t.Error("same request should produce same key")
	}
}

func TestCache_KeyDistinguishesByModel(t *testing.T) {
	a := &ChatCompletionRequest{Model: "gemma-4-12b", Messages: []ChatMessage{{Role: "user", Content: "x"}}}
	b := &ChatCompletionRequest{Model: "gemma-4-26b", Messages: []ChatMessage{{Role: "user", Content: "x"}}}
	if CacheKey(a) == CacheKey(b) {
		t.Error("different model should produce different keys")
	}
}

func TestCache_KeyDistinguishesByTemperature(t *testing.T) {
	base := &ChatCompletionRequest{Model: "m", Messages: []ChatMessage{{Role: "user", Content: "x"}}}
	hot := &ChatCompletionRequest{Model: "m", Messages: []ChatMessage{{Role: "user", Content: "x"}}, Temperature: 1.5}
	if CacheKey(base) == CacheKey(hot) {
		t.Error("different temperature should produce different keys")
	}
}

func TestCache_KeyHandlesNil(t *testing.T) {
	if CacheKey(nil) != "" {
		t.Error("nil request should produce empty key")
	}
}
