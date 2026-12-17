// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"strings"
	"testing"
)

func TestShouldEnableThinking_NonThinkingModel(t *testing.T) {
	t.Parallel()
	nonThinkingModels := []string{"llama3.1:8b", "mistral:7b"}
	complexities := []QueryComplexity{
		ComplexityTrivial, ComplexitySimple, ComplexityModerate,
		ComplexityComplex, ComplexityExpert,
	}

	for _, model := range nonThinkingModels {
		for _, c := range complexities {
			d := ShouldEnableThinking("explain quantum physics", c, model)
			if d.EnableThinking {
				t.Errorf("expected EnableThinking=false for non-thinking model %q at %s, got true", model, c)
			}
			if d.Reason != "model_no_thinking" {
				t.Errorf("expected reason 'model_no_thinking' for %q, got %q", model, d.Reason)
			}
		}
	}
}

func TestShouldEnableThinking_TrivialQuery(t *testing.T) {
	t.Parallel()
	thinkingModels := []string{"qwen3:8b", "qwen3:14b", "deepseek-r1:14b"}

	for _, model := range thinkingModels {
		d := ShouldEnableThinking("hi", ComplexityTrivial, model)
		if d.EnableThinking {
			t.Errorf("expected EnableThinking=false for trivial query with %q, got true", model)
		}
		if d.Reason != "trivial_query" {
			t.Errorf("expected reason 'trivial_query' for %q, got %q", model, d.Reason)
		}
	}
}

func TestShouldEnableThinking_SimpleQuery(t *testing.T) {
	t.Parallel()
	thinkingModels := []string{"qwen3:8b", "qwen3:14b", "deepseek-r1:14b"}

	for _, model := range thinkingModels {
		d := ShouldEnableThinking("what is the capital of France", ComplexitySimple, model)
		if d.EnableThinking {
			t.Errorf("expected EnableThinking=false for simple query with %q, got true", model)
		}
		if d.Reason != "simple_query" {
			t.Errorf("expected reason 'simple_query' for %q, got %q", model, d.Reason)
		}
	}
}

func TestShouldEnableThinking_ComplexQuery(t *testing.T) {
	t.Parallel()
	thinkingModels := []string{"qwen3:8b", "qwen3:14b", "deepseek-r1:14b"}

	for _, model := range thinkingModels {
		d := ShouldEnableThinking("design a distributed cache with consistent hashing", ComplexityComplex, model)
		if !d.EnableThinking {
			t.Errorf("expected EnableThinking=true for complex query with %q, got false", model)
		}
		if d.Reason != "complex_query" {
			t.Errorf("expected reason 'complex_query' for %q, got %q", model, d.Reason)
		}
		if d.ThinkingBudget <= 0 {
			t.Errorf("expected positive ThinkingBudget for complex query with %q, got %d", model, d.ThinkingBudget)
		}
	}
}

func TestShouldEnableThinking_ExpertQuery(t *testing.T) {
	t.Parallel()
	thinkingModels := []string{"qwen3:8b", "qwen3:14b", "deepseek-r1:14b"}

	for _, model := range thinkingModels {
		d := ShouldEnableThinking("prove the halting problem is undecidable", ComplexityExpert, model)
		if !d.EnableThinking {
			t.Errorf("expected EnableThinking=true for expert query with %q, got false", model)
		}
		if d.Reason != "complex_query" {
			t.Errorf("expected reason 'complex_query' for expert with %q, got %q", model, d.Reason)
		}
		if d.ThinkingBudget <= 0 {
			t.Errorf("expected positive ThinkingBudget for expert query with %q, got %d", model, d.ThinkingBudget)
		}
	}
}

func TestShouldEnableThinking_ModerateWithReasoningKeywords(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		query   string
		keyword string
	}{
		{"why does the sky appear blue", "why"},
		{"explain how TCP handles congestion", "explain"},
		{"compare Go and Rust for systems programming", "compare"},
		{"analyze this algorithm's time complexity", "analyze"},
		{"how does garbage collection work in Go", "how does"},
	}

	for _, tc := range testCases {
		d := ShouldEnableThinking(tc.query, ComplexityModerate, "qwen3:8b")
		if !d.EnableThinking {
			t.Errorf("expected EnableThinking=true for moderate query with keyword %q (%q), got false",
				tc.keyword, tc.query)
		}
		if d.Reason != "reasoning_keywords" {
			t.Errorf("expected reason 'reasoning_keywords' for %q, got %q", tc.query, d.Reason)
		}
	}
}

func TestShouldEnableThinking_ModerateWithoutReasoningKeywords(t *testing.T) {
	t.Parallel()
	queries := []string{
		"write a poem about autumn",
		"translate this to Spanish",
		"list the planets in the solar system",
		"generate a JSON schema for a user object",
	}

	for _, query := range queries {
		d := ShouldEnableThinking(query, ComplexityModerate, "qwen3:8b")
		if d.EnableThinking {
			t.Errorf("expected EnableThinking=false for moderate query %q without reasoning keywords, got true", query)
		}
		if d.Reason != "moderate_no_reasoning" {
			t.Errorf("expected reason 'moderate_no_reasoning' for %q, got %q", query, d.Reason)
		}
	}
}

func TestShouldEnableThinking_ThinkingBudgetScaling(t *testing.T) {
	t.Parallel()
	// Get budgets for moderate (with keyword) and complex
	dModerate := ShouldEnableThinking("why does this happen", ComplexityModerate, "qwen3:8b")
	dComplex := ShouldEnableThinking("design a distributed system", ComplexityComplex, "qwen3:8b")
	dExpert := ShouldEnableThinking("prove P != NP", ComplexityExpert, "qwen3:8b")

	if !dModerate.EnableThinking || !dComplex.EnableThinking || !dExpert.EnableThinking {
		t.Fatal("expected all three to have thinking enabled")
	}

	if dComplex.ThinkingBudget <= dModerate.ThinkingBudget {
		t.Errorf("expected complex budget (%d) > moderate budget (%d)",
			dComplex.ThinkingBudget, dModerate.ThinkingBudget)
	}
	if dExpert.ThinkingBudget <= dComplex.ThinkingBudget {
		t.Errorf("expected expert budget (%d) > complex budget (%d)",
			dExpert.ThinkingBudget, dComplex.ThinkingBudget)
	}
}

func TestInjectSyntheticCoT_ThinkingModel(t *testing.T) {
	t.Parallel()
	prompt := "You are a helpful assistant."
	thinkingModels := []string{"qwen3:8b", "qwen3:14b", "deepseek-r1:14b"}
	complexities := []QueryComplexity{ComplexityComplex, ComplexityExpert}

	for _, model := range thinkingModels {
		for _, c := range complexities {
			result := InjectSyntheticCoT(prompt, c, model)
			if result != prompt {
				t.Errorf("expected prompt unchanged for thinking model %q at %s, got %q", model, c, result)
			}
		}
	}
}

func TestInjectSyntheticCoT_NonThinkingComplex(t *testing.T) {
	t.Parallel()
	prompt := "You are a helpful assistant."
	nonThinkingModels := []string{"llama3.1:8b", "mistral:7b"}
	complexities := []QueryComplexity{ComplexityComplex, ComplexityExpert}

	for _, model := range nonThinkingModels {
		for _, c := range complexities {
			result := InjectSyntheticCoT(prompt, c, model)
			if result == prompt {
				t.Errorf("expected CoT injection for non-thinking model %q at %s, got unchanged prompt", model, c)
			}
			if !strings.Contains(result, "step by step") {
				t.Errorf("expected CoT injection to contain 'step by step' for %q at %s, got %q", model, c, result)
			}
			if !strings.HasPrefix(result, prompt) {
				t.Errorf("expected CoT injection to start with original prompt for %q at %s", model, c)
			}
		}
	}
}

func TestInjectSyntheticCoT_NonThinkingSimple(t *testing.T) {
	t.Parallel()
	prompt := "You are a helpful assistant."
	nonThinkingModels := []string{"llama3.1:8b", "mistral:7b"}
	simpleCases := []QueryComplexity{ComplexityTrivial, ComplexitySimple, ComplexityModerate}

	for _, model := range nonThinkingModels {
		for _, c := range simpleCases {
			result := InjectSyntheticCoT(prompt, c, model)
			if result != prompt {
				t.Errorf("expected prompt unchanged for non-thinking model %q at %s, got %q", model, c, result)
			}
		}
	}
}
