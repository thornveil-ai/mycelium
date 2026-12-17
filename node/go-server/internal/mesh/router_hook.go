// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
)

// ============================================================================
// STAGE 8: MESH ROUTING HOOK
// ============================================================================

// RouterHook integrates the mesh layer with the existing cascade router.
// It adds a Stage 8 — Mesh Routing — that fires when:
//
//  1. The local model cannot handle the query (complexity exceeds local tier), AND
//  2. At least one capable mesh peer is available.
//
// If both conditions are true, the hook selects the best peer and forwards
// the query transparently. The original client receives the response as if it
// came from the local node.
//
// The hook is designed to be called by the router after all local stages
// (cache, local LLM, etc.) have been attempted or deemed insufficient. It
// does not replace the existing router -- it extends it.
type RouterHook struct {
	registry  PeerRegistry
	forwarder *Forwarder
	config    MeshConfig
	logger    *slog.Logger
}

// NewRouterHook creates a new RouterHook. The registry and forwarder are
// injected so they can be mocked for testing.
func NewRouterHook(registry PeerRegistry, forwarder *Forwarder, cfg MeshConfig, logger *slog.Logger) *RouterHook {
	return &RouterHook{
		registry:  registry,
		forwarder: forwarder,
		config:    cfg,
		logger:    logger.With("subsystem", "router_hook"),
	}
}

// MeshRouteDecision captures the result of a mesh routing evaluation.
type MeshRouteDecision struct {
	// ShouldRoute is true when the query should be forwarded to a peer.
	ShouldRoute bool

	// Peer is the selected peer node (nil if ShouldRoute is false).
	Peer *Peer

	// Reason explains the routing decision for logging and debugging.
	Reason string
}

// Evaluate checks whether a query should be routed to a mesh peer.
//
// Parameters:
//   - complexity: the assessed complexity of the query (e.g. "trivial", "simple",
//     "moderate", "complex", "expert"). This comes from the router's classification.
//   - classification: the data classification level (e.g. "UNCLASS", "CUI").
//   - localContextWindow: the context window size of the local model.
//   - localThroughputTPS: the throughput of the local model in tokens/second.
//
// The hook routes to a peer when:
//   - The query's minimum context requirement exceeds localContextWindow, OR
//   - A peer scores significantly better than local (higher throughput, lower load).
//   - AND at least one capable, online peer exists for the classification level.
func (h *RouterHook) Evaluate(complexity string, classification string, localContextWindow int, localThroughputTPS float64) *MeshRouteDecision {
	minCtx := contextForComplexity(complexity)

	// Check 1: Can the local model handle this at all?
	localCanHandle := localContextWindow >= minCtx

	// Find capable peers.
	peers := h.registry.GetCapable(minCtx, classification)
	if len(peers) == 0 {
		return &MeshRouteDecision{
			ShouldRoute: false,
			Reason:      "no capable mesh peers available",
		}
	}

	best := h.registry.SelectBest(complexity, classification)
	if best == nil {
		return &MeshRouteDecision{
			ShouldRoute: false,
			Reason:      "peer selection returned nil",
		}
	}

	// Route if local model cannot handle the query.
	if !localCanHandle {
		h.logger.Info("mesh route: local context insufficient",
			"complexity", complexity,
			"min_context", minCtx,
			"local_context", localContextWindow,
			"peer_node_id", best.NodeID,
			"peer_context", best.ContextWindow,
		)
		return &MeshRouteDecision{
			ShouldRoute: true,
			Peer:        best,
			Reason: fmt.Sprintf("local context %d < required %d; routing to peer %s (context=%d)",
				localContextWindow, minCtx, best.NodeID, best.ContextWindow),
		}
	}

	// Route if the peer is materially better than local.
	// "Materially better" = peer score is at least 20% higher than a synthetic
	// local score, AND the peer's throughput is higher than local.
	localScore := syntheticLocalScore(localContextWindow, localThroughputTPS)
	bestScore := peerScore(best)

	if bestScore > localScore*1.2 && best.ThroughputTPS > localThroughputTPS {
		h.logger.Info("mesh route: peer is materially better",
			"complexity", complexity,
			"local_score", localScore,
			"peer_score", bestScore,
			"peer_node_id", best.NodeID,
			"peer_tps", best.ThroughputTPS,
			"local_tps", localThroughputTPS,
		)
		return &MeshRouteDecision{
			ShouldRoute: true,
			Peer:        best,
			Reason: fmt.Sprintf("peer %s scores %.3f vs local %.3f (20%% threshold); routing to mesh",
				best.NodeID, bestScore, localScore),
		}
	}

	return &MeshRouteDecision{
		ShouldRoute: false,
		Reason: fmt.Sprintf("local can handle (ctx=%d >= %d, score=%.3f vs peer=%.3f)",
			localContextWindow, minCtx, localScore, bestScore),
	}
}

// ForwardToMesh forwards a chat request to the selected peer and relays the
// SSE response back to the original client. This is the action taken when
// Evaluate returns ShouldRoute=true.
//
// The function handles:
//   - Extracting the current turn from the full message history
//   - Opening an SSE connection to the peer
//   - Relaying the streamed response back to the client
//   - Returning an error for transparent failover if the peer fails
//
// On error, the caller should fall back to local inference.
func (h *RouterHook) ForwardToMesh(ctx context.Context, w http.ResponseWriter, peer *Peer, messages []ChatMessage, model string) error {
	if peer == nil {
		return fmt.Errorf("mesh/router_hook: peer is nil")
	}

	// Build a minimal forwarding request (current turn only).
	req := ForwardCurrentTurn(messages, model)
	if req == nil {
		return fmt.Errorf("mesh/router_hook: no user message found in history")
	}

	h.logger.Info("forwarding to mesh peer",
		"peer_node_id", peer.NodeID,
		"peer_address", peer.Address,
		"model", model,
		"messages", len(req.Messages),
	)

	// Open SSE connection to the peer.
	resp, result, err := h.forwarder.Forward(ctx, peer, req)
	if err != nil {
		h.logger.Error("mesh forward failed, caller should fall back to local",
			"peer_node_id", peer.NodeID,
			"error", err,
		)
		return fmt.Errorf("mesh/router_hook: forward to %s failed: %w", peer.NodeID, err)
	}

	h.logger.Info("mesh forward connected, relaying SSE",
		"peer_node_id", peer.NodeID,
		"latency_ms", result.LatencyMs,
	)

	// Relay the SSE stream from peer back to the original client.
	if err := h.forwarder.RelaySSE(ctx, w, resp); err != nil {
		return fmt.Errorf("mesh/router_hook: relay from %s failed: %w", peer.NodeID, err)
	}

	return nil
}

// ============================================================================
// HELPERS
// ============================================================================

// syntheticLocalScore computes a score for the local model using the same
// weighting formula as peerScore, so the two are directly comparable.
// Load is assumed to be 0.0 (local) and reputation 0.7 (trusted local).
func syntheticLocalScore(contextWindow int, throughputTPS float64) float64 {
	const (
		weightThroughput = 0.30
		weightLoad       = 0.30
		weightReputation = 0.25
		weightContext    = 0.15
	)

	throughputNorm := clamp(throughputTPS/200.0, 0, 1)
	loadNorm := 1.0 // local model has no load penalty
	reputationNorm := 0.7 // trust local inference
	contextNorm := clamp(float64(contextWindow)/500000.0, 0, 1)

	return throughputNorm*weightThroughput +
		loadNorm*weightLoad +
		reputationNorm*weightReputation +
		contextNorm*weightContext
}
