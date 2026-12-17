// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"strings"
	"testing"
)

func TestShouldContinue_AllCovered(t *testing.T) {
	p := &Pipeline{Wave: DefaultWaveConfig()}
	wave := ResearchWave{
		Plan: &ResearchPlan{
			SubTopics: []SubTopic{
				{Name: "A", Queries: []string{"q1"}},
				{Name: "B", Queries: []string{"q2"}},
			},
		},
		Digests: []Digest{
			{Name: "A", SourceCount: 20},
			{Name: "B", SourceCount: 22},
		},
	}
	if p.shouldContinue(wave) {
		t.Error("shouldContinue returned true when all sub-topics are covered")
	}
}

func TestShouldContinue_GapsExist(t *testing.T) {
	p := &Pipeline{Wave: DefaultWaveConfig()}
	wave := ResearchWave{
		Plan: &ResearchPlan{
			SubTopics: []SubTopic{
				{Name: "A", Queries: []string{"q1"}},
				{Name: "B", Queries: []string{"q2"}},
			},
		},
		Digests: []Digest{
			{Name: "A", SourceCount: 20},
			{Name: "B", SourceCount: 3}, // Below MinSourcesPerTopic (18)
		},
	}
	if !p.shouldContinue(wave) {
		t.Error("shouldContinue returned false when sub-topic B has only 3 sources")
	}
}

func TestShouldContinue_NilPlan(t *testing.T) {
	p := &Pipeline{Wave: DefaultWaveConfig()}
	wave := ResearchWave{Plan: nil}
	if p.shouldContinue(wave) {
		t.Error("shouldContinue returned true with nil plan")
	}
}

func TestDetectGaps(t *testing.T) {
	p := &Pipeline{Wave: DefaultWaveConfig()}
	wave := ResearchWave{
		Digests: []Digest{
			{Name: "Covered Topic", SourceCount: 20},
			{Name: "Gap Topic 1", SourceCount: 2},
			{Name: "Another Covered", SourceCount: 25},
			{Name: "Gap Topic 2", SourceCount: 5},
		},
	}

	gaps := p.detectGaps(wave)

	if len(gaps) != 2 {
		t.Fatalf("expected 2 gaps, got %d: %v", len(gaps), gaps)
	}
	if gaps[0] != "Gap Topic 1" || gaps[1] != "Gap Topic 2" {
		t.Errorf("unexpected gaps: %v", gaps)
	}
}

func TestDetectGaps_NoneFound(t *testing.T) {
	p := &Pipeline{Wave: DefaultWaveConfig()}
	wave := ResearchWave{
		Digests: []Digest{
			{Name: "A", SourceCount: 20},
			{Name: "B", SourceCount: 25},
		},
	}

	gaps := p.detectGaps(wave)
	if len(gaps) != 0 {
		t.Errorf("expected no gaps, got %d: %v", len(gaps), gaps)
	}
}

func TestTrimPlanToLimit_UnderLimit(t *testing.T) {
	plan := &ResearchPlan{
		SubTopics: []SubTopic{
			{Name: "A", Queries: []string{"q1", "q2"}},
			{Name: "B", Queries: []string{"q3", "q4", "q5"}},
		},
	}
	trimPlanToLimit(plan, 10)

	total := plan.TotalQueries()
	if total != 5 {
		t.Errorf("expected 5 queries (unchanged), got %d", total)
	}
}

func TestTrimPlanToLimit_ExactLimit(t *testing.T) {
	plan := &ResearchPlan{
		SubTopics: []SubTopic{
			{Name: "A", Queries: []string{"q1", "q2", "q3"}},
			{Name: "B", Queries: []string{"q4", "q5"}},
		},
	}
	trimPlanToLimit(plan, 5)

	total := plan.TotalQueries()
	if total != 5 {
		t.Errorf("expected 5 queries, got %d", total)
	}
}

func TestTrimPlanToLimit_TruncatesQueries(t *testing.T) {
	plan := &ResearchPlan{
		SubTopics: []SubTopic{
			{Name: "A", Queries: []string{"q1", "q2", "q3"}},
			{Name: "B", Queries: []string{"q4", "q5", "q6", "q7"}},
			{Name: "C", Queries: []string{"q8", "q9"}},
		},
	}
	trimPlanToLimit(plan, 5)

	total := plan.TotalQueries()
	if total != 5 {
		t.Errorf("expected 5 queries after trim, got %d", total)
	}
	// A should have 3, B should have 2, C should be dropped
	if len(plan.SubTopics) != 2 {
		t.Errorf("expected 2 sub-topics after trim, got %d", len(plan.SubTopics))
	}
	if len(plan.SubTopics[0].Queries) != 3 {
		t.Errorf("expected A to have 3 queries, got %d", len(plan.SubTopics[0].Queries))
	}
	if len(plan.SubTopics[1].Queries) != 2 {
		t.Errorf("expected B to have 2 queries, got %d", len(plan.SubTopics[1].Queries))
	}
}

func TestTrimPlanToLimit_ZeroLimit(t *testing.T) {
	plan := &ResearchPlan{
		SubTopics: []SubTopic{
			{Name: "A", Queries: []string{"q1", "q2"}},
		},
	}
	trimPlanToLimit(plan, 0)

	if len(plan.SubTopics) != 0 {
		t.Errorf("expected 0 sub-topics with limit=0, got %d", len(plan.SubTopics))
	}
}

func TestDefaultWaveConfig(t *testing.T) {
	wc := DefaultWaveConfig()
	if wc.MaxWaves != 3 {
		t.Errorf("expected MaxWaves=3, got %d", wc.MaxWaves)
	}
	if wc.Wave1Queries != 50 {
		t.Errorf("expected Wave1Queries=50, got %d", wc.Wave1Queries)
	}
	if wc.MinSourcesPerTopic != 18 {
		t.Errorf("expected MinSourcesPerTopic=18, got %d", wc.MinSourcesPerTopic)
	}
}

func TestQueryBudget(t *testing.T) {
	wc := DefaultWaveConfig()

	tests := []struct {
		wave     int
		expected int
	}{
		{1, 50},
		{2, 25},
		{3, 15},
		{4, 15}, // Falls through to wave 3 budget
	}

	for _, tc := range tests {
		got := wc.QueryBudget(tc.wave)
		if got != tc.expected {
			t.Errorf("QueryBudget(%d) = %d, want %d", tc.wave, got, tc.expected)
		}
	}
}

func TestResearchWave_UniqueSourceCount(t *testing.T) {
	wave := ResearchWave{
		Digests: []Digest{
			{
				Sources: []Source{
					{ID: 1, URL: "https://a.com"},
					{ID: 2, URL: "https://b.com"},
				},
			},
			{
				Sources: []Source{
					{ID: 3, URL: "https://b.com"}, // Duplicate URL
					{ID: 4, URL: "https://c.com"},
				},
			},
		},
	}

	count := wave.UniqueSourceCount()
	if count != 3 {
		t.Errorf("expected 3 unique sources, got %d", count)
	}
}

func TestFallbackPlanQueries(t *testing.T) {
	plan := FallbackPlanQueries("quantum computing")
	if plan.Title != "quantum computing" {
		t.Errorf("expected title 'quantum computing', got '%s'", plan.Title)
	}
	if len(plan.SubTopics) != 6 {
		t.Fatalf("expected 6 sub-topics, got %d", len(plan.SubTopics))
	}
	total := plan.TotalQueries()
	if total < 15 {
		t.Errorf("expected >= 15 total queries, got %d", total)
	}
}

func TestPostProcessReport_StripsSummaryParagraphs(t *testing.T) {
	input := `Some good content here about fusion [^cite:1].

More analysis of the topic with specific data [^cite:5].

In summary, the history of nuclear fusion research is marked by significant milestones that have gradually transformed theoretical concepts into tangible technological achievements [^cite:12].

## Next Section`

	result := postProcessReport(input)

	if strings.Contains(result, "In summary") {
		t.Error("postProcessReport failed to strip 'In summary' paragraph")
	}
	if !strings.Contains(result, "More analysis") {
		t.Error("postProcessReport incorrectly removed legitimate content")
	}
	if !strings.Contains(result, "## Next Section") {
		t.Error("postProcessReport incorrectly removed next section heading")
	}
}

func TestPostProcessReport_StripsCJK(t *testing.T) {
	input := "growth opportunities and\u521b\u65b0\u9a71\u52a8\u7684 economic benefits"
	result := postProcessReport(input)
	if strings.Contains(result, "\u521b") {
		t.Error("postProcessReport failed to strip CJK characters")
	}
	if !strings.Contains(result, "growth opportunities and") {
		t.Error("postProcessReport removed non-CJK content")
	}
}

func TestPostProcessReport_FixesDollarSigns(t *testing.T) {
	input := "The market is worth $98.96 million"
	result := postProcessReport(input)
	if strings.Contains(result, "$9") {
		t.Error("postProcessReport failed to fix dollar sign")
	}
	if !strings.Contains(result, "USD 98.96 million") {
		t.Errorf("expected 'USD 98.96 million', got: %s", result)
	}
}

func TestPostProcessReport_PreservesLegitimateContent(t *testing.T) {
	// "Overall" at start of a sentence mid-paragraph should NOT be stripped
	// Only strip when it's the start of a new paragraph after a blank line
	input := `First paragraph with data [^cite:1].

The overall market grew 23%% in 2025 [^cite:3].`

	result := postProcessReport(input)
	if !strings.Contains(result, "overall market grew") {
		t.Error("postProcessReport incorrectly stripped 'overall' mid-sentence")
	}
}
