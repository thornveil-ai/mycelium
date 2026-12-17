// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ============================================================================
// ADAPTER GOSSIP PROTOCOL (AGP)
// ============================================================================
//
// Implements the Adapter Gossip Protocol from VISION.md Layer 4 (Federated
// Training). Nodes share LoRA adapter metadata and weights across the mesh
// without ever exchanging raw training data.
//
// Protocol flow:
//   1. A node trains a LoRA adapter locally (overnight pipeline).
//   2. The node broadcasts adapter metadata via gossip announcements.
//   3. Interested nodes request the adapter weights (typically 2-5MB).
//   4. The receiving node evaluates the adapter on a local test set.
//   5. If improvement exceeds a threshold, the adapter is merged.
//   6. Propagation follows an epidemic/gossip model — good adapters
//      spread exponentially through the mesh.
//
// Rate limiting prevents adapter spam. A reputation-aware filter ensures
// adapters from low-reputation nodes are treated with more scrutiny.

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// agpGossipInterval is how often to gossip known adapter announcements
	// to random peers.
	agpGossipInterval = 2 * time.Minute

	// agpFanout is the number of random peers to gossip to each round.
	agpFanout = 3

	// agpMaxAdapters is the maximum number of adapter entries to track.
	agpMaxAdapters = 500

	// agpMaxWeightSizeBytes is the maximum allowed adapter weight file size
	// (20 MB — generous limit for LoRA adapters).
	agpMaxWeightSizeBytes = 20 * 1024 * 1024

	// agpMinImprovementThreshold is the minimum improvement ratio on the
	// local test set before an adapter is considered for merging.
	// e.g., 0.02 means the adapter must reduce loss by at least 2%.
	agpMinImprovementThreshold = 0.02

	// agpRateLimitPerPeer is the maximum number of adapter announcements
	// accepted from a single peer per rate limit window.
	agpRateLimitPerPeer = 10

	// agpRateLimitWindow is the sliding window for per-peer rate limiting.
	agpRateLimitWindow = 1 * time.Hour

	// agpAnnounceTTL is how long an adapter announcement is valid before
	// it is considered stale and eligible for garbage collection.
	agpAnnounceTTL = 24 * time.Hour

	// agpWeightTransferTimeout is the maximum time to download adapter
	// weights from a peer.
	agpWeightTransferTimeout = 60 * time.Second
)

// ============================================================================
// ADAPTER METADATA
// ============================================================================

// AdapterMethod identifies the training method used to produce an adapter.
type AdapterMethod string

const (
	AdapterMethodLoRA     AdapterMethod = "lora"
	AdapterMethodQLoRA    AdapterMethod = "qlora"
	AdapterMethodDoRA     AdapterMethod = "dora"
	AdapterMethodGRPO     AdapterMethod = "grpo"
	AdapterMethodSimPO    AdapterMethod = "simpo"
	AdapterMethodCodeRL   AdapterMethod = "coderl"
	AdapterMethodRAFT     AdapterMethod = "raft"
)

// AdapterAnnouncement describes a LoRA adapter available for sharing.
// This is the metadata that gets gossipped through the mesh. The actual
// weight file is only transferred on explicit request.
type AdapterAnnouncement struct {
	// AdapterID is a unique identifier for this adapter (hash of weights).
	AdapterID string `json:"adapter_id"`

	// OriginNodeID is the node that originally trained this adapter.
	OriginNodeID string `json:"origin_node_id"`

	// BaseModel is the model this adapter was trained on.
	BaseModel string `json:"base_model"`

	// Method is the training method used.
	Method AdapterMethod `json:"method"`

	// Domain describes the adapter's area of expertise (e.g. "legal",
	// "medical", "arabic-translation", "code-go").
	Domain string `json:"domain"`

	// Loss is the final training loss achieved.
	Loss float64 `json:"loss"`

	// DatasetSize is the number of training examples used.
	DatasetSize int `json:"dataset_size"`

	// WeightSizeBytes is the size of the adapter weight file.
	WeightSizeBytes int64 `json:"weight_size_bytes"`

	// WeightHash is the SHA-256 hash of the adapter weight file.
	WeightHash string `json:"weight_hash"`

	// Rank is the LoRA rank (e.g. 16, 32, 64).
	Rank int `json:"rank"`

	// CreatedAt is when the adapter was trained.
	CreatedAt time.Time `json:"created_at"`

	// Hops tracks how many gossip hops this announcement has traversed.
	Hops int `json:"hops"`

	// SeenBy tracks node IDs that have already received this announcement
	// (bloom-filter-like deduplication). Limited to recent entries to
	// bound memory.
	SeenBy []string `json:"seen_by,omitempty"`
}

// ============================================================================
// ADAPTER EVALUATION RESULT
// ============================================================================

// AdapterEvalResult captures the outcome of evaluating a received adapter
// on the local test set.
type AdapterEvalResult struct {
	AdapterID       string    `json:"adapter_id"`
	BaselineLoss    float64   `json:"baseline_loss"`
	AdapterLoss     float64   `json:"adapter_loss"`
	Improvement     float64   `json:"improvement"` // (baseline - adapter) / baseline
	Accepted        bool      `json:"accepted"`
	Reason          string    `json:"reason"`
	EvaluatedAt     time.Time `json:"evaluated_at"`
	TestSetSize     int       `json:"test_set_size"`
}

// ============================================================================
// RATE LIMITER
// ============================================================================

// peerRateTracker tracks announcement rates for a single peer.
type peerRateTracker struct {
	mu         sync.Mutex
	timestamps []time.Time
}

// allow checks if the peer is within rate limits. Returns true if allowed.
func (rt *peerRateTracker) allow() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-agpRateLimitWindow)

	// Remove expired timestamps.
	valid := rt.timestamps[:0]
	for _, t := range rt.timestamps {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}
	rt.timestamps = valid

	if len(rt.timestamps) >= agpRateLimitPerPeer {
		return false
	}

	rt.timestamps = append(rt.timestamps, now)
	return true
}

// ============================================================================
// ADAPTER EVALUATOR INTERFACE
// ============================================================================

// AdapterEvaluator is the interface for evaluating received adapters on a
// local test set. The concrete implementation lives in the training subsystem.
// If no evaluator is provided, adapters are accepted based on metadata only
// (loss, dataset size, domain match).
type AdapterEvaluator interface {
	// Evaluate tests an adapter against the local test set and returns the
	// evaluation result. The adapterPath is the local file path to the
	// downloaded weight file.
	Evaluate(ctx context.Context, adapterPath string, announcement *AdapterAnnouncement) (*AdapterEvalResult, error)
}

// ============================================================================
// GOSSIP MANAGER
// ============================================================================

// GossipManager implements the Adapter Gossip Protocol. It maintains a
// catalog of known adapters, handles announcements, serves weight files,
// and manages the epidemic gossip propagation.
type GossipManager struct {
	nodeID    string
	registry  PeerRegistry
	logger    *slog.Logger
	client    *http.Client
	ctx       context.Context
	evaluator AdapterEvaluator

	// adapterDir is the local directory where adapter weight files are stored.
	adapterDir string

	// catalog holds all known adapter announcements indexed by AdapterID.
	catalog   map[string]*AdapterAnnouncement
	catalogMu sync.RWMutex

	// localAdapters are adapters trained on this node and available for serving.
	localAdapters   map[string]string // adapterID -> file path
	localAdaptersMu sync.RWMutex

	// evaluations tracks evaluation results for received adapters.
	evaluations   map[string]*AdapterEvalResult
	evaluationsMu sync.RWMutex

	// rateLimiters tracks per-peer announcement rates.
	rateLimiters   map[string]*peerRateTracker
	rateLimitersMu sync.RWMutex

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// GossipConfig holds configuration for the Gossip subsystem.
type GossipConfig struct {
	// NodeID is this node's unique identifier.
	NodeID string

	// AdapterDir is the directory for storing adapter weight files.
	AdapterDir string

	// Evaluator is the optional adapter evaluator. If nil, adapters are
	// accepted based on metadata heuristics only.
	Evaluator AdapterEvaluator
}

// NewGossipManager creates a new GossipManager. Call Start to begin
// background gossip propagation. Call RegisterRoutes to attach HTTP handlers.
func NewGossipManager(ctx context.Context, cfg GossipConfig, registry PeerRegistry, logger *slog.Logger) *GossipManager {
	return &GossipManager{
		nodeID:        cfg.NodeID,
		registry:      registry,
		logger:        logger.With("subsystem", "gossip"),
		client:        &http.Client{Timeout: agpWeightTransferTimeout},
		ctx:           ctx,
		evaluator:     cfg.Evaluator,
		adapterDir:    cfg.AdapterDir,
		catalog:       make(map[string]*AdapterAnnouncement),
		localAdapters: make(map[string]string),
		evaluations:   make(map[string]*AdapterEvalResult),
		rateLimiters:  make(map[string]*peerRateTracker),
		stopCh:        make(chan struct{}),
	}
}

// Start begins the background gossip propagation loop.
func (g *GossipManager) Start() {
	// Ensure adapter directory exists.
	if g.adapterDir != "" {
		os.MkdirAll(g.adapterDir, 0750)
	}

	g.wg.Add(1)
	go g.gossipLoop()

	g.logger.Info("adapter gossip started",
		"gossip_interval", agpGossipInterval,
		"fanout", agpFanout,
		"adapter_dir", g.adapterDir,
	)
}

// Stop shuts down the gossip propagation loop.
func (g *GossipManager) Stop() {
	close(g.stopCh)
	g.wg.Wait()
	g.logger.Info("adapter gossip stopped")
}

// RegisterRoutes attaches gossip HTTP endpoints to the given mux.
func (g *GossipManager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /mesh/gossip/announce", g.handleAnnounce)
	mux.HandleFunc("GET /mesh/gossip/catalog", g.handleCatalog)
	mux.HandleFunc("GET /mesh/gossip/adapter/{id}", g.handleServeAdapter)
	mux.HandleFunc("POST /mesh/gossip/adapter/{id}/request", g.handleAdapterRequest)

	g.logger.Info("gossip API endpoints registered",
		"endpoints", []string{
			"POST /mesh/gossip/announce",
			"GET /mesh/gossip/catalog",
			"GET /mesh/gossip/adapter/{id}",
			"POST /mesh/gossip/adapter/{id}/request",
		},
	)
}

// ============================================================================
// LOCAL ADAPTER MANAGEMENT
// ============================================================================

// AnnounceLocal registers a locally-trained adapter and broadcasts its
// announcement to the mesh.
func (g *GossipManager) AnnounceLocal(announcement *AdapterAnnouncement, weightPath string) error {
	if announcement == nil {
		return fmt.Errorf("gossip: announcement is nil")
	}
	if weightPath == "" {
		return fmt.Errorf("gossip: weight path is empty")
	}

	// Verify the weight file exists and compute its hash.
	hash, size, err := g.hashFile(weightPath)
	if err != nil {
		return fmt.Errorf("gossip: hash weight file: %w", err)
	}

	announcement.OriginNodeID = g.nodeID
	announcement.WeightHash = hash
	announcement.WeightSizeBytes = size
	announcement.CreatedAt = time.Now()
	announcement.Hops = 0
	announcement.SeenBy = []string{g.nodeID}

	// Generate adapter ID from the weight hash if not set.
	if announcement.AdapterID == "" {
		announcement.AdapterID = hash[:16]
	}

	// Register locally.
	g.localAdaptersMu.Lock()
	g.localAdapters[announcement.AdapterID] = weightPath
	g.localAdaptersMu.Unlock()

	g.catalogMu.Lock()
	g.catalog[announcement.AdapterID] = announcement
	g.catalogMu.Unlock()

	g.logger.Info("local adapter announced",
		"adapter_id", announcement.AdapterID,
		"method", announcement.Method,
		"domain", announcement.Domain,
		"loss", announcement.Loss,
		"size_bytes", size,
	)

	// Immediately gossip to peers.
	g.gossipAnnouncement(announcement)

	return nil
}

// LocalAdapters returns a list of adapters trained on this node.
func (g *GossipManager) LocalAdapters() []string {
	g.localAdaptersMu.RLock()
	defer g.localAdaptersMu.RUnlock()

	ids := make([]string, 0, len(g.localAdapters))
	for id := range g.localAdapters {
		ids = append(ids, id)
	}
	return ids
}

// ============================================================================
// GOSSIP PROPAGATION
// ============================================================================

// gossipLoop periodically selects random peers and sends them adapter
// announcements they haven't seen yet.
func (g *GossipManager) gossipLoop() {
	defer g.wg.Done()

	ticker := time.NewTicker(agpGossipInterval)
	defer ticker.Stop()

	for {
		select {
		case <-g.ctx.Done():
			return
		case <-g.stopCh:
			return
		case <-ticker.C:
			g.gossipRound()
			g.gcStaleAnnouncements()
		}
	}
}

// gossipRound selects random peers and sends them announcements.
func (g *GossipManager) gossipRound() {
	peers := g.registry.List()
	if len(peers) == 0 {
		return
	}

	g.catalogMu.RLock()
	announcements := make([]*AdapterAnnouncement, 0, len(g.catalog))
	for _, a := range g.catalog {
		announcements = append(announcements, a)
	}
	g.catalogMu.RUnlock()

	if len(announcements) == 0 {
		return
	}

	// Select up to agpFanout random peers.
	targets := g.selectRandomPeers(peers, agpFanout)

	for _, peer := range targets {
		for _, ann := range announcements {
			// Skip if this peer has already seen this announcement.
			if g.hasSeen(ann, peer.NodeID) {
				continue
			}
			g.sendAnnouncement(peer, ann)
		}
	}
}

// gossipAnnouncement immediately sends an announcement to random peers.
func (g *GossipManager) gossipAnnouncement(ann *AdapterAnnouncement) {
	peers := g.registry.List()
	if len(peers) == 0 {
		return
	}

	targets := g.selectRandomPeers(peers, agpFanout)
	for _, peer := range targets {
		if !g.hasSeen(ann, peer.NodeID) {
			go g.sendAnnouncement(peer, ann)
		}
	}
}

// sendAnnouncement sends an adapter announcement to a specific peer.
func (g *GossipManager) sendAnnouncement(peer *Peer, ann *AdapterAnnouncement) {
	// Increment hop count for the outgoing copy.
	outgoing := *ann
	outgoing.Hops++

	// Add our ID to the seen list.
	outgoing.SeenBy = appendUnique(outgoing.SeenBy, g.nodeID)

	body, err := json.Marshal(&outgoing)
	if err != nil {
		g.logger.Error("gossip: marshal announcement", "error", err)
		return
	}

	url := fmt.Sprintf("http://%s/mesh/gossip/announce", peer.Address)

	ctx, cancel := context.WithTimeout(g.ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, readerFromBytes(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mycelium-Gossip-From", g.nodeID)

	resp, err := g.client.Do(req)
	if err != nil {
		g.logger.Debug("gossip: send announcement failed",
			"peer", peer.NodeID,
			"adapter_id", ann.AdapterID,
			"error", err,
		)
		return
	}
	resp.Body.Close()
}

// selectRandomPeers returns up to n random peers from the given list.
// Uses a Fisher-Yates partial shuffle for uniform distribution.
func (g *GossipManager) selectRandomPeers(peers []*Peer, n int) []*Peer {
	if len(peers) <= n {
		return peers
	}

	// Copy to avoid mutating the original slice.
	shuffled := make([]*Peer, len(peers))
	copy(shuffled, peers)

	// Fisher-Yates partial shuffle: we only need the first n elements.
	for i := 0; i < n; i++ {
		randBytes := make([]byte, 1)
		rand.Read(randBytes)
		j := i + int(randBytes[0])%(len(shuffled)-i)
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	}

	return shuffled[:n]
}

// hasSeen checks if a node has already seen an announcement.
func (g *GossipManager) hasSeen(ann *AdapterAnnouncement, nodeID string) bool {
	for _, seen := range ann.SeenBy {
		if seen == nodeID {
			return true
		}
	}
	return false
}

// gcStaleAnnouncements removes expired announcements from the catalog.
func (g *GossipManager) gcStaleAnnouncements() {
	g.catalogMu.Lock()
	defer g.catalogMu.Unlock()

	now := time.Now()
	for id, ann := range g.catalog {
		if now.Sub(ann.CreatedAt) > agpAnnounceTTL {
			delete(g.catalog, id)
		}
	}

	// If over capacity, remove oldest.
	if len(g.catalog) > agpMaxAdapters {
		type entry struct {
			id        string
			createdAt time.Time
		}
		entries := make([]entry, 0, len(g.catalog))
		for id, ann := range g.catalog {
			entries = append(entries, entry{id, ann.CreatedAt})
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].createdAt.Before(entries[j].createdAt)
		})
		excess := len(entries) - agpMaxAdapters
		for i := 0; i < excess; i++ {
			delete(g.catalog, entries[i].id)
		}
	}
}

// ============================================================================
// ADAPTER TRANSFER
// ============================================================================

// RequestAdapter downloads an adapter's weights from a peer, verifies the
// hash, and optionally evaluates it on the local test set.
func (g *GossipManager) RequestAdapter(ctx context.Context, adapterID string) (*AdapterEvalResult, error) {
	g.catalogMu.RLock()
	ann, ok := g.catalog[adapterID]
	g.catalogMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("gossip: adapter %s not found in catalog", adapterID)
	}

	// Find a peer that might have this adapter (preferably the origin node).
	peer := g.findAdapterSource(ann)
	if peer == nil {
		return nil, fmt.Errorf("gossip: no source peer found for adapter %s", adapterID)
	}

	// Download the weight file.
	localPath, err := g.downloadWeights(ctx, peer, adapterID, ann.WeightHash, ann.WeightSizeBytes)
	if err != nil {
		return nil, fmt.Errorf("gossip: download weights: %w", err)
	}

	g.logger.Info("adapter weights downloaded",
		"adapter_id", adapterID,
		"source", peer.NodeID,
		"path", localPath,
	)

	// Evaluate the adapter if an evaluator is available.
	var result *AdapterEvalResult
	if g.evaluator != nil {
		result, err = g.evaluator.Evaluate(ctx, localPath, ann)
		if err != nil {
			g.logger.Warn("adapter evaluation failed",
				"adapter_id", adapterID,
				"error", err,
			)
			result = &AdapterEvalResult{
				AdapterID:   adapterID,
				Accepted:    false,
				Reason:      fmt.Sprintf("evaluation error: %v", err),
				EvaluatedAt: time.Now(),
			}
		}
	} else {
		// No evaluator — accept based on metadata heuristics.
		result = g.heuristicEval(ann)
	}

	// Store the evaluation result.
	g.evaluationsMu.Lock()
	g.evaluations[adapterID] = result
	g.evaluationsMu.Unlock()

	if result.Accepted {
		// Register as a local adapter so we can serve it to others.
		g.localAdaptersMu.Lock()
		g.localAdapters[adapterID] = localPath
		g.localAdaptersMu.Unlock()

		g.logger.Info("adapter accepted",
			"adapter_id", adapterID,
			"improvement", fmt.Sprintf("%.4f", result.Improvement),
			"reason", result.Reason,
		)
	} else {
		g.logger.Info("adapter rejected",
			"adapter_id", adapterID,
			"reason", result.Reason,
		)
		// Clean up the downloaded file.
		os.Remove(localPath)
	}

	return result, nil
}

// findAdapterSource finds a peer that can serve the adapter weights.
// Prefers the origin node, then falls back to any peer in the seen list.
func (g *GossipManager) findAdapterSource(ann *AdapterAnnouncement) *Peer {
	// Try the origin node first.
	origin := g.registry.Get(ann.OriginNodeID)
	if origin != nil && origin.IsOnline(90*time.Second) {
		return origin
	}

	// Try nodes in the seen list.
	for _, nodeID := range ann.SeenBy {
		peer := g.registry.Get(nodeID)
		if peer != nil && peer.IsOnline(90*time.Second) {
			return peer
		}
	}

	return nil
}

// downloadWeights downloads adapter weight file from a peer, verifying
// the hash on completion.
func (g *GossipManager) downloadWeights(ctx context.Context, peer *Peer, adapterID, expectedHash string, expectedSize int64) (string, error) {
	if expectedSize > agpMaxWeightSizeBytes {
		return "", fmt.Errorf("adapter %s too large (%d bytes, max %d)", adapterID, expectedSize, agpMaxWeightSizeBytes)
	}

	url := fmt.Sprintf("http://%s/mesh/gossip/adapter/%s", peer.Address, adapterID)

	ctx, cancel := context.WithTimeout(ctx, agpWeightTransferTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("X-Mycelium-Gossip-From", g.nodeID)

	resp, err := g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download from %s: %w", peer.Address, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("peer %s returned %d: %s", peer.NodeID, resp.StatusCode, string(body))
	}

	// Write to a temporary file.
	dir := g.adapterDir
	if dir == "" {
		dir = os.TempDir()
	}
	localPath := filepath.Join(dir, fmt.Sprintf("adapter-%s.safetensors", adapterID))

	f, err := os.Create(localPath)
	if err != nil {
		return "", fmt.Errorf("create file: %w", err)
	}

	// Hash while writing.
	hasher := sha256.New()
	writer := io.MultiWriter(f, hasher)

	written, err := io.Copy(writer, io.LimitReader(resp.Body, agpMaxWeightSizeBytes+1))
	f.Close()

	if err != nil {
		os.Remove(localPath)
		return "", fmt.Errorf("write weights: %w", err)
	}

	if written > agpMaxWeightSizeBytes {
		os.Remove(localPath)
		return "", fmt.Errorf("adapter exceeds max size (%d bytes)", written)
	}

	// Verify hash.
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if expectedHash != "" && actualHash != expectedHash {
		os.Remove(localPath)
		return "", fmt.Errorf("hash mismatch: expected %s, got %s", expectedHash, actualHash)
	}

	return localPath, nil
}

// heuristicEval evaluates an adapter based on metadata when no evaluator
// is available. Accepts adapters with reasonable loss values and dataset sizes.
func (g *GossipManager) heuristicEval(ann *AdapterAnnouncement) *AdapterEvalResult {
	result := &AdapterEvalResult{
		AdapterID:   ann.AdapterID,
		EvaluatedAt: time.Now(),
	}

	// Reject adapters with very high loss (likely undertrained).
	if ann.Loss > 2.0 {
		result.Accepted = false
		result.Reason = fmt.Sprintf("loss too high (%.4f > 2.0)", ann.Loss)
		return result
	}

	// Reject adapters with very small datasets (likely overfit).
	if ann.DatasetSize < 50 {
		result.Accepted = false
		result.Reason = fmt.Sprintf("dataset too small (%d < 50 examples)", ann.DatasetSize)
		return result
	}

	// Accept with estimated improvement based on loss.
	// Lower loss relative to a baseline of 1.0 is treated as improvement.
	baseline := 1.0
	improvement := (baseline - math.Min(ann.Loss, baseline)) / baseline
	result.Improvement = improvement
	result.Accepted = improvement >= agpMinImprovementThreshold
	result.BaselineLoss = baseline
	result.AdapterLoss = ann.Loss

	if result.Accepted {
		result.Reason = fmt.Sprintf("heuristic accept: loss=%.4f, dataset=%d, improvement=%.4f",
			ann.Loss, ann.DatasetSize, improvement)
	} else {
		result.Reason = fmt.Sprintf("heuristic reject: improvement %.4f < threshold %.4f",
			improvement, agpMinImprovementThreshold)
	}

	return result
}

// hashFile computes the SHA-256 hash of a file and returns the hex string
// and file size.
func (g *GossipManager) hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	hasher := sha256.New()
	size, err := io.Copy(hasher, f)
	if err != nil {
		return "", 0, err
	}

	return hex.EncodeToString(hasher.Sum(nil)), size, nil
}

// ============================================================================
// HTTP HANDLERS
// ============================================================================

// handleAnnounce processes an incoming adapter announcement from a peer.
func (g *GossipManager) handleAnnounce(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
		return
	}
	defer r.Body.Close()

	var ann AdapterAnnouncement
	if err := json.Unmarshal(body, &ann); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid JSON: %v", err)})
		return
	}

	// Rate limit per source peer.
	fromNodeID := r.Header.Get("X-Mycelium-Gossip-From")
	if fromNodeID != "" {
		if !g.allowAnnouncement(fromNodeID) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{
				"error": "rate limit exceeded",
			})
			return
		}
	}

	// Skip if we've already seen this announcement.
	if g.hasSeen(&ann, g.nodeID) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "already_seen"})
		return
	}

	// Mark as seen by us.
	ann.SeenBy = appendUnique(ann.SeenBy, g.nodeID)

	// Store in catalog.
	g.catalogMu.Lock()
	existing, exists := g.catalog[ann.AdapterID]
	if !exists || ann.Hops < existing.Hops {
		g.catalog[ann.AdapterID] = &ann
	}
	g.catalogMu.Unlock()

	g.logger.Info("adapter announcement received",
		"adapter_id", ann.AdapterID,
		"origin", ann.OriginNodeID,
		"method", ann.Method,
		"domain", ann.Domain,
		"hops", ann.Hops,
		"from", fromNodeID,
	)

	// Continue gossip propagation.
	go g.gossipAnnouncement(&ann)

	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

// handleCatalog returns the full adapter catalog as JSON.
func (g *GossipManager) handleCatalog(w http.ResponseWriter, r *http.Request) {
	g.catalogMu.RLock()
	catalog := make([]*AdapterAnnouncement, 0, len(g.catalog))
	for _, ann := range g.catalog {
		catalog = append(catalog, ann)
	}
	g.catalogMu.RUnlock()

	// Sort by creation time descending (newest first).
	sort.Slice(catalog, func(i, j int) bool {
		return catalog[i].CreatedAt.After(catalog[j].CreatedAt)
	})

	writeJSON(w, http.StatusOK, catalog)
}

// handleServeAdapter serves the adapter weight file for download.
func (g *GossipManager) handleServeAdapter(w http.ResponseWriter, r *http.Request) {
	adapterID := r.PathValue("id")
	if adapterID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "adapter ID required"})
		return
	}

	g.localAdaptersMu.RLock()
	path, ok := g.localAdapters[adapterID]
	g.localAdaptersMu.RUnlock()

	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "adapter not found locally"})
		return
	}

	// Verify the file still exists.
	info, err := os.Stat(path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "adapter file missing"})
		return
	}

	g.logger.Info("serving adapter weights",
		"adapter_id", adapterID,
		"size_bytes", info.Size(),
		"requester", r.Header.Get("X-Mycelium-Gossip-From"),
	)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Mycelium-Adapter-ID", adapterID)
	http.ServeFile(w, r, path)
}

// handleAdapterRequest handles an explicit request for an adapter's weights.
// This is used when a node wants to download and evaluate a specific adapter.
func (g *GossipManager) handleAdapterRequest(w http.ResponseWriter, r *http.Request) {
	adapterID := r.PathValue("id")
	if adapterID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "adapter ID required"})
		return
	}

	g.catalogMu.RLock()
	ann, ok := g.catalog[adapterID]
	g.catalogMu.RUnlock()

	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "adapter not in catalog"})
		return
	}

	writeJSON(w, http.StatusOK, ann)
}

// ============================================================================
// RATE LIMITING
// ============================================================================

// allowAnnouncement checks if an announcement from the given peer is within
// rate limits.
func (g *GossipManager) allowAnnouncement(nodeID string) bool {
	g.rateLimitersMu.RLock()
	rt, ok := g.rateLimiters[nodeID]
	g.rateLimitersMu.RUnlock()

	if !ok {
		g.rateLimitersMu.Lock()
		if rt, ok = g.rateLimiters[nodeID]; !ok {
			rt = &peerRateTracker{}
			g.rateLimiters[nodeID] = rt
		}
		g.rateLimitersMu.Unlock()
	}

	return rt.allow()
}

// ============================================================================
// CATALOG QUERIES
// ============================================================================

// CatalogSize returns the number of adapters in the catalog.
func (g *GossipManager) CatalogSize() int {
	g.catalogMu.RLock()
	defer g.catalogMu.RUnlock()
	return len(g.catalog)
}

// GetAdapter returns an adapter announcement by ID, or nil if not found.
func (g *GossipManager) GetAdapter(adapterID string) *AdapterAnnouncement {
	g.catalogMu.RLock()
	defer g.catalogMu.RUnlock()
	ann, ok := g.catalog[adapterID]
	if !ok {
		return nil
	}
	// Return a copy.
	copy := *ann
	return &copy
}

// GetEvaluation returns the evaluation result for an adapter, or nil if
// not yet evaluated.
func (g *GossipManager) GetEvaluation(adapterID string) *AdapterEvalResult {
	g.evaluationsMu.RLock()
	defer g.evaluationsMu.RUnlock()
	return g.evaluations[adapterID]
}

// FindAdaptersByDomain returns adapter announcements matching the given domain.
func (g *GossipManager) FindAdaptersByDomain(domain string) []*AdapterAnnouncement {
	g.catalogMu.RLock()
	defer g.catalogMu.RUnlock()

	var matches []*AdapterAnnouncement
	for _, ann := range g.catalog {
		if ann.Domain == domain {
			copy := *ann
			matches = append(matches, &copy)
		}
	}

	// Sort by loss ascending (best first).
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].Loss < matches[j].Loss
	})

	return matches
}

// ============================================================================
// HELPERS
// ============================================================================

// appendUnique appends a string to a slice if it is not already present.
// Limits the slice to 100 entries to bound memory.
func appendUnique(slice []string, s string) []string {
	for _, existing := range slice {
		if existing == s {
			return slice
		}
	}
	if len(slice) >= 100 {
		// Drop the oldest entries to keep the list bounded.
		slice = slice[len(slice)-99:]
	}
	return append(slice, s)
}

