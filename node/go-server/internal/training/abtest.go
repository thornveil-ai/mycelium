// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"math/rand/v2"
	"sync"
	"time"
)

// =============================================================================
// A/B TESTING
// =============================================================================

// ABTest defines an active A/B experiment between two models.
type ABTest struct {
	ID        string    `json:"id"`
	ModelA    string    `json:"model_a"`    // control (base)
	ModelB    string    `json:"model_b"`    // treatment (fine-tuned)
	SplitPct  int       `json:"split_pct"`  // % of traffic to model B (0-100)
	CreatedAt time.Time `json:"created_at"`
	Requests  ABStats   `json:"requests"`
}

// ABStats tracks per-model request and feedback counts.
type ABStats struct {
	CountA    int `json:"count_a"`
	CountB    int `json:"count_b"`
	UpvotesA  int `json:"upvotes_a"`
	UpvotesB  int `json:"upvotes_b"`
	DownvotesA int `json:"downvotes_a"`
	DownvotesB int `json:"downvotes_b"`
}

// WinRate returns the positive feedback rate for each model.
func (s ABStats) WinRate() (rateA, rateB float64) {
	totalA := s.UpvotesA + s.DownvotesA
	totalB := s.UpvotesB + s.DownvotesB
	if totalA > 0 {
		rateA = float64(s.UpvotesA) / float64(totalA)
	}
	if totalB > 0 {
		rateB = float64(s.UpvotesB) / float64(totalB)
	}
	return
}

// ABManager manages A/B test experiments.
type ABManager struct {
	mu     sync.Mutex
	active *ABTest
	history []*ABTest
}

// NewABManager creates a new A/B test manager.
func NewABManager() *ABManager {
	return &ABManager{}
}

// Configure sets up a new A/B test. Replaces any existing test.
func (m *ABManager) Configure(modelA, modelB string, splitPct int) *ABTest {
	m.mu.Lock()
	defer m.mu.Unlock()

	if splitPct < 0 {
		splitPct = 0
	} else if splitPct > 100 {
		splitPct = 100
	}

	// Archive current test if exists
	if m.active != nil {
		m.history = append(m.history, m.active)
	}

	m.active = &ABTest{
		ID:        "ab-" + time.Now().Format("20060102-150405"),
		ModelA:    modelA,
		ModelB:    modelB,
		SplitPct:  splitPct,
		CreatedAt: time.Now(),
	}
	return m.active
}

// SelectModel returns which model to use for a request based on the split.
// Returns ("", false) if no A/B test is active.
func (m *ABManager) SelectModel() (model string, isB bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active == nil {
		return "", false
	}

	useB := rand.IntN(100) < m.active.SplitPct
	if useB {
		m.active.Requests.CountB++
		return m.active.ModelB, true
	}
	m.active.Requests.CountA++
	return m.active.ModelA, false
}

// RecordFeedback records a positive or negative feedback for a model.
func (m *ABManager) RecordFeedback(model string, positive bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active == nil {
		return
	}

	if model == m.active.ModelA {
		if positive {
			m.active.Requests.UpvotesA++
		} else {
			m.active.Requests.DownvotesA++
		}
	} else if model == m.active.ModelB {
		if positive {
			m.active.Requests.UpvotesB++
		} else {
			m.active.Requests.DownvotesB++
		}
	}
}

// Active returns the current A/B test, or nil.
func (m *ABManager) Active() *ABTest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// Status returns the active test with computed win rates.
func (m *ABManager) Status() map[string]interface{} {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active == nil {
		return map[string]interface{}{
			"active": false,
		}
	}

	rateA, rateB := m.active.Requests.WinRate()
	return map[string]interface{}{
		"active":     true,
		"test":       m.active,
		"win_rate_a": rateA,
		"win_rate_b": rateB,
	}
}

// Promote ends the A/B test and returns the winning model name.
func (m *ABManager) Promote() (winner string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active == nil {
		return ""
	}

	rateA, rateB := m.active.Requests.WinRate()
	if rateB > rateA {
		winner = m.active.ModelB
	} else {
		winner = m.active.ModelA
	}

	m.history = append(m.history, m.active)
	m.active = nil
	return winner
}

// History returns past A/B tests.
func (m *ABManager) History() []*ABTest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.history
}
