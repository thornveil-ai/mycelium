// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package confidence

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Mock LLMClient
// ---------------------------------------------------------------------------

// MockLLMClient implements LLMClient for testing.
type MockLLMClient struct {
	ChatFunc       func(ctx context.Context, model string, messages []Message) (string, error)
	EmbeddingsFunc func(ctx context.Context, model string, texts []string) ([][]float64, error)
}

func (m *MockLLMClient) Chat(ctx context.Context, model string, messages []Message) (string, error) {
	if m.ChatFunc != nil {
		return m.ChatFunc(ctx, model, messages)
	}
	return "", fmt.Errorf("ChatFunc not set")
}

func (m *MockLLMClient) Embeddings(ctx context.Context, model string, texts []string) ([][]float64, error) {
	if m.EmbeddingsFunc != nil {
		return m.EmbeddingsFunc(ctx, model, texts)
	}
	return nil, fmt.Errorf("EmbeddingsFunc not set")
}

// ---------------------------------------------------------------------------
// Deterministic embedding helper
// ---------------------------------------------------------------------------

// deterministicEmbedding returns a simple hash-based deterministic embedding
// for testing. The result is normalized to unit length.
func deterministicEmbedding(text string) []float64 {
	vec := make([]float64, 8)
	for i, ch := range text {
		vec[i%8] += float64(ch) / 1000.0
	}
	// Normalize.
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	if norm > 0 {
		for i := range vec {
			vec[i] /= norm
		}
	}
	return vec
}

// approxEqual returns true when a and b are within tolerance.
func approxEqual(a, b, tolerance float64) bool {
	return math.Abs(a-b) <= tolerance
}

// =========================================================================
// 1. TrajectoryTracker tests
// =========================================================================

func TestTrajectoryRecord_BasicRecording(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	tt.Record("conv-1", 0.8)
	tt.Record("conv-1", 0.7)
	tt.Record("conv-1", 0.9)

	traj := tt.Get("conv-1")
	if traj == nil {
		t.Fatal("expected trajectory, got nil")
	}
	if len(traj.Points) != 3 {
		t.Fatalf("expected 3 points, got %d", len(traj.Points))
	}
	if traj.Points[0].Score != 0.8 {
		t.Errorf("point[0].Score = %f, want 0.8", traj.Points[0].Score)
	}
	if traj.Points[1].Score != 0.7 {
		t.Errorf("point[1].Score = %f, want 0.7", traj.Points[1].Score)
	}
	if traj.Points[2].Score != 0.9 {
		t.Errorf("point[2].Score = %f, want 0.9", traj.Points[2].Score)
	}
}

func TestTrajectoryRecord_StablePattern(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	scores := []float64{0.80, 0.81, 0.79, 0.80, 0.82}
	for _, s := range scores {
		tt.Record("conv-stable", s)
	}

	traj := tt.Get("conv-stable")
	if traj == nil {
		t.Fatal("expected trajectory, got nil")
	}
	if traj.Pattern != PatternStable {
		t.Errorf("pattern = %q, want %q", traj.Pattern, PatternStable)
	}
	if traj.Health != 1.0 {
		t.Errorf("health = %f, want 1.0", traj.Health)
	}
}

func TestTrajectoryRecord_DecayPattern(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	scores := []float64{0.9, 0.8, 0.7, 0.6, 0.5}
	for _, s := range scores {
		tt.Record("conv-decay", s)
	}

	traj := tt.Get("conv-decay")
	if traj == nil {
		t.Fatal("expected trajectory, got nil")
	}
	if traj.Pattern != PatternDecay {
		t.Errorf("pattern = %q, want %q", traj.Pattern, PatternDecay)
	}
	if traj.Health != 0.3 {
		t.Errorf("health = %f, want 0.3", traj.Health)
	}
}

func TestTrajectoryRecord_CliffPattern(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	// A sudden drop of 0.6 exceeds the default CliffThreshold of 0.30.
	scores := []float64{0.9, 0.9, 0.3}
	for _, s := range scores {
		tt.Record("conv-cliff", s)
	}

	traj := tt.Get("conv-cliff")
	if traj == nil {
		t.Fatal("expected trajectory, got nil")
	}
	if traj.Pattern != PatternCliff {
		t.Errorf("pattern = %q, want %q", traj.Pattern, PatternCliff)
	}
	if traj.Health != 0.1 {
		t.Errorf("health = %f, want 0.1", traj.Health)
	}
}

func TestTrajectoryRecord_OscillatePattern(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	// Use oscillations that stay within the cliff threshold (0.30) per step
	// so the cliff detector does not fire first. Deltas alternate sign with
	// magnitude 0.2, giving 4 sign changes across 5 points.
	scores := []float64{0.7, 0.5, 0.7, 0.5, 0.7}
	for _, s := range scores {
		tt.Record("conv-osc", s)
	}

	traj := tt.Get("conv-osc")
	if traj == nil {
		t.Fatal("expected trajectory, got nil")
	}
	if traj.Pattern != PatternOscillate {
		t.Errorf("pattern = %q, want %q", traj.Pattern, PatternOscillate)
	}
	if traj.Health != 0.5 {
		t.Errorf("health = %f, want 0.5", traj.Health)
	}
}

func TestTrajectoryGet_ReturnsNilForUnknown(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	traj := tt.Get("nonexistent-conv")
	if traj != nil {
		t.Errorf("expected nil for unknown conversation, got %+v", traj)
	}
}

func TestTrajectoryCleanup(t *testing.T) {
	cfg := DefaultConfig()
	tt := NewTrajectoryTracker(cfg)

	tt.Record("conv-old", 0.8)

	// Give time for the point to be "old enough".
	time.Sleep(20 * time.Millisecond)

	// Cleanup with a very short maxAge so that the trajectory is removed.
	tt.Cleanup(10 * time.Millisecond)

	traj := tt.Get("conv-old")
	if traj != nil {
		t.Errorf("expected nil after cleanup, got %+v", traj)
	}
}

// =========================================================================
// 2. ClaimAnalyzer tests
// =========================================================================

func TestClaimAnalyze_BasicClaims(t *testing.T) {
	callCount := 0
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			callCount++
			switch {
			case callCount == 1:
				// Decomposition response.
				return `[{"id":"c1","text":"claim one"},{"id":"c2","text":"claim two"},{"id":"c3","text":"claim three"}]`, nil
			case callCount == 2:
				// Dependency response: no dependencies.
				return `[]`, nil
			default:
				return "", fmt.Errorf("unexpected call %d", callCount)
			}
		},
		EmbeddingsFunc: func(ctx context.Context, model string, texts []string) ([][]float64, error) {
			result := make([][]float64, len(texts))
			for i, txt := range texts {
				result[i] = deterministicEmbedding(txt)
			}
			return result, nil
		},
	}

	ca := NewClaimAnalyzer(mock, DefaultConfig())
	ctx := context.Background()

	graph, err := ca.Analyze(ctx, "The sky is blue. Water is wet. Fire is hot.", nil)
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if graph == nil {
		t.Fatal("expected graph, got nil")
	}
	if len(graph.Claims) != 3 {
		t.Errorf("expected 3 claims, got %d", len(graph.Claims))
	}
}

func TestClaimAnalyze_DependencyPropagation(t *testing.T) {
	callCount := 0
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			callCount++
			switch {
			case callCount == 1:
				// Decomposition: 2 claims.
				return `[{"id":"c1","text":"premise"},{"id":"c2","text":"conclusion"}]`, nil
			case callCount == 2:
				// c2 depends on c1.
				return `[{"claim":"c2","depends_on":["c1"]}]`, nil
			default:
				return "", fmt.Errorf("unexpected call %d", callCount)
			}
		},
		EmbeddingsFunc: func(ctx context.Context, model string, texts []string) ([][]float64, error) {
			// Not used for raw confidence when ragDocs is nil.
			result := make([][]float64, len(texts))
			for i, txt := range texts {
				result[i] = deterministicEmbedding(txt)
			}
			return result, nil
		},
	}

	ca := NewClaimAnalyzer(mock, DefaultConfig())
	ctx := context.Background()

	// Provide RAG docs so embeddings are used for grounding.
	ragDocs := []RAGDocument{
		{Content: "premise supporting text", Source: "doc1", Similarity: 0.9},
	}

	graph, err := ca.Analyze(ctx, "premise. conclusion.", ragDocs)
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if graph == nil {
		t.Fatal("expected graph, got nil")
	}

	c1 := graph.Claims["c1"]
	c2 := graph.Claims["c2"]
	if c1 == nil || c2 == nil {
		t.Fatal("expected both claims to exist in graph")
	}

	// c2.EffConfidence should equal c2.RawConfidence * c1.EffConfidence.
	// c1 is a root so c1.EffConfidence == c1.RawConfidence.
	expected := c2.RawConfidence * c1.EffConfidence
	if !approxEqual(c2.EffConfidence, expected, 0.001) {
		t.Errorf("c2 EffConfidence = %f, want %f (c2.raw=%f * c1.eff=%f)",
			c2.EffConfidence, expected, c2.RawConfidence, c1.EffConfidence)
	}
}

func TestClaimAnalyze_EmptyResponse(t *testing.T) {
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			// Return empty claims list.
			return `[]`, nil
		},
	}

	ca := NewClaimAnalyzer(mock, DefaultConfig())
	ctx := context.Background()

	graph, err := ca.Analyze(ctx, "", nil)
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if graph == nil {
		t.Fatal("expected graph, got nil")
	}
	if len(graph.Claims) != 0 {
		t.Errorf("expected 0 claims, got %d", len(graph.Claims))
	}
	if graph.MinLeafConf != 0.5 {
		t.Errorf("MinLeafConf = %f, want 0.5", graph.MinLeafConf)
	}
}

// =========================================================================
// 3. PerturbationTester tests
// =========================================================================

func TestPerturbation_StableConfidence(t *testing.T) {
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			content := messages[len(messages)-1].Content
			// Perturbation generation: return a simple paraphrase.
			if len(content) > 0 && content[0] == 'R' {
				return "Rephrased question", nil
			}
			if len(content) > 0 && content[0] == 'A' {
				return "Add misleading premise question", nil
			}
			if len(content) > 0 && content[0:6] == "Remove" {
				return "Simplified question", nil
			}
			// For confidence estimation, always return high confidence.
			if len(content) > 20 && content[:20] == "You were asked:" {
				return "0.85", nil
			}
			// Default answer for perturbed queries.
			return "consistent answer", nil
		},
		EmbeddingsFunc: func(ctx context.Context, model string, texts []string) ([][]float64, error) {
			// Return very similar embeddings so divergence is not detected.
			base := deterministicEmbedding("consistent answer")
			result := make([][]float64, len(texts))
			for i := range texts {
				result[i] = make([]float64, len(base))
				copy(result[i], base)
			}
			return result, nil
		},
	}

	cfg := DefaultConfig()
	cfg.PerturbationCount = 3
	pt := NewPerturbationTester(mock, cfg)
	ctx := context.Background()

	pri, _, err := pt.Test(ctx, "What is 2+2?", "4", "test-model")
	if err != nil {
		t.Fatalf("Test returned error: %v", err)
	}

	// All perturbations return similar confidence, so PRI should be near 1.0.
	if pri < 0.8 {
		t.Errorf("PRI = %f, want >= 0.8 for stable confidence", pri)
	}
}

func TestPerturbation_UnstableConfidence(t *testing.T) {
	var callIdx int64
	// Wildly different confidence values for each perturbation estimate.
	confValues := []string{"0.1", "0.9", "0.2", "0.8", "0.15", "0.95"}
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			content := messages[len(messages)-1].Content
			// Perturbation generation prompts start with "Rephrase", "Remove", or "Add".
			if len(content) > 5 {
				first := content[:5]
				if first == "Rephr" || first == "Remov" || first == "Add a" {
					return "some perturbed question", nil
				}
			}
			// Confidence estimation (starts with "You were asked:").
			if len(content) > 15 && content[:15] == "You were asked:" {
				idx := atomic.AddInt64(&callIdx, 1) - 1
				return confValues[idx%int64(len(confValues))], nil
			}
			// Default: answer to perturbed query.
			return "some answer", nil
		},
		EmbeddingsFunc: func(ctx context.Context, model string, texts []string) ([][]float64, error) {
			result := make([][]float64, len(texts))
			for i, txt := range texts {
				result[i] = deterministicEmbedding(txt)
			}
			return result, nil
		},
	}

	cfg := DefaultConfig()
	cfg.PerturbationCount = 4
	pt := NewPerturbationTester(mock, cfg)
	ctx := context.Background()

	pri, _, err := pt.Test(ctx, "obscure trivia question", "some answer", "test-model")
	if err != nil {
		t.Fatalf("Test returned error: %v", err)
	}

	// With wildly different confidence values, PRI should be low.
	if pri > 0.6 {
		t.Errorf("PRI = %f, want <= 0.6 for unstable confidence", pri)
	}
}

// =========================================================================
// 4. DeltaAnalyzer tests
// =========================================================================

func TestPreConfidence_ParsesFloat(t *testing.T) {
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			return "0.75", nil
		},
	}

	da := NewDeltaAnalyzer(mock)
	ctx := context.Background()

	val, err := da.PreConfidence(ctx, "test query", "test-model")
	if err != nil {
		t.Fatalf("PreConfidence returned error: %v", err)
	}
	if !approxEqual(val, 0.75, 0.001) {
		t.Errorf("val = %f, want 0.75", val)
	}
}

func TestPreConfidence_ParsesNoisyFloat(t *testing.T) {
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			return "I'd say about 0.6", nil
		},
	}

	da := NewDeltaAnalyzer(mock)
	ctx := context.Background()

	val, err := da.PreConfidence(ctx, "test query", "test-model")
	if err != nil {
		t.Fatalf("PreConfidence returned error: %v", err)
	}
	if !approxEqual(val, 0.6, 0.05) {
		t.Errorf("val = %f, want ~0.6", val)
	}
}

func TestComputeDelta_Confabulation(t *testing.T) {
	delta, diagnosis := ComputeDelta(0.3, 0.8)
	if diagnosis != "possible_confabulation" {
		t.Errorf("diagnosis = %q, want %q", diagnosis, "possible_confabulation")
	}
	if !approxEqual(delta, 0.5, 0.001) {
		t.Errorf("delta = %f, want 0.5", delta)
	}
}

func TestComputeDelta_FactualError(t *testing.T) {
	delta, diagnosis := ComputeDelta(0.9, 0.4)
	if diagnosis != "factual_error" {
		t.Errorf("diagnosis = %q, want %q", diagnosis, "factual_error")
	}
	if !approxEqual(delta, -0.5, 0.001) {
		t.Errorf("delta = %f, want -0.5", delta)
	}
}

func TestComputeDelta_Stable(t *testing.T) {
	_, diagnosis := ComputeDelta(0.7, 0.75)
	if diagnosis != "stable" {
		t.Errorf("diagnosis = %q, want %q", diagnosis, "stable")
	}
}

// =========================================================================
// 5. HesitationCollector tests
// =========================================================================

func TestHesitation_NoHedging(t *testing.T) {
	hc := NewHesitationCollector()

	now := time.Now()
	hc.RecordFirstToken(now.Add(100 * time.Millisecond))
	hc.RecordChunk(now.Add(100*time.Millisecond), 5)
	hc.RecordChunk(now.Add(200*time.Millisecond), 5)
	hc.RecordChunk(now.Add(300*time.Millisecond), 5)

	// Clean content with no hedging or self-correction markers.
	hc.RecordContent("The capital of France is Paris. It has a population of approximately 2 million.")

	metrics := hc.Finalize()

	// "approximately" is a hedging word, so account for that one hit.
	// But with only 1 hedging word, penalty is 0.05, so index should be ~0.95.
	if metrics.Index < 0.85 {
		t.Errorf("index = %f, want >= 0.85 for mostly clean content", metrics.Index)
	}
}

func TestHesitation_HeavyHedging(t *testing.T) {
	hc := NewHesitationCollector()

	now := time.Now()
	hc.RecordFirstToken(now.Add(100 * time.Millisecond))
	hc.RecordChunk(now.Add(100*time.Millisecond), 10)
	hc.RecordChunk(now.Add(200*time.Millisecond), 10)

	// Content loaded with hedging markers.
	hc.RecordContent("I think maybe perhaps it seems like it might be possibly something. I believe I'm not sure.")

	metrics := hc.Finalize()

	// Lots of hedging should reduce the index significantly.
	if metrics.Index > 0.85 {
		t.Errorf("index = %f, want < 0.85 for heavy hedging", metrics.Index)
	}
	if metrics.HedgingCount < 3 {
		t.Errorf("HedgingCount = %d, want >= 3", metrics.HedgingCount)
	}
}

// =========================================================================
// 6. GatingFusion tests
// =========================================================================

func TestFusion_FactualDomain(t *testing.T) {
	cfg := DefaultConfig()
	gf := NewGatingFusion(cfg)

	signals := []Signal{
		{Name: "rag_grounding", Value: 0.9},
		{Name: "claim_graph", Value: 0.8},
		{Name: "self_consistency", Value: 0.7},
		{Name: "logprob_entropy", Value: 0.7},
		{Name: "perturbation", Value: 0.7},
		{Name: "pre_post_delta", Value: 0.7},
		{Name: "hesitation", Value: 0.7},
	}

	_, fused := gf.Fuse(signals, "factual", "factual")

	// In the factual domain, rag_grounding should have the highest weight.
	var ragWeight, claimWeight float64
	for _, s := range fused {
		switch s.Name {
		case "rag_grounding":
			ragWeight = s.Weight
		case "claim_graph":
			claimWeight = s.Weight
		}
	}

	if ragWeight < claimWeight {
		t.Errorf("factual domain: rag_grounding weight (%f) should be >= claim_graph weight (%f)",
			ragWeight, claimWeight)
	}
	if ragWeight != 0.25 {
		t.Errorf("factual domain: rag_grounding weight = %f, want 0.25", ragWeight)
	}
}

func TestFusion_CodeDomain(t *testing.T) {
	cfg := DefaultConfig()
	gf := NewGatingFusion(cfg)

	signals := []Signal{
		{Name: "rag_grounding", Value: 0.7},
		{Name: "claim_graph", Value: 0.9},
		{Name: "self_consistency", Value: 0.9},
		{Name: "logprob_entropy", Value: 0.7},
		{Name: "perturbation", Value: 0.7},
		{Name: "pre_post_delta", Value: 0.7},
		{Name: "hesitation", Value: 0.7},
	}

	_, fused := gf.Fuse(signals, "code", "code")

	var claimWeight, selfConsWeight, ragWeight float64
	for _, s := range fused {
		switch s.Name {
		case "claim_graph":
			claimWeight = s.Weight
		case "self_consistency":
			selfConsWeight = s.Weight
		case "rag_grounding":
			ragWeight = s.Weight
		}
	}

	// In code domain, claim_graph and self_consistency should get higher weight.
	if claimWeight < ragWeight {
		t.Errorf("code domain: claim_graph weight (%f) should be >= rag_grounding weight (%f)",
			claimWeight, ragWeight)
	}
	if selfConsWeight < ragWeight {
		t.Errorf("code domain: self_consistency weight (%f) should be >= rag_grounding weight (%f)",
			selfConsWeight, ragWeight)
	}
	if claimWeight != 0.22 {
		t.Errorf("code domain: claim_graph weight = %f, want 0.22", claimWeight)
	}
	if selfConsWeight != 0.20 {
		t.Errorf("code domain: self_consistency weight = %f, want 0.20", selfConsWeight)
	}
}

func TestFusion_MetaUncertaintyPenalty(t *testing.T) {
	cfg := DefaultConfig()
	gf := NewGatingFusion(cfg)

	// Signals with high disagreement (std dev > 0.3).
	disagreeing := []Signal{
		{Name: "rag_grounding", Value: 0.1},
		{Name: "claim_graph", Value: 0.9},
		{Name: "self_consistency", Value: 0.1},
		{Name: "logprob_entropy", Value: 0.9},
		{Name: "perturbation", Value: 0.1},
		{Name: "pre_post_delta", Value: 0.9},
		{Name: "hesitation", Value: 0.1},
	}

	// Signals with agreement (std dev <= 0.3).
	agreeing := []Signal{
		{Name: "rag_grounding", Value: 0.7},
		{Name: "claim_graph", Value: 0.7},
		{Name: "self_consistency", Value: 0.7},
		{Name: "logprob_entropy", Value: 0.7},
		{Name: "perturbation", Value: 0.7},
		{Name: "pre_post_delta", Value: 0.7},
		{Name: "hesitation", Value: 0.7},
	}

	scoreDisagree, _ := gf.Fuse(disagreeing, "factual", "factual")
	scoreAgree, _ := gf.Fuse(agreeing, "factual", "factual")

	// With uniform 0.7 values and no penalty, the fused score would be 0.7.
	// With the disagreeing signals, the weighted average is 0.5, but the
	// 10% penalty should reduce it further.

	// The agreeing signals should produce a higher fused score than the
	// disagreeing ones even beyond the raw average difference, because of
	// the meta-uncertainty penalty.
	if !approxEqual(scoreAgree, 0.7, 0.001) {
		t.Errorf("agreeing score = %f, want ~0.7", scoreAgree)
	}

	// Compute what the weighted average would be without penalty.
	vals := []float64{0.1, 0.9, 0.1, 0.9, 0.1, 0.9, 0.1}
	sd := stdDevFloat(vals)
	if sd <= 0.3 {
		t.Fatalf("expected std dev > 0.3 for disagreeing signals, got %f", sd)
	}

	// The disagreeing score should have been penalized by 10%.
	// Weighted average is ~0.5, so penalized to ~0.45.
	expectedApprox := 0.5 * 0.9
	if !approxEqual(scoreDisagree, expectedApprox, 0.1) {
		t.Logf("scoreDisagree = %f (expected roughly %f after 10%% penalty)", scoreDisagree, expectedApprox)
	}

	// Core assertion: penalty reduces the score.
	if scoreDisagree >= 0.5 {
		t.Errorf("meta-uncertainty penalty should reduce score below 0.5, got %f", scoreDisagree)
	}
}

// =========================================================================
// 7. Full Module integration test
// =========================================================================

func TestModule_FullPipeline(t *testing.T) {
	chatCallCount := 0
	mock := &MockLLMClient{
		ChatFunc: func(ctx context.Context, model string, messages []Message) (string, error) {
			chatCallCount++
			content := messages[len(messages)-1].Content

			// Pre-confidence estimation.
			if len(content) > 30 && content[:30] == "On a scale of 0.0 to 1.0, how" {
				return "0.70", nil
			}

			// Logprob entropy proxy.
			if len(content) > 20 && content[:20] == "Rate your certainty" {
				return `[{"statement":"test","certainty":0.8}]`, nil
			}

			// Claim decomposition.
			if len(content) > 20 && content[:20] == "Extract all factual" {
				return `[{"id":"c1","text":"test claim"}]`, nil
			}

			// Claim dependencies.
			if len(content) > 20 && content[:20] == "Given these claims, " {
				return `[]`, nil
			}

			// Perturbation generation.
			if len(content) > 5 {
				first := content[:5]
				if first == "Rephr" || first == "Remov" || first == "Add a" {
					return "a perturbed question", nil
				}
			}

			// Confidence estimation for perturbations.
			if len(content) > 15 && content[:15] == "You were asked:" {
				return "0.75", nil
			}

			// Default: return a reasonable answer.
			return "The answer is 42.", nil
		},
		EmbeddingsFunc: func(ctx context.Context, model string, texts []string) ([][]float64, error) {
			result := make([][]float64, len(texts))
			for i, txt := range texts {
				result[i] = deterministicEmbedding(txt)
			}
			return result, nil
		},
	}

	cfg := DefaultConfig()
	cfg.PerturbationCount = 2
	mod := NewModule(mock, cfg)
	ctx := context.Background()

	cc := CompletionContext{
		ConversationID: "integration-test",
		Messages: []Message{
			{Role: "user", Content: "What is the meaning of life?"},
		},
		Query:    "What is the meaning of life?",
		Model:    "test-model",
		Response: "The answer is 42, according to Douglas Adams.",
		Hesitation: &HesitationMetrics{
			TimeToFirstTokenMs: 150,
			HedgingCount:       0,
			Index:              0.95,
		},
		TurnNumber: 1,
	}

	score, err := mod.Analyze(ctx, cc)
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if score == nil {
		t.Fatal("expected ConfidenceScore, got nil")
	}

	// Verify all fields are populated.
	t.Run("Overall", func(t *testing.T) {
		if score.Overall < 0.0 || score.Overall > 1.0 {
			t.Errorf("Overall = %f, want in [0, 1]", score.Overall)
		}
	})

	t.Run("Signals", func(t *testing.T) {
		if len(score.Signals) == 0 {
			t.Error("expected non-empty Signals slice")
		}
		signalNames := make(map[string]bool)
		for _, s := range score.Signals {
			signalNames[s.Name] = true
			if s.Weight <= 0 {
				t.Errorf("signal %q has zero/negative weight: %f", s.Name, s.Weight)
			}
		}
		for _, expected := range []string{"logprob_entropy", "self_consistency", "rag_grounding"} {
			if !signalNames[expected] {
				t.Errorf("missing signal: %s", expected)
			}
		}
	})

	t.Run("TrajectoryHealth", func(t *testing.T) {
		// After one turn, trajectory should be stable with health 1.0.
		if score.TrajectoryHealth != 1.0 {
			t.Errorf("TrajectoryHealth = %f, want 1.0 after first turn", score.TrajectoryHealth)
		}
	})

	t.Run("TrajectoryPattern", func(t *testing.T) {
		if score.TrajectoryPattern != string(PatternStable) {
			t.Errorf("TrajectoryPattern = %q, want %q", score.TrajectoryPattern, PatternStable)
		}
	})

	t.Run("HesitationIndex", func(t *testing.T) {
		if score.HesitationIndex != 0.95 {
			t.Errorf("HesitationIndex = %f, want 0.95", score.HesitationIndex)
		}
	})

	t.Run("Domain", func(t *testing.T) {
		if score.Domain == "" {
			t.Error("Domain should not be empty")
		}
	})

	t.Run("QuestionType", func(t *testing.T) {
		if score.QuestionType == "" {
			t.Error("QuestionType should not be empty")
		}
	})

	t.Run("Action", func(t *testing.T) {
		validActions := map[ActionDecision]bool{
			ActionPass: true, ActionCaveat: true,
			ActionVerify: true, ActionRefuse: true,
		}
		if !validActions[score.Action] {
			t.Errorf("Action = %q, want one of pass/caveat/verify/refuse", score.Action)
		}
	})

	t.Run("Explanation", func(t *testing.T) {
		if score.Explanation == "" {
			t.Error("Explanation should not be empty")
		}
	})

	t.Run("Timestamp", func(t *testing.T) {
		if score.Timestamp.IsZero() {
			t.Error("Timestamp should not be zero")
		}
	})

	t.Run("DurationMs", func(t *testing.T) {
		if score.DurationMs < 0 {
			t.Errorf("DurationMs = %d, want >= 0", score.DurationMs)
		}
	})

	t.Run("PrePostDelta", func(t *testing.T) {
		// Pre and post confidence should both be populated.
		if score.PreConfidence == 0 && score.PostConfidence == 0 {
			t.Error("both PreConfidence and PostConfidence are zero")
		}
	})
}
