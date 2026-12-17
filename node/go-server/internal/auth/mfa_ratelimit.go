// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"sync"
	"time"
)

// =============================================================================
// MFA RATE LIMITER
// =============================================================================

// MFARateLimiter provides per-user TOTP attempt rate limiting to prevent
// brute-force attacks against MFA codes. After maxAttempts failures within
// the configured window, further attempts are rejected until the window resets.
type MFARateLimiter struct {
	mu          sync.Mutex
	attempts    map[string]*rateLimitEntry // userID -> entry
	maxAttempts int
	window      time.Duration
	stopCleanup chan struct{}
}

// rateLimitEntry tracks failed MFA attempts for a single user.
type rateLimitEntry struct {
	count       int
	windowStart time.Time
}

// NewMFARateLimiter creates a new MFARateLimiter with the given limits.
// Typical values: maxAttempts=5, window=5*time.Minute.
// A background goroutine periodically removes expired entries to prevent
// unbounded memory growth. Call Stop() when the limiter is no longer needed.
func NewMFARateLimiter(maxAttempts int, window time.Duration) *MFARateLimiter {
	rl := &MFARateLimiter{
		attempts:    make(map[string]*rateLimitEntry),
		maxAttempts: maxAttempts,
		window:      window,
		stopCleanup: make(chan struct{}),
	}
	go rl.cleanupLoop()
	return rl
}

// Allow checks whether the given user is allowed another MFA attempt.
// Returns true if the user has not exceeded maxAttempts within the current window.
func (rl *MFARateLimiter) Allow(userID string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	entry, exists := rl.attempts[userID]
	if !exists {
		return true
	}

	// If the window has expired, reset and allow.
	if time.Since(entry.windowStart) > rl.window {
		delete(rl.attempts, userID)
		return true
	}

	return entry.count < rl.maxAttempts
}

// Record records a failed MFA attempt for the given user.
func (rl *MFARateLimiter) Record(userID string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	entry, exists := rl.attempts[userID]
	if !exists || time.Since(entry.windowStart) > rl.window {
		rl.attempts[userID] = &rateLimitEntry{
			count:       1,
			windowStart: time.Now(),
		}
		return
	}

	entry.count++
}

// Reset clears the rate limit state for a user after a successful verification.
func (rl *MFARateLimiter) Reset(userID string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	delete(rl.attempts, userID)
}

// Stop shuts down the background cleanup goroutine.
func (rl *MFARateLimiter) Stop() {
	close(rl.stopCleanup)
}

// cleanupLoop runs periodically (at the rate-limit window interval) and removes
// expired entries from the attempts map to prevent unbounded memory growth.
func (rl *MFARateLimiter) cleanupLoop() {
	// Cleanup interval is the rate limit window (entries expire after this).
	ticker := time.NewTicker(rl.window)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			rl.purgeExpired()
		case <-rl.stopCleanup:
			return
		}
	}
}

// purgeExpired removes all entries whose window has expired.
func (rl *MFARateLimiter) purgeExpired() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	for userID, entry := range rl.attempts {
		if time.Since(entry.windowStart) > rl.window {
			delete(rl.attempts, userID)
		}
	}
}
