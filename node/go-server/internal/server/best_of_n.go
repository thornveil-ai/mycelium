// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"errors"
	"log"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jeranaias/mycelium/internal/ollama"
)

var errNoBackend = errors.New("no backend available")

// =============================================================================
// BEST-OF-N SAMPLING
// =============================================================================

// BestOfNConfig controls Best-of-N sampling behavior.
type BestOfNConfig struct {
	// N is the number of candidate responses to generate (2-5).
	N int
	// Temperature diversity: each candidate uses base_temp + i*TempStep.
	TempStep float64
	// Timeout per candidate generation.
	Timeout time.Duration
}

// DefaultBestOfNConfig returns reasonable defaults for Best-of-N.
func DefaultBestOfNConfig() BestOfNConfig {
	return BestOfNConfig{
		N:        3,
		TempStep: 0.15,
		Timeout:  60 * time.Second,
	}
}

// bestOfNCandidate holds a single candidate response with its score.
type bestOfNCandidate struct {
	Content string
	Score   float64
	Tokens  int
	Index   int
}

// handleBestOfN generates N candidate responses from the same model,
// scores each, and returns the best one as a non-streaming response.
// The best response is then streamed to the client word-by-word for UX.
func (s *Server) generateBestOfN(
	ctx context.Context,
	model string,
	messages []ollama.Message,
	baseTemp float64,
	config BestOfNConfig,
) (*bestOfNCandidate, error) {
	if config.N < 2 {
		config.N = 2
	}
	if config.N > 5 {
		config.N = 5
	}

	start := time.Now()
	candidates := make([]bestOfNCandidate, config.N)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error

	s.mu.RLock()
	backend := s.backend
	s.mu.RUnlock()

	if backend == nil {
		return nil, errNoBackend
	}

	for i := 0; i < config.N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			// Vary temperature for diversity
			temp := baseTemp + float64(idx)*config.TempStep
			if temp > 1.5 {
				temp = 1.5
			}
			if temp < 0.01 {
				temp = 0.01
			}

			genCtx, cancel := context.WithTimeout(ctx, config.Timeout)
			defer cancel()

			opts := &ollama.Options{
				Temperature: temp,
				NumCtx:      DefaultChatNumCtx,
			}

			resp, err := backend.ChatWithOptions(genCtx, model, messages, opts)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}

			content := resp.Message.Content
			score := scoreResponse(content)

			mu.Lock()
			candidates[idx] = bestOfNCandidate{
				Content: content,
				Score:   score,
				Tokens:  resp.EvalCount,
				Index:   idx,
			}
			mu.Unlock()
		}(i)
	}

	wg.Wait()
	elapsed := time.Since(start)

	// Find the best candidate (highest score)
	var best *bestOfNCandidate
	for i := range candidates {
		if candidates[i].Content == "" {
			continue
		}
		if best == nil || candidates[i].Score > best.Score {
			best = &candidates[i]
		}
	}

	if best == nil {
		return nil, firstErr
	}

	log.Printf("BEST_OF_N | n=%d best_idx=%d best_score=%.3f elapsed=%dms temps=[%.2f..%.2f]",
		config.N, best.Index, best.Score, elapsed.Milliseconds(),
		baseTemp, baseTemp+float64(config.N-1)*config.TempStep)

	return best, nil
}

// scoreResponse produces a quality score for a response using heuristics.
// Returns a score between 0.0 and 1.0.
func scoreResponse(content string) float64 {
	if content == "" {
		return 0.0
	}

	var score float64

	// 1. Length score: prefer substantive responses, penalize very short or very long
	charCount := utf8.RuneCountInString(content)
	switch {
	case charCount < 10:
		score += 0.05
	case charCount < 50:
		score += 0.15
	case charCount < 200:
		score += 0.20
	case charCount < 1000:
		score += 0.25 // sweet spot
	case charCount < 3000:
		score += 0.20
	default:
		score += 0.15 // too long may be rambling
	}

	// 2. Structure score: presence of formatting signals quality
	lower := strings.ToLower(content)
	if strings.Contains(content, "```") {
		score += 0.10 // code blocks
	}
	if strings.Contains(content, "\n\n") {
		score += 0.05 // paragraph breaks
	}
	if strings.Contains(content, "- ") || strings.Contains(content, "* ") {
		score += 0.05 // bullet points
	}
	if strings.Contains(content, "1.") || strings.Contains(content, "2.") {
		score += 0.05 // numbered lists
	}

	// 3. Hedging penalty: excessive uncertainty markers
	hedgeWords := []string{
		"i'm not sure", "i think maybe", "it's possible that",
		"i don't know", "i cannot", "i'm unable",
	}
	hedgeCount := 0
	for _, h := range hedgeWords {
		if strings.Contains(lower, h) {
			hedgeCount++
		}
	}
	score -= float64(hedgeCount) * 0.05

	// 4. Repetition penalty: detect repeated phrases
	sentences := strings.Split(content, ".")
	if len(sentences) > 3 {
		seen := make(map[string]int)
		for _, s := range sentences {
			s = strings.TrimSpace(s)
			if len(s) > 20 {
				seen[s]++
			}
		}
		for _, count := range seen {
			if count > 1 {
				score -= 0.10 * float64(count-1)
			}
		}
	}

	// 5. Coherence: first-person consistency
	if strings.Contains(lower, "i ") || strings.Contains(lower, "i'm") {
		score += 0.05
	}

	// Clamp to [0, 1]
	return math.Max(0.0, math.Min(1.0, score))
}
