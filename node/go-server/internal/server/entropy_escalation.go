// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"log"
	"math"
	"sync"
)

// =============================================================================
// ENTROPY-BASED AUTO-ESCALATION (Phase 8.3)
// =============================================================================
//
// Monitors token-level log probabilities during streaming generation from a
// smaller model (e.g. 27B). If the model's uncertainty (entropy) exceeds a
// threshold for a sustained window, the stream is cancelled and the query is
// re-routed to a larger model (e.g. 122B).
//
// Logprob values from llama.cpp are negative (log probability); lower values
// mean less confidence. Entropy = -logprob (positive, higher = more uncertain).

// EntropyEscalationConfig controls the escalation behavior.
type EntropyEscalationConfig struct {
	// EntropyThreshold is the per-token entropy above which a token is "uncertain".
	// Typical values: 2.0-4.0 nats. Higher = more tolerant.
	EntropyThreshold float64

	// WindowSize is how many consecutive high-entropy tokens trigger escalation.
	WindowSize int

	// MinTokensBeforeCheck is how many tokens to skip before starting entropy checks.
	// Avoids false positives from initial tokens which often have higher entropy.
	MinTokensBeforeCheck int

	// Enabled controls whether entropy monitoring is active.
	Enabled bool

	// ShapeWindow is the window for monotonicity analysis (ArXiv 2603.18940).
	// Entropy SHAPE (monotonicity) predicts accuracy better than magnitude.
	ShapeWindow int

	// MonoThreshold is the fraction of increases in the shape window that
	// triggers shape-based escalation. 0.7 = 70% of deltas are increasing.
	MonoThreshold float64
}

// DefaultEntropyEscalationConfig returns conservative defaults.
func DefaultEntropyEscalationConfig() EntropyEscalationConfig {
	return EntropyEscalationConfig{
		EntropyThreshold:     3.0,  // ~5% probability per token
		WindowSize:           8,    // 8 consecutive uncertain tokens
		MinTokensBeforeCheck: 15,   // Skip first 15 tokens
		Enabled:              true,
		ShapeWindow:          10,   // 10-token window for shape analysis
		MonoThreshold:        0.7,  // 70% increasing = monotone rising
	}
}

// EntropyMonitor tracks streaming entropy and decides when to escalate.
type EntropyMonitor struct {
	mu     sync.Mutex
	config EntropyEscalationConfig

	tokenCount     int
	highEntropyRun int       // consecutive high-entropy token count
	entropies      []float64 // all observed entropy values for logging
	escalated      bool      // whether escalation was triggered
}

// NewEntropyMonitor creates a new entropy monitor with the given config.
func NewEntropyMonitor(config EntropyEscalationConfig) *EntropyMonitor {
	return &EntropyMonitor{
		config:    config,
		entropies: make([]float64, 0, 128),
	}
}

// ObserveToken processes a new token's logprob and returns true if escalation
// should be triggered. The logprob is a negative number from the model.
func (em *EntropyMonitor) ObserveToken(logprob float64) bool {
	if !em.config.Enabled {
		return false
	}

	em.mu.Lock()
	defer em.mu.Unlock()

	if em.escalated {
		return true // Already decided to escalate
	}

	em.tokenCount++

	// Convert logprob to entropy (nats): entropy = -logprob
	entropy := -logprob
	if math.IsNaN(entropy) || math.IsInf(entropy, 0) {
		return false
	}

	em.entropies = append(em.entropies, entropy)

	// Skip initial tokens — they often have higher natural entropy
	if em.tokenCount < em.config.MinTokensBeforeCheck {
		return false
	}

	// Track consecutive high-entropy tokens
	if entropy > em.config.EntropyThreshold {
		em.highEntropyRun++
	} else {
		em.highEntropyRun = 0
	}

	// Trigger escalation if sustained high entropy (magnitude check)
	if em.highEntropyRun >= em.config.WindowSize {
		em.escalated = true
		meanEntropy := em.meanEntropy()
		log.Printf("ENTROPY_ESCALATE | token=%d run=%d mean_entropy=%.3f threshold=%.3f trigger=magnitude",
			em.tokenCount, em.highEntropyRun, meanEntropy, em.config.EntropyThreshold)
		return true
	}

	// Entropy shape check (ArXiv 2603.18940): monotonically increasing
	// entropy predicts reasoning failure better than magnitude alone.
	// 22pp accuracy gap between monotone and non-monotone chains.
	if em.isMonotoneIncreasing() {
		em.escalated = true
		meanEntropy := em.meanEntropy()
		shapeScore := em.shapeScore()
		log.Printf("ENTROPY_ESCALATE | token=%d shape_score=%.3f mean_entropy=%.3f trigger=shape_monotone",
			em.tokenCount, shapeScore, meanEntropy)
		return true
	}

	return false
}

// isMonotoneIncreasing checks if recent entropy values are predominantly
// increasing, indicating the model is progressively losing confidence.
// Based on ArXiv 2603.18940: entropy trajectory shape predicts accuracy.
func (em *EntropyMonitor) isMonotoneIncreasing() bool {
	window := em.config.ShapeWindow
	if window <= 0 || len(em.entropies) < window {
		return false
	}

	// Only check after MinTokensBeforeCheck
	if em.tokenCount < em.config.MinTokensBeforeCheck+window {
		return false
	}

	recent := em.entropies[len(em.entropies)-window:]
	increases := 0
	for i := 1; i < len(recent); i++ {
		if recent[i] > recent[i-1] {
			increases++
		}
	}

	return float64(increases)/float64(len(recent)-1) >= em.config.MonoThreshold
}

// shapeScore returns 0-1: fraction of entropy increases in the shape window.
// 0 = consistently decreasing (good), 1 = consistently increasing (bad).
func (em *EntropyMonitor) shapeScore() float64 {
	window := em.config.ShapeWindow
	if window <= 0 || len(em.entropies) < 3 {
		return 0
	}
	if len(em.entropies) < window {
		window = len(em.entropies)
	}

	recent := em.entropies[len(em.entropies)-window:]
	increases := 0
	for i := 1; i < len(recent); i++ {
		if recent[i] > recent[i-1] {
			increases++
		}
	}

	if len(recent) <= 1 {
		return 0
	}
	return float64(increases) / float64(len(recent)-1)
}

// EntropyStats contains summary statistics for logging and analysis.
type EntropyStats struct {
	TokenCount         int     `json:"token_count"`
	MeanEntropy        float64 `json:"mean_entropy"`
	MaxEntropy         float64 `json:"max_entropy"`
	Escalated          bool    `json:"escalated"`
	ShapeScore         float64 `json:"shape_score"`
	MonotoneIncreasing bool    `json:"monotone_increasing"`
}

// Stats returns summary statistics for logging.
func (em *EntropyMonitor) Stats() (tokenCount int, meanEntropy float64, maxEntropy float64, escalated bool) {
	em.mu.Lock()
	defer em.mu.Unlock()

	tokenCount = em.tokenCount
	escalated = em.escalated
	meanEntropy = em.meanEntropy()
	maxEntropy = em.maxEntropy()
	return
}

// FullStats returns comprehensive statistics including shape analysis.
func (em *EntropyMonitor) FullStats() EntropyStats {
	em.mu.Lock()
	defer em.mu.Unlock()

	return EntropyStats{
		TokenCount:         em.tokenCount,
		MeanEntropy:        em.meanEntropy(),
		MaxEntropy:         em.maxEntropy(),
		Escalated:          em.escalated,
		ShapeScore:         em.shapeScore(),
		MonotoneIncreasing: em.isMonotoneIncreasing(),
	}
}

// meanEntropy computes the mean entropy across all observed tokens. Caller holds lock.
func (em *EntropyMonitor) meanEntropy() float64 {
	if len(em.entropies) == 0 {
		return 0
	}
	sum := 0.0
	for _, e := range em.entropies {
		sum += e
	}
	return sum / float64(len(em.entropies))
}

// maxEntropy returns the maximum entropy observed. Caller holds lock.
func (em *EntropyMonitor) maxEntropy() float64 {
	max := 0.0
	for _, e := range em.entropies {
		if e > max {
			max = e
		}
	}
	return max
}
