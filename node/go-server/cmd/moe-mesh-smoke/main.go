// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Command moe-mesh-smoke drives the distributed-MoE coordinator against
// a live mesh of Python expert workers (typically the six processes
// spawned by scripts/launch-moe-demo.sh on the RTX 6000) and reports
// per-worker dispatch counts, token rate, and any degradation events.
//
// This is the Day 25 deliverable that proves end-to-end orchestration
// of the core mechanism against REAL workers serving REAL Gemma-4 expert
// weights. It complements scripts/smoke-moe-mesh.py: the Python smoke
// test verifies inventory + per-worker compute round-trip; this Go
// validator drives the full coordinator pipeline (per-token top-K
// dispatch across all layers).
//
// Usage:
//
//	moe-mesh-smoke \
//	    --worker http://127.0.0.1:7001 \
//	    --worker http://127.0.0.1:7002 \
//	    ...
//	    --num-layers 28 --experts-per-layer 128 --top-k 8 --hidden-dim 3072 \
//	    --max-tokens 16
//
// Per-worker dispatch coverage is computed by polling each worker's
// /expert/stats endpoint before and after Generate and taking the
// delta in total_requests. This is non-invasive (no hooks into the
// internal ExpertProxy http.Client) and accurate to the dispatch.
//
// Exit codes:
//
//	0  generation completed; every worker received at least one dispatch
//	2  coordinator construction or quorum failed
//	3  generation failed (network, timeout, or all-experts-down)
//	4  quorum reached but at least one worker received zero dispatches
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
)

type workerURLs []string

func (w *workerURLs) String() string     { return strings.Join(*w, ",") }
func (w *workerURLs) Set(v string) error { *w = append(*w, v); return nil }

func main() {
	var (
		workers      workerURLs
		numLayers    int
		expertsPerL  int
		topK         int
		hiddenDim    int
		maxTokens    int
		prompt       string
		layerTimeout time.Duration
		quorumMin    int
	)

	flag.Var(&workers, "worker", "Worker URL (repeatable), e.g. http://127.0.0.1:7001")
	flag.IntVar(&numLayers, "num-layers", 28, "Total transformer layers in the model")
	flag.IntVar(&expertsPerL, "experts-per-layer", 128, "Experts per MoE layer")
	flag.IntVar(&topK, "top-k", 8, "Experts dispatched per token per layer")
	flag.IntVar(&hiddenDim, "hidden-dim", 3072, "Model embedding dimension")
	flag.IntVar(&maxTokens, "max-tokens", 16, "Tokens to generate")
	flag.StringVar(&prompt, "prompt", "ping",
		"Prompt for the stub embedder (any string; embed is hash-based stub)")
	flag.DurationVar(&layerTimeout, "layer-timeout", 10*time.Second,
		"Per-layer dispatch timeout")
	flag.IntVar(&quorumMin, "quorum-min-experts", 1,
		"Minimum experts per layer required to start (substitute fills the rest)")
	flag.Parse()

	if len(workers) == 0 {
		fatalf(2, "at least one --worker URL required")
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// 1. Build the registry by polling every worker's inventory.
	registry := mesh.NewExpertRegistry(logger)
	hosted, err := buildRegistry(workers, registry)
	if err != nil {
		fatalf(2, "registry build: %v", err)
	}
	totalHosted := 0
	for _, n := range hosted {
		totalHosted += n
	}
	fmt.Printf("[smoke] registry: %d (layer,expert) slots from %d workers\n",
		totalHosted, len(workers))
	expectedSlots := numLayers * expertsPerL
	if totalHosted < expectedSlots {
		fmt.Printf("[smoke] WARN: hosted slots (%d) < expected (%d * %d = %d) -- "+
			"substitute will fire for missing experts\n",
			totalHosted, numLayers, expertsPerL, expectedSlots)
	}

	// 2. Snapshot per-worker total_requests BEFORE Generate.
	preStats, err := pollAllStats(workers)
	if err != nil {
		fatalf(2, "pre-Generate stats poll: %v", err)
	}

	// 3. Construct the coordinator and run Generate.
	proxy := mesh.NewExpertProxy(registry, logger)
	cfg := mesh.CoordinatorConfig{
		NumLayers:        numLayers,
		ExpertsPerLayer:  expertsPerL,
		TopK:             topK,
		HiddenDim:        hiddenDim,
		MaxTokens:        maxTokens,
		LayerTimeout:     layerTimeout,
		MinQuorumExperts: quorumMin,
	}
	coord, err := mesh.NewCoordinator(cfg, proxy, registry, logger)
	if err != nil {
		fatalf(2, "coordinator construction: %v", err)
	}

	fmt.Printf("[smoke] generate: max_tokens=%d  topK=%d  layers=%d  hidden=%d\n",
		maxTokens, topK, numLayers, hiddenDim)
	tokens := 0
	startGen := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := coord.Generate(ctx, mesh.GenerateOptions{
		Prompt:    prompt,
		MaxTokens: maxTokens,
		OnToken: func(tok string) error {
			tokens++
			fmt.Printf("[smoke]   tok %3d: %q\n", tokens, tok)
			return nil
		},
	})
	if err != nil {
		fatalf(3, "Generate failed after %d tokens: %v", tokens, err)
	}
	elapsed := time.Since(startGen)

	fmt.Printf("[smoke] generate complete: tokens=%d degraded=%v elapsed=%s rate=%.2f tok/s\n",
		res.TokensGenerated, res.Degraded, elapsed.Round(time.Millisecond),
		float64(res.TokensGenerated)/elapsed.Seconds())
	fmt.Printf("[smoke] coordinator stats: layer_calls=%d substitutions=%d per_token=%s\n",
		res.TotalLayerCalls, res.Substitutions, res.PerTokenLatency.Round(time.Millisecond))

	// 4. Snapshot per-worker total_requests AFTER and compute delta.
	postStats, err := pollAllStats(workers)
	if err != nil {
		fatalf(3, "post-Generate stats poll: %v", err)
	}

	fmt.Printf("[smoke] === per-worker dispatch counts (delta from /expert/stats) ===\n")
	zeros := 0
	type row struct {
		url   string
		delta uint64
		host  string
	}
	rows := make([]row, 0, len(workers))
	for _, w := range workers {
		pre := preStats[w].TotalRequests
		post := postStats[w].TotalRequests
		var delta uint64
		if post >= pre {
			delta = post - pre
		}
		rows = append(rows, row{url: w, delta: delta, host: postStats[w].NodeID})
		if delta == 0 {
			zeros++
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].url < rows[j].url })
	for _, r := range rows {
		marker := " "
		if r.delta == 0 {
			marker = "!"
		}
		fmt.Printf("[smoke] %s %-35s  node=%-25s  %d dispatches\n",
			marker, r.url, r.host, r.delta)
	}

	// Sanity check: total dispatches across workers should ≈ TotalLayerCalls * TopK.
	var totalDelta uint64
	for _, r := range rows {
		totalDelta += r.delta
	}
	expectedDispatches := uint64(res.TotalLayerCalls * topK)
	fmt.Printf("[smoke] total dispatches across workers: %d  expected ≈ layer_calls(%d) * top_k(%d) = %d\n",
		totalDelta, res.TotalLayerCalls, topK, expectedDispatches)

	if zeros > 0 {
		fmt.Printf("[smoke] FAIL: %d worker(s) received zero dispatches; "+
			"check shard layout vs Coordinator config\n", zeros)
		os.Exit(4)
	}

	fmt.Printf("[smoke] PASS: every worker served at least one dispatch; " +
		"distributed MoE end-to-end on the live mesh.\n")
}

// ---------------------------------------------------------------------
// inventory + stats wire types
// ---------------------------------------------------------------------

type inventoryDoc struct {
	NodeID  string          `json:"node_id"`
	Experts []inventoryItem `json:"experts"`
	Load    float64         `json:"load"`
}

type inventoryItem struct {
	LayerID  int `json:"layer_id"`
	ExpertID int `json:"expert_id"`
}

type statsDoc struct {
	NodeID         string  `json:"node_id"`
	TotalRequests  uint64  `json:"total_requests"`
	TotalComputeMs float64 `json:"total_compute_ms"`
	AvgComputeMs   float64 `json:"avg_compute_ms"`
}

func buildRegistry(workerURLs []string, reg *mesh.ExpertRegistry) (map[string]int, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	hosted := make(map[string]int)
	for _, raw := range workerURLs {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("bad worker URL %q: %w", raw, err)
		}
		invURL := strings.TrimRight(raw, "/") + "/expert/inventory"
		resp, err := client.Get(invURL)
		if err != nil {
			return nil, fmt.Errorf("inventory fetch %s: %w", raw, err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("inventory %s returned status %d (body=%s)",
				raw, resp.StatusCode, snippet(body))
		}
		var inv inventoryDoc
		if err := json.Unmarshal(body, &inv); err != nil {
			return nil, fmt.Errorf("inventory %s parse: %w (body=%s)",
				raw, err, snippet(body))
		}
		for _, e := range inv.Experts {
			reg.Register(mesh.ExpertCapability{
				LayerID:   e.LayerID,
				ExpertID:  e.ExpertID,
				NodeID:    inv.NodeID,
				Address:   u.Host,
				LatencyMs: 0,
				Load:      inv.Load,
			})
		}
		hosted[raw] = len(inv.Experts)
		fmt.Printf("[smoke]   discovered %s: node_id=%s experts=%d\n",
			raw, inv.NodeID, len(inv.Experts))
	}
	return hosted, nil
}

func pollAllStats(workerURLs []string) (map[string]statsDoc, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	out := make(map[string]statsDoc, len(workerURLs))
	for _, raw := range workerURLs {
		statsURL := strings.TrimRight(raw, "/") + "/expert/stats"
		resp, err := client.Get(statsURL)
		if err != nil {
			return nil, fmt.Errorf("stats fetch %s: %w", raw, err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("stats %s returned status %d", raw, resp.StatusCode)
		}
		var s statsDoc
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, fmt.Errorf("stats %s parse: %w", raw, err)
		}
		out[raw] = s
	}
	return out, nil
}

func snippet(b []byte) string {
	const max = 200
	if len(b) <= max {
		return string(b)
	}
	return string(b[:max]) + "..."
}

func fatalf(code int, format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[smoke] FATAL: "+format+"\n", args...)
	os.Exit(code)
}
