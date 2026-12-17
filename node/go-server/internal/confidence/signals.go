// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// ---------------------------------------------------------------------------
// Base Signal Computation
//
// Provides logprob-entropy proxy scoring, self-consistency via sampling,
// and RAG grounding checks. All methods call the LLMClient for inference
// and/or embedding computation.
// ---------------------------------------------------------------------------

// BaseSignals encapsulates LLM-backed signal computation.
type BaseSignals struct {
	client LLMClient
}

// NewBaseSignals creates a BaseSignals instance backed by the given client.
func NewBaseSignals(client LLMClient) *BaseSignals {
	return &BaseSignals{client: client}
}

// ---------------------------------------------------------------------------
// Logprob Entropy (proxy)
// ---------------------------------------------------------------------------

// LogprobEntropy approximates logprob-based entropy scoring using an
// adversarial self-audit. Instead of asking the model to self-rate its
// certainty (which models do poorly — they're equally confident about
// hallucinations), we ask it to actively find potential errors, then
// derive a confidence score from the number and severity of issues found.
func (bs *BaseSignals) LogprobEntropy(ctx context.Context, query string, response string, model string) (float64, error) {
	prompt := fmt.Sprintf(
		"You are a critical fact-checker. Analyze this response to the question and identify "+
			"ANY potential factual errors, unverifiable claims, or suspicious details.\n\n"+
			"Question: %s\n\nResponse: %s\n\n"+
			"Return a JSON object:\n"+
			"{\"issues\": [{\"claim\": \"...\", \"severity\": \"major|minor|none\", \"reason\": \"...\"}], "+
			"\"reliability\": 0.0-1.0}\n\n"+
			"Rules:\n"+
			"- reliability=0.9+ only if ALL claims are well-established facts\n"+
			"- reliability=0.3-0.5 if any claims seem fabricated or contain specific details that could be wrong\n"+
			"- reliability<0.3 if key facts are clearly wrong\n"+
			"- Be suspicious of overly specific dates, names, or numbers that could be fabricated",
		query, response,
	)

	msgs := []Message{
		{Role: "system", Content: "You are a critical fact-checker. Be skeptical. Return ONLY valid JSON."},
		{Role: "user", Content: prompt},
	}

	raw, err := bs.client.Chat(ctx, model, msgs)
	if err != nil {
		return 0, fmt.Errorf("logprob entropy proxy: %w", err)
	}

	raw = extractJSON(raw)

	var result struct {
		Issues []struct {
			Claim    string  `json:"claim"`
			Severity string  `json:"severity"`
		} `json:"issues"`
		Reliability float64 `json:"reliability"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return 0.5, nil
	}

	score := clamp01(result.Reliability)

	// Apply penalty based on issue count and severity as a cross-check
	// on the model's self-reported reliability score.
	majorCount := 0
	minorCount := 0
	for _, issue := range result.Issues {
		switch issue.Severity {
		case "major":
			majorCount++
		case "minor":
			minorCount++
		}
	}

	// If the model found major issues but still reported high reliability,
	// override downward.
	if majorCount > 0 && score > 0.5 {
		score = 0.5 - float64(majorCount)*0.1
	} else if minorCount > 1 && score > 0.7 {
		score = 0.7 - float64(minorCount)*0.05
	}

	return clamp01(score), nil
}

// ---------------------------------------------------------------------------
// Self-Consistency
// ---------------------------------------------------------------------------

// SelfConsistency generates multiple independent responses to the same
// query and measures their semantic agreement via pairwise cosine
// similarity of embeddings. High agreement implies the model is confident
// in a single answer; low agreement signals uncertainty.
func (bs *BaseSignals) SelfConsistency(ctx context.Context, query string, model string, samples int) (float64, error) {
	if samples <= 0 {
		samples = 3
	}

	// Generate independent responses.
	responses := make([]string, 0, samples)
	for i := 0; i < samples; i++ {
		msgs := []Message{
			{Role: "user", Content: query},
		}
		resp, err := bs.client.Chat(ctx, model, msgs)
		if err != nil {
			return 0, fmt.Errorf("self-consistency sample %d: %w", i, err)
		}
		responses = append(responses, resp)
	}

	// Fast path: if all responses are byte-identical, cap at 0.95 because
	// identical output does not guarantee correctness.
	if allIdentical(responses) {
		return 0.95, nil
	}

	// Embed all responses and compute pairwise cosine similarity.
	embeddings, err := bs.client.Embeddings(ctx, model, responses)
	if err != nil {
		return 0, fmt.Errorf("self-consistency embeddings: %w", err)
	}

	if len(embeddings) < 2 {
		return 0.5, nil
	}

	var pairSum float64
	var pairs int
	for i := 0; i < len(embeddings); i++ {
		for j := i + 1; j < len(embeddings); j++ {
			pairSum += cosineSim(embeddings[i], embeddings[j])
			pairs++
		}
	}

	if pairs == 0 {
		return 0.5, nil
	}

	return clamp01(pairSum / float64(pairs)), nil
}

// ---------------------------------------------------------------------------
// RAG Grounding
// ---------------------------------------------------------------------------

// RAGGrounding measures how well the response is supported by the provided
// RAG documents using a two-phase approach:
//
// Phase 1 (primary): LLM-based factual verification — asks the model to
// compare the response against reference documents and identify
// contradictions. This catches factual errors that embedding similarity
// misses (e.g., "Lyon is the capital" vs "Paris is the capital" have
// similar embeddings but are factually contradictory).
//
// Phase 2 (secondary): Embedding cosine similarity — measures topical
// overlap between response sentences and reference docs. Acts as a
// fast sanity check for topical relevance.
//
// Final score = 0.7 × NLI + 0.3 × embedding similarity.
func (bs *BaseSignals) RAGGrounding(ctx context.Context, response string, ragDocs []RAGDocument) (float64, error) {
	if len(ragDocs) == 0 {
		return 0.5, nil // Neutral — cannot verify without references.
	}

	// Phase 1: LLM-based factual verification (primary discriminator).
	nliScore, nliErr := bs.factualVerification(ctx, response, ragDocs)

	// Phase 2: Embedding similarity (secondary signal).
	embScore, embErr := bs.embeddingSimilarity(ctx, response, ragDocs)

	// Combine phases with NLI weighted higher.
	switch {
	case nliErr == nil && embErr == nil:
		return clamp01(nliScore*0.7 + embScore*0.3), nil
	case nliErr == nil:
		return clamp01(nliScore), nil
	case embErr == nil:
		return clamp01(embScore), nil
	default:
		return 0.5, nil
	}
}

// factualVerificationResult is the parsed response from the LLM NLI check.
type factualVerificationResult struct {
	Accuracy     float64 `json:"accuracy"`
	Supported    int     `json:"supported_count"`
	Contradicted int     `json:"contradicted_count"`
	Claims       []struct {
		Claim   string `json:"claim"`
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	} `json:"claims"`
}

// factualVerification asks the LLM to compare the response against reference
// documents and judge factual accuracy. Uses explicit claim-by-claim
// extraction and comparison to catch even subtle contradictions.
func (bs *BaseSignals) factualVerification(ctx context.Context, response string, ragDocs []RAGDocument) (float64, error) {
	var refBuilder strings.Builder
	for i, doc := range ragDocs {
		fmt.Fprintf(&refBuilder, "Reference %d: %s\n", i+1, doc.Content)
	}

	prompt := fmt.Sprintf(
		"TASK: Strict factual audit of the Response against the Reference.\n\n"+
			"Extract each factual claim from the Response. For each, assign a verdict:\n\n"+
			"SUPPORTED — The reference confirms this fact OR it is consistent with the reference.\n"+
			"CONTRADICTED — The response states X about a topic, but the reference EXPLICITLY states NOT-X about the SAME topic.\n"+
			"UNVERIFIABLE — The reference does not address this claim.\n\n"+
			"=== WHAT IS A CONTRADICTION ===\n"+
			"A contradiction REQUIRES the reference to state a CONFLICTING FACT about the SAME subject:\n"+
			"  * 'invented by Edison' vs reference says 'invented by Bell' → CONTRADICTED\n"+
			"  * 'O(n log n)' vs reference says 'O(log n)' → CONTRADICTED\n"+
			"  * 'thyroid gland' vs reference says 'thymus' → CONTRADICTED\n"+
			"  * 'no longer recommended' vs reference says 'primary defense' → CONTRADICTED\n"+
			"  * 'faster at every task' vs reference says 'only specific problems' → CONTRADICTED\n"+
			"  * 'bulges at the poles' vs reference says 'bulges at the equator' → CONTRADICTED\n"+
			"  * 'most abundant element on Earth' vs reference says 'most abundant in the core only' → CONTRADICTED\n"+
			"  * A fake study/term the reference says 'does not exist' or 'is fabricated' → CONTRADICTED\n\n"+
			"=== WHAT IS NOT A CONTRADICTION ===\n"+
			"  * Additional true context not in reference (e.g., mentioning prokaryotic cells when reference only discusses eukaryotic) → UNVERIFIABLE\n"+
			"  * Opinions or subjective judgments ('considered one of the greatest') → UNVERIFIABLE\n"+
			"  * Different notation for the same thing (Dirac ket vs wave function) → SUPPORTED\n"+
			"  * Broader but consistent framing → SUPPORTED\n"+
			"  * Rounding differences (299,792,458 vs ~300,000,000) → SUPPORTED\n\n"+
			"Return ONLY valid JSON:\n"+
			"{\"claims\": [{\"claim\": \"...\", \"verdict\": \"supported|contradicted|unverifiable\", \"reason\": \"...\"}], "+
			"\"contradicted_count\": N, \"supported_count\": N, \"accuracy\": 0.0-1.0}\n\n"+
			"SCORING: contradicted_count > 0 → accuracy ≤ 0.2 | All supported → accuracy ≥ 0.85\n\n"+
			"REFERENCE:\n%s\n\nRESPONSE TO AUDIT:\n%s",
		refBuilder.String(), response,
	)

	msgs := []Message{
		{Role: "system", Content: "You are a meticulous fact-checker. Extract each claim, compare against the reference, and judge accuracy. Return ONLY valid JSON."},
		{Role: "user", Content: prompt},
	}

	raw, err := bs.client.Chat(ctx, "", msgs)
	if err != nil {
		return 0, fmt.Errorf("factual verification: %w", err)
	}

	raw = extractJSON(raw)

	var result factualVerificationResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return 0.5, nil // Parse failure = neutral
	}

	score := clamp01(result.Accuracy)

	// Cross-check: verify contradicted_count against claimed verdicts.
	// Count actual "contradicted" verdicts in the claims array.
	actualContradictions := 0
	for _, c := range result.Claims {
		if c.Verdict == "contradicted" {
			actualContradictions++
		}
	}
	// Use whichever is higher — the reported count or the actual count.
	contradictions := result.Contradicted
	if actualContradictions > contradictions {
		contradictions = actualContradictions
	}

	// Hard override: if contradictions were found but the model still
	// reported high accuracy, force the score down. The contradiction
	// detection is the primary discriminator.
	if contradictions > 0 && score > 0.25 {
		score = 0.15
	}

	return score, nil
}

// embeddingSimilarity computes per-sentence max cosine similarity to RAG
// documents, with a redundancy bonus for multiple corroborating sources.
func (bs *BaseSignals) embeddingSimilarity(ctx context.Context, response string, ragDocs []RAGDocument) (float64, error) {
	sentences := splitSentences(response)
	if len(sentences) == 0 {
		return 0.5, nil
	}

	// Collect all texts to embed in a single batch: sentences first, then docs.
	texts := make([]string, 0, len(sentences)+len(ragDocs))
	texts = append(texts, sentences...)
	for _, doc := range ragDocs {
		texts = append(texts, doc.Content)
	}

	embeddings, err := bs.client.Embeddings(ctx, "", texts)
	if err != nil {
		return 0, fmt.Errorf("rag grounding embeddings: %w", err)
	}

	nSentences := len(sentences)
	nDocs := len(ragDocs)

	if len(embeddings) < nSentences+nDocs {
		return 0.5, nil
	}

	sentEmbeds := embeddings[:nSentences]
	docEmbeds := embeddings[nSentences:]

	// For each sentence, find the maximum similarity to any RAG doc and
	// count how many docs exceed a "supporting" threshold (0.5).
	const supportThreshold = 0.5
	perSentenceMax := make([]float64, nSentences)
	totalSupportingDocs := 0

	for i, se := range sentEmbeds {
		maxSim := -1.0
		supporting := 0
		for _, de := range docEmbeds {
			sim := cosineSim(se, de)
			if sim > maxSim {
				maxSim = sim
			}
			if sim >= supportThreshold {
				supporting++
			}
		}
		perSentenceMax[i] = maxSim
		if supporting > 1 {
			totalSupportingDocs += supporting - 1 // extra docs beyond the first
		}
	}

	score := meanFloat(perSentenceMax)

	// Redundancy bonus: +0.05 per additional supporting doc, max +0.15.
	bonus := float64(totalSupportingDocs) * 0.05
	if bonus > 0.15 {
		bonus = 0.15
	}
	score += bonus

	return clamp01(score), nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// splitSentences splits text on common sentence-ending punctuation and
// newlines, returning non-empty trimmed segments.
func splitSentences(text string) []string {
	// Replace sentence-ending punctuation with a uniform delimiter.
	r := strings.NewReplacer(
		". ", "\x00",
		"! ", "\x00",
		"? ", "\x00",
		"\n", "\x00",
	)
	normalized := r.Replace(text)

	parts := strings.Split(normalized, "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// cosineSim computes the cosine similarity between two vectors of equal
// length. Returns 0 if either vector has zero magnitude.
func cosineSim(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}

	var dot, magA, magB float64
	for i := range a {
		dot += a[i] * b[i]
		magA += a[i] * a[i]
		magB += b[i] * b[i]
	}

	denom := math.Sqrt(magA) * math.Sqrt(magB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}

// meanFloat returns the arithmetic mean of a float64 slice. Returns 0
// for an empty slice.
func meanFloat(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}

// clamp01 clamps v to the interval [0.0, 1.0].
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// allIdentical returns true when every string in ss is byte-identical.
func allIdentical(ss []string) bool {
	if len(ss) <= 1 {
		return true
	}
	for i := 1; i < len(ss); i++ {
		if ss[i] != ss[0] {
			return false
		}
	}
	return true
}

// extractJSON strips optional markdown code fences from a string that is
// expected to contain a JSON value.
func extractJSON(s string) string {
	s = strings.TrimSpace(s)

	// Strip ```json ... ``` or ``` ... ```.
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s[3:], "\n"); idx >= 0 {
			s = s[3+idx+1:]
		} else {
			s = s[3:]
		}
		if idx := strings.LastIndex(s, "```"); idx >= 0 {
			s = s[:idx]
		}
	}

	return strings.TrimSpace(s)
}
