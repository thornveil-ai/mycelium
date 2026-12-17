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
	"sort"
	"sync"
	"time"
)

// ============================================================================
// DISTRIBUTED MOE EXPERT REGISTRY
// ============================================================================
//
// Tracks which mesh peers host which MoE experts (by layer and expert index).
// When local inference hits a gating decision that routes to a remote expert,
// the registry is consulted to find the best peer to handle the computation.
//
// Each peer runs a Python expert_server.py that exposes:
//   - GET  /expert/inventory   — returns the list of experts hosted on that node
//   - POST /expert/compute     — accepts a hidden state tensor and returns the expert output
//
// The ExpertRegistry discovers capabilities via periodic inventory polling
// and selects the optimal peer based on a composite load * latency score.

// ============================================================================
// TYPES
// ============================================================================

// expertKey is the composite key for the capability map: (layerID, expertID).
type expertKey struct {
	LayerID  int
	ExpertID int
}

// ExpertCapability describes a single MoE expert hosted on a mesh peer.
type ExpertCapability struct {
	// LayerID is the transformer layer index this expert belongs to.
	LayerID int `json:"layer_id"`

	// ExpertID is the expert index within the layer.
	ExpertID int `json:"expert_id"`

	// NodeID is the unique identifier of the peer hosting this expert.
	NodeID string `json:"node_id"`

	// Address is the reachable endpoint of the peer in "host:port" format.
	Address string `json:"address"`

	// LatencyMs is the last measured round-trip latency to this peer in milliseconds.
	LatencyMs float64 `json:"latency_ms"`

	// Load is the current load factor of the peer (0.0 idle to 1.0 saturated).
	Load float64 `json:"load"`

	// LastSeen is the last time this capability was confirmed via inventory poll.
	LastSeen time.Time `json:"last_seen"`
}

// score returns a composite ranking score. Lower is better.
// Combines load and latency so that idle, low-latency peers are preferred.
func (c *ExpertCapability) score() float64 {
	// Ensure a minimum latency floor to avoid division-by-zero edge cases.
	latency := c.LatencyMs
	if latency < 0.1 {
		latency = 0.1
	}
	// Weighted product: load contributes more than raw latency.
	// A fully loaded peer (1.0) is heavily penalized even if latency is low.
	return (0.3 + c.Load) * latency
}

// ============================================================================
// EXPERT REGISTRY
// ============================================================================

// ExpertRegistry is a thread-safe registry mapping (layerID, expertID) pairs
// to the set of mesh peers that can serve each expert computation. It supports
// discovery via HTTP inventory polling, best-peer selection, and stale entry
// pruning.
type ExpertRegistry struct {
	mu     sync.RWMutex
	caps   map[expertKey][]ExpertCapability
	logger *slog.Logger
	client *http.Client
}

// NewExpertRegistry creates a new ExpertRegistry.
func NewExpertRegistry(logger *slog.Logger) *ExpertRegistry {
	return &ExpertRegistry{
		caps:   make(map[expertKey][]ExpertCapability),
		logger: logger.With("subsystem", "expert-registry"),
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

// ============================================================================
// REGISTRATION
// ============================================================================

// Register adds or updates an expert capability entry. If an entry for the
// same (layerID, expertID, nodeID) already exists, it is updated in place.
func (r *ExpertRegistry) Register(cap ExpertCapability) {
	cap.LastSeen = time.Now()

	key := expertKey{LayerID: cap.LayerID, ExpertID: cap.ExpertID}

	r.mu.Lock()
	defer r.mu.Unlock()

	existing := r.caps[key]
	for i, c := range existing {
		if c.NodeID == cap.NodeID {
			existing[i] = cap
			return
		}
	}
	r.caps[key] = append(existing, cap)
}

// ============================================================================
// QUERIES
// ============================================================================

// Locate finds the best peer for a given (layerID, expertID) pair. Selection
// is based on the lowest composite score (load * latency). Returns the chosen
// capability and true, or a zero value and false if no peer hosts this expert.
func (r *ExpertRegistry) Locate(layerID, expertID int) (ExpertCapability, bool) {
	key := expertKey{LayerID: layerID, ExpertID: expertID}

	r.mu.RLock()
	caps := r.caps[key]
	r.mu.RUnlock()

	if len(caps) == 0 {
		return ExpertCapability{}, false
	}

	// Find the capability with the lowest score.
	best := caps[0]
	bestScore := best.score()
	for _, c := range caps[1:] {
		s := c.score()
		if s < bestScore {
			best = c
			bestScore = s
		}
	}
	return best, true
}

// IsRemote returns true if at least one peer in the mesh hosts the given expert.
func (r *ExpertRegistry) IsRemote(layerID, expertID int) bool {
	key := expertKey{LayerID: layerID, ExpertID: expertID}

	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.caps[key]) > 0
}

// PeerCapabilities returns all expert capabilities registered for a specific
// peer, across all layers and expert IDs.
func (r *ExpertRegistry) PeerCapabilities(nodeID string) []ExpertCapability {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var result []ExpertCapability
	for _, caps := range r.caps {
		for _, c := range caps {
			if c.NodeID == nodeID {
				result = append(result, c)
			}
		}
	}

	// Sort by layer then expert for deterministic output.
	sort.Slice(result, func(i, j int) bool {
		if result[i].LayerID != result[j].LayerID {
			return result[i].LayerID < result[j].LayerID
		}
		return result[i].ExpertID < result[j].ExpertID
	})

	return result
}

// Count returns the total number of registered capability entries across all
// (layerID, expertID) pairs and peers.
func (r *ExpertRegistry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	total := 0
	for _, caps := range r.caps {
		total += len(caps)
	}
	return total
}

// ============================================================================
// DISCOVERY
// ============================================================================

// inventoryResponse is the expected JSON structure from a peer's
// GET /expert/inventory endpoint.
type inventoryResponse struct {
	NodeID  string            `json:"node_id"`
	Experts []inventoryExpert `json:"experts"`
	Load    float64           `json:"load"`
}

type inventoryExpert struct {
	LayerID  int `json:"layer_id"`
	ExpertID int `json:"expert_id"`
}

// DiscoverPeers queries each peer's /expert/inventory endpoint and populates
// the registry with the reported expert capabilities. Peers that fail to
// respond are logged but do not cause the discovery to abort.
func (r *ExpertRegistry) DiscoverPeers(peers []*Peer) {
	var wg sync.WaitGroup

	for _, peer := range peers {
		wg.Add(1)
		go func(p *Peer) {
			defer wg.Done()
			r.discoverSinglePeer(p)
		}(peer)
	}

	wg.Wait()
}

// discoverSinglePeer queries a single peer's inventory endpoint.
func (r *ExpertRegistry) discoverSinglePeer(peer *Peer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	url := fmt.Sprintf("http://%s/expert/inventory", peer.Address)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		r.logger.Debug("expert discovery: create request failed",
			"peer", peer.NodeID,
			"error", err,
		)
		return
	}
	req.Header.Set("X-Mycelium-Node-ID", peer.NodeID)

	resp, err := r.client.Do(req)
	if err != nil {
		r.logger.Debug("expert discovery: request failed",
			"peer", peer.NodeID,
			"address", peer.Address,
			"error", err,
		)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		r.logger.Debug("expert discovery: non-200 response",
			"peer", peer.NodeID,
			"status", resp.StatusCode,
			"body", string(body),
		)
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		r.logger.Debug("expert discovery: read body failed",
			"peer", peer.NodeID,
			"error", err,
		)
		return
	}

	var inv inventoryResponse
	if err := json.Unmarshal(body, &inv); err != nil {
		r.logger.Debug("expert discovery: unmarshal failed",
			"peer", peer.NodeID,
			"error", err,
		)
		return
	}

	registered := 0
	for _, exp := range inv.Experts {
		r.Register(ExpertCapability{
			LayerID:   exp.LayerID,
			ExpertID:  exp.ExpertID,
			NodeID:    peer.NodeID,
			Address:   peer.Address,
			LatencyMs: 0, // Updated on first actual computation.
			Load:      inv.Load,
		})
		registered++
	}

	r.logger.Info("expert discovery complete",
		"peer", peer.NodeID,
		"experts_found", registered,
		"load", inv.Load,
	)
}

// ============================================================================
// PRUNING
// ============================================================================

// Prune removes all capability entries that have not been seen within the
// given maxAge duration. Returns the number of entries removed.
func (r *ExpertRegistry) Prune(maxAge time.Duration) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	cutoff := time.Now().Add(-maxAge)
	removed := 0

	for key, caps := range r.caps {
		var kept []ExpertCapability
		for _, c := range caps {
			if c.LastSeen.After(cutoff) {
				kept = append(kept, c)
			} else {
				removed++
				r.logger.Debug("expert capability pruned",
					"layer_id", c.LayerID,
					"expert_id", c.ExpertID,
					"node_id", c.NodeID,
					"last_seen", c.LastSeen,
				)
			}
		}
		if len(kept) == 0 {
			delete(r.caps, key)
		} else {
			r.caps[key] = kept
		}
	}

	if removed > 0 {
		r.logger.Info("expert registry pruned", "removed", removed)
	}

	return removed
}
