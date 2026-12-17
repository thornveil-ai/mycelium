// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"sync"
	"time"
)

// RevocationSet tracks revoked JWT token IDs with automatic expiry cleanup.
// This in-memory implementation is suitable for single-instance deployments.
// For distributed systems, use Redis or similar.
type RevocationSet struct {
	mu      sync.RWMutex
	entries map[string]time.Time // tokenID -> expiry
	stopCh  chan struct{}
}

// NewRevocationSet creates a new RevocationSet and starts a background cleanup
// goroutine that runs every 5 minutes to remove expired entries.
func NewRevocationSet() *RevocationSet {
	r := &RevocationSet{
		entries: make(map[string]time.Time),
		stopCh:  make(chan struct{}),
	}
	go r.cleanupLoop()
	return r
}

// Revoke adds a token ID to the revocation set with the given expiry time.
// After the expiry time, the entry will be automatically removed by the cleanup goroutine.
func (r *RevocationSet) Revoke(tokenID string, expiry time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[tokenID] = expiry
}

// IsRevoked checks if a token ID is in the revocation set and has not yet expired.
func (r *RevocationSet) IsRevoked(tokenID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	expiry, exists := r.entries[tokenID]
	if !exists {
		return false
	}

	// If the entry has expired, it is no longer considered revoked
	// (the token itself would fail validation anyway).
	if time.Now().After(expiry) {
		return false
	}

	return true
}

// cleanup removes all expired entries from the revocation set.
func (r *RevocationSet) cleanup() {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	for tokenID, expiry := range r.entries {
		if now.After(expiry) {
			delete(r.entries, tokenID)
		}
	}
}

// cleanupLoop runs cleanup every 5 minutes until Close is called.
func (r *RevocationSet) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			r.cleanup()
		case <-r.stopCh:
			return
		}
	}
}

// Close stops the background cleanup goroutine.
func (r *RevocationSet) Close() {
	close(r.stopCh)
}
