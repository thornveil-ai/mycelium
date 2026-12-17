// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Compile-time check: Registry must satisfy PeerRegistry.
var _ PeerRegistry = (*Registry)(nil)

// ============================================================================
// PEER REGISTRY IMPLEMENTATION
// ============================================================================

// Registry is a thread-safe implementation of the PeerRegistry interface.
// Peers are keyed by NodeID and automatically expired when not seen within
// the configured PeerTimeout. A background goroutine handles expiry.
type Registry struct {
	mu          sync.RWMutex
	peers       map[string]*Peer
	peerTimeout time.Duration
	logger      *slog.Logger

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewRegistry creates a new Registry with the given timeout. A background
// goroutine runs to expire stale peers. Call Close to stop it.
func NewRegistry(peerTimeout time.Duration, logger *slog.Logger) *Registry {
	r := &Registry{
		peers:       make(map[string]*Peer),
		peerTimeout: peerTimeout,
		logger:      logger.With("subsystem", "registry"),
		stopCh:      make(chan struct{}),
	}

	r.wg.Add(1)
	go r.expiryLoop()

	return r
}

// Close stops the background expiry goroutine.
func (r *Registry) Close() {
	close(r.stopCh)
	r.wg.Wait()
}

// ============================================================================
// REGISTRATION
// ============================================================================

// Register adds or updates a peer in the registry.
// If the peer already exists, its fields are updated and LastSeen is refreshed.
// On update, reputation is blended (80% old / 20% new) to smooth transitions.
func (r *Registry) Register(peer *Peer) {
	if peer == nil || peer.NodeID == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	existing, found := r.peers[peer.NodeID]
	if found {
		// Update mutable fields, preserve reputation history.
		existing.Address = peer.Address
		existing.Model = peer.Model
		existing.Quantization = peer.Quantization
		existing.ContextWindow = peer.ContextWindow
		existing.ThroughputTPS = peer.ThroughputTPS
		existing.Classification = peer.Classification
		existing.Load = peer.Load
		existing.LastSeen = time.Now()
		existing.MissedChecks = 0 // Registration counts as a sighting.
		// Reputation: blend toward advertised value (smooth updates).
		if peer.Reputation > 0 {
			existing.Reputation = existing.Reputation*0.8 + peer.Reputation*0.2
		}
	} else {
		peer.LastSeen = time.Now()
		if peer.Reputation <= 0 {
			peer.Reputation = 0.5 // Default neutral reputation.
		}
		peer.MissedChecks = 0
		r.peers[peer.NodeID] = peer
		r.logger.Info("peer added",
			"peer_node_id", peer.NodeID,
			"address", peer.Address,
			"model", peer.Model,
		)
	}
}

// Remove removes a peer from the registry by NodeID.
func (r *Registry) Remove(nodeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if peer, found := r.peers[nodeID]; found {
		delete(r.peers, nodeID)
		r.logger.Info("peer removed",
			"peer_node_id", peer.NodeID,
			"address", peer.Address,
		)
	}
}

// ============================================================================
// QUERIES
// ============================================================================

// Get returns a peer by NodeID, or nil if not found.
func (r *Registry) Get(nodeID string) *Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.peers[nodeID]
}

// List returns all known peers, including offline ones.
// The returned slice is a snapshot; callers may read it without holding a lock.
func (r *Registry) List() []*Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]*Peer, 0, len(r.peers))
	for _, p := range r.peers {
		result = append(result, p)
	}
	return result
}

// Count returns the number of peers in the registry.
func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.peers)
}

// GetCapable returns peers that meet the minimum context window requirement
// and match the given classification level. Only online peers (seen within
// PeerTimeout and fewer than MaxMissedChecks) are returned.
//
// If classification is empty, all classifications are accepted.
func (r *Registry) GetCapable(minContext int, classification string) []*Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var result []*Peer
	for _, p := range r.peers {
		if !p.IsOnline(r.peerTimeout) {
			continue
		}
		if p.ContextWindow < minContext {
			continue
		}
		if classification != "" && !classificationSatisfies(p.Classification, classification) {
			continue
		}
		result = append(result, p)
	}
	return result
}

// SelectBest picks the best peer for a query with the given complexity and
// classification. Selection is based on a composite score that balances
// throughput, load, context capacity, and reputation.
//
// Returns nil if no suitable peer is available.
func (r *Registry) SelectBest(complexity string, classification string) *Peer {
	minContext := contextForComplexity(complexity)

	candidates := r.GetCapable(minContext, classification)
	if len(candidates) == 0 {
		return nil
	}

	// Score each candidate. Higher is better.
	sort.Slice(candidates, func(i, j int) bool {
		return peerScore(candidates[i]) > peerScore(candidates[j])
	})

	best := candidates[0]
	r.logger.Info("peer selected",
		"peer_node_id", best.NodeID,
		"score", peerScore(best),
		"complexity", complexity,
		"classification", classification,
		"candidates", len(candidates),
	)

	return best
}

// ============================================================================
// MISSED-CHECK COUNTERS
// ============================================================================

// IncrementMissed increments the missed-check counter for a peer.
// Returns the new counter value, or -1 if the peer is not found.
func (r *Registry) IncrementMissed(nodeID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, found := r.peers[nodeID]
	if !found {
		return -1
	}
	p.MissedChecks++
	return p.MissedChecks
}

// ResetMissed resets the missed-check counter for a peer and refreshes
// its LastSeen timestamp. Called when a health check succeeds.
func (r *Registry) ResetMissed(nodeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, found := r.peers[nodeID]
	if !found {
		return
	}
	wasOffline := p.MissedChecks >= MaxMissedChecks
	p.MissedChecks = 0
	p.LastSeen = time.Now()

	if wasOffline {
		r.logger.Info("peer recovered",
			"peer_node_id", nodeID,
			"address", p.Address,
		)
	}
}

// ============================================================================
// SCORING
// ============================================================================

// peerScore computes a composite quality score for peer selection.
// Factors:
//   - ThroughputTPS: higher is better (normalized to 0-1 assuming max 200 TPS)
//   - Load: lower is better (inverted)
//   - Reputation: direct 0-1 factor
//   - ContextWindow: bonus for larger context (normalized assuming max 500K)
func peerScore(p *Peer) float64 {
	const (
		weightThroughput = 0.30
		weightLoad       = 0.30
		weightReputation = 0.25
		weightContext    = 0.15
	)

	throughputNorm := clamp(p.ThroughputTPS/200.0, 0, 1)
	loadNorm := 1.0 - clamp(p.Load, 0, 1)
	reputationNorm := clamp(p.Reputation, 0, 1)
	contextNorm := clamp(float64(p.ContextWindow)/500000.0, 0, 1)

	return throughputNorm*weightThroughput +
		loadNorm*weightLoad +
		reputationNorm*weightReputation +
		contextNorm*weightContext
}

// clamp restricts v to the range [lo, hi].
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// contextForComplexity maps a complexity string to the minimum context window
// needed. This is a rough heuristic; the router should refine this.
func contextForComplexity(complexity string) int {
	switch complexity {
	case "trivial":
		return 2048
	case "simple":
		return 4096
	case "moderate":
		return 8192
	case "complex":
		return 32768
	case "expert":
		return 65536
	default:
		return 4096
	}
}

// classificationSatisfies returns true if the peer's classification level
// is at least as restrictive as the required level.
func classificationSatisfies(peerClass, requiredClass string) bool {
	// Classification hierarchy: higher index = more restrictive.
	hierarchy := map[string]int{
		"UNCLASS": 0,
		"CUI":     1,
		"SECRET":  2,
		"TS":      3,
	}

	peerLevel, peerOK := hierarchy[peerClass]
	reqLevel, reqOK := hierarchy[requiredClass]

	if !peerOK || !reqOK {
		// Unknown classification: require exact match.
		return peerClass == requiredClass
	}

	// Peer must be at least as restrictive as required.
	return peerLevel >= reqLevel
}

// ============================================================================
// EXPIRY
// ============================================================================

// expiryLoop runs in the background and removes peers that have not been
// seen within the PeerTimeout AND have exceeded MaxMissedChecks.
func (r *Registry) expiryLoop() {
	defer r.wg.Done()

	// Check every 1/3 of the timeout period for responsive cleanup.
	interval := r.peerTimeout / 3
	if interval < 5*time.Second {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			r.expireStale()
		}
	}
}

// expireStale removes peers that are both past the timeout window and have
// exceeded the maximum missed-check count.
func (r *Registry) expireStale() {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	for id, p := range r.peers {
		timeSince := now.Sub(p.LastSeen)
		if timeSince > r.peerTimeout && p.MissedChecks >= MaxMissedChecks {
			delete(r.peers, id)
			r.logger.Info("peer expired",
				"peer_node_id", p.NodeID,
				"address", p.Address,
				"last_seen_ago", timeSince.Round(time.Second),
				"missed_checks", p.MissedChecks,
			)
		}
	}
}
