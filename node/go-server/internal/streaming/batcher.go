// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"strings"
	"sync"
	"time"
)

// TokenBatcher accumulates tokens and flushes at configurable intervals.
type TokenBatcher struct {
	mu         sync.Mutex
	buffer     strings.Builder
	interval   time.Duration
	flushFn    func(content string) error
	timer      *time.Timer
	firstToken bool // flush immediately on first token
	closed     bool
}

// NewTokenBatcher creates a new batcher that calls flushFn at the given interval.
func NewTokenBatcher(interval time.Duration, flushFn func(string) error) *TokenBatcher {
	return &TokenBatcher{
		interval:   interval,
		flushFn:    flushFn,
		firstToken: true,
	}
}

// Add appends a token to the buffer. The first token is flushed immediately.
// Subsequent tokens are batched and flushed when the timer fires.
func (tb *TokenBatcher) Add(content string) {
	tb.mu.Lock()

	if tb.closed {
		tb.mu.Unlock()
		return
	}

	tb.buffer.WriteString(content)

	if tb.firstToken {
		tb.firstToken = false
		s := tb.buffer.String()
		tb.buffer.Reset()
		tb.mu.Unlock()
		// Call flushFn outside lock to avoid deadlock with streamMu.
		tb.flushFn(s)
		return
	}

	// Start a timer if one isn't already running.
	if tb.timer == nil {
		tb.timer = time.AfterFunc(tb.interval, func() {
			tb.mu.Lock()
			s := tb.drainLocked()
			tb.mu.Unlock()
			if s != "" {
				tb.flushFn(s)
			}
		})
	}
	tb.mu.Unlock()
}

// Flush immediately flushes any buffered content.
func (tb *TokenBatcher) Flush() error {
	tb.mu.Lock()
	s := tb.drainLocked()
	tb.mu.Unlock()
	if s != "" {
		return tb.flushFn(s)
	}
	return nil
}

// Close flushes remaining content and marks the batcher as closed.
func (tb *TokenBatcher) Close() error {
	tb.mu.Lock()
	tb.closed = true
	if tb.timer != nil {
		tb.timer.Stop()
		tb.timer = nil
	}
	s := tb.drainLocked()
	tb.mu.Unlock()
	if s != "" {
		return tb.flushFn(s)
	}
	return nil
}

// drainLocked extracts buffered content and resets the buffer.
// Caller must hold tb.mu.
func (tb *TokenBatcher) drainLocked() string {
	if tb.timer != nil {
		tb.timer.Stop()
		tb.timer = nil
	}
	if tb.buffer.Len() == 0 {
		return ""
	}
	s := tb.buffer.String()
	tb.buffer.Reset()
	return s
}
