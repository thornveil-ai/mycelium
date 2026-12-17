// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build fullmesh

// Package mesh provides the core distributed mesh networking logic for Mycelium.
// This file (wire.go) acts as the top-level coordinator, wiring together all
// subsystems into a cohesive FullMesh instance.
// Build with -tags fullmesh to include this coordinator.
package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"log/slog"
)

// FullMesh is the top-level coordinator that connects all mesh subsystems.
// It manages the lifecycle of discovery, routing, health, and data distribution.
type FullMesh struct {
	cfg       MeshConfig
	nodeID    string
	logger    *slog.Logger
	startTime time.Time

	// Subsystems
	registry    *PeerRegistry
	discovery   *Discovery
	dht         *DHT
	health      *HealthChecker
	forwarder   *Forwarder
	loadBalancer *LoadBalancer
	gossip      *GossipManager
	modelDist   *ModelDistributor
	degradation *DegradationManager
	routerHook  *RouterHook

	// Lifecycle control
	mu       sync.RWMutex
	cancelFn context.CancelFunc
	wg       sync.WaitGroup
	isRunning bool
}

// NewFullMesh initializes all mesh subsystems with the provided configuration.
func NewFullMesh(cfg MeshConfig, nodeID string, logger *slog.Logger) *FullMesh {
	if logger == nil {
		logger = slog.Default()
	}

	m := &FullMesh{
		cfg:       cfg,
		nodeID:    nodeID,
		logger:    logger.With("node_id", nodeID),
		startTime: time.Now(),
	}

	// 1. Initialize Registry (Foundation)
	m.registry = NewPeerRegistry(nodeID)

	// 2. Initialize DHT (Storage/Discovery backbone)
	m.dht = NewDHT(nodeID, m.registry, cfg.DHTConfig, logger)

	// 3. Initialize Discovery (mDNS)
	m.discovery = NewDiscovery(nodeID, m.registry, m.dht, cfg.DiscoveryConfig, logger)

	// 4. Initialize Health Checker
	m.health = NewHealthChecker(m.registry, cfg.HealthConfig, logger)

	// 5. Initialize Load Balancer
	m.loadBalancer = NewLoadBalancer(m.registry, cfg.LoadBalancerConfig, logger)

	// 6. Initialize Gossip Adapter
	m.gossip = NewGossipManager(nodeID, m.registry, m.dht, cfg.GossipConfig, logger)

	// 7. Initialize Model Distributor (BitTorrent style)
	m.modelDist = NewModelDistributor(nodeID, m.registry, m.dht, cfg.ModelDistConfig, logger)

	// 8. Initialize Degradation Manager
	m.degradation = NewDegradationManager(m.registry, cfg.DegradationConfig, logger)

	// 9. Initialize Router Hook
	m.routerHook = NewRouterHook(m.loadBalancer, m.degradation, logger)

	// 10. Initialize Forwarder (SSE)
	m.forwarder = NewForwarder(m.registry, m.loadBalancer, m.degradation, logger)

	return m
}

// Start initializes and starts all subsystems in the correct dependency order.
// Order: registry -> discovery+DHT -> health -> loadbalancer+gossip+modeldist -> degradation.
func (m *FullMesh) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.isRunning {
		m.mu.Unlock()
		return errors.New("mesh is already running")
	}
	m.isRunning = true
	m.mu.Unlock()

	// Create a cancellable context for the mesh lifecycle
	meshCtx, cancel := context.WithCancel(context.Background())
	m.cancelFn = cancel

	m.logger.Info("starting mesh subsystems", "node_id", m.nodeID)

	// 1. Registry is in-memory, effectively "started" upon creation.
	// We just ensure it's ready.
	m.logger.Debug("registry ready")

	// 2. Start Discovery and DHT (Parallel as they are somewhat independent but DHT needs Registry)
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		if err := m.discovery.Start(meshCtx); err != nil {
			m.logger.Error("discovery failed", "err", err)
		}
	}()

	go func() {
		defer m.wg.Done()
		if err := m.dht.Start(meshCtx); err != nil {
			m.logger.Error("DHT failed", "err", err)
		}
	}()

	// Small delay to allow DHT/Discovery to bootstrap slightly before health checks begin
	time.Sleep(100 * time.Millisecond)

	// 3. Start Health Checker
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.health.Start(meshCtx); err != nil {
			m.logger.Error("health checker failed", "err", err)
		}
	}()

	// 4. Start Load Balancer, Gossip, and Model Distribution
	m.wg.Add(3)
	go func() {
		defer m.wg.Done()
		if err := m.loadBalancer.Start(meshCtx); err != nil {
			m.logger.Error("load balancer failed", "err", err)
		}
	}()

	go func() {
		defer m.wg.Done()
		if err := m.gossip.Start(meshCtx); err != nil {
			m.logger.Error("gossip failed", "err", err)
		}
	}()

	go func() {
		defer m.wg.Done()
		if err := m.modelDist.Start(meshCtx); err != nil {
			m.logger.Error("model distribution failed", "err", err)
		}
	}()

	// 5. Start Degradation Manager (Last, as it depends on health and registry state)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.degradation.Start(meshCtx); err != nil {
			m.logger.Error("degradation manager failed", "err", err)
		}
	}()

	m.logger.Info("mesh subsystems started successfully")
	return nil
}

// Stop shuts down all subsystems in reverse order with a timeout.
func (m *FullMesh) Stop() error {
	m.mu.Lock()
	if !m.isRunning {
		m.mu.Unlock()
		return nil
	}
	m.isRunning = false
	m.mu.Unlock()

	m.logger.Info("stopping mesh subsystems")

	// Trigger cancellation
	if m.cancelFn != nil {
		m.cancelFn()
	}

	// Define shutdown order: Degradation -> ModelDist/Gossip/LB -> Health -> DHT/Discovery
	// We use a timeout context for the whole shutdown process
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Helper to wait for a group with timeout
	waitWithTimeout := func(name string, wg *sync.WaitGroup) {
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()

		select {
		case <-done:
			m.logger.Debug(name + " shutdown complete")
		case <-shutdownCtx.Done():
			m.logger.Warn(name + " shutdown timed out, forcing exit")
		}
	}

	// 1. Stop Degradation (Graceful)
	m.degradation.Stop()
	// 2. Stop Model Dist, Gossip, LB
	m.modelDist.Stop()
	m.gossip.Stop()
	m.loadBalancer.Stop()
	// 3. Stop Health
	m.health.Stop()
	// 4. Stop DHT and Discovery
	m.dht.Stop()
	m.discovery.Stop()

	// Wait for goroutines to finish
	waitWithTimeout("mesh goroutines", &m.wg)

	m.logger.Info("mesh stopped")
	return nil
}

// RegisterRoutes registers all HTTP endpoints on the provided ServeMux.
func (m *FullMesh) RegisterRoutes(mux *http.ServeMux) {
	m.logger.Debug("registering HTTP routes")
	
	// API endpoints
	mux.HandleFunc("/api/v1/peers", m.handlePeers)
	mux.HandleFunc("/api/v1/status", m.handleStatus)
	mux.HandleFunc("/api/v1/distribute", m.handleDistribute)
	
	// Main query entry point (SSE)
	mux.HandleFunc("/api/v1/query", m.HandleQuery)
}

// HandleQuery is the main entry point for client queries.
// It checks degradation tier, consults the router, forwards if needed, and relays SSE.
func (m *FullMesh) HandleQuery(ctx context.Context, w http.ResponseWriter, req *http.Request) {
	// Ensure SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	// 1. Check Degradation Tier
	tier := m.degradation.GetCurrentTier()
	if tier == DegradationTierCritical {
		m.logger.Warn("query rejected due to critical degradation")
		fmt.Fprintf(w, "event: error\ndata: {\"error\": \"System under critical load, query rejected\"}\n\n")
		flusher.Flush()
		return
	}

	// Log query start
	m.logger.Debug("handling query", "tier", tier, "remote_addr", req.RemoteAddr)

	// 2. Consult Router (Load Balancer + Router Hook)
	// The router determines the best peer or local execution path
	targetPeer, err := m.routerHook.RouteQuery(req)
	if err != nil {
		m.logger.Error("routing failed", "err", err)
		fmt.Fprintf(w, "event: error\ndata: {\"error\": \"Routing failed\"}\n\n")
		flusher.Flush()
		return
	}

	// 3. Forward if needed (if target is not self)
	if targetPeer != nil && targetPeer.ID != m.nodeID {
		m.logger.Info("forwarding query to peer", "peer_id", targetPeer.ID)
		// Use the forwarder to handle the SSE relay to the client
		// The forwarder will handle the connection to the remote peer and stream back
		if err := m.forwarder.ForwardSSE(ctx, w, req, targetPeer); err != nil {
			m.logger.Error("forwarding failed", "err", err)
			return
		}
		return
	}

	// 4. Local Execution (if target is self or no target found but allowed)
	// Simulate local processing for this example, or trigger local model dist
	m.logger.Debug("executing query locally")
	
	// Send initial success event
	fmt.Fprintf(w, "event: start\ndata: {\"status\": \"processing\", \"tier\": \"%s\"}\n\n", tier.String())
	flusher.Flush()

	// Simulate work or stream local results
	// In a real implementation, this would stream actual data from the local model or DHT
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			fmt.Fprintf(w, "event: close\ndata: {\"status\": \"cancelled\"}\n\n")
			flusher.Flush()
			return
		case <-ticker.C:
			// Simulate progress
			fmt.Fprintf(w, "event: progress\ndata: {\"status\": \"working\", \"node\": \"%s\"}\n\n", m.nodeID)
			flusher.Flush()
			
			// Check if we should stop (e.g., after a few ticks for demo)
			// In production, this loop continues until data is exhausted
			if false { // Placeholder for actual completion logic
				fmt.Fprintf(w, "event: complete\ndata: {\"status\": \"done\"}\n\n")
				flusher.Flush()
				return
			}
		}
	}
}

// handlePeers returns the list of known peers.
func (m *FullMesh) handlePeers(w http.ResponseWriter, req *http.Request) {
	peers := m.registry.ListPeers()
	w.Header().Set("Content-Type", "application/json")
	if err := jsonEncode(w, peers); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleStatus returns the current mesh status.
func (m *FullMesh) handleStatus(w http.ResponseWriter, req *http.Request) {
	status := struct {
		NodeID       string `json:"node_id"`
		Uptime       string `json:"uptime"`
		PeerCount    int    `json:"peer_count"`
		Degradation  string `json:"degradation_tier"`
		Running      bool   `json:"running"`
	}{
		NodeID:      m.nodeID,
		Uptime:      time.Since(m.startTime).String(),
		PeerCount:   len(m.registry.ListPeers()),
		Degradation: m.degradation.GetCurrentTier().String(),
		Running:     m.isRunning,
	}
	w.Header().Set("Content-Type", "application/json")
	if err := jsonEncode(w, status); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleDistribute triggers a model distribution event.
func (m *FullMesh) handleDistribute(w http.ResponseWriter, req *http.Request) {
	// Trigger a distribution cycle
	if err := m.modelDist.TriggerDistribution(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Distribution triggered"))
}

// jsonEncode is a helper to encode JSON to a writer.
func jsonEncode(w io.Writer, v interface{}) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
