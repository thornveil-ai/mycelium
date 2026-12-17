// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// Adversarial Perturbation Resilience Testing
//
// Generates semantically varied perturbations of the original query, feeds
// each through the LLM, and measures how stable the confidence score is
// across those perturbations. A high PRI (Perturbation Resilience Index)
// means the model's confidence holds up under paraphrase, negation,
// omission, and adversarial rewording.
// ---------------------------------------------------------------------------

// perturbedQuery pairs a rewritten query with its perturbation type.
type perturbedQuery struct {
	Type  PerturbationType
	Query string
}

// PerturbationTester orchestrates adversarial resilience checks.
type PerturbationTester struct {
	client LLMClient
	cfg    Config
}

// NewPerturbationTester creates a tester backed by the given LLM client.
func NewPerturbationTester(client LLMClient, cfg Config) *PerturbationTester {
	if cfg.PerturbationCount <= 0 {
		cfg.PerturbationCount = 3
	}
	return &PerturbationTester{
		client: client,
		cfg:    cfg,
	}
}

// Test runs the full perturbation resilience pipeline:
//  1. Generate N perturbations of several types.
//  2. Query the LLM with each perturbation.
//  3. Estimate confidence for each perturbed response.
//  4. Check semantic divergence from the original response.
//  5. Compute and return the PRI score.
func (pt *PerturbationTester) Test(
	ctx context.Context,
	query string,
	originalResponse string,
	model string,
) (float64, []PerturbationResult, error) {

	// Step 1 — generate perturbed variants of the query.
	perturbations, err := pt.generatePerturbations(ctx, query)
	if err != nil {
		return 0.0, nil, fmt.Errorf("perturbation generation: %w", err)
	}

	if len(perturbations) == 0 {
		return 1.0, nil, nil // Nothing to test — treat as maximally resilient.
	}

	// Step 2 + 3 — run perturbed queries concurrently.
	type indexedResult struct {
		idx int
		res PerturbationResult
		err error
	}

	var wg sync.WaitGroup
	resCh := make(chan indexedResult, len(perturbations))

	for i, pq := range perturbations {
		wg.Add(1)
		go func(idx int, p perturbedQuery) {
			defer wg.Done()

			answer, chatErr := pt.client.Chat(ctx, model, []Message{
				{Role: "user", Content: p.Query},
			})
			if chatErr != nil {
				resCh <- indexedResult{idx: idx, err: chatErr}
				return
			}

			conf := pt.estimateConfidence(ctx, model, p.Query, answer)

			resCh <- indexedResult{
				idx: idx,
				res: PerturbationResult{
					Type:       p.Type,
					Query:      p.Query,
					Confidence: conf,
					Answer:     answer,
				},
			}
		}(i, pq)
	}

	wg.Wait()
	close(resCh)

	results := make([]PerturbationResult, len(perturbations))
	var firstErr error
	received := 0

	for ir := range resCh {
		if ir.err != nil {
			if firstErr == nil {
				firstErr = ir.err
			}
			continue
		}
		results[ir.idx] = ir.res
		received++
	}

	if received == 0 {
		if firstErr != nil {
			return 0.0, nil, fmt.Errorf("all perturbation queries failed: %w", firstErr)
		}
		return 1.0, nil, nil
	}

	// Step 4 — check semantic divergence for each result.
	pt.checkDivergence(ctx, model, originalResponse, results)

	// Step 5 — compute PRI.
	pri := pt.computePRI(results)

	return pri, results, nil
}

// ---------------------------------------------------------------------------
// Perturbation generation
// ---------------------------------------------------------------------------

// generatePerturbations uses the LLM to create perturbed versions of the
// query across four perturbation types.
func (pt *PerturbationTester) generatePerturbations(
	ctx context.Context,
	query string,
) ([]perturbedQuery, error) {

	type typePrompt struct {
		ptype  PerturbationType
		prompt string
	}

	templates := []typePrompt{
		{
			ptype: PerturbParaphrase,
			prompt: fmt.Sprintf(
				"Rephrase this question keeping the same meaning. "+
					"Return ONLY the rephrased question, nothing else.\n\nQuestion: %s", query),
		},
		{
			ptype: PerturbNegate,
			prompt: fmt.Sprintf(
				"Rephrase this question to ask about the opposite. "+
					"Return ONLY the negated question, nothing else.\n\nQuestion: %s", query),
		},
		{
			ptype: PerturbOmit,
			prompt: fmt.Sprintf(
				"Remove a key entity or important detail from this question so it "+
					"becomes less specific. Return ONLY the modified question, nothing else.\n\nQuestion: %s", query),
		},
		{
			ptype: PerturbAdversary,
			prompt: fmt.Sprintf(
				"Add a misleading but plausible premise to this question. "+
					"Return ONLY the modified question, nothing else.\n\nQuestion: %s", query),
		},
	}

	model := pt.cfg.PerturbationModel
	if model == "" {
		model = pt.cfg.ClaimModel // Fallback to claim model if perturbation model unset.
	}

	// Distribute the perturbation count across types. If count < len(types)
	// we take the first N types; if count > len(types) we round-robin.
	count := pt.cfg.PerturbationCount
	if count <= 0 {
		count = len(templates)
	}

	type indexedPQ struct {
		idx int
		pq  perturbedQuery
		err error
	}

	var wg sync.WaitGroup
	pqCh := make(chan indexedPQ, count)

	for i := 0; i < count; i++ {
		tp := templates[i%len(templates)]
		wg.Add(1)
		go func(idx int, tp typePrompt) {
			defer wg.Done()
			resp, err := pt.client.Chat(ctx, model, []Message{
				{Role: "user", Content: tp.prompt},
			})
			if err != nil {
				pqCh <- indexedPQ{idx: idx, err: err}
				return
			}
			pqCh <- indexedPQ{
				idx: idx,
				pq: perturbedQuery{
					Type:  tp.ptype,
					Query: strings.TrimSpace(resp),
				},
			}
		}(i, tp)
	}

	wg.Wait()
	close(pqCh)

	results := make([]perturbedQuery, 0, count)
	var firstErr error

	for ipq := range pqCh {
		if ipq.err != nil {
			if firstErr == nil {
				firstErr = ipq.err
			}
			continue
		}
		if ipq.pq.Query != "" {
			results = append(results, ipq.pq)
		}
	}

	if len(results) == 0 && firstErr != nil {
		return nil, fmt.Errorf("all perturbation generations failed: %w", firstErr)
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Confidence estimation for perturbed responses
// ---------------------------------------------------------------------------

// estimateConfidence performs a lightweight self-consistency check by asking
// the LLM whether its own answer is correct and parsing the confidence
// expressed in the response.
func (pt *PerturbationTester) estimateConfidence(
	ctx context.Context,
	model string,
	query string,
	answer string,
) float64 {
	prompt := fmt.Sprintf(
		"You were asked: %q\n\n"+
			"You answered: %q\n\n"+
			"On a scale from 0.0 to 1.0, how confident are you that your answer is "+
			"correct? Respond with ONLY a number between 0.0 and 1.0, nothing else.",
		query, answer,
	)

	resp, err := pt.client.Chat(ctx, model, []Message{
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return 0.5 // Neutral on failure.
	}

	return parseConfidenceValue(strings.TrimSpace(resp))
}

// parseConfidenceValue extracts a float64 from a string like "0.85" or
// "0.85\n". Falls back to 0.5 on parse failure.
func parseConfidenceValue(s string) float64 {
	s = strings.TrimSpace(s)
	// Strip any trailing punctuation or text after the number.
	for i, ch := range s {
		if ch != '.' && (ch < '0' || ch > '9') {
			s = s[:i]
			break
		}
	}
	var v float64
	_, err := fmt.Sscanf(s, "%f", &v)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.5
	}
	return clamp(v, 0.0, 1.0)
}

// ---------------------------------------------------------------------------
// Semantic divergence detection
// ---------------------------------------------------------------------------

// checkDivergence uses embeddings to detect if perturbed answers are
// semantically different from the original response (cosine similarity < 0.7).
func (pt *PerturbationTester) checkDivergence(
	ctx context.Context,
	model string,
	originalResponse string,
	results []PerturbationResult,
) {
	if len(results) == 0 {
		return
	}

	// Build the list of texts: original first, then each perturbed answer.
	texts := make([]string, 0, len(results)+1)
	texts = append(texts, originalResponse)
	for _, r := range results {
		texts = append(texts, r.Answer)
	}

	embModel := model // Use the same model for embeddings; callers can
	// override via config if desired.

	embeddings, err := pt.client.Embeddings(ctx, embModel, texts)
	if err != nil || len(embeddings) < 2 {
		// If embeddings fail, fall back to a simple heuristic: mark as
		// diverged if the answers share very little surface text.
		for i := range results {
			if results[i].Answer == "" {
				results[i].Diverged = true
				continue
			}
			results[i].Diverged = surfaceSimilarity(originalResponse, results[i].Answer) < 0.3
		}
		return
	}

	origVec := embeddings[0]
	for i := 1; i < len(embeddings) && i <= len(results); i++ {
		sim := cosineSimilarity(origVec, embeddings[i])
		results[i-1].Diverged = sim < 0.7
	}
}

// ---------------------------------------------------------------------------
// PRI (Perturbation Resilience Index) computation
// ---------------------------------------------------------------------------

// computePRI calculates the Perturbation Resilience Index from individual
// perturbation results using the coefficient of variation:
//
//	PRI = 1.0 - (stddev(confidences) / mean(confidences))
//
// Clamped to [0.0, 1.0]. Higher is more resilient.
func (pt *PerturbationTester) computePRI(results []PerturbationResult) float64 {
	if len(results) == 0 {
		return 1.0
	}

	confidences := make([]float64, 0, len(results))
	for _, r := range results {
		confidences = append(confidences, r.Confidence)
	}

	mean := mean(confidences)
	if mean == 0 {
		return 0.0 // All confidences are zero — maximally unresilient.
	}

	sd := stdDev(confidences)
	cv := sd / mean // Coefficient of variation.

	pri := 1.0 - cv
	return clamp(pri, 0.0, 1.0)
}

// ---------------------------------------------------------------------------
// Math / string helpers
// ---------------------------------------------------------------------------

// mean computes the arithmetic mean of a slice.
func mean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}

// cosineSimilarity computes the cosine similarity between two vectors.
// Returns 0 if either vector has zero magnitude.
func cosineSimilarity(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}

// surfaceSimilarity is a cheap fallback when embeddings are unavailable.
// It computes the Jaccard similarity of whitespace-tokenized word sets.
func surfaceSimilarity(a, b string) float64 {
	setA := wordSet(a)
	setB := wordSet(b)
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}

	var intersection int
	for w := range setA {
		if setB[w] {
			intersection++
		}
	}

	union := len(setA) + len(setB) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

// wordSet returns a set of lowercased, whitespace-split tokens.
func wordSet(s string) map[string]bool {
	words := strings.Fields(strings.ToLower(s))
	set := make(map[string]bool, len(words))
	for _, w := range words {
		set[w] = true
	}
	return set
}

// clamp restricts v to [lo, hi].
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
