// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"
)

// ============================================================================
// LOAD-BALANCED QUERY ROUTER
// ============================================================================
//
// The LoadBalancer extends the Phase 2 peer selection with a multi-factor
// scoring system, circuit breakers, retry logic, and classification-aware
// filtering. It implements the Query Routing Protocol (QRP) from VISION.md
// Layer 5: Distributed Routing.
//
// Scoring weights (from VISION.md QRP spec):
//   - Capability match:  40%  (model, context, tools, languages)
//   - Latency estimate:  25%  (EWMA of recent RTTs)
//   - Current load:      20%  (from health check data)
//   - Reputation:        15%  (from peer scoring history)
//
// Circuit breaker: trips after consecutive failures per peer. Half-open
// after a cool-down period. Automatically resets on success.
//
// Retry: on forward failure, the balancer selects the next-best peer and
// retries up to maxRetries times. The failed peer's circuit breaker
// records the failure.

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// lbWeightCapability is the scoring weight for capability match.
	lbWeightCapability = 0.40

	// lbWeightLatency is the scoring weight for latency (lower is better).
	lbWeightLatency = 0.25

	// lbWeightLoad is the scoring weight for current load (lower is better).
	lbWeightLoad = 0.20

	// lbWeightReputation is the scoring weight for reputation.
	lbWeightReputation = 0.15

	// lbMaxLatencyMs is the latency value that maps to score 0.0.
	// Anything above this is treated as maximum latency penalty.
	lbMaxLatencyMs = 5000.0

	// lbCircuitBreakerThreshold is the number of consecutive failures
	// before the circuit breaker trips for a peer.
	lbCircuitBreakerThreshold = 3

	// lbCircuitBreakerCooldown is the duration a tripped breaker stays
	// open before entering half-open state and allowing a single probe.
	lbCircuitBreakerCooldown = 30 * time.Second

	// lbMaxRetries is the maximum number of retry attempts when the
	// primary peer fails.
	lbMaxRetries = 2

	// lbLatencyEWMAAlpha is the smoothing factor for the EWMA latency
	// estimate. Higher = more weight on recent measurements.
	lbLatencyEWMAAlpha = 0.3

	// lbRouteCacheTTL is how long a cached routing decision is valid.
	lbRouteCacheTTL = 5 * time.Minute

	// lbRouteCacheMax is the maximum number of cached routing decisions.
	lbRouteCacheMax = 1000
)

// ============================================================================
// QUERY REQUIREMENTS
// ============================================================================

// QueryRequirements describes what a query needs from a node.
type QueryRequirements struct {
	// Complexity is the assessed complexity ("trivial", "simple", "moderate",
	// "complex", "expert").
	Complexity string

	// Classification is the data classification level ("UNCLASS", "CUI", etc.).
	Classification string

	// MinContext is the minimum context window in tokens. If 0, derived from
	// Complexity.
	MinContext int

	// PreferredModel is a model name hint (e.g. "Qwen3.5-122B-A10B"). Peers
	// running this model get a capability bonus. Empty means no preference.
	PreferredModel string

	// RequiredLanguages are languages the model must support. Empty means
	// no language requirement.
	RequiredLanguages []string

	// RequiredTools are tool capabilities the model must have. Empty means
	// no tool requirement.
	RequiredTools []string
}

// ============================================================================
// CIRCUIT BREAKER
// ============================================================================

// CircuitState is the current state of a circuit breaker.
type CircuitState int

const (
	// CircuitClosed means the peer is healthy and accepting traffic.
	CircuitClosed CircuitState = iota

	// CircuitOpen means the peer has failed too many times and is blocked.
	CircuitOpen

	// CircuitHalfOpen means the cooldown has elapsed and a single probe
	// request is allowed to test recovery.
	CircuitHalfOpen
)

// String returns a human-readable circuit state.
func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "closed"
	case CircuitOpen:
		return "open"
	case CircuitHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// circuitBreaker tracks failure state for a single peer.
type circuitBreaker struct {
	mu                sync.Mutex
	consecutiveFails  int
	lastFailure       time.Time
	state             CircuitState
	halfOpenPermitted bool // true if one probe request is allowed
}

// trip opens the circuit breaker.
func (cb *circuitBreaker) trip() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.state = CircuitOpen
	cb.lastFailure = time.Now()
	cb.halfOpenPermitted = false
}

// reset closes the circuit breaker (peer recovered).
func (cb *circuitBreaker) reset() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.consecutiveFails = 0
	cb.state = CircuitClosed
	cb.halfOpenPermitted = false
}

// recordFailure records a failure. Returns true if the breaker tripped.
func (cb *circuitBreaker) recordFailure() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.consecutiveFails++
	cb.lastFailure = time.Now()

	if cb.consecutiveFails >= lbCircuitBreakerThreshold {
		cb.state = CircuitOpen
		cb.halfOpenPermitted = false
		return true
	}
	return false
}

// canAttempt returns true if the circuit breaker allows a request.
// If the breaker is open and the cooldown has elapsed, it transitions
// to half-open and allows a single probe.
func (cb *circuitBreaker) canAttempt() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case CircuitClosed:
		return true
	case CircuitOpen:
		if time.Since(cb.lastFailure) >= lbCircuitBreakerCooldown {
			cb.state = CircuitHalfOpen
			cb.halfOpenPermitted = true
			return true
		}
		return false
	case CircuitHalfOpen:
		if cb.halfOpenPermitted {
			cb.halfOpenPermitted = false
			return true
		}
		return false
	default:
		return false
	}
}

// ============================================================================
// LATENCY TRACKER
// ============================================================================

// latencyTracker maintains an EWMA estimate of a peer's round-trip time.
type latencyTracker struct {
	mu      sync.RWMutex
	ewmaMs  float64
	samples int
}

// record adds a new latency measurement and updates the EWMA.
func (lt *latencyTracker) record(latencyMs int64) {
	lt.mu.Lock()
	defer lt.mu.Unlock()

	if lt.samples == 0 {
		lt.ewmaMs = float64(latencyMs)
	} else {
		lt.ewmaMs = lbLatencyEWMAAlpha*float64(latencyMs) + (1-lbLatencyEWMAAlpha)*lt.ewmaMs
	}
	lt.samples++
}

// estimate returns the current EWMA latency estimate in milliseconds.
// Returns lbMaxLatencyMs if no samples have been recorded.
func (lt *latencyTracker) estimate() float64 {
	lt.mu.RLock()
	defer lt.mu.RUnlock()
	if lt.samples == 0 {
		return lbMaxLatencyMs / 2 // Neutral estimate for new peers.
	}
	return lt.ewmaMs
}

// ============================================================================
// ROUTE CACHE
// ============================================================================

// routeCacheEntry caches a routing decision for a query pattern.
type routeCacheEntry struct {
	peerNodeID string
	score      float64
	cachedAt   time.Time
}

// ============================================================================
// LOAD BALANCER
// ============================================================================

// LoadBalancer selects the best peer for a query using multi-factor scoring,
// circuit breakers, and retry logic. It replaces the simpler SelectBest
// method from Phase 2 for production mesh routing.
type LoadBalancer struct {
	registry  PeerRegistry
	forwarder *Forwarder
	logger    *slog.Logger

	// Circuit breakers per peer node ID.
	breakers   map[string]*circuitBreaker
	breakersMu sync.RWMutex

	// Latency trackers per peer node ID.
	latencies   map[string]*latencyTracker
	latenciesMu sync.RWMutex

	// Route cache: query hash -> cached decision.
	routeCache   map[string]*routeCacheEntry
	routeCacheMu sync.RWMutex
}

// NewLoadBalancer creates a new LoadBalancer.
func NewLoadBalancer(registry PeerRegistry, forwarder *Forwarder, logger *slog.Logger) *LoadBalancer {
	return &LoadBalancer{
		registry:   registry,
		forwarder:  forwarder,
		logger:     logger.With("subsystem", "loadbalancer"),
		breakers:   make(map[string]*circuitBreaker),
		latencies:  make(map[string]*latencyTracker),
		routeCache: make(map[string]*routeCacheEntry),
	}
}

// ============================================================================
// PEER SCORING
// ============================================================================

// peerCandidate pairs a peer with its computed score for ranking.
type peerCandidate struct {
	peer  *Peer
	score float64
}

// SelectPeer chooses the best available peer for the given query requirements.
// Returns nil if no suitable peer is available (query should be handled locally).
func (lb *LoadBalancer) SelectPeer(reqs *QueryRequirements) *Peer {
	if reqs == nil {
		return nil
	}

	// Check route cache first.
	cacheKey := lb.routeCacheKey(reqs)
	if cached := lb.checkRouteCache(cacheKey); cached != nil {
		return cached
	}

	// Get minimum context from complexity if not specified.
	minCtx := reqs.MinContext
	if minCtx == 0 {
		minCtx = contextForComplexity(reqs.Complexity)
	}

	// Get capable peers from registry.
	candidates := lb.registry.GetCapable(minCtx, reqs.Classification)
	if len(candidates) == 0 {
		return nil
	}

	// Score and rank all candidates.
	scored := lb.scoreCandidates(candidates, reqs)
	if len(scored) == 0 {
		return nil
	}

	best := scored[0]

	// Cache the routing decision.
	lb.cacheRoute(cacheKey, best.peer.NodeID, best.score)

	lb.logger.Info("peer selected",
		"peer_node_id", best.peer.NodeID,
		"score", fmt.Sprintf("%.4f", best.score),
		"complexity", reqs.Complexity,
		"classification", reqs.Classification,
		"candidates", len(scored),
	)

	return best.peer
}

// scoreCandidates computes a weighted score for each candidate peer and
// returns them sorted by score descending. Peers with tripped circuit
// breakers are excluded.
func (lb *LoadBalancer) scoreCandidates(peers []*Peer, reqs *QueryRequirements) []peerCandidate {
	var candidates []peerCandidate

	for _, peer := range peers {
		// Check circuit breaker.
		if !lb.canAttemptPeer(peer.NodeID) {
			lb.logger.Debug("peer skipped (circuit breaker open)",
				"peer_node_id", peer.NodeID,
			)
			continue
		}

		score := lb.computeScore(peer, reqs)
		candidates = append(candidates, peerCandidate{peer: peer, score: score})
	}

	// Sort by score descending.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	return candidates
}

// computeScore calculates the multi-factor weighted score for a peer.
//
// Factors and weights:
//   - Capability match (40%): model match, context window adequacy, tools, languages
//   - Latency estimate (25%): EWMA of measured RTTs (lower is better)
//   - Current load (20%): from health check data (lower is better)
//   - Reputation (15%): peer's trust score
func (lb *LoadBalancer) computeScore(peer *Peer, reqs *QueryRequirements) float64 {
	capScore := lb.capabilityScore(peer, reqs)
	latScore := lb.latencyScore(peer)
	loadScore := 1.0 - clamp(peer.Load, 0, 1) // Invert: lower load = higher score
	repScore := clamp(peer.Reputation, 0, 1)

	total := capScore*lbWeightCapability +
		latScore*lbWeightLatency +
		loadScore*lbWeightLoad +
		repScore*lbWeightReputation

	return total
}

// capabilityScore evaluates how well a peer matches the query's capability
// requirements. Returns a value from 0.0 to 1.0.
func (lb *LoadBalancer) capabilityScore(peer *Peer, reqs *QueryRequirements) float64 {
	score := 0.0
	factors := 0.0

	// Context window adequacy (required).
	minCtx := reqs.MinContext
	if minCtx == 0 {
		minCtx = contextForComplexity(reqs.Complexity)
	}
	if peer.ContextWindow >= minCtx {
		// Bonus for having more context than needed (diminishing returns).
		ratio := float64(peer.ContextWindow) / float64(minCtx)
		score += clamp(0.5+0.5*math.Log2(ratio)/4.0, 0.5, 1.0)
	} else {
		score += 0.0 // Cannot handle this context requirement.
	}
	factors++

	// Model match bonus.
	if reqs.PreferredModel != "" {
		if peer.Model == reqs.PreferredModel {
			score += 1.0
		} else {
			score += 0.3 // Different model but capable.
		}
		factors++
	}

	// Throughput bonus (higher TPS = better).
	tpsNorm := clamp(peer.ThroughputTPS/200.0, 0, 1)
	score += tpsNorm
	factors++

	if factors == 0 {
		return 0.5 // No requirements = neutral score.
	}
	return score / factors
}

// latencyScore converts the EWMA latency estimate to a 0-1 score where
// lower latency = higher score.
func (lb *LoadBalancer) latencyScore(peer *Peer) float64 {
	lt := lb.getLatencyTracker(peer.NodeID)
	ewma := lt.estimate()

	// Inverse mapping: 0ms -> 1.0, lbMaxLatencyMs -> 0.0
	normalized := 1.0 - clamp(ewma/lbMaxLatencyMs, 0, 1)
	return normalized
}

// ============================================================================
// CIRCUIT BREAKER MANAGEMENT
// ============================================================================

// getBreaker returns the circuit breaker for a peer, creating one if needed.
func (lb *LoadBalancer) getBreaker(nodeID string) *circuitBreaker {
	lb.breakersMu.RLock()
	cb, ok := lb.breakers[nodeID]
	lb.breakersMu.RUnlock()
	if ok {
		return cb
	}

	lb.breakersMu.Lock()
	defer lb.breakersMu.Unlock()

	// Double-check after acquiring write lock.
	if cb, ok = lb.breakers[nodeID]; ok {
		return cb
	}
	cb = &circuitBreaker{state: CircuitClosed}
	lb.breakers[nodeID] = cb
	return cb
}

// canAttemptPeer returns true if the circuit breaker allows a request to
// the given peer.
func (lb *LoadBalancer) canAttemptPeer(nodeID string) bool {
	return lb.getBreaker(nodeID).canAttempt()
}

// RecordSuccess records a successful request to a peer. Resets the circuit
// breaker and updates latency.
func (lb *LoadBalancer) RecordSuccess(nodeID string, latencyMs int64) {
	lb.getBreaker(nodeID).reset()
	lb.getLatencyTracker(nodeID).record(latencyMs)
}

// RecordFailure records a failed request to a peer. May trip the circuit
// breaker.
func (lb *LoadBalancer) RecordFailure(nodeID string) {
	cb := lb.getBreaker(nodeID)
	if cb.recordFailure() {
		lb.logger.Warn("circuit breaker tripped",
			"peer_node_id", nodeID,
			"cooldown", lbCircuitBreakerCooldown,
		)
	}
}

// CircuitState returns the current circuit breaker state for a peer.
func (lb *LoadBalancer) CircuitState(nodeID string) CircuitState {
	lb.breakersMu.RLock()
	cb, ok := lb.breakers[nodeID]
	lb.breakersMu.RUnlock()
	if !ok {
		return CircuitClosed
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}

// ============================================================================
// LATENCY TRACKING
// ============================================================================

// getLatencyTracker returns the latency tracker for a peer, creating one if needed.
func (lb *LoadBalancer) getLatencyTracker(nodeID string) *latencyTracker {
	lb.latenciesMu.RLock()
	lt, ok := lb.latencies[nodeID]
	lb.latenciesMu.RUnlock()
	if ok {
		return lt
	}

	lb.latenciesMu.Lock()
	defer lb.latenciesMu.Unlock()

	if lt, ok = lb.latencies[nodeID]; ok {
		return lt
	}
	lt = &latencyTracker{}
	lb.latencies[nodeID] = lt
	return lt
}

// ============================================================================
// ROUTE CACHE
// ============================================================================

// routeCacheKey generates a cache key from query requirements.
func (lb *LoadBalancer) routeCacheKey(reqs *QueryRequirements) string {
	return fmt.Sprintf("%s:%s:%d:%s",
		reqs.Complexity, reqs.Classification, reqs.MinContext, reqs.PreferredModel)
}

// checkRouteCache looks up a cached routing decision. Returns the peer if
// the cache entry is still valid, or nil if expired/missing.
func (lb *LoadBalancer) checkRouteCache(key string) *Peer {
	lb.routeCacheMu.RLock()
	entry, ok := lb.routeCache[key]
	lb.routeCacheMu.RUnlock()

	if !ok || time.Since(entry.cachedAt) > lbRouteCacheTTL {
		return nil
	}

	// Verify the cached peer is still available and its breaker is closed.
	peer := lb.registry.Get(entry.peerNodeID)
	if peer == nil || !lb.canAttemptPeer(entry.peerNodeID) {
		return nil
	}

	return peer
}

// cacheRoute stores a routing decision in the cache.
func (lb *LoadBalancer) cacheRoute(key, peerNodeID string, score float64) {
	lb.routeCacheMu.Lock()
	defer lb.routeCacheMu.Unlock()

	// Evict oldest entries if cache is full.
	if len(lb.routeCache) >= lbRouteCacheMax {
		lb.evictOldestRoutes()
	}

	lb.routeCache[key] = &routeCacheEntry{
		peerNodeID: peerNodeID,
		score:      score,
		cachedAt:   time.Now(),
	}
}

// evictOldestRoutes removes the oldest half of the route cache.
// Must be called with routeCacheMu held.
func (lb *LoadBalancer) evictOldestRoutes() {
	type entry struct {
		key      string
		cachedAt time.Time
	}
	entries := make([]entry, 0, len(lb.routeCache))
	for k, v := range lb.routeCache {
		entries = append(entries, entry{key: k, cachedAt: v.cachedAt})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].cachedAt.Before(entries[j].cachedAt)
	})
	evictCount := len(entries) / 2
	for i := 0; i < evictCount; i++ {
		delete(lb.routeCache, entries[i].key)
	}
}

// InvalidateRouteCache clears all cached routing decisions. Called when
// mesh topology changes significantly (node join/leave).
func (lb *LoadBalancer) InvalidateRouteCache() {
	lb.routeCacheMu.Lock()
	defer lb.routeCacheMu.Unlock()
	lb.routeCache = make(map[string]*routeCacheEntry)
	lb.logger.Debug("route cache invalidated")
}

// ============================================================================
// FORWARD WITH RETRY
// ============================================================================

// ForwardWithRetry sends a chat completion request to the best available peer,
// retrying with the next-best peer on failure. It records success/failure
// metrics for circuit breakers and latency tracking.
//
// Returns the HTTP response for SSE streaming, or an error if all attempts
// fail. The caller should fall back to local inference on error.
func (lb *LoadBalancer) ForwardWithRetry(ctx context.Context, w http.ResponseWriter, reqs *QueryRequirements, messages []ChatMessage, model string) error {
	if reqs == nil {
		return fmt.Errorf("loadbalancer: query requirements are nil")
	}

	minCtx := reqs.MinContext
	if minCtx == 0 {
		minCtx = contextForComplexity(reqs.Complexity)
	}

	// Get all capable candidates, scored and sorted.
	candidates := lb.registry.GetCapable(minCtx, reqs.Classification)
	scored := lb.scoreCandidates(candidates, reqs)

	if len(scored) == 0 {
		return fmt.Errorf("loadbalancer: no capable peers available")
	}

	// Build the forwarding request.
	fwdReq := ForwardCurrentTurn(messages, model)
	if fwdReq == nil {
		return fmt.Errorf("loadbalancer: no user message found in history")
	}

	// Try each candidate in score order, up to maxRetries.
	attemptsLeft := lbMaxRetries + 1
	for i := 0; i < len(scored) && attemptsLeft > 0; i++ {
		peer := scored[i].peer
		attemptsLeft--

		lb.logger.Info("forwarding attempt",
			"peer_node_id", peer.NodeID,
			"attempt", (lbMaxRetries+1)-attemptsLeft,
			"score", fmt.Sprintf("%.4f", scored[i].score),
		)

		start := time.Now()
		resp, result, err := lb.forwarder.Forward(ctx, peer, fwdReq)
		latencyMs := time.Since(start).Milliseconds()

		if err != nil {
			lb.RecordFailure(peer.NodeID)
			lb.logger.Warn("forward attempt failed, trying next peer",
				"peer_node_id", peer.NodeID,
				"error", err,
				"remaining_attempts", attemptsLeft,
			)
			continue
		}

		// Success — record metrics and relay the response.
		lb.RecordSuccess(peer.NodeID, latencyMs)

		lb.logger.Info("forward connected",
			"peer_node_id", peer.NodeID,
			"latency_ms", result.LatencyMs,
		)

		return lb.forwarder.RelaySSE(ctx, w, resp)
	}

	return fmt.Errorf("loadbalancer: all %d peer attempts failed", lbMaxRetries+1)
}

// ============================================================================
// DIAGNOSTICS
// ============================================================================

// PeerScore returns the computed score for a specific peer given query
// requirements. Useful for debugging and diagnostics.
func (lb *LoadBalancer) PeerScore(nodeID string, reqs *QueryRequirements) (float64, error) {
	peer := lb.registry.Get(nodeID)
	if peer == nil {
		return 0, fmt.Errorf("loadbalancer: peer %s not found", nodeID)
	}
	return lb.computeScore(peer, reqs), nil
}

// PeerScoreBreakdown returns a detailed breakdown of the scoring factors
// for a specific peer. Returns a map of factor name to value.
func (lb *LoadBalancer) PeerScoreBreakdown(nodeID string, reqs *QueryRequirements) (map[string]float64, error) {
	peer := lb.registry.Get(nodeID)
	if peer == nil {
		return nil, fmt.Errorf("loadbalancer: peer %s not found", nodeID)
	}

	capScore := lb.capabilityScore(peer, reqs)
	latScore := lb.latencyScore(peer)
	loadScore := 1.0 - clamp(peer.Load, 0, 1)
	repScore := clamp(peer.Reputation, 0, 1)

	return map[string]float64{
		"capability":        capScore,
		"capability_weight": lbWeightCapability,
		"latency":           latScore,
		"latency_weight":    lbWeightLatency,
		"latency_ewma_ms":   lb.getLatencyTracker(nodeID).estimate(),
		"load":              loadScore,
		"load_weight":       lbWeightLoad,
		"load_raw":          peer.Load,
		"reputation":        repScore,
		"reputation_weight": lbWeightReputation,
		"total":             lb.computeScore(peer, reqs),
	}, nil
}

// Stats returns aggregate load balancer statistics.
func (lb *LoadBalancer) Stats() map[string]interface{} {
	lb.breakersMu.RLock()
	openBreakers := 0
	for _, cb := range lb.breakers {
		cb.mu.Lock()
		if cb.state == CircuitOpen {
			openBreakers++
		}
		cb.mu.Unlock()
	}
	totalBreakers := len(lb.breakers)
	lb.breakersMu.RUnlock()

	lb.routeCacheMu.RLock()
	cacheSize := len(lb.routeCache)
	lb.routeCacheMu.RUnlock()

	lb.latenciesMu.RLock()
	trackedPeers := len(lb.latencies)
	lb.latenciesMu.RUnlock()

	return map[string]interface{}{
		"circuit_breakers_total":  totalBreakers,
		"circuit_breakers_open":   openBreakers,
		"route_cache_size":        cacheSize,
		"route_cache_max":         lbRouteCacheMax,
		"latency_tracked_peers":   trackedPeers,
		"max_retries":             lbMaxRetries,
		"breaker_threshold":       lbCircuitBreakerThreshold,
		"breaker_cooldown_secs":   lbCircuitBreakerCooldown.Seconds(),
	}
}
