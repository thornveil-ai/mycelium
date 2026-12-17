// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"math"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Temporal Confidence Trajectory Tracker
//
// Tracks confidence scores across conversation turns and detects failure
// patterns such as monotonic decay, cliff drops, and oscillation. All
// methods are safe for concurrent use.
// ---------------------------------------------------------------------------

// TrajectoryTracker maintains per-conversation confidence trajectories.
type TrajectoryTracker struct {
	mu           sync.RWMutex
	trajectories map[string]*Trajectory
	cfg          Config
}

// NewTrajectoryTracker creates a tracker with the given configuration.
func NewTrajectoryTracker(cfg Config) *TrajectoryTracker {
	if cfg.TrajectoryMaxPoints <= 0 {
		cfg.TrajectoryMaxPoints = 50
	}
	if cfg.CliffThreshold <= 0 {
		cfg.CliffThreshold = 0.30
	}
	if cfg.OscillationWindow <= 0 {
		cfg.OscillationWindow = 5
	}
	return &TrajectoryTracker{
		trajectories: make(map[string]*Trajectory),
		cfg:          cfg,
	}
}

// Record adds a new confidence observation for the given conversation.
// It computes the delta from the previous point, trims to the configured
// maximum number of points, and re-evaluates trajectory health/pattern.
func (tt *TrajectoryTracker) Record(conversationID string, score float64) {
	tt.mu.Lock()
	defer tt.mu.Unlock()

	t, ok := tt.trajectories[conversationID]
	if !ok {
		t = &Trajectory{
			ConversationID: conversationID,
			Points:         make([]TrajectoryPoint, 0, 16),
			Health:         1.0,
			Pattern:        PatternStable,
		}
		tt.trajectories[conversationID] = t
	}

	// Compute delta from previous point.
	var delta float64
	turn := 1
	if n := len(t.Points); n > 0 {
		prev := t.Points[n-1]
		delta = score - prev.Score
		turn = prev.TurnNumber + 1
	}

	t.Points = append(t.Points, TrajectoryPoint{
		TurnNumber: turn,
		Score:      score,
		Delta:      delta,
		Timestamp:  time.Now(),
	})

	// Trim oldest points when exceeding the cap.
	if len(t.Points) > tt.cfg.TrajectoryMaxPoints {
		excess := len(t.Points) - tt.cfg.TrajectoryMaxPoints
		t.Points = t.Points[excess:]
	}

	tt.computeHealth(t)
}

// Get returns a deep copy of the trajectory for the given conversation,
// or nil if none exists. The copy is safe to read without holding the lock.
func (tt *TrajectoryTracker) Get(conversationID string) *Trajectory {
	tt.mu.RLock()
	defer tt.mu.RUnlock()

	t, ok := tt.trajectories[conversationID]
	if !ok {
		return nil
	}

	// Return a copy so callers cannot mutate the internal state.
	cpy := &Trajectory{
		ConversationID: t.ConversationID,
		Health:         t.Health,
		Pattern:        t.Pattern,
		Points:         make([]TrajectoryPoint, len(t.Points)),
	}
	copy(cpy.Points, t.Points)
	return cpy
}

// Cleanup removes trajectories whose most recent point is older than maxAge.
func (tt *TrajectoryTracker) Cleanup(maxAge time.Duration) {
	cutoff := time.Now().Add(-maxAge)

	tt.mu.Lock()
	defer tt.mu.Unlock()

	for id, t := range tt.trajectories {
		if len(t.Points) == 0 {
			delete(tt.trajectories, id)
			continue
		}
		last := t.Points[len(t.Points)-1]
		if last.Timestamp.Before(cutoff) {
			delete(tt.trajectories, id)
		}
	}
}

// ---------------------------------------------------------------------------
// Pattern detection & health scoring
// ---------------------------------------------------------------------------

// computeHealth analyzes the trajectory and sets Health and Pattern.
// Must be called with tt.mu held (write lock).
func (tt *TrajectoryTracker) computeHealth(t *Trajectory) {
	n := len(t.Points)
	if n == 0 {
		t.Health = 1.0
		t.Pattern = PatternStable
		return
	}

	// Single point — not enough data to detect a pattern.
	if n == 1 {
		t.Health = 1.0
		t.Pattern = PatternStable
		return
	}

	// 1. Cliff detection — any single delta below the negative threshold.
	for i := 1; i < n; i++ {
		if t.Points[i].Delta < -tt.cfg.CliffThreshold {
			t.Pattern = PatternCliff
			t.Health = 0.1
			return
		}
	}

	// 2. Decay — monotonic decrease over last 3+ points.
	if n >= 3 && tt.isMonotonicDecrease(t.Points) {
		t.Pattern = PatternDecay
		t.Health = 0.3
		return
	}

	// 3. Oscillation — delta sign alternates 3+ times within the window.
	if tt.isOscillating(t.Points) {
		t.Pattern = PatternOscillate
		t.Health = 0.5
		return
	}

	// 4. Improve — monotonic increase over last 3+ points.
	if n >= 3 && tt.isMonotonicIncrease(t.Points) {
		t.Pattern = PatternImprove
		t.Health = 0.9
		return
	}

	// 5. Stable — std deviation of recent scores is small.
	if tt.isStable(t.Points) {
		t.Pattern = PatternStable
		t.Health = 1.0
		return
	}

	// Default: treat as stable with slightly reduced health.
	t.Pattern = PatternStable
	t.Health = 1.0
}

// isMonotonicDecrease checks if the last 3+ points are each strictly lower
// than their predecessor.
func (tt *TrajectoryTracker) isMonotonicDecrease(pts []TrajectoryPoint) bool {
	n := len(pts)
	count := minInt(n, tt.cfg.OscillationWindow)
	if count < 3 {
		return false
	}
	start := n - count
	for i := start + 1; i < n; i++ {
		if pts[i].Score >= pts[i-1].Score {
			return false
		}
	}
	return true
}

// isMonotonicIncrease checks if the last 3+ points are each strictly higher
// than their predecessor.
func (tt *TrajectoryTracker) isMonotonicIncrease(pts []TrajectoryPoint) bool {
	n := len(pts)
	count := minInt(n, tt.cfg.OscillationWindow)
	if count < 3 {
		return false
	}
	start := n - count
	for i := start + 1; i < n; i++ {
		if pts[i].Score <= pts[i-1].Score {
			return false
		}
	}
	return true
}

// isOscillating checks if the sign of delta alternates 3 or more times
// within the oscillation window.
func (tt *TrajectoryTracker) isOscillating(pts []TrajectoryPoint) bool {
	n := len(pts)
	window := minInt(n, tt.cfg.OscillationWindow)
	if window < 4 { // Need at least 4 points for 3 sign changes.
		return false
	}

	start := n - window
	alternations := 0
	var prevSign int

	for i := start; i < n; i++ {
		d := pts[i].Delta
		if d == 0 {
			continue
		}
		sign := 1
		if d < 0 {
			sign = -1
		}
		if prevSign != 0 && sign != prevSign {
			alternations++
		}
		prevSign = sign
	}
	return alternations >= 3
}

// isStable checks if the standard deviation of the most recent scores
// (within the oscillation window) is below 0.1.
func (tt *TrajectoryTracker) isStable(pts []TrajectoryPoint) bool {
	n := len(pts)
	window := minInt(n, tt.cfg.OscillationWindow)
	if window == 0 {
		return true
	}

	start := n - window
	scores := make([]float64, 0, window)
	for i := start; i < n; i++ {
		scores = append(scores, pts[i].Score)
	}
	return stdDev(scores) < 0.1
}

// ---------------------------------------------------------------------------
// Numeric helpers
// ---------------------------------------------------------------------------

// stdDev computes the population standard deviation of a slice.
func stdDev(vals []float64) float64 {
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

// minInt returns the smaller of two integers.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
