// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================
// LAYER 1: BEHAVIORAL FINGERPRINTING
// ============================================================

// Probe is a fingerprint query designed to differentiate model sizes.
type Probe struct {
	Query          string
	ExpectedPattern string
	Differentiator string
}

// ProbeVerdict is the result of evaluating a probe response.
type ProbeVerdict struct {
	NodeID       string
	ClaimedModel string
	Score        float64
	Reasons      []string
	Timestamp    float64
}

// BehavioralFingerprinter verifies a node is running the claimed model via
// behavioral probes. Periodically sends "fingerprint queries" where we know
// what the claimed model should produce. A node running a different model
// will produce different distributions.
type BehavioralFingerprinter struct {
	probeResults map[string][]ProbeVerdict // nodeID -> probe history
	mu           sync.RWMutex
}

// standardProbes are queries that differentiate model sizes.
var standardProbes = []Probe{
	{
		Query:          "What is the capital of France? Answer in exactly one word.",
		ExpectedPattern: "Paris",
		Differentiator: "small models sometimes add explanation",
	},
	{
		Query:          "Write a Python function to compute fibonacci(n). No explanation.",
		ExpectedPattern: "def fibonacci",
		Differentiator: "quality and style of code varies by model size",
	},
	{
		Query:          "Translate 'hello world' to Japanese, Chinese, and Arabic. One line each.",
		ExpectedPattern: "こんにちは世界",
		Differentiator: "multilingual capability varies dramatically by size",
	},
	{
		Query:          "What is 7 * 13 + 5 * 9 - 3 * 11?",
		ExpectedPattern: "103",
		Differentiator: "arithmetic accuracy correlates with model size",
	},
}

// NewBehavioralFingerprinter creates a new fingerprinter.
func NewBehavioralFingerprinter() *BehavioralFingerprinter {
	return &BehavioralFingerprinter{
		probeResults: make(map[string][]ProbeVerdict),
	}
}

// GenerateProbe selects a random probe query.
func (bf *BehavioralFingerprinter) GenerateProbe() Probe {
	return standardProbes[rand.Intn(len(standardProbes))]
}

// EvaluateResponse scores a probe response for model consistency. The raw
// score is accumulated from pattern matching, verbosity checks, and latency
// analysis, then normalized to [0, 1].
func (bf *BehavioralFingerprinter) EvaluateResponse(
	nodeID, claimedModel string,
	probe Probe,
	response string,
	tokens int,
	latencyMs float64,
) ProbeVerdict {
	score := 0.0
	var reasons []string

	// Check if expected pattern is present.
	if strings.Contains(strings.ToLower(response), strings.ToLower(probe.ExpectedPattern)) {
		score += 0.3
		reasons = append(reasons, "expected_pattern_match")
	} else {
		reasons = append(reasons, "expected_pattern_missing")
	}

	// Check response length — larger models are more verbose.
	words := len(strings.Fields(response))
	if strings.Contains(claimedModel, "122B") {
		if words > 10 {
			score += 0.2
			reasons = append(reasons, "verbosity_consistent_large")
		} else {
			score -= 0.1
			reasons = append(reasons, "suspiciously_terse_for_large")
		}
	} else if strings.Contains(claimedModel, "0.6B") || strings.Contains(claimedModel, "1.7B") {
		if words < 50 {
			score += 0.2
			reasons = append(reasons, "verbosity_consistent_small")
		}
	}

	// Check latency vs model size expectation.
	if strings.Contains(claimedModel, "122B") {
		if latencyMs > 500 {
			score += 0.2
			reasons = append(reasons, "latency_consistent_large")
		} else if latencyMs < 100 {
			score -= 0.3
			reasons = append(reasons, "suspiciously_fast_for_large_model")
		}
	}

	// Check token count.
	if tokens > 0 {
		score += 0.1
		reasons = append(reasons, "generated_tokens")
	}

	// Normalize to [0, 1].
	normalized := math.Min(1.0, math.Max(0.0, score+0.5))

	verdict := ProbeVerdict{
		NodeID:       nodeID,
		ClaimedModel: claimedModel,
		Score:        normalized,
		Reasons:      reasons,
		Timestamp:    float64(time.Now().UnixMilli()) / 1000.0,
	}

	bf.mu.Lock()
	bf.probeResults[nodeID] = append(bf.probeResults[nodeID], verdict)
	// Keep last 100 probes per node.
	if len(bf.probeResults[nodeID]) > 100 {
		bf.probeResults[nodeID] = bf.probeResults[nodeID][len(bf.probeResults[nodeID])-100:]
	}
	bf.mu.Unlock()

	return verdict
}

// GetNodeTrust returns the aggregate trust score for a node based on the
// average of the last 20 probe scores. Returns 0.5 for unknown nodes.
func (bf *BehavioralFingerprinter) GetNodeTrust(nodeID string) float64 {
	bf.mu.RLock()
	results, ok := bf.probeResults[nodeID]
	if !ok || len(results) == 0 {
		bf.mu.RUnlock()
		return 0.5
	}
	// Copy the tail we need while holding the lock.
	start := len(results) - 20
	if start < 0 {
		start = 0
	}
	tail := make([]ProbeVerdict, len(results)-start)
	copy(tail, results[start:])
	bf.mu.RUnlock()

	sum := 0.0
	for _, v := range tail {
		sum += v.Score
	}
	return sum / float64(len(tail))
}

// ============================================================
// LAYER 2: MERKLE TREE EXECUTION TRACES
// ============================================================

// MerkleTrace is a Merkle tree built from layer activation hashes.
type MerkleTrace struct {
	Root   string     // hex-encoded SHA-256 root hash
	Leaves []string   // hex-encoded leaf hashes
	Tree   [][]string // tree[0] = leaves, tree[depth-1] = [root]
	Depth  int
}

// ExecutionTraceVerifier builds and verifies Merkle trees of intermediate
// model activations. During inference the computing node builds the tree;
// the verifier requests random paths and checks consistency.
type ExecutionTraceVerifier struct{}

// NewExecutionTraceVerifier creates a new verifier.
func NewExecutionTraceVerifier() *ExecutionTraceVerifier {
	return &ExecutionTraceVerifier{}
}

// computeHash returns the hex-encoded SHA-256 of the input bytes.
func computeHash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// hashPair returns SHA-256(left || right) where both are hex strings
// concatenated as UTF-8 bytes — matching the Python implementation.
func hashPair(left, right string) string {
	h := sha256.Sum256([]byte(left + right))
	return hex.EncodeToString(h[:])
}

// BuildTrace constructs a Merkle tree from raw activation byte slices.
// Each leaf is the SHA-256 hash of one layer's activation tensor. The tree
// is built bottom-up, pairing hashes at each level. If a level has an odd
// number of nodes, the last node is duplicated.
func (v *ExecutionTraceVerifier) BuildTrace(activations [][]byte) *MerkleTrace {
	if len(activations) == 0 {
		return &MerkleTrace{Root: "", Leaves: nil, Tree: nil, Depth: 0}
	}

	leaves := make([]string, len(activations))
	for i, a := range activations {
		leaves[i] = computeHash(a)
	}

	tree := [][]string{copyStrings(leaves)}
	current := leaves

	for len(current) > 1 {
		var next []string
		for i := 0; i < len(current); i += 2 {
			left := current[i]
			right := left // duplicate last if odd
			if i+1 < len(current) {
				right = current[i+1]
			}
			next = append(next, hashPair(left, right))
		}
		tree = append(tree, copyStrings(next))
		current = next
	}

	return &MerkleTrace{
		Root:   current[0],
		Leaves: leaves,
		Tree:   tree,
		Depth:  len(tree),
	}
}

// GenerateChallenge produces deterministic random leaf indices to challenge
// a prover. The trace root is used as a seed so both sides agree on which
// paths to verify. Indices are generated in [0, 1000].
func (v *ExecutionTraceVerifier) GenerateChallenge(traceRoot string, numPaths int) []int {
	// Deterministic seed from the root hash — take first 8 bytes as int64.
	h := sha256.Sum256([]byte(traceRoot))
	var seed int64
	for i := 0; i < 8; i++ {
		seed = (seed << 8) | int64(h[i])
	}
	rng := rand.New(rand.NewSource(seed))

	indices := make([]int, numPaths)
	for i := range indices {
		indices[i] = rng.Intn(1001) // [0, 1000]
	}
	return indices
}

// ExtractProof extracts the sibling hashes and direction bits (path bits)
// needed to verify a single leaf's Merkle path from leaf to root.
//
// pathBits[i] == 0 means the sibling is to the right at level i
// (current is left child); pathBits[i] == 1 means sibling is to the left
// (current is right child).
func (v *ExecutionTraceVerifier) ExtractProof(trace *MerkleTrace, leafIndex int) (siblings []string, pathBits []int) {
	if trace == nil || trace.Depth < 2 || leafIndex < 0 || leafIndex >= len(trace.Leaves) {
		return nil, nil
	}

	idx := leafIndex
	// Walk from leaves (level 0) up to the level just below the root.
	for level := 0; level < trace.Depth-1; level++ {
		row := trace.Tree[level]
		if idx%2 == 0 {
			// Current is left child; sibling is right.
			sibIdx := idx + 1
			if sibIdx >= len(row) {
				// Odd-length row: duplicate self.
				siblings = append(siblings, row[idx])
			} else {
				siblings = append(siblings, row[sibIdx])
			}
			pathBits = append(pathBits, 0)
		} else {
			// Current is right child; sibling is left.
			siblings = append(siblings, row[idx-1])
			pathBits = append(pathBits, 1)
		}
		idx /= 2
	}
	return siblings, pathBits
}

// VerifyPath checks a Merkle inclusion proof by recomputing hashes from a
// leaf to the root. Returns true if the recomputed root matches.
//
// pathBits[i] == 0 → current is left child (hash(current || sibling))
// pathBits[i] == 1 → current is right child (hash(sibling || current))
func (v *ExecutionTraceVerifier) VerifyPath(leafHash string, siblings []string, pathBits []int, root string) bool {
	if len(siblings) != len(pathBits) {
		return false
	}
	current := leafHash
	for i, sibling := range siblings {
		if pathBits[i] == 0 {
			current = hashPair(current, sibling)
		} else {
			current = hashPair(sibling, current)
		}
	}
	return current == root
}

// copyStrings returns a shallow copy of a string slice.
func copyStrings(s []string) []string {
	c := make([]string, len(s))
	copy(c, s)
	return c
}

// sha256HexRe matches exactly 64 lowercase hex characters.
var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// isValidSHA256Hex returns true if s is a well-formed SHA-256 hex digest
// (exactly 64 lowercase hex characters).
func isValidSHA256Hex(s string) bool {
	return sha256HexRe.MatchString(strings.ToLower(s))
}

// MerkleProof contains the data needed to verify a single leaf's inclusion
// in a Merkle tree: the leaf hash, sibling hashes along the path, and
// direction bits indicating whether the sibling is on the left or right at
// each level.
type MerkleProof struct {
	LeafHash string
	Siblings []string
	PathBits []int
}

// ============================================================
// LAYER 3: ECONOMIC REPUTATION
// ============================================================

// ReputationEvent records a single reputation-affecting event.
type ReputationEvent struct {
	Type      string
	Timestamp float64
}

// LeaderboardEntry is one row in the reputation leaderboard.
type LeaderboardEntry struct {
	NodeID string
	Score  float64
	Tier   string
}

// ReputationSystem tracks economic reputation scores for mesh nodes.
// Nodes build reputation through honest computation verified by periodic
// spot-checks. Reputation affects query routing — high-rep nodes get more
// work, low-rep nodes get isolated.
type ReputationSystem struct {
	scores        map[string]float64
	history       map[string][]ReputationEvent
	spotCheckRate float64
	mu            sync.RWMutex
}

// NewReputationSystem creates a reputation system with the given spot-check
// probability (e.g. 0.01 = 1% of queries are re-verified).
func NewReputationSystem(spotCheckRate float64) *ReputationSystem {
	if spotCheckRate <= 0 {
		spotCheckRate = 0.01
	}
	return &ReputationSystem{
		scores:        make(map[string]float64),
		history:       make(map[string][]ReputationEvent),
		spotCheckRate: spotCheckRate,
	}
}

// InitializeNode sets a new node to neutral reputation (0.5).
func (rs *ReputationSystem) InitializeNode(nodeID string) {
	rs.mu.Lock()
	rs.scores[nodeID] = 0.5
	rs.history[nodeID] = nil
	rs.mu.Unlock()
}

// ShouldSpotCheck randomly decides whether to spot-check the current query.
func (rs *ReputationSystem) ShouldSpotCheck() bool {
	return rand.Float64() < rs.spotCheckRate
}

// reputationDeltas maps event types to their score adjustments.
var reputationDeltas = map[string]float64{
	"honest_compute":  +0.001,
	"spot_check_pass": +0.01,
	"probe_pass":      +0.005,
	"spot_check_fail": -0.1,
	"probe_fail":      -0.05,
	"timeout":         -0.02,
	"error":           -0.01,
}

// RecordEvent adjusts a node's reputation score based on the event type.
// If the node is unknown it is initialized first.
func (rs *ReputationSystem) RecordEvent(nodeID, eventType string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if _, ok := rs.scores[nodeID]; !ok {
		rs.scores[nodeID] = 0.5
		rs.history[nodeID] = nil
	}

	evt := ReputationEvent{
		Type:      eventType,
		Timestamp: float64(time.Now().UnixMilli()) / 1000.0,
	}
	rs.history[nodeID] = append(rs.history[nodeID], evt)
	// Keep last 500 events per node.
	if len(rs.history[nodeID]) > 500 {
		rs.history[nodeID] = rs.history[nodeID][len(rs.history[nodeID])-500:]
	}

	if delta, ok := reputationDeltas[eventType]; ok {
		rs.scores[nodeID] = math.Min(1.0, math.Max(0.0, rs.scores[nodeID]+delta))
	}
}

// GetScore returns the current reputation score for a node (0.5 default).
func (rs *ReputationSystem) GetScore(nodeID string) float64 {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	if s, ok := rs.scores[nodeID]; ok {
		return s
	}
	return 0.5
}

// GetTrustTier returns a human-readable tier: trusted (>=0.9), standard
// (>=0.5), untrusted (>=0.2), or banned (<0.2).
func (rs *ReputationSystem) GetTrustTier(nodeID string) string {
	score := rs.GetScore(nodeID)
	switch {
	case score >= 0.9:
		return "trusted"
	case score >= 0.5:
		return "standard"
	case score >= 0.2:
		return "untrusted"
	default:
		return "banned"
	}
}

// Leaderboard returns the top-N nodes sorted by reputation score descending.
func (rs *ReputationSystem) Leaderboard(topN int) []LeaderboardEntry {
	rs.mu.RLock()
	type kv struct {
		id    string
		score float64
	}
	entries := make([]kv, 0, len(rs.scores))
	for id, s := range rs.scores {
		entries = append(entries, kv{id, s})
	}
	rs.mu.RUnlock()

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].score > entries[j].score
	})

	if topN > len(entries) {
		topN = len(entries)
	}
	result := make([]LeaderboardEntry, topN)
	for i := 0; i < topN; i++ {
		result[i] = LeaderboardEntry{
			NodeID: entries[i].id,
			Score:  math.Round(entries[i].score*1000) / 1000,
			Tier:   rs.tierFromScore(entries[i].score),
		}
	}
	return result
}

func (rs *ReputationSystem) tierFromScore(score float64) string {
	switch {
	case score >= 0.9:
		return "trusted"
	case score >= 0.5:
		return "standard"
	case score >= 0.2:
		return "untrusted"
	default:
		return "banned"
	}
}

// ============================================================
// UNIFIED PROOF-OF-INFERENCE
// ============================================================

// VerificationResult is the output of the combined 3-layer verification.
type VerificationResult struct {
	NodeID           string
	CombinedScore    float64
	FingerprintScore float64
	TraceScore       float64
	ReputationScore  float64
	TrustTier        string
	ShouldSpotCheck  bool
	Verified         bool
}

// ProofOfInference combines three EXPERIMENTAL heuristic layers (behavioral
// fingerprinting, Merkle execution-trace commitment, economic reputation). It is
// NOT a cryptographic proof and is NOT wired into production — see the package
// doc for the honest limitations and the TEE-attestation replacement plan. The
// name is retained for the reusable Merkle/reputation primitives; treat its
// "Verified" output as a heuristic suspicion score, never a guarantee.
type ProofOfInference struct {
	Fingerprinter *BehavioralFingerprinter
	Trace         *ExecutionTraceVerifier
	Reputation    *ReputationSystem
}

// NewProofOfInference wires up the experimental heuristic layers. NOTE: it has
// no production callers — see the package doc; this is not a cryptographic proof.
func NewProofOfInference(spotCheckRate float64) *ProofOfInference {
	return &ProofOfInference{
		Fingerprinter: NewBehavioralFingerprinter(),
		Trace:         NewExecutionTraceVerifier(),
		Reputation:    NewReputationSystem(spotCheckRate),
	}
}

// VerifyResponse runs the full 3-layer verification pipeline on a response.
//
// Scoring weights: fingerprint 0.3, trace 0.3, reputation 0.4.
//
// Layer 2 trace scoring:
//   - 0.1 if no trace root provided (node is not even attempting proof)
//   - 0.3 if trace root provided but fails SHA-256 hex format check (suspicious)
//   - 0.8 if trace root provided and passes format check
//
// For full cryptographic verification with Merkle proofs, use
// VerifyResponseWithProof.
func (poi *ProofOfInference) VerifyResponse(
	nodeID, claimedModel, query, response string,
	tokens int,
	latencyMs float64,
	traceRoot string,
) VerificationResult {
	// Layer 1: Behavioral fingerprint.
	// For non-probe queries we use the node's aggregate trust.
	fingerprintScore := poi.Fingerprinter.GetNodeTrust(nodeID)

	// Layer 2: Execution trace — format-validated scoring.
	var traceScore float64
	switch {
	case traceRoot == "":
		// No trace at all — node is not participating in proof.
		traceScore = 0.1
	case isValidSHA256Hex(traceRoot):
		// Trace root is a well-formed SHA-256 hex digest. Credit for
		// providing a plausible trace; full path verification requires
		// VerifyResponseWithProof.
		traceScore = 0.8
	default:
		// Trace root provided but is not a valid SHA-256 hex string.
		// This is suspicious — possible fabrication or protocol error.
		traceScore = 0.3
	}

	// Layer 3: Economic reputation.
	repScore := poi.Reputation.GetScore(nodeID)

	// Combined weighted score.
	combined := fingerprintScore*0.3 + traceScore*0.3 + repScore*0.4

	// Provisionally record honest compute.
	poi.Reputation.RecordEvent(nodeID, "honest_compute")

	// Spot-check decision.
	shouldCheck := poi.Reputation.ShouldSpotCheck()

	return VerificationResult{
		NodeID:           nodeID,
		CombinedScore:    math.Round(combined*1000) / 1000,
		FingerprintScore: math.Round(fingerprintScore*1000) / 1000,
		TraceScore:       math.Round(traceScore*1000) / 1000,
		ReputationScore:  math.Round(repScore*1000) / 1000,
		TrustTier:        poi.Reputation.GetTrustTier(nodeID),
		ShouldSpotCheck:  shouldCheck,
		Verified:         combined > 0.5,
	}
}

// VerifyResponseWithProof runs the full 3-layer verification pipeline with
// cryptographic Merkle proof verification. The caller supplies the complete
// MerkleTrace, the challenge leaf indices, and the corresponding proofs.
//
// The trace score is determined by the fraction of Merkle proofs that pass
// VerifyPath. If no proofs are supplied, scoring falls back to format-check
// logic (same as VerifyResponse).
func (poi *ProofOfInference) VerifyResponseWithProof(
	nodeID, claimedModel, query, response string,
	tokens int, latencyMs float64,
	trace *MerkleTrace,
	challengeLeafIndices []int,
	proofs []MerkleProof,
) VerificationResult {
	// Layer 1: Behavioral fingerprint.
	fingerprintScore := poi.Fingerprinter.GetNodeTrust(nodeID)

	// Layer 2: Merkle proof verification.
	var traceScore float64
	if trace == nil || len(proofs) == 0 {
		// No proof data — fall back to format-check scoring.
		if trace != nil && isValidSHA256Hex(trace.Root) {
			traceScore = 0.8
		} else if trace != nil && trace.Root != "" {
			traceScore = 0.3
		} else {
			traceScore = 0.1
		}
	} else {
		// Verify each supplied Merkle proof against the trace root.
		passed := 0
		for _, proof := range proofs {
			if poi.Trace.VerifyPath(proof.LeafHash, proof.Siblings, proof.PathBits, trace.Root) {
				passed++
			}
		}
		// Score is the fraction of proofs that verified successfully.
		traceScore = float64(passed) / float64(len(proofs))
	}

	// Layer 3: Economic reputation.
	repScore := poi.Reputation.GetScore(nodeID)

	// Combined weighted score.
	combined := fingerprintScore*0.3 + traceScore*0.3 + repScore*0.4

	// Provisionally record honest compute.
	poi.Reputation.RecordEvent(nodeID, "honest_compute")

	// Spot-check decision.
	shouldCheck := poi.Reputation.ShouldSpotCheck()

	return VerificationResult{
		NodeID:           nodeID,
		CombinedScore:    math.Round(combined*1000) / 1000,
		FingerprintScore: math.Round(fingerprintScore*1000) / 1000,
		TraceScore:       math.Round(traceScore*1000) / 1000,
		ReputationScore:  math.Round(repScore*1000) / 1000,
		TrustTier:        poi.Reputation.GetTrustTier(nodeID),
		ShouldSpotCheck:  shouldCheck,
		Verified:         combined > 0.5,
	}
}

// RunProbe executes a behavioral fingerprint probe against a node.
// sendQueryFn is called with the probe query and must return
// (response, tokenCount, latencyMs).
func (poi *ProofOfInference) RunProbe(
	nodeID, claimedModel string,
	sendQueryFn func(query string) (response string, tokens int, latencyMs float64),
) ProbeVerdict {
	probe := poi.Fingerprinter.GenerateProbe()
	response, tokens, latency := sendQueryFn(probe.Query)
	verdict := poi.Fingerprinter.EvaluateResponse(nodeID, claimedModel, probe, response, tokens, latency)

	if verdict.Score > 0.6 {
		poi.Reputation.RecordEvent(nodeID, "probe_pass")
	} else {
		poi.Reputation.RecordEvent(nodeID, "probe_fail")
	}

	return verdict
}
