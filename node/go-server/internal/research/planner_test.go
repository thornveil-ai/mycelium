// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"testing"
)

// =============================================================================
// FALLBACK STRATEGY TESTS
// =============================================================================

func TestFallbackStrategy(t *testing.T) {
	strategy := FallbackStrategy("quantum computing", "standard")

	if strategy.Topic != "quantum computing" {
		t.Errorf("Topic = %q, want %q", strategy.Topic, "quantum computing")
	}
	if strategy.DepthLevel != "standard" {
		t.Errorf("DepthLevel = %q, want %q", strategy.DepthLevel, "standard")
	}
	if len(strategy.Questions) == 0 {
		t.Error("Questions should not be empty")
	}
	if len(strategy.Hypotheses) == 0 {
		t.Error("Hypotheses should not be empty")
	}
	if len(strategy.SearchStrategy) == 0 {
		t.Error("SearchStrategy should not be empty")
	}
	if strategy.EstimatedTime == "" {
		t.Error("EstimatedTime should not be empty")
	}
	if strategy.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}

func TestFallbackStrategy_DeepDepth(t *testing.T) {
	strategy := FallbackStrategy("AI safety", "deep")

	// Deep depth should produce more search phases than standard.
	standardStrategy := FallbackStrategy("AI safety", "standard")
	if len(strategy.SearchStrategy) <= len(standardStrategy.SearchStrategy) {
		t.Errorf("deep search phases (%d) should be > standard (%d)",
			len(strategy.SearchStrategy), len(standardStrategy.SearchStrategy))
	}
}

func TestFallbackStrategy_ComprehensiveDepth(t *testing.T) {
	strategy := FallbackStrategy("machine learning", "comprehensive")

	// Comprehensive should have the most search phases.
	deepStrategy := FallbackStrategy("machine learning", "deep")
	if len(strategy.SearchStrategy) <= len(deepStrategy.SearchStrategy) {
		t.Errorf("comprehensive search phases (%d) should be > deep (%d)",
			len(strategy.SearchStrategy), len(deepStrategy.SearchStrategy))
	}
}

// =============================================================================
// EXTRACT JSON TESTS
// =============================================================================

func TestExtractJSON(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain JSON",
			input: `{"key": "value"}`,
			want:  `{"key": "value"}`,
		},
		{
			name:  "JSON in code fence",
			input: "```json\n{\"key\": \"value\"}\n```",
			want:  `{"key": "value"}`,
		},
		{
			name:  "JSON in plain code fence",
			input: "```\n{\"key\": \"value\"}\n```",
			want:  `{"key": "value"}`,
		},
		{
			name:  "JSON with surrounding text",
			input: "Here is the result: {\"key\": \"value\"} done.",
			want:  `{"key": "value"}`,
		},
		{
			name:  "nested JSON objects",
			input: `{"outer": {"inner": "value"}}`,
			want:  `{"outer": {"inner": "value"}}`,
		},
		{
			name:  "no JSON at all",
			input: "just plain text",
			want:  "just plain text",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractJSON(tt.input)
			if got != tt.want {
				t.Errorf("extractJSON(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

// =============================================================================
// DEPTH DESCRIPTION TESTS
// =============================================================================

func TestDepthDescription(t *testing.T) {
	tests := []struct {
		depth       string
		wantContain string
	}{
		{"quick", "Quick overview"},
		{"standard", "Standard research"},
		{"deep", "Deep research"},
		{"comprehensive", "Comprehensive research"},
		{"unknown", "Standard research"}, // default
	}

	for _, tt := range tests {
		t.Run(tt.depth, func(t *testing.T) {
			got := depthDescription(tt.depth)
			if got == "" {
				t.Errorf("depthDescription(%q) returned empty string", tt.depth)
			}
			if len(got) < 10 {
				t.Errorf("depthDescription(%q) = %q, seems too short", tt.depth, got)
			}
			// Verify it contains the expected keyword
			found := false
			for i := 0; i <= len(got)-len(tt.wantContain); i++ {
				if got[i:i+len(tt.wantContain)] == tt.wantContain {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("depthDescription(%q) = %q, want it to contain %q", tt.depth, got, tt.wantContain)
			}
		})
	}
}

// =============================================================================
// DEPTH ESTIMATE TESTS
// =============================================================================

func TestDepthEstimate(t *testing.T) {
	tests := []struct {
		depth string
		want  string
	}{
		{"quick", "2-3 minutes"},
		{"standard", "5-8 minutes"},
		{"deep", "10-15 minutes"},
		{"comprehensive", "15-25 minutes"},
		{"unknown", "5-8 minutes"}, // default
	}

	for _, tt := range tests {
		t.Run(tt.depth, func(t *testing.T) {
			got := depthEstimate(tt.depth)
			if got != tt.want {
				t.Errorf("depthEstimate(%q) = %q, want %q", tt.depth, got, tt.want)
			}
		})
	}
}

// =============================================================================
// RESEARCH STRATEGY METHOD TESTS
// =============================================================================

func TestResearchStrategy_TotalQueries(t *testing.T) {
	strategy := &ResearchStrategy{
		SearchStrategy: []SearchPhase{
			{Phase: 1, Queries: []string{"q1", "q2", "q3"}},
			{Phase: 2, Queries: []string{"q4", "q5"}},
		},
	}

	got := strategy.TotalQueries()
	if got != 5 {
		t.Errorf("TotalQueries() = %d, want 5", got)
	}
}

func TestResearchStrategy_TotalQueries_Empty(t *testing.T) {
	strategy := &ResearchStrategy{}
	got := strategy.TotalQueries()
	if got != 0 {
		t.Errorf("TotalQueries() = %d, want 0", got)
	}
}

func TestResearchStrategy_HighPriorityQuestions(t *testing.T) {
	strategy := &ResearchStrategy{
		Questions: []ResearchQuestion{
			{Question: "What is X?", Priority: 1, Category: "factual"},
			{Question: "How does X compare?", Priority: 3, Category: "comparative"},
			{Question: "Why is X important?", Priority: 2, Category: "analytical"},
			{Question: "What is the future of X?", Priority: 5, Category: "exploratory"},
		},
	}

	// Threshold of 2 should return priorities 1 and 2
	result := strategy.HighPriorityQuestions(2)
	if len(result) != 2 {
		t.Fatalf("HighPriorityQuestions(2) returned %d questions, want 2", len(result))
	}

	for _, q := range result {
		if q.Priority > 2 {
			t.Errorf("HighPriorityQuestions(2) returned question with priority %d", q.Priority)
		}
	}
}

func TestResearchStrategy_QueriesForPhase(t *testing.T) {
	strategy := &ResearchStrategy{
		SearchStrategy: []SearchPhase{
			{Phase: 1, Queries: []string{"q1", "q2"}},
			{Phase: 2, Queries: []string{"q3"}},
		},
	}

	queries := strategy.QueriesForPhase(1)
	if len(queries) != 2 {
		t.Errorf("QueriesForPhase(1) returned %d queries, want 2", len(queries))
	}

	queries = strategy.QueriesForPhase(99)
	if queries != nil {
		t.Errorf("QueriesForPhase(99) = %v, want nil", queries)
	}
}

// =============================================================================
// STRATEGY TO RESEARCH PLAN TESTS
// =============================================================================

func TestStrategyToResearchPlan(t *testing.T) {
	strategy := &ResearchStrategy{
		Topic: "test topic",
		SearchStrategy: []SearchPhase{
			{Phase: 1, Queries: []string{"q1", "q2"}, Purpose: "Foundation"},
			{Phase: 2, Queries: []string{"q3"}, Purpose: "Analysis"},
		},
	}

	plan := StrategyToResearchPlan(strategy)

	if plan.Title != "test topic" {
		t.Errorf("Title = %q, want %q", plan.Title, "test topic")
	}
	if len(plan.SubTopics) != 2 {
		t.Fatalf("SubTopics count = %d, want 2", len(plan.SubTopics))
	}
	if plan.SubTopics[0].Name != "Foundation" {
		t.Errorf("SubTopics[0].Name = %q, want %q", plan.SubTopics[0].Name, "Foundation")
	}
	if len(plan.SubTopics[0].Queries) != 2 {
		t.Errorf("SubTopics[0].Queries count = %d, want 2", len(plan.SubTopics[0].Queries))
	}
}
