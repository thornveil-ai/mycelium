// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"strings"
	"sync"
	"time"
)

// thinkingState tracks the thinking phase as a state machine.
type thinkingState int

const (
	thinkingIdle   thinkingState = iota // No thinking started
	thinkingActive                      // Thinking chunks arriving
	thinkingDone                        // First content arrived or stream done
)

// MaxThinkingBytes is the maximum size of accumulated thinking content (100KB).
// Extended-thinking models (DeepSeek-R1, Qwen3 deep) can produce very long
// reasoning chains; this prevents unbounded memory growth.
const MaxThinkingBytes = 100 * 1024

// ThinkingBatcher accumulates thinking content and provides bounded,
// state-machine-driven management of the thinking lifecycle.
//
// It solves three problems from the original implementation:
//   - State machine replaces error-prone boolean pairs (thinkingStarted/thinkingStopped)
//   - Bounded accumulation prevents OOM from extended thinking chains
//   - Centralized state makes cleanup on cancellation reliable
type ThinkingBatcher struct {
	mu        sync.Mutex
	state     thinkingState
	buf       strings.Builder
	truncated bool
	startTime time.Time
	blockID   string
}

// NewThinkingBatcher creates a new batcher in idle state.
func NewThinkingBatcher(blockID string) *ThinkingBatcher {
	return &ThinkingBatcher{
		blockID: blockID,
	}
}

// State returns the current thinking state (thread-safe).
func (tb *ThinkingBatcher) State() thinkingState {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.state
}

// AddThinking accumulates a thinking chunk. Returns true if this is the first
// thinking chunk (state transitions from Idle → Active), signaling that a
// thinking_start event should be sent.
func (tb *ThinkingBatcher) AddThinking(content string) (isFirst bool) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	if tb.state == thinkingDone {
		return false // Ignore thinking after content started
	}

	if tb.state == thinkingIdle {
		tb.state = thinkingActive
		tb.startTime = time.Now()
		isFirst = true
	}

	// Bounded accumulation
	if tb.buf.Len()+len(content) > MaxThinkingBytes {
		remaining := MaxThinkingBytes - tb.buf.Len()
		if remaining > 0 {
			tb.buf.WriteString(content[:remaining])
		}
		tb.truncated = true
		return isFirst
	}

	tb.buf.WriteString(content)
	return isFirst
}

// TransitionToContent marks thinking as done. Returns true if there was an
// active thinking phase to close (state transitions from Active → Done),
// signaling that a thinking_stop event should be sent.
func (tb *ThinkingBatcher) TransitionToContent() (hadThinking bool) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	if tb.state == thinkingActive {
		tb.state = thinkingDone
		return true
	}
	return false
}

// ForceClose ensures thinking is stopped (e.g., on stream cancellation or Done chunk).
// Returns true if there was active thinking to close.
func (tb *ThinkingBatcher) ForceClose() (hadThinking bool) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	if tb.state == thinkingActive {
		tb.state = thinkingDone
		return true
	}
	return false
}

// Content returns the accumulated thinking content.
func (tb *ThinkingBatcher) Content() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.buf.String()
}

// Len returns the current size of accumulated thinking.
func (tb *ThinkingBatcher) Len() int {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.buf.Len()
}

// IsTruncated returns true if thinking was truncated due to MaxThinkingBytes.
func (tb *ThinkingBatcher) IsTruncated() bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.truncated
}

// DurationMs returns the thinking duration in milliseconds.
func (tb *ThinkingBatcher) DurationMs() int64 {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.startTime.IsZero() {
		return 0
	}
	return time.Since(tb.startTime).Milliseconds()
}

// BlockID returns the thinking block ID.
func (tb *ThinkingBatcher) BlockID() string {
	return tb.blockID
}
