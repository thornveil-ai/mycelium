// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ---------------------------------------------------------------------------
// Claim Dependency Graph with Confidence Propagation
//
// Decomposes LLM responses into atomic claims, builds a DAG of logical
// dependencies, and propagates confidence through the graph so downstream
// claims inherit upstream uncertainty.
// ---------------------------------------------------------------------------

// ClaimAnalyzer decomposes LLM responses into atomic claims, constructs a
// dependency DAG, and propagates confidence so downstream claims inherit
// upstream uncertainty.
type ClaimAnalyzer struct {
	client LLMClient
	cfg    Config
}

// NewClaimAnalyzer returns a ClaimAnalyzer wired to the given LLM client and
// configuration.
func NewClaimAnalyzer(client LLMClient, cfg Config) *ClaimAnalyzer {
	return &ClaimAnalyzer{
		client: client,
		cfg:    cfg,
	}
}

// claimExtraction is the JSON shape returned by the LLM for claim decomposition.
type claimExtraction struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// claimDependency is the JSON shape returned by the LLM for dependency identification.
type claimDependency struct {
	Claim     string   `json:"claim"`
	DependsOn []string `json:"depends_on"`
}

// Analyze runs the full claim-graph pipeline: decomposition, dependency
// identification, raw grounding, DAG propagation, and leaf-minimum detection.
func (ca *ClaimAnalyzer) Analyze(ctx context.Context, response string, ragDocs []RAGDocument) (*ClaimGraph, error) {
	// Step 1: Decompose into atomic claims.
	claims, err := ca.decomposeClaims(ctx, response)
	if err != nil {
		return nil, fmt.Errorf("claim decomposition: %w", err)
	}

	graph := NewClaimGraph()

	if len(claims) == 0 {
		// Nothing to analyse — return an empty graph with neutral confidence.
		graph.MinLeafConf = 0.5
		return graph, nil
	}

	// Populate graph with extracted claims.
	for _, c := range claims {
		graph.Claims[c.ID] = &Claim{
			ID:   c.ID,
			Text: c.Text,
		}
	}

	// Step 2: Identify dependencies and build DAG edges.
	if err := ca.identifyDependencies(ctx, claims, graph); err != nil {
		return nil, fmt.Errorf("dependency identification: %w", err)
	}

	// Break any cycles that the LLM may have introduced so the graph is a DAG.
	breakCycles(graph)

	// Classify root claims (no parents).
	for id, claim := range graph.Claims {
		if len(claim.DependsOn) == 0 {
			graph.RootClaims = append(graph.RootClaims, id)
		}
	}

	// Step 3: Compute raw confidence via RAG grounding.
	if err := ca.computeRawConfidence(ctx, graph, ragDocs); err != nil {
		return nil, fmt.Errorf("raw confidence: %w", err)
	}

	// Step 4: Propagate through the DAG.
	propagateConfidence(graph)

	// Step 5: Find minimum effective confidence among leaf claims.
	computeLeafMinimum(graph)

	return graph, nil
}

// decomposeClaims prompts the LLM to extract atomic factual claims.
func (ca *ClaimAnalyzer) decomposeClaims(ctx context.Context, response string) ([]claimExtraction, error) {
	prompt := `Extract all factual claims from this text as a JSON array. Each claim should be a single atomic assertion that can be independently verified. Return JSON: [{"id": "c1", "text": "..."}]

Text:
` + response

	model := ca.claimModel()
	raw, err := ca.client.Chat(ctx, model, []Message{
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return nil, fmt.Errorf("LLM chat: %w", err)
	}

	raw = extractJSON(raw)

	var claims []claimExtraction
	if err := json.Unmarshal([]byte(raw), &claims); err != nil {
		return nil, fmt.Errorf("parse claims JSON: %w (raw: %s)", err, truncate(raw, 200))
	}
	return claims, nil
}

// identifyDependencies prompts the LLM to find logical dependency edges.
func (ca *ClaimAnalyzer) identifyDependencies(ctx context.Context, claims []claimExtraction, graph *ClaimGraph) error {
	// Build a readable list for the prompt.
	var sb strings.Builder
	for _, c := range claims {
		fmt.Fprintf(&sb, "%s: %s\n", c.ID, c.Text)
	}

	prompt := `Given these claims, identify logical dependencies. If claim B assumes claim A is true, B depends on A. Return JSON: [{"claim": "c2", "depends_on": ["c1"]}]

Claims:
` + sb.String()

	model := ca.claimModel()
	raw, err := ca.client.Chat(ctx, model, []Message{
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return fmt.Errorf("LLM chat: %w", err)
	}

	raw = extractJSON(raw)

	var deps []claimDependency
	if err := json.Unmarshal([]byte(raw), &deps); err != nil {
		// If we can't parse deps we just proceed with no edges — all claims
		// are independent, which is the conservative fallback.
		return nil
	}

	for _, d := range deps {
		claim, ok := graph.Claims[d.Claim]
		if !ok {
			continue
		}
		for _, parentID := range d.DependsOn {
			if _, exists := graph.Claims[parentID]; !exists {
				continue // skip references to unknown claims
			}
			claim.DependsOn = append(claim.DependsOn, parentID)
			graph.Edges[parentID] = append(graph.Edges[parentID], d.Claim)
		}
	}
	return nil
}

// computeRawConfidence scores each claim against RAG documents using
// embedding cosine similarity. If no RAG documents are provided the raw
// confidence defaults to 0.5 (neutral).
func (ca *ClaimAnalyzer) computeRawConfidence(ctx context.Context, graph *ClaimGraph, ragDocs []RAGDocument) error {
	if len(ragDocs) == 0 {
		for _, c := range graph.Claims {
			c.RawConfidence = 0.5
			c.Grounding = 0.5
		}
		return nil
	}

	// Collect texts for embedding: claims first, then RAG docs.
	claimIDs := make([]string, 0, len(graph.Claims))
	texts := make([]string, 0, len(graph.Claims)+len(ragDocs))
	for id, c := range graph.Claims {
		claimIDs = append(claimIDs, id)
		texts = append(texts, c.Text)
	}
	for _, doc := range ragDocs {
		texts = append(texts, doc.Content)
	}

	model := ca.claimModel()
	embeddings, err := ca.client.Embeddings(ctx, model, texts)
	if err != nil {
		// Fallback: use neutral confidence if embeddings fail.
		for _, c := range graph.Claims {
			c.RawConfidence = 0.5
			c.Grounding = 0.5
		}
		return nil
	}

	numClaims := len(claimIDs)
	docEmbeddings := embeddings[numClaims:]

	for i, id := range claimIDs {
		if i >= len(embeddings) {
			graph.Claims[id].RawConfidence = 0.5
			graph.Claims[id].Grounding = 0.5
			continue
		}
		claimEmb := embeddings[i]
		maxSim := 0.0
		for _, docEmb := range docEmbeddings {
			sim := cosineSimilarity(claimEmb, docEmb)
			if sim > maxSim {
				maxSim = sim
			}
		}
		graph.Claims[id].RawConfidence = maxSim
		graph.Claims[id].Grounding = maxSim
	}
	return nil
}

// propagateConfidence performs a topological-order pass over the claim DAG.
// Each claim's effective confidence is its raw confidence multiplied by the
// product of its parents' effective confidences — so low-confidence premises
// collapse everything that depends on them.
func propagateConfidence(graph *ClaimGraph) {
	order := topologicalSort(graph)

	for _, id := range order {
		c := graph.Claims[id]
		c.EffConfidence = c.RawConfidence

		if len(c.DependsOn) > 0 {
			parentProduct := 1.0
			for _, pid := range c.DependsOn {
				parent, ok := graph.Claims[pid]
				if ok {
					parentProduct *= parent.EffConfidence
				}
			}
			c.EffConfidence *= parentProduct
		}

		// Mark as verified if effective confidence is high enough.
		c.Verified = c.EffConfidence >= 0.7
	}
}

// computeLeafMinimum identifies the weakest leaf claim (a claim with no
// children) and sets MinLeafConf on the graph.
func computeLeafMinimum(graph *ClaimGraph) {
	// Build set of claims that ARE parents (have children).
	hasChildren := make(map[string]bool, len(graph.Edges))
	for parent := range graph.Edges {
		if len(graph.Edges[parent]) > 0 {
			hasChildren[parent] = true
		}
	}

	minConf := 1.0
	leafCount := 0

	for id, c := range graph.Claims {
		if hasChildren[id] {
			continue // not a leaf
		}
		leafCount++
		if c.EffConfidence < minConf {
			minConf = c.EffConfidence
		}
	}

	if leafCount == 0 {
		// All claims have children — treat every claim as a leaf.
		for _, c := range graph.Claims {
			if c.EffConfidence < minConf {
				minConf = c.EffConfidence
			}
		}
	}

	graph.MinLeafConf = minConf
}

// ---------------------------------------------------------------------------
// Topological Sort — Kahn's Algorithm
// ---------------------------------------------------------------------------

// topologicalSort returns claim IDs in topological order using Kahn's
// algorithm. Nodes with no remaining in-edges are processed first so that
// parent confidences are resolved before children.
func topologicalSort(g *ClaimGraph) []string {
	// In-degree: for each claim, count how many parents it has.
	inDegree := make(map[string]int, len(g.Claims))
	for id, c := range g.Claims {
		inDegree[id] = len(c.DependsOn)
	}

	// Seed queue with root claims (in-degree 0).
	queue := make([]string, 0, len(g.Claims))
	for id, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, id)
		}
	}

	var order []string
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		order = append(order, node)

		for _, child := range g.Edges[node] {
			inDegree[child]--
			if inDegree[child] == 0 {
				queue = append(queue, child)
			}
		}
	}

	// If some nodes were not visited they are in a cycle that was not fully
	// broken — append them so they still get processed.
	if len(order) < len(g.Claims) {
		for id := range g.Claims {
			found := false
			for _, o := range order {
				if o == id {
					found = true
					break
				}
			}
			if !found {
				order = append(order, id)
			}
		}
	}

	return order
}

// ---------------------------------------------------------------------------
// Cycle Breaking
// ---------------------------------------------------------------------------

// breakCycles detects and removes back-edges so the graph becomes a DAG.
// Uses iterative DFS with a color map (white/gray/black).
func breakCycles(graph *ClaimGraph) {
	const (
		white = 0 // unvisited
		gray  = 1 // in current path
		black = 2 // fully processed
	)

	color := make(map[string]int, len(graph.Claims))
	for id := range graph.Claims {
		color[id] = white
	}

	// We'll collect edges to remove so we don't mutate during iteration.
	type edge struct{ from, to string }
	var toRemove []edge

	var dfs func(id string)
	dfs = func(id string) {
		color[id] = gray
		for _, child := range graph.Edges[id] {
			switch color[child] {
			case gray:
				// Back-edge — this creates a cycle. Mark for removal.
				toRemove = append(toRemove, edge{id, child})
			case white:
				dfs(child)
			}
		}
		color[id] = black
	}

	for id := range graph.Claims {
		if color[id] == white {
			dfs(id)
		}
	}

	// Remove back-edges.
	for _, e := range toRemove {
		// Remove e.to from graph.Edges[e.from].
		children := graph.Edges[e.from]
		filtered := children[:0]
		for _, c := range children {
			if c != e.to {
				filtered = append(filtered, c)
			}
		}
		graph.Edges[e.from] = filtered

		// Remove e.from from graph.Claims[e.to].DependsOn.
		claim := graph.Claims[e.to]
		deps := claim.DependsOn[:0]
		for _, d := range claim.DependsOn {
			if d != e.from {
				deps = append(deps, d)
			}
		}
		claim.DependsOn = deps
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// claimModel returns the model to use for claim decomposition, falling back
// to a sensible default.
func (ca *ClaimAnalyzer) claimModel() string {
	if ca.cfg.ClaimModel != "" {
		return ca.cfg.ClaimModel
	}
	return "llama3.2:3b"
}

// extractJSON is defined in signals.go (shared across the package).

// truncate shortens a string for error messages.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
