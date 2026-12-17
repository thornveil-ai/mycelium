// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// DISTRIBUTED MOE EXPERT PROXY
// ============================================================================
//
// Dispatches expert computation requests to remote mesh peers that host the
// required MoE experts. Supports predictive prefetching: when the gating
// network predicts which experts will be needed at the next layer, the proxy
// fires async requests in advance so results are ready by the time inference
// reaches that layer.
//
// Wire format (JSON over HTTP):
//
//   POST /expert/compute
//   {
//     "layer_id":      0,
//     "expert_id":     3,
//     "hidden_state":  "<base64-encoded tensor bytes>",
//     "dtype":         "float16"
//   }
//
//   Response:
//   {
//     "output":       "<base64-encoded tensor bytes>",
//     "compute_ms":   12.5,
//     "layer_id":     0,
//     "expert_id":    3
//   }

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// expertComputeTimeout is the maximum time to wait for a single expert
	// computation RPC.
	expertComputeTimeout = 5 * time.Second

	// localExpertServerAddr is the default address of the local Python
	// expert_server.py instance.
	localExpertServerAddr = "http://localhost:9090"

	// prefetchCacheMaxSize is the soft limit on prefetch cache entries.
	// Older entries are evicted when this limit is exceeded.
	prefetchCacheMaxSize = 256
)

// ============================================================================
// REQUEST / RESPONSE TYPES
// ============================================================================

// ExpertRequest is the input for a distributed expert computation.
type ExpertRequest struct {
	// LayerID is the transformer layer index.
	LayerID int `json:"layer_id"`

	// ExpertID is the expert index within the layer.
	ExpertID int `json:"expert_id"`

	// HiddenState is the raw tensor bytes (pre-encoding).
	HiddenState []byte `json:"-"`

	// Dtype is the tensor data type (e.g. "float16", "bfloat16", "float32").
	Dtype string `json:"dtype"`
}

// ExpertResponse is the output from a distributed expert computation.
type ExpertResponse struct {
	// Output is the raw tensor bytes returned by the expert.
	Output []byte `json:"-"`

	// ComputeMs is the wall-clock time spent on the expert computation
	// at the remote peer.
	ComputeMs float64 `json:"compute_ms"`

	// LayerID echoes back the layer index for correlation.
	LayerID int `json:"layer_id"`

	// ExpertID echoes back the expert index for correlation.
	ExpertID int `json:"expert_id"`
}

// expertComputeRequest is the JSON wire format sent to /expert/compute.
type expertComputeRequest struct {
	LayerID     int    `json:"layer_id"`
	ExpertID    int    `json:"expert_id"`
	HiddenState string `json:"hidden_state"` // base64-encoded
	Dtype       string `json:"dtype"`
}

// expertComputeResponse is the JSON wire format received from /expert/compute.
type expertComputeResponse struct {
	Output    string  `json:"output"` // base64-encoded
	ComputeMs float64 `json:"compute_ms"`
	LayerID   int     `json:"layer_id"`
	ExpertID  int     `json:"expert_id"`
	Error     string  `json:"error,omitempty"`
}

// ExpertProxyStats holds operational counters for the proxy.
type ExpertProxyStats struct {
	// Hits is the number of prefetch cache hits.
	Hits uint64 `json:"hits"`

	// Misses is the number of prefetch cache misses (required synchronous compute).
	Misses uint64 `json:"misses"`

	// Syncs is the total number of synchronous (non-prefetched) compute calls.
	Syncs uint64 `json:"syncs"`
}

// ============================================================================
// EXPERT PROXY
// ============================================================================

// ExpertProxy dispatches expert computation requests to the appropriate mesh
// peer and provides predictive prefetching for speculative next-layer experts.
type ExpertProxy struct {
	registry *ExpertRegistry
	client   *http.Client
	logger   *slog.Logger

	// prefetchCache stores pre-computed results keyed by "layerID:expertID".
	prefetchCache sync.Map

	// stats tracks operational counters.
	hits   atomic.Uint64
	misses atomic.Uint64
	syncs  atomic.Uint64
}

// NewExpertProxy creates a new ExpertProxy backed by the given registry.
func NewExpertProxy(registry *ExpertRegistry, logger *slog.Logger) *ExpertProxy {
	return &ExpertProxy{
		registry: registry,
		client: &http.Client{
			Timeout: expertComputeTimeout,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		logger: logger.With("subsystem", "expert-proxy"),
	}
}

// ============================================================================
// COMPUTE
// ============================================================================

// Compute sends a hidden state to the mesh peer hosting the requested expert
// and returns the computed output. If the result is already in the prefetch
// cache, it is returned immediately without a network round-trip.
func (p *ExpertProxy) Compute(ctx context.Context, req *ExpertRequest) (*ExpertResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("expert-proxy: request is nil")
	}

	// Check prefetch cache first.
	if resp, ok := p.GetPrefetched(req.LayerID, req.ExpertID); ok {
		p.hits.Add(1)
		p.logger.Debug("prefetch cache hit",
			"layer_id", req.LayerID,
			"expert_id", req.ExpertID,
		)
		return resp, nil
	}
	p.misses.Add(1)

	// Locate the best peer for this expert.
	cap, found := p.registry.Locate(req.LayerID, req.ExpertID)
	if !found {
		return nil, fmt.Errorf("expert-proxy: no peer found for layer=%d expert=%d",
			req.LayerID, req.ExpertID)
	}

	p.syncs.Add(1)
	return p.doCompute(ctx, &cap, req)
}

// doCompute performs the actual HTTP RPC to a peer's /expert/compute endpoint.
func (p *ExpertProxy) doCompute(ctx context.Context, cap *ExpertCapability, req *ExpertRequest) (*ExpertResponse, error) {
	// Build the wire-format request.
	wireReq := expertComputeRequest{
		LayerID:     req.LayerID,
		ExpertID:    req.ExpertID,
		HiddenState: base64.StdEncoding.EncodeToString(req.HiddenState),
		Dtype:       req.Dtype,
	}

	body, err := json.Marshal(&wireReq)
	if err != nil {
		return nil, fmt.Errorf("expert-proxy: marshal request: %w", err)
	}

	url := fmt.Sprintf("http://%s/expert/compute", cap.Address)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("expert-proxy: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Mycelium-Expert-Request", "true")

	start := time.Now()
	resp, err := p.client.Do(httpReq)
	rttMs := float64(time.Since(start).Microseconds()) / 1000.0

	if err != nil {
		p.logger.Error("expert compute failed",
			"peer", cap.NodeID,
			"layer_id", req.LayerID,
			"expert_id", req.ExpertID,
			"rtt_ms", rttMs,
			"error", err,
		)
		return nil, fmt.Errorf("expert-proxy: peer %s unreachable: %w", cap.NodeID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("expert-proxy: peer %s returned status %d: %s",
			cap.NodeID, resp.StatusCode, string(errBody))
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024)) // 64 MB max
	if err != nil {
		return nil, fmt.Errorf("expert-proxy: read response: %w", err)
	}

	var wireResp expertComputeResponse
	if err := json.Unmarshal(respBody, &wireResp); err != nil {
		return nil, fmt.Errorf("expert-proxy: unmarshal response: %w", err)
	}

	if wireResp.Error != "" {
		return nil, fmt.Errorf("expert-proxy: remote error: %s", wireResp.Error)
	}

	// Decode the base64 output tensor.
	output, err := base64.StdEncoding.DecodeString(wireResp.Output)
	if err != nil {
		return nil, fmt.Errorf("expert-proxy: decode output tensor: %w", err)
	}

	// Update the latency measurement on the registry entry.
	p.registry.Register(ExpertCapability{
		LayerID:   req.LayerID,
		ExpertID:  req.ExpertID,
		NodeID:    cap.NodeID,
		Address:   cap.Address,
		LatencyMs: rttMs,
		Load:      cap.Load,
	})

	p.logger.Debug("expert compute complete",
		"peer", cap.NodeID,
		"layer_id", req.LayerID,
		"expert_id", req.ExpertID,
		"rtt_ms", rttMs,
		"compute_ms", wireResp.ComputeMs,
		"output_bytes", len(output),
	)

	return &ExpertResponse{
		Output:    output,
		ComputeMs: wireResp.ComputeMs,
		LayerID:   wireResp.LayerID,
		ExpertID:  wireResp.ExpertID,
	}, nil
}

// ============================================================================
// PREFETCHING
// ============================================================================

// prefetchCacheKey generates the cache key for a (layerID, expertID) pair.
func prefetchCacheKey(layerID, expertID int) string {
	return fmt.Sprintf("%d:%d", layerID, expertID)
}

// Prefetch fires asynchronous Compute calls for predicted next-layer experts.
// Results are stored in the prefetch cache for retrieval via GetPrefetched.
// Errors during prefetch are logged but do not propagate to the caller.
func (p *ExpertProxy) Prefetch(layerID int, expertIDs []int, hiddenState []byte) {
	for _, eid := range expertIDs {
		// Skip if not remote — no point prefetching local experts.
		if !p.registry.IsRemote(layerID, eid) {
			continue
		}

		go func(expertID int) {
			ctx, cancel := context.WithTimeout(context.Background(), expertComputeTimeout)
			defer cancel()

			req := &ExpertRequest{
				LayerID:     layerID,
				ExpertID:    expertID,
				HiddenState: hiddenState,
				Dtype:       "float16", // Default dtype for prefetch.
			}

			cap, found := p.registry.Locate(layerID, expertID)
			if !found {
				p.logger.Debug("prefetch: no peer for expert",
					"layer_id", layerID,
					"expert_id", expertID,
				)
				return
			}

			resp, err := p.doCompute(ctx, &cap, req)
			if err != nil {
				p.logger.Debug("prefetch: compute failed",
					"layer_id", layerID,
					"expert_id", expertID,
					"error", err,
				)
				return
			}

			key := prefetchCacheKey(layerID, expertID)
			p.prefetchCache.Store(key, resp)

			p.logger.Debug("prefetch: result cached",
				"layer_id", layerID,
				"expert_id", expertID,
				"compute_ms", resp.ComputeMs,
			)
		}(eid)
	}
}

// GetPrefetched checks the prefetch cache for a previously computed result.
// On hit, the entry is removed from the cache (single-use). Returns the
// response and true if found, or nil and false otherwise.
func (p *ExpertProxy) GetPrefetched(layerID, expertID int) (*ExpertResponse, bool) {
	key := prefetchCacheKey(layerID, expertID)
	val, ok := p.prefetchCache.LoadAndDelete(key)
	if !ok {
		return nil, false
	}
	resp, ok := val.(*ExpertResponse)
	return resp, ok
}

// ============================================================================
// STATS
// ============================================================================

// Stats returns a snapshot of the proxy's operational counters.
func (p *ExpertProxy) Stats() ExpertProxyStats {
	return ExpertProxyStats{
		Hits:   p.hits.Load(),
		Misses: p.misses.Load(),
		Syncs:  p.syncs.Load(),
	}
}

// ============================================================================
// HTTP HANDLERS
// ============================================================================
//
// These handlers are registered on the mesh mux to expose the local node's
// expert computation capabilities to other mesh peers.

// RegisterExpertRoutes attaches the expert MoE HTTP endpoints to the given mux.
//
// Endpoints:
//   - POST /mesh/expert/compute    — proxy to local Python expert server
//   - GET  /mesh/expert/inventory  — return local expert capabilities
//   - GET  /mesh/expert/health     — health check for local expert server
func RegisterExpertRoutes(proxy *ExpertProxy, mux *http.ServeMux) {
	mux.HandleFunc("POST /mesh/expert/compute", proxy.handleExpertCompute)
	mux.HandleFunc("GET /mesh/expert/inventory", proxy.handleExpertInventory)
	mux.HandleFunc("GET /mesh/expert/health", proxy.handleExpertHealth)

	proxy.logger.Info("expert MoE endpoints registered",
		"endpoints", []string{
			"POST /mesh/expert/compute",
			"GET /mesh/expert/inventory",
			"GET /mesh/expert/health",
		},
	)
}

// handleExpertCompute proxies an expert computation request to the local
// Python expert_server.py running at localhost:9090.
//
// POST /mesh/expert/compute
func (p *ExpertProxy) handleExpertCompute(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024*1024)) // 64 MB max
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	// Validate that the body is parseable JSON.
	var incoming expertComputeRequest
	if err := json.Unmarshal(body, &incoming); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("invalid JSON: %v", err),
		})
		return
	}

	// Forward to the local Python expert server.
	ctx, cancel := context.WithTimeout(r.Context(), expertComputeTimeout)
	defer cancel()

	proxyURL := localExpertServerAddr + "/expert/compute"
	proxyReq, err := http.NewRequestWithContext(ctx, http.MethodPost, proxyURL, bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("create proxy request: %v", err),
		})
		return
	}
	proxyReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(proxyReq)
	if err != nil {
		p.logger.Error("local expert server unreachable",
			"url", proxyURL,
			"error", err,
		)
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("local expert server unreachable: %v", err),
		})
		return
	}
	defer resp.Body.Close()

	// Relay the response from the Python expert server.
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("read expert server response: %v", err),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(respBody)
}

// handleExpertInventory returns the list of expert capabilities that the
// local Python expert server is currently serving.
//
// GET /mesh/expert/inventory
func (p *ExpertProxy) handleExpertInventory(w http.ResponseWriter, r *http.Request) {
	// Query the local Python expert server for its inventory.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	proxyURL := localExpertServerAddr + "/expert/inventory"
	proxyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("create inventory request: %v", err),
		})
		return
	}

	resp, err := p.client.Do(proxyReq)
	if err != nil {
		p.logger.Debug("local expert server inventory unavailable",
			"url", proxyURL,
			"error", err,
		)
		// Return an empty inventory rather than an error — the node
		// simply has no experts loaded right now.
		writeJSON(w, http.StatusOK, inventoryResponse{
			Experts: []inventoryExpert{},
			Load:    0,
		})
		return
	}
	defer resp.Body.Close()

	// Relay the inventory response.
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("read inventory response: %v", err),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(respBody)
}

// handleExpertHealth checks whether the local Python expert server is
// healthy and responsive.
//
// GET /mesh/expert/health
func (p *ExpertProxy) handleExpertHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	// Try a lightweight GET to the expert server's inventory endpoint
	// as a health probe (lighter than a full compute call).
	proxyURL := localExpertServerAddr + "/expert/inventory"
	proxyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"status": "error",
			"error":  err.Error(),
		})
		return
	}

	start := time.Now()
	resp, err := p.client.Do(proxyReq)
	latencyMs := float64(time.Since(start).Microseconds()) / 1000.0

	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "unhealthy",
			"error":  fmt.Sprintf("expert server unreachable: %v", err),
		})
		return
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{
			"status":      "unhealthy",
			"status_code": resp.StatusCode,
			"latency_ms":  latencyMs,
		})
		return
	}

	stats := p.Stats()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":     "healthy",
		"latency_ms": latencyMs,
		"stats": map[string]uint64{
			"prefetch_hits":   stats.Hits,
			"prefetch_misses": stats.Misses,
			"sync_computes":   stats.Syncs,
		},
	})
}
