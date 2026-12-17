// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandbox

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// =============================================================================
// POOL: Pre-warmed container pool for low-latency sandbox creation
//
// Maintains a pool of idle, pre-created containers that can be assigned to
// conversations on demand. When a sandbox is requested, the pool tries to:
//   1. Return an existing sandbox for the conversation (affinity)
//   2. Assign a pre-warmed container from the pool
//   3. Create a new container on-demand (fallback)
//
// A background goroutine keeps the pool topped up to the target size.
// =============================================================================

// Pool manages a set of pre-warmed sandbox containers.
type Pool struct {
	manager  *Manager
	warmPool chan *Sandbox // buffered channel of ready-to-use sandboxes
	poolSize int          // target number of warm containers

	mu       sync.Mutex
	stopCh   chan struct{}
	stopped  bool
}

// NewPool creates a sandbox pool with the given target size.
// It starts a background goroutine to keep the pool warm.
func NewPool(manager *Manager, size int) *Pool {
	if size <= 0 {
		size = 2
	}

	p := &Pool{
		manager:  manager,
		warmPool: make(chan *Sandbox, size),
		poolSize: size,
		stopCh:   make(chan struct{}),
	}

	// Start warm-up in background
	go p.warmUp()

	log.Printf("SANDBOX_POOL | started pool_size=%d", size)
	return p
}

// Acquire gets a sandbox for the given conversation. It checks:
//   1. Conversation affinity (reuse existing sandbox)
//   2. Pre-warmed pool
//   3. On-demand creation (if pool is empty)
func (p *Pool) Acquire(conversationID, classification string) (*Sandbox, error) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil, fmt.Errorf("sandbox pool is shut down")
	}
	p.mu.Unlock()

	// 1. Check conversation affinity
	if sb, ok := p.manager.GetSandboxForConversation(conversationID); ok {
		log.Printf("SANDBOX_POOL_REUSE | id=%s conversation=%s", sb.ID, conversationID)
		return sb, nil
	}

	// 2. Try to get from warm pool (non-blocking)
	select {
	case sb := <-p.warmPool:
		// Assign the pre-warmed sandbox to this conversation
		p.manager.mu.Lock()
		sb.ConversationID = conversationID
		sb.Classification = classification
		sb.LastUsedAt = time.Now()
		if conversationID != "" {
			p.manager.conversationMap[conversationID] = sb.ID
		}

		// Apply classification-specific network policy
		// For pre-warmed containers that need different network settings,
		// we need to recreate. Check if network matches.
		needsAirGap := isCUIClassification(classification)
		currentlyAirGapped := sb.Config.NetworkMode == "none"

		p.manager.mu.Unlock()

		if needsAirGap != currentlyAirGapped {
			// Network mismatch — can't reuse, stop and create new
			log.Printf("SANDBOX_POOL_NETWORK_MISMATCH | id=%s need_airgap=%v has_airgap=%v",
				sb.ID, needsAirGap, currentlyAirGapped)
			_ = p.manager.StopSandbox(sb.ID)
			// Fall through to on-demand creation
		} else {
			log.Printf("SANDBOX_POOL_ASSIGN | id=%s conversation=%s classification=%s",
				sb.ID, conversationID, classification)
			return sb, nil
		}

	default:
		// Pool empty — fall through
	}

	// 3. On-demand creation
	config := DefaultSandboxConfig()
	sb, err := p.manager.CreateSandbox(conversationID, classification, config)
	if err != nil {
		return nil, fmt.Errorf("on-demand sandbox creation failed: %w", err)
	}

	log.Printf("SANDBOX_POOL_ONDEMAND | id=%s conversation=%s classification=%s",
		sb.ID, conversationID, classification)
	return sb, nil
}

// Release returns a sandbox to the pool if it's still healthy, or stops it.
func (p *Pool) Release(sb *Sandbox) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		_ = p.manager.StopSandbox(sb.ID)
		return
	}
	p.mu.Unlock()

	// Only return to pool if in ready state and pool isn't full
	if sb.Status != StatusReady {
		_ = p.manager.StopSandbox(sb.ID)
		return
	}

	// Clear conversation affinity before returning to pool
	p.manager.mu.Lock()
	if sb.ConversationID != "" {
		delete(p.manager.conversationMap, sb.ConversationID)
	}
	sb.ConversationID = ""
	sb.Classification = "UNCLASSIFIED"
	sb.LastUsedAt = time.Now()
	p.manager.mu.Unlock()

	// Try to return to pool (non-blocking)
	select {
	case p.warmPool <- sb:
		log.Printf("SANDBOX_POOL_RETURNED | id=%s", sb.ID)
	default:
		// Pool is full — stop the sandbox
		log.Printf("SANDBOX_POOL_FULL | id=%s (stopping excess sandbox)", sb.ID)
		_ = p.manager.StopSandbox(sb.ID)
	}
}

// warmUp is a background goroutine that keeps the pool at the target size.
func (p *Pool) warmUp() {
	// Initial warm-up with a small delay to let the server finish starting
	time.Sleep(2 * time.Second)
	p.fillPool()

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.fillPool()
		}
	}
}

// fillPool creates containers to bring the warm pool up to target size.
func (p *Pool) fillPool() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	for len(p.warmPool) < p.poolSize {
		// Check that we haven't hit the global sandbox limit
		if p.manager.ActiveCount() >= p.manager.config.MaxSandboxes {
			log.Printf("SANDBOX_POOL_WARMUP | skipping (global limit reached: %d/%d)",
				p.manager.ActiveCount(), p.manager.config.MaxSandboxes)
			break
		}

		config := DefaultSandboxConfig()
		// Pre-warmed containers default to UNCLASSIFIED (bridge network)
		// They will be reconfigured when assigned via Acquire()
		sb, err := p.manager.CreateSandbox("", "UNCLASSIFIED", config)
		if err != nil {
			log.Printf("SANDBOX_POOL_WARMUP_ERR | error=%v", err)
			break
		}

		select {
		case p.warmPool <- sb:
			log.Printf("SANDBOX_POOL_WARMUP | id=%s pool_size=%d/%d",
				sb.ID, len(p.warmPool), p.poolSize)
		default:
			// Pool filled while we were creating — stop the excess
			_ = p.manager.StopSandbox(sb.ID)
			return
		}
	}
}

// Shutdown drains the pool and stops all pooled containers.
func (p *Pool) Shutdown() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	close(p.stopCh)
	p.mu.Unlock()

	// Drain and stop all pooled containers
	drained := 0
	for {
		select {
		case sb := <-p.warmPool:
			_ = p.manager.StopSandbox(sb.ID)
			drained++
		default:
			log.Printf("SANDBOX_POOL_SHUTDOWN | drained=%d", drained)
			return
		}
	}
}

// Size returns the current number of warm containers in the pool.
func (p *Pool) Size() int {
	return len(p.warmPool)
}

// IsAvailable returns true if the underlying manager has Docker available.
func (p *Pool) IsAvailable() bool {
	return p.manager.IsAvailable()
}
