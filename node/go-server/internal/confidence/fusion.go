// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"math"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// Adaptive Domain-Conditioned Gating Network
//
// Dynamically adjusts signal weights based on the detected domain, question
// type, and inter-signal agreement patterns. When signals strongly disagree
// (high standard deviation), the fused score is penalized to surface
// meta-uncertainty to the caller.
// ---------------------------------------------------------------------------

// GatingFusion selects and applies per-domain weight profiles to the seven
// confidence signals before fusing them into a single score.
type GatingFusion struct {
	baseWeights    map[string]float64            // fallback weights from Config
	domainProfiles map[string]map[string]float64 // domain -> signal -> weight
	mu             sync.RWMutex
}

// NewGatingFusion initialises the gating network with base weights from
// the supplied config and hard-coded domain profiles tuned for each
// question category.
func NewGatingFusion(cfg Config) *GatingFusion {
	// Deep-copy base weights so callers cannot mutate the config map.
	bw := make(map[string]float64, len(cfg.BaseWeights))
	for k, v := range cfg.BaseWeights {
		bw[k] = v
	}

	gf := &GatingFusion{
		baseWeights:    bw,
		domainProfiles: make(map[string]map[string]float64, 4),
	}

	gf.domainProfiles["factual"] = map[string]float64{
		"rag_grounding":    0.25,
		"claim_graph":      0.18,
		"cross_model":      0.15,
		"self_consistency": 0.12,
		"logprob_entropy":  0.10,
		"perturbation":     0.08,
		"pre_post_delta":   0.07,
		"hesitation":       0.05,
	}

	gf.domainProfiles["analytical"] = map[string]float64{
		"self_consistency": 0.20,
		"claim_graph":      0.18,
		"cross_model":      0.15,
		"logprob_entropy":  0.12,
		"rag_grounding":    0.10,
		"perturbation":     0.10,
		"pre_post_delta":   0.08,
		"hesitation":       0.07,
	}

	gf.domainProfiles["creative"] = map[string]float64{
		"logprob_entropy":  0.20,
		"self_consistency": 0.18,
		"hesitation":       0.15,
		"perturbation":     0.12,
		"cross_model":      0.10,
		"claim_graph":      0.10,
		"rag_grounding":    0.05,
		"pre_post_delta":   0.10,
	}

	gf.domainProfiles["code"] = map[string]float64{
		"claim_graph":      0.22,
		"self_consistency": 0.20,
		"cross_model":      0.15,
		"logprob_entropy":  0.13,
		"perturbation":     0.12,
		"rag_grounding":    0.08,
		"pre_post_delta":   0.05,
		"hesitation":       0.05,
	}

	return gf
}

// Fuse computes a weighted confidence score from the individual signals.
//
// The fusion uses three mechanisms:
//  1. Weighted average with automatically normalized weights (handles
//     variable numbers of active signals).
//  2. Min-weighted pull: the minimum signal value pulls the fused score
//     downward, ensuring a single strong "this is wrong" signal isn't
//     drowned out by noise.
//  3. Cross-signal coherence: when RAG grounding detects a factual error
//     but self-consistency is high (model is confidently wrong), the
//     self-consistency value is suppressed.
//
// Returns the fused score clamped to [0.0, 1.0] and the input signals
// annotated with their applied weights.
func (gf *GatingFusion) Fuse(signals []Signal, domain string, questionType string) (float64, []Signal) {
	if len(signals) == 0 {
		return 0.0, signals
	}

	gf.mu.RLock()
	profile := gf.profileForDomain(domain)
	gf.mu.RUnlock()

	// --- Cross-signal coherence ---
	// If RAG grounding says "wrong" (< 0.4) but self-consistency says
	// "confident" (> 0.7), the model is confidently wrong. Suppress
	// self-consistency to avoid it pulling the score up.
	ragVal := -1.0
	scIdx := -1
	for i, sig := range signals {
		if sig.Name == "rag_grounding" {
			ragVal = sig.Value
		}
		if sig.Name == "self_consistency" {
			scIdx = i
		}
	}
	// Make a copy to avoid mutating caller's slice.
	adjusted := make([]Signal, len(signals))
	copy(adjusted, signals)
	if ragVal >= 0 && ragVal < 0.4 && scIdx >= 0 && adjusted[scIdx].Value > 0.7 {
		// Suppress: cap self-consistency at rag_grounding + 0.1
		adjusted[scIdx].Value = ragVal + 0.1
		if adjusted[scIdx].Meta == nil {
			adjusted[scIdx].Meta = make(map[string]any)
		}
		adjusted[scIdx].Meta["coherence_suppressed"] = true
	}

	// --- Compute weights and weighted average ---
	var weightedSum, totalWeight float64
	var minWeightedVal float64 = 2.0 // Track minimum for min-weighting
	vals := make([]float64, 0, len(adjusted))

	out := make([]Signal, len(adjusted))
	for i, sig := range adjusted {
		w, ok := profile[sig.Name]
		if !ok {
			w = 0.05
		}

		out[i] = Signal{
			Name:   sig.Name,
			Value:  sig.Value,
			Weight: w,
			Meta:   sig.Meta,
		}

		weightedSum += sig.Value * w
		totalWeight += w
		vals = append(vals, sig.Value)

		// Track the weighted minimum — only consider signals with
		// significant weight (>= 0.15) to avoid low-weight signals
		// like adversarial self-audit from vetoing the score.
		if w >= 0.15 && sig.Value < minWeightedVal {
			minWeightedVal = sig.Value
		}
	}

	if minWeightedVal > 1.0 {
		minWeightedVal = 0.5 // fallback if no signal had enough weight
	}

	var weightedAvg float64
	if totalWeight > 0 {
		weightedAvg = weightedSum / totalWeight
	}

	// --- Min-weighted fusion ---
	// Blend weighted average with the minimum significant signal to
	// prevent a legitimate factual error detection from being drowned
	// out. The 70/30 blend gives the minimum real pull without letting
	// it dominate.
	fused := 0.7*weightedAvg + 0.3*minWeightedVal

	// --- Meta-uncertainty penalty ---
	if sd := stdDevFloat(vals); sd > 0.3 {
		fused *= 0.9
	}

	// --- Veto mechanism ---
	// If any signal with significant weight scores extremely low (<0.25),
	// cap the fused score. Only high-weight signals (≥0.15) can trigger
	// the veto — a weak signal finding should not override the ensemble.
	for i, sig := range adjusted {
		w := out[i].Weight
		if w >= 0.15 && sig.Value < 0.25 {
			if fused > 0.40 {
				fused = 0.40
			}
			break
		}
	}

	// Clamp to [0, 1].
	fused = math.Max(0.0, math.Min(1.0, fused))

	return fused, out
}

// profileForDomain returns the weight map for the given domain, or the
// base weights if no domain-specific profile is registered.
// Caller must hold at least a read lock on gf.mu.
func (gf *GatingFusion) profileForDomain(domain string) map[string]float64 {
	if p, ok := gf.domainProfiles[domain]; ok {
		return p
	}
	return gf.baseWeights
}

// ---------------------------------------------------------------------------
// Domain & question-type classification (keyword heuristic)
// ---------------------------------------------------------------------------

// codeKeywords triggers the "code" domain classification.
var codeKeywords = []string{
	"function", "class", "error", "bug", "code", "implement",
	"api", "database", "sql",
}

// factualKeywords triggers the "factual" domain classification.
var factualKeywords = []string{
	"who", "what", "when", "where", "how many",
	"capital", "population", "founded",
}

// analyticalKeywords triggers the "analytical" domain classification.
var analyticalKeywords = []string{
	"why", "explain", "analyze", "compare", "evaluate", "pros cons",
}

// ClassifyDomain applies a simple keyword heuristic to assign a domain
// label to the user's query. The order of checks is deliberate: code
// keywords are tested first because they tend to be the most
// unambiguous.
func (gf *GatingFusion) ClassifyDomain(query string) string {
	lower := strings.ToLower(query)

	if containsAny(lower, codeKeywords) {
		return "code"
	}
	if containsAny(lower, factualKeywords) {
		return "factual"
	}
	if containsAny(lower, analyticalKeywords) {
		return "analytical"
	}
	return "creative"
}

// ClassifyQuestionType returns a question-type label using the same
// keyword heuristic as ClassifyDomain. The return values are identical
// ("factual", "analytical", "creative", "code") but the method is
// provided separately so callers can classify domain and question type
// independently if they later diverge.
func (gf *GatingFusion) ClassifyQuestionType(query string) string {
	return gf.ClassifyDomain(query)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// containsAny returns true if text contains any of the keywords as whole
// words. Uses word-boundary checking to avoid false positives like "api"
// matching inside "capital".
func containsAny(text string, keywords []string) bool {
	words := strings.Fields(text)
	// Also check for multi-word keywords via substring.
	for _, kw := range keywords {
		if strings.Contains(kw, " ") {
			// Multi-word keyword: use substring match.
			if strings.Contains(text, kw) {
				return true
			}
			continue
		}
		// Single-word keyword: check against individual words.
		for _, w := range words {
			// Strip common punctuation from word edges.
			w = strings.Trim(w, "?!.,;:'\"()[]{}") //nolint:gocritic
			if w == kw {
				return true
			}
		}
	}
	return false
}

// stdDevFloat computes the population standard deviation of a float64
// slice. It intentionally does not reuse the package-level stdDev
// (which operates on the same type) to avoid coupling across files —
// both are tiny and self-contained.
func stdDevFloat(vals []float64) float64 {
	n := float64(len(vals))
	if n == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / n

	var variance float64
	for _, v := range vals {
		d := v - mean
		variance += d * d
	}
	return math.Sqrt(variance / n)
}
