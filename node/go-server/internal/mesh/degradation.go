// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ============================================================================
// GRACEFUL DEGRADATION MANAGER
// ============================================================================
//
// Implements the graceful degradation strategy from VISION.md Layer 5
// (Distributed Routing, "Graceful Degradation" section). The mesh never
// returns "service unavailable" — it always provides the best answer
// available given current resources.
//
// Quality tiers track the overall mesh health and automatically adjust
// routing strategies:
//
//   - Full:     All (or nearly all) peers online. Route to best peer by score.
//   - Degraded: Some peers offline. Widen candidate pool, accept lower scores.
//   - Minimal:  Most peers offline. Prefer local inference, route only when
//               local model absolutely cannot handle the query.
//   - Solo:     No peers reachable. Standalone operation — answer everything
//               locally with the best available model.
//
// Transitions are logged and can be monitored. The manager provides routing
// strategy adjustments that the LoadBalancer and RouterHook can query.

// ============================================================================
// QUALITY TIERS
// ============================================================================

// QualityTier represents the current mesh health level.
type QualityTier int

const (
	// QualityFull means all or nearly all peers are online. The mesh
	// operates at peak capability — queries route to the optimal node.
	QualityFull QualityTier = iota

	// QualityDegraded means some peers are offline but the mesh still
	// has meaningful routing options. Query routing is more lenient.
	QualityDegraded

	// QualityMinimal means most peers are offline. The mesh prefers
	// local inference and only routes when absolutely necessary.
	QualityMinimal

	// QualitySolo means no peers are reachable. The node operates in
	// standalone mode — all queries answered locally.
	QualitySolo
)

// String returns a human-readable tier name.
func (t QualityTier) String() string {
	switch t {
	case QualityFull:
		return "full"
	case QualityDegraded:
		return "degraded"
	case QualityMinimal:
		return "minimal"
	case QualitySolo:
		return "solo"
	default:
		return "unknown"
	}
}

// ============================================================================
// TIER THRESHOLDS
// ============================================================================

const (
	// degradedThreshold: if online peers drop below this fraction of total
	// known peers, the mesh transitions from Full to Degraded.
	degradedThreshold = 0.75

	// minimalThreshold: if online peers drop below this fraction, the
	// mesh transitions from Degraded to Minimal.
	minimalThreshold = 0.25

	// soloThreshold: if zero peers are online, the mesh is Solo.
	// (Implemented as a count check, not a fraction.)

	// recoveryHysteresis prevents rapid tier oscillation. A tier upgrade
	// requires the condition to be met for this duration.
	recoveryHysteresis = 30 * time.Second

	// degradationCheckInterval is how often the degradation manager
	// re-evaluates mesh health.
	degradationCheckInterval = 10 * time.Second

	// transitionLogCooldown prevents flooding the log with repeated
	// transition messages. Only log once per this interval per transition.
	transitionLogCooldown = 5 * time.Minute
)

// ============================================================================
// ROUTING STRATEGY ADJUSTMENTS
// ============================================================================

// RoutingStrategy contains the adjustments the LoadBalancer and RouterHook
// should apply based on the current quality tier.
type RoutingStrategy struct {
	// Tier is the current quality tier.
	Tier QualityTier `json:"tier"`

	// PreferLocal indicates whether the node should prefer local inference
	// over mesh routing. True for Minimal and Solo tiers.
	PreferLocal bool `json:"prefer_local"`

	// MinPeerScoreThreshold is the minimum score a peer must achieve to be
	// considered for routing. Lower in degraded mode to widen the pool.
	MinPeerScoreThreshold float64 `json:"min_peer_score_threshold"`

	// MaxRetries is the number of retry attempts. Reduced in degraded mode
	// to avoid wasting time on failing peers.
	MaxRetries int `json:"max_retries"`

	// AllowComplexityDowngrade permits answering a complex query with a
	// lower-capability model when better nodes are unavailable. True for
	// Degraded and below.
	AllowComplexityDowngrade bool `json:"allow_complexity_downgrade"`

	// TimeoutMultiplier scales the forwarding timeout. Increased in degraded
	// mode to be more patient with slower peers.
	TimeoutMultiplier float64 `json:"timeout_multiplier"`

	// QualityNote is a human-readable explanation of the current state
	// for inclusion in API responses.
	QualityNote string `json:"quality_note"`
}

// strategyForTier returns the routing strategy adjustments for a given tier.
func strategyForTier(tier QualityTier, onlinePeers, totalPeers int) RoutingStrategy {
	switch tier {
	case QualityFull:
		return RoutingStrategy{
			Tier:                     QualityFull,
			PreferLocal:              false,
			MinPeerScoreThreshold:    0.3,
			MaxRetries:               lbMaxRetries,
			AllowComplexityDowngrade: false,
			TimeoutMultiplier:        1.0,
			QualityNote:              fmt.Sprintf("full mesh: %d/%d peers online", onlinePeers, totalPeers),
		}

	case QualityDegraded:
		return RoutingStrategy{
			Tier:                     QualityDegraded,
			PreferLocal:              false,
			MinPeerScoreThreshold:    0.15,
			MaxRetries:               1,
			AllowComplexityDowngrade: true,
			TimeoutMultiplier:        1.5,
			QualityNote:              fmt.Sprintf("degraded mesh: %d/%d peers online — quality may be reduced", onlinePeers, totalPeers),
		}

	case QualityMinimal:
		return RoutingStrategy{
			Tier:                     QualityMinimal,
			PreferLocal:              true,
			MinPeerScoreThreshold:    0.05,
			MaxRetries:               0,
			AllowComplexityDowngrade: true,
			TimeoutMultiplier:        2.0,
			QualityNote:              fmt.Sprintf("minimal mesh: %d/%d peers online — mostly local inference", onlinePeers, totalPeers),
		}

	case QualitySolo:
		return RoutingStrategy{
			Tier:                     QualitySolo,
			PreferLocal:              true,
			MinPeerScoreThreshold:    0.0,
			MaxRetries:               0,
			AllowComplexityDowngrade: true,
			TimeoutMultiplier:        1.0,
			QualityNote:              "solo mode: no peers reachable — all queries handled locally",
		}

	default:
		return strategyForTier(QualitySolo, 0, 0)
	}
}

// ============================================================================
// TIER TRANSITION EVENT
// ============================================================================

// TierTransition records a change in the mesh quality tier.
type TierTransition struct {
	// From is the previous tier.
	From QualityTier `json:"from"`

	// To is the new tier.
	To QualityTier `json:"to"`

	// OnlinePeers is the number of online peers at the time of transition.
	OnlinePeers int `json:"online_peers"`

	// TotalPeers is the total number of known peers.
	TotalPeers int `json:"total_peers"`

	// Timestamp is when the transition occurred.
	Timestamp time.Time `json:"timestamp"`

	// Direction is "upgrade" or "downgrade".
	Direction string `json:"direction"`
}

// ============================================================================
// DEGRADATION MANAGER
// ============================================================================

// DegradationManager monitors mesh health and provides routing strategy
// adjustments based on the current quality tier. It ensures the mesh
// degrades gracefully — never returning errors, always providing the best
// available answer.
type DegradationManager struct {
	registry PeerRegistry
	config   MeshConfig
	logger   *slog.Logger
	ctx      context.Context

	mu              sync.RWMutex
	currentTier     QualityTier
	currentStrategy RoutingStrategy
	lastTransition  time.Time

	// transitions records the history of tier changes for diagnostics.
	transitions []TierTransition

	// upgradeHeldSince tracks when upgrade conditions were first met,
	// for hysteresis.
	upgradeHeldSince time.Time

	// lastLoggedTier prevents flooding logs with repeated tier messages.
	lastLoggedTier     QualityTier
	lastLoggedTierTime time.Time

	// onTransition is an optional callback invoked on tier changes.
	onTransition func(TierTransition)

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewDegradationManager creates a new DegradationManager. Call Start to begin
// background health monitoring.
func NewDegradationManager(ctx context.Context, cfg MeshConfig, registry PeerRegistry, logger *slog.Logger) *DegradationManager {
	dm := &DegradationManager{
		registry:    registry,
		config:      cfg,
		logger:      logger.With("subsystem", "degradation"),
		ctx:         ctx,
		currentTier: QualitySolo, // Start in solo mode until we discover peers.
		stopCh:      make(chan struct{}),
	}

	dm.currentStrategy = strategyForTier(QualitySolo, 0, 0)
	return dm
}

// Start begins the background health monitoring loop.
func (dm *DegradationManager) Start() {
	dm.wg.Add(1)
	go dm.monitorLoop()

	dm.logger.Info("degradation manager started",
		"initial_tier", dm.currentTier.String(),
		"check_interval", degradationCheckInterval,
		"hysteresis", recoveryHysteresis,
	)
}

// Stop shuts down the degradation manager.
func (dm *DegradationManager) Stop() {
	close(dm.stopCh)
	dm.wg.Wait()
	dm.logger.Info("degradation manager stopped",
		"final_tier", dm.currentTier.String(),
	)
}

// OnTransition registers a callback that is invoked whenever the quality
// tier changes. The callback receives the transition details. Only one
// callback is supported; setting a new one replaces the previous.
func (dm *DegradationManager) OnTransition(fn func(TierTransition)) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	dm.onTransition = fn
}

// ============================================================================
// CURRENT STATE
// ============================================================================

// CurrentTier returns the current quality tier.
func (dm *DegradationManager) CurrentTier() QualityTier {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	return dm.currentTier
}

// Strategy returns the current routing strategy based on mesh health.
// The LoadBalancer and RouterHook should call this before making routing
// decisions.
func (dm *DegradationManager) Strategy() RoutingStrategy {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	return dm.currentStrategy
}

// Transitions returns a copy of the tier transition history.
func (dm *DegradationManager) Transitions() []TierTransition {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	result := make([]TierTransition, len(dm.transitions))
	copy(result, dm.transitions)
	return result
}

// MeshHealth returns a snapshot of current mesh health metrics.
func (dm *DegradationManager) MeshHealth() map[string]interface{} {
	dm.mu.RLock()
	tier := dm.currentTier
	strategy := dm.currentStrategy
	transitionCount := len(dm.transitions)
	lastTransition := dm.lastTransition
	dm.mu.RUnlock()

	totalPeers, onlinePeers := dm.countPeers()

	result := map[string]interface{}{
		"tier":                tier.String(),
		"total_peers":         totalPeers,
		"online_peers":        onlinePeers,
		"prefer_local":        strategy.PreferLocal,
		"complexity_downgrade": strategy.AllowComplexityDowngrade,
		"max_retries":         strategy.MaxRetries,
		"quality_note":        strategy.QualityNote,
		"transitions_total":   transitionCount,
	}

	if !lastTransition.IsZero() {
		result["last_transition"] = lastTransition.Format(time.RFC3339)
		result["time_in_tier_secs"] = time.Since(lastTransition).Seconds()
	}

	return result
}

// ============================================================================
// QUERY DECISION HELPERS
// ============================================================================

// ShouldRouteToMesh returns true if the current degradation tier and strategy
// recommend routing a query to the mesh (as opposed to handling it locally).
//
// Parameters:
//   - complexity: the query complexity level
//   - localCanHandle: whether the local model can handle this query
//   - bestPeerScore: the score of the best available peer (0 if none)
func (dm *DegradationManager) ShouldRouteToMesh(complexity string, localCanHandle bool, bestPeerScore float64) bool {
	strategy := dm.Strategy()

	// In solo mode, never route.
	if strategy.Tier == QualitySolo {
		return false
	}

	// If local can handle and strategy prefers local, keep it local.
	if localCanHandle && strategy.PreferLocal {
		return false
	}

	// If local cannot handle, route if any peer exceeds the minimum threshold.
	if !localCanHandle && bestPeerScore >= strategy.MinPeerScoreThreshold {
		return true
	}

	// If local can handle but a peer is significantly better, and we're
	// not in prefer-local mode, route to mesh.
	if !strategy.PreferLocal && bestPeerScore >= strategy.MinPeerScoreThreshold {
		return true
	}

	return false
}

// BestEffortResponse returns guidance for providing a best-effort response
// when the ideal routing target is unavailable. It never says "unavailable".
//
// Returns:
//   - action: "local" (answer locally), "route" (try mesh anyway), "downgrade" (use simpler local model)
//   - explanation: human-readable reason for the decision
func (dm *DegradationManager) BestEffortResponse(complexity string, localCanHandle bool) (action string, explanation string) {
	strategy := dm.Strategy()

	if localCanHandle {
		return "local", "answering locally — local model can handle this query"
	}

	if strategy.Tier == QualitySolo {
		if strategy.AllowComplexityDowngrade {
			return "downgrade", "solo mode — answering locally with reduced quality (no peers available)"
		}
		return "local", "solo mode — best-effort local answer"
	}

	if strategy.AllowComplexityDowngrade {
		return "downgrade", fmt.Sprintf("%s mesh — answering with potentially reduced quality", strategy.Tier)
	}

	return "route", fmt.Sprintf("attempting mesh routing in %s mode", strategy.Tier)
}

// ============================================================================
// MONITORING LOOP
// ============================================================================

// monitorLoop periodically evaluates mesh health and adjusts the quality tier.
func (dm *DegradationManager) monitorLoop() {
	defer dm.wg.Done()

	ticker := time.NewTicker(degradationCheckInterval)
	defer ticker.Stop()

	// Run an initial evaluation.
	dm.evaluate()

	for {
		select {
		case <-dm.ctx.Done():
			return
		case <-dm.stopCh:
			return
		case <-ticker.C:
			dm.evaluate()
		}
	}
}

// evaluate assesses mesh health and transitions the quality tier if needed.
func (dm *DegradationManager) evaluate() {
	totalPeers, onlinePeers := dm.countPeers()
	targetTier := dm.determineTier(totalPeers, onlinePeers)

	dm.mu.Lock()
	currentTier := dm.currentTier
	dm.mu.Unlock()

	if targetTier == currentTier {
		// Reset upgrade hysteresis if conditions no longer met.
		dm.mu.Lock()
		dm.upgradeHeldSince = time.Time{}
		dm.mu.Unlock()
		return
	}

	// Determine if this is an upgrade or downgrade.
	isUpgrade := targetTier < currentTier // Lower tier number = better health

	if isUpgrade {
		// Apply hysteresis for upgrades to prevent oscillation.
		dm.mu.Lock()
		if dm.upgradeHeldSince.IsZero() {
			dm.upgradeHeldSince = time.Now()
			dm.mu.Unlock()
			dm.logger.Debug("upgrade conditions detected, starting hysteresis timer",
				"from", currentTier.String(),
				"to", targetTier.String(),
				"hysteresis", recoveryHysteresis,
			)
			return
		}
		held := time.Since(dm.upgradeHeldSince)
		dm.mu.Unlock()

		if held < recoveryHysteresis {
			return // Still within hysteresis window.
		}
	}

	// Transition to the new tier.
	dm.transitionTo(targetTier, totalPeers, onlinePeers)
}

// determineTier calculates the appropriate tier based on peer counts.
func (dm *DegradationManager) determineTier(totalPeers, onlinePeers int) QualityTier {
	if totalPeers == 0 || onlinePeers == 0 {
		return QualitySolo
	}

	ratio := float64(onlinePeers) / float64(totalPeers)

	if ratio >= degradedThreshold {
		return QualityFull
	}
	if ratio >= minimalThreshold {
		return QualityDegraded
	}
	return QualityMinimal
}

// transitionTo changes the quality tier and logs the transition.
func (dm *DegradationManager) transitionTo(newTier QualityTier, totalPeers, onlinePeers int) {
	dm.mu.Lock()
	oldTier := dm.currentTier
	dm.currentTier = newTier
	dm.currentStrategy = strategyForTier(newTier, onlinePeers, totalPeers)
	dm.lastTransition = time.Now()
	dm.upgradeHeldSince = time.Time{} // Reset hysteresis.

	direction := "downgrade"
	if newTier < oldTier {
		direction = "upgrade"
	}

	transition := TierTransition{
		From:        oldTier,
		To:          newTier,
		OnlinePeers: onlinePeers,
		TotalPeers:  totalPeers,
		Timestamp:   time.Now(),
		Direction:   direction,
	}
	dm.transitions = append(dm.transitions, transition)

	// Keep transition history bounded.
	if len(dm.transitions) > 1000 {
		dm.transitions = dm.transitions[len(dm.transitions)-500:]
	}

	callback := dm.onTransition
	dm.mu.Unlock()

	// Log the transition (with cooldown to prevent spam).
	dm.logTransition(transition)

	// Invoke callback outside the lock.
	if callback != nil {
		callback(transition)
	}
}

// logTransition logs a tier change, respecting the cooldown to prevent
// log spam during rapid oscillation.
func (dm *DegradationManager) logTransition(t TierTransition) {
	dm.mu.Lock()
	shouldLog := t.To != dm.lastLoggedTier ||
		time.Since(dm.lastLoggedTierTime) > transitionLogCooldown
	if shouldLog {
		dm.lastLoggedTier = t.To
		dm.lastLoggedTierTime = time.Now()
	}
	dm.mu.Unlock()

	if !shouldLog {
		return
	}

	logFn := dm.logger.Info
	if t.Direction == "downgrade" {
		logFn = dm.logger.Warn
	}

	logFn("mesh quality tier transition",
		"from", t.From.String(),
		"to", t.To.String(),
		"direction", t.Direction,
		"online_peers", t.OnlinePeers,
		"total_peers", t.TotalPeers,
	)
}

// ============================================================================
// PEER COUNTING
// ============================================================================

// countPeers returns the total and online peer counts from the registry.
func (dm *DegradationManager) countPeers() (total, online int) {
	peers := dm.registry.List()
	total = len(peers)
	for _, p := range peers {
		if p.IsOnline(dm.config.PeerTimeout) {
			online++
		}
	}
	return total, online
}

// ============================================================================
// FORCED TIER (TESTING / OVERRIDE)
// ============================================================================

// ForceTier manually sets the quality tier, overriding automatic detection.
// This is intended for testing and emergency override scenarios. The monitor
// loop will re-evaluate on the next tick, so this is not permanent unless
// the actual health matches.
func (dm *DegradationManager) ForceTier(tier QualityTier) {
	totalPeers, onlinePeers := dm.countPeers()
	dm.transitionTo(tier, totalPeers, onlinePeers)

	dm.logger.Warn("quality tier forced",
		"tier", tier.String(),
		"note", "will be re-evaluated on next health check",
	)
}

// ============================================================================
// STATUS RESPONSE
// ============================================================================

// DegradationStatus is the JSON response for degradation state queries.
type DegradationStatus struct {
	Tier            string          `json:"tier"`
	TotalPeers      int             `json:"total_peers"`
	OnlinePeers     int             `json:"online_peers"`
	OnlineRatio     float64         `json:"online_ratio"`
	Strategy        RoutingStrategy `json:"strategy"`
	LastTransition  string          `json:"last_transition,omitempty"`
	TransitionCount int             `json:"transition_count"`
}

// Status returns a structured degradation status for API responses.
func (dm *DegradationManager) Status() DegradationStatus {
	dm.mu.RLock()
	tier := dm.currentTier
	strategy := dm.currentStrategy
	lastTransition := dm.lastTransition
	transitionCount := len(dm.transitions)
	dm.mu.RUnlock()

	totalPeers, onlinePeers := dm.countPeers()

	ratio := 0.0
	if totalPeers > 0 {
		ratio = float64(onlinePeers) / float64(totalPeers)
	}

	status := DegradationStatus{
		Tier:            tier.String(),
		TotalPeers:      totalPeers,
		OnlinePeers:     onlinePeers,
		OnlineRatio:     ratio,
		Strategy:        strategy,
		TransitionCount: transitionCount,
	}

	if !lastTransition.IsZero() {
		status.LastTransition = lastTransition.Format(time.RFC3339)
	}

	return status
}
