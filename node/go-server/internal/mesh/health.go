// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// ============================================================================
// HEALTH CHECK TYPES
// ============================================================================

// HealthResponse is the expected JSON response from a peer's GET /health endpoint.
type HealthResponse struct {
	// NodeID is the peer's unique identifier.
	NodeID string `json:"node_id"`

	// Status is "ok" when the peer is healthy.
	Status string `json:"status"`

	// Load is the current load factor (0.0 to 1.0).
	Load float64 `json:"load"`

	// Model is the model currently loaded on the peer.
	Model string `json:"model,omitempty"`

	// ContextWindow is the peer's context window size.
	ContextWindow int `json:"context_window,omitempty"`

	// ThroughputTPS is the peer's current throughput in tokens per second.
	ThroughputTPS float64 `json:"throughput_tps,omitempty"`

	// Uptime is the peer's uptime in seconds.
	Uptime float64 `json:"uptime,omitempty"`

	// Quantization is the peer's quantization scheme (e.g. "FP8", "Q4_K_M").
	Quantization string `json:"quantization,omitempty"`

	// Classification is the peer's data classification ceiling.
	Classification string `json:"classification,omitempty"`
}

// ============================================================================
// HEALTH CHECKER
// ============================================================================

// HealthChecker runs a background loop that periodically pings each peer in
// the registry, updates their Load and LastSeen fields, and tracks missed
// health checks. After MaxMissedChecks consecutive failures a peer is marked
// offline. When a previously-offline peer responds again, it auto-recovers.
type HealthChecker struct {
	config   MeshConfig
	registry PeerRegistry
	logger   *slog.Logger
	client   *http.Client
	ctx      context.Context

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewHealthChecker creates a new HealthChecker. Call Start to begin the
// background health check loop.
func NewHealthChecker(ctx context.Context, cfg MeshConfig, registry PeerRegistry, logger *slog.Logger) *HealthChecker {
	return &HealthChecker{
		config:   cfg,
		registry: registry,
		logger:   logger.With("subsystem", "health"),
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
		ctx:    ctx,
		stopCh: make(chan struct{}),
	}
}

// Start begins the background health check loop. It pings all registered
// peers at the configured HealthCheckInterval (default: 30 seconds).
func (hc *HealthChecker) Start() {
	hc.wg.Add(1)
	go hc.loop()
	hc.logger.Info("health checker started",
		"interval", hc.config.HealthCheckInterval,
		"peer_timeout", hc.config.PeerTimeout,
		"max_missed", MaxMissedChecks,
	)
}

// Stop shuts down the health check loop gracefully.
func (hc *HealthChecker) Stop() {
	close(hc.stopCh)
	hc.wg.Wait()
	hc.logger.Info("health checker stopped")
}

// ============================================================================
// MAIN LOOP
// ============================================================================

// loop is the background goroutine that periodically checks all peers.
func (hc *HealthChecker) loop() {
	defer hc.wg.Done()

	// Run an initial check immediately, then on each tick.
	hc.checkAll()

	ticker := time.NewTicker(hc.config.HealthCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-hc.ctx.Done():
			return
		case <-hc.stopCh:
			return
		case <-ticker.C:
			hc.checkAll()
		}
	}
}

// checkAll pings every peer in the registry concurrently and updates their
// status. Peers that fail get their missed-check counter incremented.
// Peers that succeed get their counter reset and are marked online.
func (hc *HealthChecker) checkAll() {
	peers := hc.registry.List()
	if len(peers) == 0 {
		return
	}

	hc.logger.Debug("health check round starting", "peers", len(peers))

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Add(1)
		go func(p *Peer) {
			defer wg.Done()
			hc.checkOne(p)
		}(peer)
	}
	wg.Wait()

	hc.logger.Debug("health check round complete", "peers", len(peers))
}

// ============================================================================
// INDIVIDUAL PEER CHECK
// ============================================================================

// checkOne pings a single peer's /health endpoint and updates its registry
// entry on success. On failure, increments the missed-check counter.
// After MaxMissedChecks consecutive failures the peer is considered offline
// (but not removed -- the expiry loop handles eventual removal).
// When a previously-offline peer responds, it auto-recovers.
func (hc *HealthChecker) checkOne(peer *Peer) {
	ctx, cancel := context.WithTimeout(hc.ctx, 10*time.Second)
	defer cancel()

	url := fmt.Sprintf("http://%s/health", peer.Address)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		hc.logger.Error("health request creation failed",
			"peer_node_id", peer.NodeID,
			"error", err,
		)
		return
	}
	req.Header.Set("X-Mycelium-Health-Check", "true")

	start := time.Now()
	resp, err := hc.client.Do(req)
	latencyMs := time.Since(start).Milliseconds()

	if err != nil {
		missed := hc.registry.IncrementMissed(peer.NodeID)
		hc.logger.Warn("peer unreachable",
			"peer_node_id", peer.NodeID,
			"address", peer.Address,
			"latency_ms", latencyMs,
			"missed_checks", missed,
			"error", err,
		)
		if missed >= MaxMissedChecks {
			hc.logger.Warn("peer marked offline after max missed checks",
				"peer_node_id", peer.NodeID,
				"address", peer.Address,
				"missed_checks", missed,
			)
		}
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		missed := hc.registry.IncrementMissed(peer.NodeID)
		hc.logger.Warn("peer health bad status",
			"peer_node_id", peer.NodeID,
			"status", resp.StatusCode,
			"latency_ms", latencyMs,
			"missed_checks", missed,
			"body", string(body),
		)
		return
	}

	// Parse the health response.
	var health HealthResponse
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		hc.logger.Error("health response read failed",
			"peer_node_id", peer.NodeID,
			"error", err,
		)
		// Even a read error after 200 is technically a response. Reset missed.
		hc.registry.ResetMissed(peer.NodeID)
		return
	}

	if err := json.Unmarshal(body, &health); err != nil {
		hc.logger.Warn("health response parse failed",
			"peer_node_id", peer.NodeID,
			"body", string(body),
			"error", err,
		)
		// Peer is reachable even if response is malformed. Reset missed and
		// do a minimal update.
		hc.registry.ResetMissed(peer.NodeID)
		hc.registry.Register(&Peer{
			NodeID:   peer.NodeID,
			Address:  peer.Address,
			LastSeen: time.Now(),
		})
		return
	}

	// Success: reset missed-check counter (this auto-recovers offline peers).
	hc.registry.ResetMissed(peer.NodeID)

	// Update the peer's registry entry with fresh health data.
	// If the health response includes a real NodeID (not "pending-*"),
	// use it to replace any placeholder from manual AddPeer.
	nodeID := peer.NodeID
	if health.NodeID != "" && health.NodeID != nodeID {
		hc.registry.Remove(nodeID)
		nodeID = health.NodeID
	}

	updated := &Peer{
		NodeID:         nodeID,
		Address:        peer.Address,
		Model:          nonEmpty(health.Model, peer.Model),
		Quantization:   nonEmpty(health.Quantization, peer.Quantization),
		ContextWindow:  nonZero(health.ContextWindow, peer.ContextWindow),
		ThroughputTPS:  nonZeroFloat(health.ThroughputTPS, peer.ThroughputTPS),
		Classification: nonEmpty(health.Classification, peer.Classification),
		Load:           health.Load,
		LastSeen:       time.Now(),
		Reputation:     peer.Reputation,
	}

	hc.registry.Register(updated)

	hc.logger.Debug("peer healthy",
		"peer_node_id", nodeID,
		"address", peer.Address,
		"load", health.Load,
		"latency_ms", latencyMs,
		"model", health.Model,
	)
}

// ============================================================================
// HELPERS
// ============================================================================

// nonEmpty returns a if non-empty, otherwise b.
func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// nonZero returns a if non-zero, otherwise b.
func nonZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

// nonZeroFloat returns a if non-zero, otherwise b.
func nonZeroFloat(a, b float64) float64 {
	if a != 0 {
		return a
	}
	return b
}
