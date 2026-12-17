// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------------------
// Pre/Post Confidence Delta
//
// Estimates confidence BEFORE the LLM generates a response, then compares
// with post-generation confidence to detect confabulation and factual errors.
// A large positive delta (model was unsure but produced a fluent answer)
// signals possible confabulation. A large negative delta (model expected to
// know but stumbled) signals a factual error.
// ---------------------------------------------------------------------------

// DeltaAnalyzer computes pre-generation confidence and compares it with
// post-generation confidence to surface diagnostic signals.
type DeltaAnalyzer struct {
	client LLMClient
}

// NewDeltaAnalyzer returns a DeltaAnalyzer wired to the given LLM client.
func NewDeltaAnalyzer(client LLMClient) *DeltaAnalyzer {
	return &DeltaAnalyzer{client: client}
}

// PreConfidence asks the LLM to self-assess how confident it is about
// answering the given query BEFORE it generates a response. The returned
// value is clamped to [0.0, 1.0]. If the model produces unparseable output
// the method returns 0.5 (neutral) with no error.
func (da *DeltaAnalyzer) PreConfidence(ctx context.Context, query string, model string) (float64, error) {
	prompt := fmt.Sprintf(
		"On a scale of 0.0 to 1.0, how confident are you that you can correctly "+
			"and accurately answer the following question? Consider your training "+
			"data coverage, the specificity of the question, and potential for "+
			"ambiguity. Respond with ONLY a decimal number.\n\nQuestion: %s",
		query,
	)

	raw, err := da.client.Chat(ctx, model, []Message{
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return 0, fmt.Errorf("pre-confidence LLM call: %w", err)
	}

	return parseConfidenceFloat(raw), nil
}

// ComputeDelta compares pre-generation and post-generation confidence scores.
// It returns the arithmetic delta and a diagnostic string classifying the
// relationship between the two values.
//
// Diagnosis categories:
//
//	delta >  0.30  "possible_confabulation" — model was unsure but produced fluent answer
//	delta < -0.30  "factual_error"          — model expected to know but result is inconsistent
//	delta >  0.15  "mild_overconfidence"    — slight positive shift, mild concern
//	delta < -0.15  "mild_underperformance"  — slight negative shift
//	else           "stable"                 — pre and post agree, higher trust
func ComputeDelta(preConf float64, postConf float64) (delta float64, diagnosis string) {
	delta = postConf - preConf

	switch {
	case delta > 0.3:
		diagnosis = "possible_confabulation"
	case delta < -0.3:
		diagnosis = "factual_error"
	case delta > 0.15:
		diagnosis = "mild_overconfidence"
	case delta < -0.15:
		diagnosis = "mild_underperformance"
	default:
		diagnosis = "stable"
	}

	return delta, diagnosis
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// parseConfidenceFloat extracts a floating-point number from potentially
// noisy LLM output. It strips whitespace, removes surrounding text, and
// clamps the result to [0.0, 1.0]. Returns 0.5 if parsing fails entirely.
func parseConfidenceFloat(raw string) float64 {
	raw = strings.TrimSpace(raw)

	// The model might wrap the number in quotes or add trailing punctuation.
	raw = strings.Trim(raw, "\"'`.,;!? \t\n\r")

	// If the response contains multiple lines or words, try to find the
	// first token that looks like a float.
	fields := strings.Fields(raw)
	for _, f := range fields {
		f = strings.Trim(f, "\"'`.,;!? \t\n\r")
		val, err := strconv.ParseFloat(f, 64)
		if err == nil {
			return clamp01(val)
		}
	}

	// Last resort: try parsing the whole trimmed string.
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0.5 // neutral fallback
	}
	return clamp01(val)
}

// clamp01 is defined in signals.go (shared across the package).
