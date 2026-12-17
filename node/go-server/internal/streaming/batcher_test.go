// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"sync"
	"testing"
	"time"
)

func TestSingleTokenFlush(t *testing.T) {	t.Parallel()

	var mu sync.Mutex
	var flushed []string

	b := NewTokenBatcher(100*time.Millisecond, func(content string) error {
		mu.Lock()
		flushed = append(flushed, content)
		mu.Unlock()
		return nil
	})
	defer b.Close()

	b.Add("hello")

	mu.Lock()
	if len(flushed) != 1 || flushed[0] != "hello" {
		t.Errorf("first token should flush immediately, got %v", flushed)
	}
	mu.Unlock()
}

func TestBatchAccumulation(t *testing.T) {	t.Parallel()

	var mu sync.Mutex
	var flushed []string

	b := NewTokenBatcher(200*time.Millisecond, func(content string) error {
		mu.Lock()
		flushed = append(flushed, content)
		mu.Unlock()
		return nil
	})
	defer b.Close()

	// First token flushes immediately.
	b.Add("a")
	// These should accumulate.
	b.Add("b")
	b.Add("c")

	mu.Lock()
	count := len(flushed)
	mu.Unlock()
	if count != 1 {
		t.Errorf("expected only first token flushed so far, got %d flushes", count)
	}
}

func TestTimerFlush(t *testing.T) {	t.Parallel()

	var mu sync.Mutex
	var flushed []string

	b := NewTokenBatcher(50*time.Millisecond, func(content string) error {
		mu.Lock()
		flushed = append(flushed, content)
		mu.Unlock()
		return nil
	})
	defer b.Close()

	b.Add("a") // immediate
	b.Add("b")
	b.Add("c")

	// Poll until the timer fires and produces the second flush.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			mu.Lock()
			t.Fatalf("timed out waiting for timer flush; got %d flushes: %v", len(flushed), flushed)
		default:
			mu.Lock()
			n := len(flushed)
			mu.Unlock()
			if n >= 2 {
				goto timerFired
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
timerFired:

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 2 {
		t.Fatalf("expected 2 flushes (immediate + timer), got %d: %v", len(flushed), flushed)
	}
	if flushed[0] != "a" {
		t.Errorf("first flush = %q, want %q", flushed[0], "a")
	}
	if flushed[1] != "bc" {
		t.Errorf("second flush = %q, want %q", flushed[1], "bc")
	}
}

func TestExplicitFlush(t *testing.T) {	t.Parallel()

	var mu sync.Mutex
	var flushed []string

	b := NewTokenBatcher(10*time.Second, func(content string) error {
		mu.Lock()
		flushed = append(flushed, content)
		mu.Unlock()
		return nil
	})
	defer b.Close()

	b.Add("a") // immediate
	b.Add("b")
	b.Add("c")
	b.Flush()

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 2 {
		t.Fatalf("expected 2 flushes, got %d: %v", len(flushed), flushed)
	}
	if flushed[1] != "bc" {
		t.Errorf("explicit flush = %q, want %q", flushed[1], "bc")
	}
}

func TestClose(t *testing.T) {	t.Parallel()

	var mu sync.Mutex
	var flushed []string

	b := NewTokenBatcher(10*time.Second, func(content string) error {
		mu.Lock()
		flushed = append(flushed, content)
		mu.Unlock()
		return nil
	})

	b.Add("a") // immediate
	b.Add("b")
	b.Add("c")
	b.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 2 {
		t.Fatalf("expected 2 flushes after close, got %d: %v", len(flushed), flushed)
	}
	if flushed[1] != "bc" {
		t.Errorf("close flush = %q, want %q", flushed[1], "bc")
	}
}

func TestConcurrentAdds(t *testing.T) {
	var mu sync.Mutex
	var total int

	b := NewTokenBatcher(20*time.Millisecond, func(content string) error {
		mu.Lock()
		total += len(content)
		mu.Unlock()
		return nil
	})

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				b.Add("x")
			}
		}()
	}
	wg.Wait()
	b.Close()

	mu.Lock()
	defer mu.Unlock()
	if total != 100 {
		t.Errorf("total flushed chars = %d, want 100", total)
	}
}
