// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
// Proprietary and confidential — Thornveil LLC trade secret. Unauthorized use or disclosure prohibited.

package confidence

import (
	"context"
	"time"
)

// ---------------------------------------------------------------------------
// Core Types — Multi-Signal Confidence Module
//
// Novel architecture combining 7 signal sources with adaptive fusion,
// temporal trajectory tracking, adversarial perturbation resilience,
// claim dependency graph propagation, and pre/post confidence delta.
// ---------------------------------------------------------------------------

// ActionDecision determines how the system should act on a confidence score.
type ActionDecision string

const (
	ActionPass   ActionDecision = "pass"   // High confidence — serve as-is
	ActionCaveat ActionDecision = "caveat" // Medium — add uncertainty disclaimer
	ActionVerify ActionDecision = "verify" // Low — suggest user verification
	ActionRefuse ActionDecision = "refuse" // Very low — refuse to serve
)

// Signal represents a single confidence signal with its computed value.
type Signal struct {
	Name   string         `json:"name"`
	Value  float64        `json:"value"`  // 0.0 = no confidence, 1.0 = full confidence
	Weight float64        `json:"weight"` // Dynamic weight from gating network
	Meta   map[string]any `json:"meta,omitempty"`
}

// ConfidenceScore is the complete output of the confidence module.
type ConfidenceScore struct {
	Overall           float64            `json:"overall"`           // 0.0–1.0 fused score
	Signals           []Signal           `json:"signals"`           // Individual signal values
	TrajectoryHealth  float64            `json:"trajectory_health"` // Multi-turn health 0.0–1.0
	TrajectoryPattern string             `json:"trajectory_pattern"`
	PerturbationPRI   float64            `json:"perturbation_pri"`   // Perturbation resilience index
	CrossModelResult  *CrossModelResult  `json:"cross_model_result,omitempty"`
	PreConfidence     float64            `json:"pre_confidence"`     // Before generation
	PostConfidence    float64            `json:"post_confidence"`    // After generation
	PrePostDelta      float64            `json:"pre_post_delta"`     // Diagnostic delta
	ClaimSummary      ClaimSummary       `json:"claim_summary"`
	HesitationIndex   float64            `json:"hesitation_index"`
	Domain            string             `json:"domain"`
	QuestionType      string             `json:"question_type"` // factual, analytical, creative
	Action            ActionDecision     `json:"action"`
	Explanation        string            `json:"explanation"` // Human-readable reasoning
	Timestamp         time.Time          `json:"timestamp"`
	DurationMs        int64              `json:"duration_ms"`
}

// ClaimSummary is the serializable summary of claim graph analysis.
type ClaimSummary struct {
	TotalClaims    int     `json:"total_claims"`
	VerifiedClaims int     `json:"verified_claims"`
	MinEffective   float64 `json:"min_effective_confidence"`
	WeakestClaim   string  `json:"weakest_claim,omitempty"`
}

// ---------------------------------------------------------------------------
// Claim Dependency Graph
// ---------------------------------------------------------------------------

// Claim is an atomic factual assertion extracted from a response.
type Claim struct {
	ID            string   `json:"id"`
	Text          string   `json:"text"`
	RawConfidence float64  `json:"raw_confidence"`
	EffConfidence float64  `json:"eff_confidence"` // After dependency propagation
	DependsOn     []string `json:"depends_on"`     // Parent claim IDs
	Grounding     float64  `json:"grounding"`      // RAG grounding score
	Verified      bool     `json:"verified"`
}

// ClaimGraph is a directed acyclic graph of claims with dependency edges.
type ClaimGraph struct {
	Claims      map[string]*Claim   `json:"claims"`
	Edges       map[string][]string `json:"edges"` // parent -> children
	MinLeafConf float64             `json:"min_leaf_conf"`
	RootClaims  []string            `json:"root_claims"` // Claims with no dependencies
}

// NewClaimGraph creates an empty claim graph.
func NewClaimGraph() *ClaimGraph {
	return &ClaimGraph{
		Claims:      make(map[string]*Claim),
		Edges:       make(map[string][]string),
		MinLeafConf: 1.0,
	}
}

// ---------------------------------------------------------------------------
// Temporal Trajectory
// ---------------------------------------------------------------------------

// TrajectoryPoint records confidence at a single conversation turn.
type TrajectoryPoint struct {
	TurnNumber int       `json:"turn"`
	Score      float64   `json:"score"`
	Delta      float64   `json:"delta"` // Change from previous turn
	Timestamp  time.Time `json:"timestamp"`
}

// TrajectoryPattern classifies the confidence trend across turns.
type TrajectoryPattern string

const (
	PatternStable    TrajectoryPattern = "stable"    // Confidence stays consistent
	PatternDecay     TrajectoryPattern = "decay"     // Monotonic decline
	PatternCliff     TrajectoryPattern = "cliff"     // Sudden large drop
	PatternOscillate TrajectoryPattern = "oscillate" // Toggling high/low
	PatternImprove   TrajectoryPattern = "improve"   // Getting more confident
)

// Trajectory tracks confidence across a conversation session.
type Trajectory struct {
	ConversationID string            `json:"conversation_id"`
	Points         []TrajectoryPoint `json:"points"`
	Health         float64           `json:"health"` // 0.0–1.0
	Pattern        TrajectoryPattern `json:"pattern"`
}

// ---------------------------------------------------------------------------
// Perturbation Testing
// ---------------------------------------------------------------------------

// PerturbationType describes how the input was modified.
type PerturbationType string

const (
	PerturbParaphrase PerturbationType = "paraphrase"
	PerturbNegate     PerturbationType = "negate"
	PerturbOmit       PerturbationType = "omit"      // Remove context
	PerturbAdversary  PerturbationType = "adversary"  // Misleading context
)

// PerturbationResult captures the confidence of one perturbed query.
type PerturbationResult struct {
	Type       PerturbationType `json:"type"`
	Query      string           `json:"query"`
	Confidence float64          `json:"confidence"`
	Answer     string           `json:"answer"`
	Diverged   bool             `json:"diverged"` // Answer changed semantically
}

// ---------------------------------------------------------------------------
// Hesitation Metrics
// ---------------------------------------------------------------------------

// HesitationMetrics captures behavioral signals from the generation process.
type HesitationMetrics struct {
	TimeToFirstTokenMs  int64   `json:"ttft_ms"`
	MeanInterTokenMs    float64 `json:"mean_itl_ms"`
	InterTokenVariance  float64 `json:"itl_variance"`
	SelfCorrectionCount int     `json:"self_corrections"`
	HedgingCount        int     `json:"hedging_count"`
	ReasoningPathLength int     `json:"reasoning_path_len"` // Tokens in CoT
	ChunkSizeVariance   float64 `json:"chunk_size_variance"`
	Index               float64 `json:"index"` // Normalized 0.0–1.0
}

// ---------------------------------------------------------------------------
// Module Interface
// ---------------------------------------------------------------------------

// LLMClient abstracts LLM inference for the confidence module.
// Implementations wrap Ollama, OpenRouter, etc.
type LLMClient interface {
	// Chat sends a non-streaming request and returns the full response.
	Chat(ctx context.Context, model string, messages []Message) (string, error)

	// Embeddings computes embeddings for a list of texts.
	Embeddings(ctx context.Context, model string, texts []string) ([][]float64, error)
}

// Message is a simplified chat message for confidence module use.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// CompletionContext is everything the confidence module needs to analyze.
type CompletionContext struct {
	// Input
	ConversationID string
	Messages       []Message // Full conversation history
	Query          string    // The user's latest query
	Model          string    // Model that generated the response

	// Output
	Response string // The full generated response

	// Streaming metrics (optional, populated during streaming)
	Hesitation *HesitationMetrics

	// RAG context (optional)
	RAGDocuments []RAGDocument

	// Turn number in conversation
	TurnNumber int
}

// RAGDocument is a retrieved document used for grounding checks.
type RAGDocument struct {
	Content    string  `json:"content"`
	Source     string  `json:"source"`
	Similarity float64 `json:"similarity"`
}

// Analyzer is the main interface for the confidence module.
type Analyzer interface {
	// Analyze runs the full confidence pipeline on a completed response.
	Analyze(ctx context.Context, cc CompletionContext) (*ConfidenceScore, error)

	// PreGenerationConfidence estimates confidence before the LLM generates.
	PreGenerationConfidence(ctx context.Context, query string, model string) (float64, error)

	// UpdateTrajectory records a new confidence point for trajectory tracking.
	UpdateTrajectory(conversationID string, score float64)

	// GetTrajectory returns the trajectory for a conversation.
	GetTrajectory(conversationID string) *Trajectory
}

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

// Config controls the confidence module behavior.
type Config struct {
	// Signal toggles
	EnablePerturbation bool `json:"enable_perturbation"`
	EnableClaimGraph   bool `json:"enable_claim_graph"`
	EnablePrePost      bool `json:"enable_pre_post"`
	EnableHesitation   bool `json:"enable_hesitation"`
	EnableCrossModel   bool `json:"enable_cross_model"`

	// Perturbation settings
	PerturbationCount int    `json:"perturbation_count"` // Number of perturbations (default 3)
	PerturbationModel string `json:"perturbation_model"` // Model for generating perturbations

	// Claim settings
	ClaimModel string `json:"claim_model"` // Model for claim decomposition

	// Cross-model settings
	CrossModels []string `json:"cross_models"` // Models for cross-model disagreement

	// Thresholds for action decisions
	ThresholdPass   float64 `json:"threshold_pass"`   // Above this = pass (default 0.8)
	ThresholdCaveat float64 `json:"threshold_caveat"` // Above this = caveat (default 0.5)
	ThresholdVerify float64 `json:"threshold_verify"` // Above this = verify (default 0.3)
	// Below ThresholdVerify = refuse

	// Trajectory settings
	TrajectoryMaxPoints int     `json:"trajectory_max_points"` // Max points to keep (default 50)
	CliffThreshold      float64 `json:"cliff_threshold"`       // Delta for cliff detection (default 0.3)
	OscillationWindow   int     `json:"oscillation_window"`    // Window for oscillation detection (default 5)

	// Fusion weights (initial, before adaptive gating)
	BaseWeights map[string]float64 `json:"base_weights"`
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		EnablePerturbation: true,
		EnableClaimGraph:   true,
		EnablePrePost:      true,
		EnableHesitation:   true,
		EnableCrossModel:   false, // Expensive, off by default

		PerturbationCount: 3,
		ThresholdPass:     0.80,
		ThresholdCaveat:   0.50,
		ThresholdVerify:   0.30,

		TrajectoryMaxPoints: 50,
		CliffThreshold:      0.30,
		OscillationWindow:   5,

		BaseWeights: map[string]float64{
			"logprob_entropy":  0.12,
			"self_consistency": 0.15,
			"rag_grounding":    0.20,
			"claim_graph":      0.13,
			"perturbation":     0.10,
			"cross_model":      0.10,
			"pre_post_delta":   0.10,
			"hesitation":       0.10,
		},
	}
}
