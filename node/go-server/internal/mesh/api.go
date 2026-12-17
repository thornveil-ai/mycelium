// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ============================================================================
// API RESPONSE TYPES
// ============================================================================

// PeerResponse is the JSON representation of a peer for API responses.
type PeerResponse struct {
	NodeID         string  `json:"node_id"`
	Address        string  `json:"address"`
	Model          string  `json:"model"`
	Quantization   string  `json:"quantization"`
	ContextWindow  int     `json:"context_window"`
	ThroughputTPS  float64 `json:"throughput_tps"`
	Classification string  `json:"classification"`
	Load           float64 `json:"load"`
	LastSeen       string  `json:"last_seen"`
	Reputation     float64 `json:"reputation"`
	Online         bool    `json:"online"`
	MissedChecks   int     `json:"missed_checks"`
}

// MeshStatusResponse is the JSON response for GET /mesh/status.
type MeshStatusResponse struct {
	NodeID          string `json:"node_id"`
	PeerCount       int    `json:"peer_count"`
	OnlinePeerCount int    `json:"online_peer_count"`
	ListenPort      int    `json:"listen_port"`
	Status          string `json:"status"` // "healthy", "degraded", "isolated"
}

// AddPeerRequest is the JSON body for POST /mesh/peers.
type AddPeerRequest struct {
	Address string `json:"address"`
}

// ============================================================================
// ROUTE REGISTRATION
// ============================================================================

// registerMeshAPI attaches the mesh management HTTP endpoints to the given mux.
// Called by Mesh.RegisterRoutes. Uses Go 1.22+ enhanced ServeMux patterns.
//
// Endpoints:
//   - GET    /mesh/peers       -- list all known peers
//   - GET    /mesh/status      -- mesh health summary
//   - POST   /mesh/peers       -- manually add a peer by address
//   - DELETE /mesh/peers/{id}  -- remove a peer by NodeID
func registerMeshAPI(m *Mesh, mux *http.ServeMux) {
	mux.HandleFunc("GET /mesh/peers", m.handleListPeers)
	mux.HandleFunc("GET /mesh/status", m.handleMeshStatus)
	mux.HandleFunc("POST /mesh/peers", m.handleAddPeer)
	mux.HandleFunc("DELETE /mesh/peers/{id}", m.handleRemovePeer)

	// Observable-convergence layer: one-shot snapshot + live SSE stream.
	mux.HandleFunc("GET /mesh/convergence", m.handleConvergence)
	mux.HandleFunc("GET /mesh/convergence/stream", m.handleConvergenceStream)
	mux.HandleFunc("GET /mesh/reachback", m.handleReachBack)
	mux.HandleFunc("GET /mesh/reachback/open", m.handleReachBackOpen)
	mux.HandleFunc("GET /mesh/resolve", m.handleResolve)

	// CRDT anti-entropy: push-pull peer state exchange (real convergence).
	mux.HandleFunc("POST /mesh/gossip/crdt-snapshot", m.handleCRDTSnapshot)

	m.logger.Info("mesh API endpoints registered",
		"endpoints", []string{
			"GET /mesh/peers",
			"GET /mesh/status",
			"POST /mesh/peers",
			"DELETE /mesh/peers/{id}",
		},
	)
}

// ============================================================================
// HANDLERS
// ============================================================================

// handleListPeers returns all known peers as a JSON array.
//
// GET /mesh/peers
func (m *Mesh) handleListPeers(w http.ResponseWriter, r *http.Request) {
	peers := m.registry.List()
	response := make([]PeerResponse, 0, len(peers))

	for _, p := range peers {
		response = append(response, peerToResponse(p, m.config.PeerTimeout))
	}

	writeJSON(w, http.StatusOK, response)
}

// handleMeshStatus returns a summary of the mesh network health.
//
// GET /mesh/status
func (m *Mesh) handleMeshStatus(w http.ResponseWriter, r *http.Request) {
	peers := m.registry.List()
	onlineCount := 0
	for _, p := range peers {
		if p.IsOnline(m.config.PeerTimeout) {
			onlineCount++
		}
	}

	status := "isolated"
	if onlineCount > 0 {
		status = "healthy"
	}
	if len(peers) > 0 && onlineCount == 0 {
		status = "degraded"
	}

	resp := MeshStatusResponse{
		NodeID:          m.config.NodeID,
		PeerCount:       len(peers),
		OnlinePeerCount: onlineCount,
		ListenPort:      m.config.ListenPort,
		Status:          status,
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleAddPeer manually adds a peer by address. When the mesh is
// configured with an invite-token signer (production / tactical posture),
// the request must carry a valid invite token in the X-Mycelium-Invite
// header or as a Bearer token in Authorization. Without a valid token,
// the request is rejected with 401. When the signer is nil (legacy /
// dev mode), the open-add path is used.
//
// POST /mesh/peers
// Body: {"address": "192.168.1.20:8787"}
// Header (production): X-Mycelium-Invite: <token> OR Authorization: Bearer <token>
func (m *Mesh) handleAddPeer(w http.ResponseWriter, r *http.Request) {
	// Invite gate: enforced when a signer is configured.
	if m.invites != nil {
		token := r.Header.Get("X-Mycelium-Invite")
		if token == "" {
			if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
				token = strings.TrimPrefix(a, "Bearer ")
			}
		}
		if token == "" {
			w.Header().Set("WWW-Authenticate", `MyceliumInvite realm="mesh"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "invite token required (X-Mycelium-Invite header or Bearer auth)",
			})
			return
		}
		payload, err := m.invites.Verify(token)
		if err != nil {
			m.logger.Warn("invite verification failed",
				"remote", r.RemoteAddr, "err", err.Error())
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error":  "invite token invalid",
				"reason": err.Error(),
			})
			return
		}
		m.logger.Info("invite verified",
			"issuer", payload.ISS, "jti", payload.JTI, "exp", payload.EXP)
	}

	// Operator activity signal for the dead-man switch.
	m.deadman.Touch()

	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	var req AddPeerRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("invalid JSON: %v", err),
		})
		return
	}

	if req.Address == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "address is required",
		})
		return
	}

	if err := m.discovery.AddPeer(req.Address); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error(),
		})
		return
	}

	m.logger.Info("peer added via API", "address", req.Address)

	writeJSON(w, http.StatusCreated, map[string]string{
		"message": "peer added",
		"address": req.Address,
	})
}

// handleRemovePeer removes a peer by NodeID.
//
// DELETE /mesh/peers/{id}
func (m *Mesh) handleRemovePeer(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("id")
	if nodeID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "node ID is required",
		})
		return
	}

	peer := m.registry.Get(nodeID)
	if peer == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "peer not found",
		})
		return
	}

	m.registry.Remove(nodeID)
	m.logger.Info("peer removed via API", "node_id", nodeID)

	writeJSON(w, http.StatusOK, map[string]string{
		"message": "peer removed",
		"node_id": nodeID,
	})
}

// ============================================================================
// HELPERS
// ============================================================================

// peerToResponse converts an internal Peer to an API response struct.
func peerToResponse(p *Peer, timeout time.Duration) PeerResponse {
	return PeerResponse{
		NodeID:         p.NodeID,
		Address:        p.Address,
		Model:          p.Model,
		Quantization:   p.Quantization,
		ContextWindow:  p.ContextWindow,
		ThroughputTPS:  p.ThroughputTPS,
		Classification: p.Classification,
		Load:           p.Load,
		LastSeen:       p.LastSeen.Format(time.RFC3339),
		Reputation:     p.Reputation,
		Online:         p.IsOnline(timeout),
		MissedChecks:   p.MissedChecks,
	}
}

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, `{"error":"internal server error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}
