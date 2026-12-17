// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"context"
	"encoding/json"
	"net/http"
	_ "embed"
	"time"

	"github.com/jeranaias/mycelium/internal/hardware"
	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

//go:embed dashboard.html
var dashboardHTML []byte

// buildDashboardHandler returns the GET /dashboard handler.
func buildDashboardHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(dashboardHTML)
	}
}

// dashboardState is the JSON shape returned by /dashboard/api/state.
// The dashboard HTML polls this every few seconds to refresh its UI.
type dashboardState struct {
	Node      nodeconfig.NodeConfig        `json:"node"`
	Mesh      mesh.MeshStatusResponse      `json:"mesh"`
	Peers     []mesh.PeerResponse          `json:"peers"`
	Share     []shareCandidate             `json:"share"`
	Health    *mesh.HealthResponse         `json:"health,omitempty"`
	Timestamp time.Time                    `json:"timestamp"`
	Recommend hardware.ModelRecommendation `json:"recommend"`
}

// buildDashboardStateHandler returns the GET /dashboard/api/state
// handler. The mesh API endpoints (/mesh/peers, /mesh/status, /health,
// /v1/node) all already exist; this handler bundles them into one
// request so the HTML page only needs to fetch once per refresh.
func buildDashboardStateHandler(cfg nodeconfig.NodeConfig, m *mesh.Mesh) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")

		state := dashboardState{
			Node:      cfg,
			Recommend: cfg.Model,
			Share:     collectShareCandidates(cfg),
			Timestamp: time.Now().UTC(),
		}
		state.Node.Backend.APIKey = "" // never leak

		// Build mesh status from the live registry.
		peers := m.Registry().List()
		online := 0
		for _, p := range peers {
			if p.IsOnline(m.Config().PeerTimeout) {
				online++
			}
		}
		status := "isolated"
		if online > 0 {
			status = "healthy"
		}
		if len(peers) > 0 && online == 0 {
			status = "degraded"
		}
		state.Mesh = mesh.MeshStatusResponse{
			NodeID:          cfg.NodeID,
			PeerCount:       len(peers),
			OnlinePeerCount: online,
			ListenPort:      cfg.Mesh.ListenPort,
			Status:          status,
		}
		state.Peers = peersToResponses(peers, m.Config().PeerTimeout)

		hr := mesh.HealthResponse{
			NodeID:         cfg.NodeID,
			Status:         "ok",
			Load:           0.0,
			Model:          cfg.Model.Model,
			ContextWindow:  cfg.Model.ContextWindow,
			Quantization:   cfg.Model.Quantization,
			Classification: cfg.Safety.Classification,
		}
		state.Health = &hr

		_ = ctxJSON(r.Context(), w, state)
	}
}

// peersToResponses converts a slice of *mesh.Peer into the JSON
// response shape used by the existing /mesh/peers endpoint.
func peersToResponses(peers []*mesh.Peer, timeout time.Duration) []mesh.PeerResponse {
	out := make([]mesh.PeerResponse, 0, len(peers))
	for _, p := range peers {
		out = append(out, mesh.PeerResponse{
			NodeID:         p.NodeID,
			Address:        p.Address,
			Model:          p.Model,
			Quantization:   p.Quantization,
			ContextWindow:  p.ContextWindow,
			ThroughputTPS:  p.ThroughputTPS,
			Classification: p.Classification,
			Load:           p.Load,
			LastSeen:       p.LastSeen.UTC().Format(time.RFC3339),
			Reputation:     p.Reputation,
			Online:         p.IsOnline(timeout),
			MissedChecks:   p.MissedChecks,
		})
	}
	return out
}

// ctxJSON encodes payload as JSON unless ctx is already cancelled.
func ctxJSON(ctx context.Context, w http.ResponseWriter, payload any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return json.NewEncoder(w).Encode(payload)
}
