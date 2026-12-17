// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
// Proprietary and confidential — Thornveil LLC trade secret. Unauthorized use or disclosure prohibited.

package confidence

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"
)

// ---------------------------------------------------------------------------
// Cross-Model Epistemic Disagreement
//
// Novel mechanism that decomposes disagreement between multiple LLMs into
// two orthogonal components:
//
//   1. Aleatoric disagreement — inherent ambiguity in the question. Multiple
//      models give different but plausible answers because the question
//      admits multiple valid interpretations. This is NOT a confidence
//      problem; it signals the system should ask for clarification.
//
//   2. Epistemic disagreement — genuine factual uncertainty. Models disagree
//      on facts, not interpretation. This IS a confidence problem and
//      should reduce the score.
//
// The decomposition works by asking each model to answer the same query,
// then using a judge prompt to classify the nature of any disagreement.
// Pure aleatoric disagreement does not penalize confidence; epistemic
// disagreement drives it down proportionally.
//
// This is technically distinct from standard ensemble methods, which treat
// all disagreement equally, and from self-consistency, which only uses
// a single model.
// ---------------------------------------------------------------------------

// CrossModelTester coordinates cross-model disagreement analysis.
type CrossModelTester struct {
	client LLMClient
	cfg    Config
}

// NewCrossModelTester creates a cross-model disagreement analyzer.
func NewCrossModelTester(client LLMClient, cfg Config) *CrossModelTester {
	return &CrossModelTester{client: client, cfg: cfg}
}

// CrossModelResult captures the outcome of cross-model disagreement analysis.
type CrossModelResult struct {
	Models            []string `json:"models"`
	Responses         []string `json:"responses"`
	AgreementScore    float64  `json:"agreement_score"`    // 0.0=total disagreement, 1.0=full agreement
	EpistemicFraction float64  `json:"epistemic_fraction"` // Fraction of disagreement that is epistemic
	AleatoricFraction float64  `json:"aleatoric_fraction"` // Fraction that is aleatoric
	ConfidenceSignal  float64  `json:"confidence_signal"`  // Final signal value (0.0-1.0)
}

// Test runs the cross-model disagreement analysis.
//
// It queries each model in cfg.CrossModels with the same query, computes
// pairwise agreement via embeddings, and if disagreement is detected,
// decomposes it into aleatoric vs epistemic components.
func (cm *CrossModelTester) Test(ctx context.Context, query string, primaryResponse string, primaryModel string) (*CrossModelResult, error) {
	if len(cm.cfg.CrossModels) == 0 {
		return &CrossModelResult{ConfidenceSignal: 0.5}, nil
	}

	// Collect responses from all cross-models concurrently.
	type modelResponse struct {
		model    string
		response string
		err      error
	}

	ch := make(chan modelResponse, len(cm.cfg.CrossModels))
	var wg sync.WaitGroup

	for _, model := range cm.cfg.CrossModels {
		wg.Add(1)
		go func(m string) {
			defer wg.Done()
			msgs := []Message{
				{Role: "user", Content: query},
			}
			resp, err := cm.client.Chat(ctx, m, msgs)
			ch <- modelResponse{model: m, response: resp, err: err}
		}(model)
	}

	go func() {
		wg.Wait()
		close(ch)
	}()

	// Gather successful responses.
	allModels := []string{primaryModel}
	allResponses := []string{primaryResponse}

	for mr := range ch {
		if mr.err == nil && mr.response != "" {
			allModels = append(allModels, mr.model)
			allResponses = append(allResponses, mr.response)
		}
	}

	result := &CrossModelResult{
		Models:    allModels,
		Responses: allResponses,
	}

	// Need at least 2 responses to compute disagreement.
	if len(allResponses) < 2 {
		result.ConfidenceSignal = 0.5
		return result, nil
	}

	// Compute pairwise agreement via embeddings.
	embeddings, err := cm.client.Embeddings(ctx, "", allResponses)
	if err != nil {
		result.ConfidenceSignal = 0.5
		return result, nil
	}

	if len(embeddings) < 2 {
		result.ConfidenceSignal = 0.5
		return result, nil
	}

	// Pairwise cosine similarity.
	var pairSum float64
	var pairs int
	for i := 0; i < len(embeddings); i++ {
		for j := i + 1; j < len(embeddings); j++ {
			pairSum += cosineSim(embeddings[i], embeddings[j])
			pairs++
		}
	}

	if pairs > 0 {
		result.AgreementScore = clamp01(pairSum / float64(pairs))
	}

	// If agreement is high (>0.85), models agree — high confidence signal.
	if result.AgreementScore > 0.85 {
		result.ConfidenceSignal = result.AgreementScore
		return result, nil
	}

	// Disagreement detected — decompose into aleatoric vs epistemic.
	epistemicFrac, err := cm.decomposeDisagreement(ctx, query, allResponses)
	if err != nil {
		// If decomposition fails, treat all disagreement as epistemic
		// (conservative — reduces confidence).
		epistemicFrac = 1.0
	}

	result.EpistemicFraction = epistemicFrac
	result.AleatoricFraction = 1.0 - epistemicFrac

	// Confidence signal = agreement + (disagreement × aleatoric fraction).
	// Aleatoric disagreement doesn't reduce confidence; epistemic does.
	disagreement := 1.0 - result.AgreementScore
	epistemicDisagreement := disagreement * epistemicFrac

	result.ConfidenceSignal = clamp01(1.0 - epistemicDisagreement)

	return result, nil
}

// decomposeDisagreement uses an LLM judge to classify the nature of
// disagreement between multiple model responses.
func (cm *CrossModelTester) decomposeDisagreement(ctx context.Context, query string, responses []string) (float64, error) {
	// Build response comparison text.
	var respText string
	for i, r := range responses {
		respText += fmt.Sprintf("Response %d: %s\n\n", i+1, truncateStr(r, 500))
	}

	prompt := fmt.Sprintf(
		"Multiple AI models answered the same question differently. "+
			"Classify the nature of their disagreement.\n\n"+
			"Question: %s\n\n%s"+
			"Classify the disagreement:\n"+
			"- EPISTEMIC: Models disagree on FACTS (e.g., different dates, names, numbers). "+
			"This means at least one model is wrong.\n"+
			"- ALEATORIC: Models give different but equally valid perspectives, styles, or "+
			"interpretations. No model is necessarily wrong.\n"+
			"- MIXED: Some factual disagreement plus some stylistic variation.\n\n"+
			"Return JSON: {\"type\": \"epistemic|aleatoric|mixed\", "+
			"\"epistemic_fraction\": 0.0-1.0, \"reason\": \"...\"}",
		query, respText,
	)

	msgs := []Message{
		{Role: "system", Content: "You are a disagreement classifier. Return ONLY valid JSON."},
		{Role: "user", Content: prompt},
	}

	raw, err := cm.client.Chat(ctx, "", msgs)
	if err != nil {
		return 1.0, err
	}

	raw = extractJSON(raw)

	var result struct {
		Type              string  `json:"type"`
		EpistemicFraction float64 `json:"epistemic_fraction"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return 1.0, nil // Conservative: treat as epistemic
	}

	// Override based on type if fraction is missing or inconsistent.
	switch result.Type {
	case "aleatoric":
		if result.EpistemicFraction > 0.3 {
			result.EpistemicFraction = 0.1
		}
	case "epistemic":
		if result.EpistemicFraction < 0.7 {
			result.EpistemicFraction = 0.9
		}
	case "mixed":
		if result.EpistemicFraction < 0.3 || result.EpistemicFraction > 0.7 {
			result.EpistemicFraction = 0.5
		}
	}

	return clamp01(result.EpistemicFraction), nil
}

// truncateStr truncates a string to maxLen characters.
func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// stdDevResponses computes the standard deviation of a set of similarity scores.
// Not currently used but available for future signal analysis.
func stdDevResponses(sims []float64) float64 {
	if len(sims) == 0 {
		return 0
	}
	mean := 0.0
	for _, s := range sims {
		mean += s
	}
	mean /= float64(len(sims))

	variance := 0.0
	for _, s := range sims {
		d := s - mean
		variance += d * d
	}
	return math.Sqrt(variance / float64(len(sims)))
}
