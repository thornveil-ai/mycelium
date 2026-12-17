// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestThinkingBatcher_InitialState(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-1")

	if tb.State() != thinkingIdle {
		t.Errorf("expected state thinkingIdle (%d), got %d", thinkingIdle, tb.State())
	}
	if tb.Content() != "" {
		t.Errorf("expected empty content, got %q", tb.Content())
	}
	if tb.Len() != 0 {
		t.Errorf("expected length 0, got %d", tb.Len())
	}
	if tb.IsTruncated() {
		t.Error("expected IsTruncated() == false for new batcher")
	}
	if tb.DurationMs() != 0 {
		t.Errorf("expected DurationMs() == 0 for new batcher, got %d", tb.DurationMs())
	}
}

func TestThinkingBatcher_AddThinking_FirstChunk(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-2")

	isFirst := tb.AddThinking("thinking about it...")
	if !isFirst {
		t.Error("expected AddThinking to return true for first chunk")
	}
	if tb.State() != thinkingActive {
		t.Errorf("expected state thinkingActive (%d), got %d", thinkingActive, tb.State())
	}
	if tb.Content() != "thinking about it..." {
		t.Errorf("expected content %q, got %q", "thinking about it...", tb.Content())
	}
}

func TestThinkingBatcher_AddThinking_SubsequentChunks(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-3")

	_ = tb.AddThinking("first")
	isFirst := tb.AddThinking("second")
	if isFirst {
		t.Error("expected AddThinking to return false for second chunk")
	}

	isFirst = tb.AddThinking("third")
	if isFirst {
		t.Error("expected AddThinking to return false for third chunk")
	}
}

func TestThinkingBatcher_TransitionToContent(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-4")

	tb.AddThinking("some reasoning")

	hadThinking := tb.TransitionToContent()
	if !hadThinking {
		t.Error("expected TransitionToContent to return true when active")
	}
	if tb.State() != thinkingDone {
		t.Errorf("expected state thinkingDone (%d), got %d", thinkingDone, tb.State())
	}
}

func TestThinkingBatcher_TransitionToContent_NotActive(t *testing.T) {
	t.Parallel()
	// Test from idle state
	tbIdle := NewThinkingBatcher("block-5a")
	hadThinking := tbIdle.TransitionToContent()
	if hadThinking {
		t.Error("expected TransitionToContent to return false when idle")
	}

	// Test from done state (transition twice)
	tbDone := NewThinkingBatcher("block-5b")
	tbDone.AddThinking("reasoning")
	tbDone.TransitionToContent()

	hadThinking = tbDone.TransitionToContent()
	if hadThinking {
		t.Error("expected TransitionToContent to return false when already done")
	}
}

func TestThinkingBatcher_ForceClose(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-6")

	tb.AddThinking("reasoning in progress")

	hadThinking := tb.ForceClose()
	if !hadThinking {
		t.Error("expected ForceClose to return true when active")
	}
	if tb.State() != thinkingDone {
		t.Errorf("expected state thinkingDone (%d), got %d", thinkingDone, tb.State())
	}
}

func TestThinkingBatcher_ForceClose_AlreadyDone(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-7")

	tb.AddThinking("reasoning")
	tb.TransitionToContent() // now done

	hadThinking := tb.ForceClose()
	if hadThinking {
		t.Error("expected ForceClose to return false when already done")
	}

	// Also test ForceClose from idle
	tbIdle := NewThinkingBatcher("block-7b")
	hadThinking = tbIdle.ForceClose()
	if hadThinking {
		t.Error("expected ForceClose to return false when idle")
	}
}

func TestThinkingBatcher_BoundedAccumulation(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-8")

	// Write a chunk that is exactly MaxThinkingBytes
	bigChunk := strings.Repeat("A", MaxThinkingBytes)
	tb.AddThinking(bigChunk)

	if tb.Len() != MaxThinkingBytes {
		t.Errorf("expected length %d, got %d", MaxThinkingBytes, tb.Len())
	}
	if tb.IsTruncated() {
		t.Error("expected IsTruncated() == false when exactly at limit")
	}

	// Adding one more byte should trigger truncation
	tb.AddThinking("B")
	if tb.Len() != MaxThinkingBytes {
		t.Errorf("expected length to stay at %d after overflow, got %d", MaxThinkingBytes, tb.Len())
	}
	if !tb.IsTruncated() {
		t.Error("expected IsTruncated() == true after exceeding MaxThinkingBytes")
	}

	// Verify content is the original big chunk (no extra bytes)
	if tb.Content() != bigChunk {
		t.Errorf("expected content to be exactly %d 'A' characters", MaxThinkingBytes)
	}
}

func TestThinkingBatcher_IgnoreThinkingAfterDone(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-9")

	tb.AddThinking("reasoning")
	tb.TransitionToContent()

	isFirst := tb.AddThinking("should be ignored")
	if isFirst {
		t.Error("expected AddThinking to return false after TransitionToContent")
	}

	if tb.Content() != "reasoning" {
		t.Errorf("expected content %q, got %q", "reasoning", tb.Content())
	}
}

func TestThinkingBatcher_DurationMs(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-10")

	tb.AddThinking("start")
	time.Sleep(10 * time.Millisecond)

	dur := tb.DurationMs()
	if dur <= 0 {
		t.Errorf("expected positive DurationMs after thinking started, got %d", dur)
	}
}

func TestThinkingBatcher_BlockID(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("my-unique-block-id")

	if tb.BlockID() != "my-unique-block-id" {
		t.Errorf("expected BlockID %q, got %q", "my-unique-block-id", tb.BlockID())
	}
}

func TestThinkingBatcher_ContentAccumulation(t *testing.T) {
	t.Parallel()
	tb := NewThinkingBatcher("block-12")

	tb.AddThinking("Hello ")
	tb.AddThinking("world ")
	tb.AddThinking("from thinking")

	expected := "Hello world from thinking"
	if tb.Content() != expected {
		t.Errorf("expected content %q, got %q", expected, tb.Content())
	}
	if tb.Len() != len(expected) {
		t.Errorf("expected length %d, got %d", len(expected), tb.Len())
	}
}

func TestThinkingBatcher_ConcurrentSafety(t *testing.T) {
	tb := NewThinkingBatcher("block-13")

	const goroutines = 50
	const chunksPerGoroutine = 100

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < chunksPerGoroutine; j++ {
				tb.AddThinking("x")
				_ = tb.State()
				_ = tb.Content()
				_ = tb.Len()
				_ = tb.IsTruncated()
				_ = tb.DurationMs()
			}
		}()
	}

	wg.Wait()

	// Verify no panic and state is consistent
	if tb.State() != thinkingActive {
		t.Errorf("expected state thinkingActive after concurrent adds, got %d", tb.State())
	}

	contentLen := tb.Len()
	expectedMax := goroutines * chunksPerGoroutine // each "x" is 1 byte
	if contentLen > expectedMax {
		t.Errorf("content length %d exceeds expected max %d", contentLen, expectedMax)
	}
	if contentLen > MaxThinkingBytes {
		t.Errorf("content length %d exceeds MaxThinkingBytes %d", contentLen, MaxThinkingBytes)
	}
}
