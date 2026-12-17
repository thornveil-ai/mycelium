// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"math"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Hesitation Metrics Collector
//
// Accumulates timing and linguistic signals during streaming inference to
// detect hedging, self-correction, and irregular generation patterns. The
// normalised hesitation index (0.0 = maximum hesitation, 1.0 = no
// hesitation) feeds into the adaptive fusion network as one of the seven
// confidence signals.
//
// All methods are safe for concurrent use.
// ---------------------------------------------------------------------------

// HesitationCollector gathers timing and content data from streamed chunks
// and produces a finalized HesitationMetrics snapshot.
type HesitationCollector struct {
	mu sync.Mutex

	// Timing
	startTime      time.Time
	firstTokenTime time.Time
	chunkTimes     []time.Time
	chunkSizes     []int // token count per chunk
	totalTokens    int

	// Content
	selfCorrections int
	hedgingWords    int
}

// hedgingPhrases are linguistic markers of uncertainty.
var hedgingPhrases = []string{
	"i think",
	"perhaps",
	"maybe",
	"possibly",
	"might be",
	"i believe",
	"i'm not sure",
	"it seems",
	"approximately",
}

// selfCorrectionPhrases indicate the model is revising its own output.
var selfCorrectionPhrases = []string{
	"actually",
	"let me correct",
	"i apologize",
	"i was wrong",
	"wait,",
	"correction:",
}

// NewHesitationCollector creates a collector with the clock started at
// the current instant.
func NewHesitationCollector() *HesitationCollector {
	return &HesitationCollector{
		startTime:  time.Now(),
		chunkTimes: make([]time.Time, 0, 64),
		chunkSizes: make([]int, 0, 64),
	}
}

// RecordFirstToken records the timestamp of the first token arrival.
// Calling this more than once is a no-op after the first invocation.
func (hc *HesitationCollector) RecordFirstToken(ts time.Time) {
	hc.mu.Lock()
	defer hc.mu.Unlock()

	if hc.firstTokenTime.IsZero() {
		hc.firstTokenTime = ts
	}
}

// RecordChunk records a chunk's arrival time and its token count.
func (hc *HesitationCollector) RecordChunk(ts time.Time, tokenCount int) {
	hc.mu.Lock()
	defer hc.mu.Unlock()

	hc.chunkTimes = append(hc.chunkTimes, ts)
	hc.chunkSizes = append(hc.chunkSizes, tokenCount)
	hc.totalTokens += tokenCount
}

// RecordContent scans content for hedging language and self-correction
// patterns. It is safe to call multiple times (e.g., once per chunk).
func (hc *HesitationCollector) RecordContent(content string) {
	lower := strings.ToLower(content)

	hc.mu.Lock()
	defer hc.mu.Unlock()

	for _, phrase := range hedgingPhrases {
		hc.hedgingWords += strings.Count(lower, phrase)
	}
	for _, phrase := range selfCorrectionPhrases {
		hc.selfCorrections += strings.Count(lower, phrase)
	}
}

// Finalize computes the full HesitationMetrics from the accumulated data.
// After Finalize is called the collector should be considered consumed.
func (hc *HesitationCollector) Finalize() *HesitationMetrics {
	hc.mu.Lock()
	defer hc.mu.Unlock()

	m := &HesitationMetrics{
		SelfCorrectionCount: hc.selfCorrections,
		HedgingCount:        hc.hedgingWords,
		ReasoningPathLength: hc.totalTokens,
	}

	// --- Time to first token ---
	if !hc.firstTokenTime.IsZero() {
		m.TimeToFirstTokenMs = hc.firstTokenTime.Sub(hc.startTime).Milliseconds()
	}

	// --- Inter-chunk timing ---
	if len(hc.chunkTimes) > 1 {
		intervals := make([]float64, 0, len(hc.chunkTimes)-1)
		for i := 1; i < len(hc.chunkTimes); i++ {
			dt := hc.chunkTimes[i].Sub(hc.chunkTimes[i-1]).Seconds() * 1000 // ms
			intervals = append(intervals, dt)
		}
		m.MeanInterTokenMs = meanFloatHes(intervals)
		m.InterTokenVariance = varianceFloat(intervals)
	}

	// --- Chunk size variance ---
	if len(hc.chunkSizes) > 0 {
		sizes := make([]float64, len(hc.chunkSizes))
		for i, s := range hc.chunkSizes {
			sizes[i] = float64(s)
		}
		m.ChunkSizeVariance = varianceFloat(sizes)
	}

	// --- Normalised hesitation index ---
	m.Index = hc.computeIndex(m)

	return m
}

// computeIndex derives the 0.0–1.0 hesitation index.
//
//	Start at 1.0 (no hesitation = high confidence).
//	Subtract penalties for hedging, self-correction, TTFT, and ITL variance.
//	Clamp to [0.0, 1.0].
func (hc *HesitationCollector) computeIndex(m *HesitationMetrics) float64 {
	idx := 1.0

	// Hedging penalty: -0.05 per hedging word, max -0.3.
	hedgePenalty := float64(m.HedgingCount) * 0.05
	if hedgePenalty > 0.3 {
		hedgePenalty = 0.3
	}
	idx -= hedgePenalty

	// Self-correction penalty: -0.1 per self-correction, max -0.3.
	corrPenalty := float64(m.SelfCorrectionCount) * 0.1
	if corrPenalty > 0.3 {
		corrPenalty = 0.3
	}
	idx -= corrPenalty

	// TTFT penalty.
	ttft := m.TimeToFirstTokenMs
	if ttft > 5000 {
		idx -= 0.2
	} else if ttft > 2000 {
		idx -= 0.1
	}

	// Inter-token latency variance penalty: high variance is a sign of
	// uneven generation confidence. Normalise the variance against a
	// reference value (10000 ms^2) and subtract up to 0.1.
	if m.InterTokenVariance > 0 {
		normVar := m.InterTokenVariance / 10000.0
		if normVar > 1.0 {
			normVar = 1.0
		}
		idx -= normVar * 0.1
	}

	// Clamp.
	idx = math.Max(0.0, math.Min(1.0, idx))

	return idx
}

// ---------------------------------------------------------------------------
// Local numeric helpers (unexported; avoid collision with other files)
// ---------------------------------------------------------------------------

// meanFloatHes returns the arithmetic mean of a float64 slice.
func meanFloatHes(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var s float64
	for _, v := range vals {
		s += v
	}
	return s / float64(len(vals))
}

// varianceFloat returns the population variance of a float64 slice.
func varianceFloat(vals []float64) float64 {
	n := float64(len(vals))
	if n == 0 {
		return 0
	}
	mean := meanFloatHes(vals)
	var sum float64
	for _, v := range vals {
		d := v - mean
		sum += d * d
	}
	return sum / n
}
