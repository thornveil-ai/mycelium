// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// EVALUATOR — Go-native model quality testing
// =============================================================================

// TestPrompt is a single evaluation prompt loaded from test-prompts.json.
type TestPrompt struct {
	ID          string     `json:"id"`
	Category    string     `json:"category"`
	Prompt      string     `json:"prompt"`
	Capability  string     `json:"capability"`
	Assertions  Assertions `json:"assertions"`
	Description string     `json:"description"`
	Timeout     int        `json:"timeout,omitempty"` // ms, 0 = use default
}

// CategoryResult holds aggregate results for one test category.
type CategoryResult struct {
	Total    int     `json:"total"`
	Passed   int     `json:"passed"`
	Failed   int     `json:"failed"`
	PassRate float64 `json:"pass_rate"`
}

// EvalResult holds the full evaluation outcome for a model.
type EvalResult struct {
	Model        string                    `json:"model"`
	Total        int                       `json:"total"`
	Passed       int                       `json:"passed"`
	Failed       int                       `json:"failed"`
	PassRate     float64                   `json:"pass_rate"`
	AvgLatencyMs float64                   `json:"avg_latency_ms"`
	Categories   map[string]CategoryResult `json:"categories"`
	Details      []TestResult              `json:"details,omitempty"`
	StartedAt    time.Time                 `json:"started_at"`
	CompletedAt  time.Time                 `json:"completed_at"`
}

// TestResult holds the outcome of a single test prompt.
type TestResult struct {
	ID         string            `json:"id"`
	Category   string            `json:"category"`
	Passed     bool              `json:"passed"`
	LatencyMs  int64             `json:"latency_ms"`
	Tokens     int               `json:"tokens"`
	Assertions []AssertionResult `json:"assertions"`
	Error      string            `json:"error,omitempty"`
}

// Evaluator runs model quality tests against an Ollama instance.
type Evaluator struct {
	backend backend.InferenceBackend
	prompts []TestPrompt
	mu      sync.Mutex
	running bool
	results map[string]*EvalResult // model → result
}

// NewEvaluator creates an evaluator. promptsPath should point to test-prompts.json.
func NewEvaluator(b backend.InferenceBackend, promptsPath string) (*Evaluator, error) {
	data, err := os.ReadFile(promptsPath)
	if err != nil {
		return nil, fmt.Errorf("read prompts: %w", err)
	}

	var prompts []TestPrompt
	if err := json.Unmarshal(data, &prompts); err != nil {
		return nil, fmt.Errorf("parse prompts: %w", err)
	}

	return &Evaluator{
		backend: b,
		prompts: prompts,
		results: make(map[string]*EvalResult),
	}, nil
}

// PromptCount returns the number of loaded test prompts.
func (e *Evaluator) PromptCount() int {
	return len(e.prompts)
}

// IsRunning returns whether an evaluation is in progress.
func (e *Evaluator) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Results returns stored evaluation results.
func (e *Evaluator) Results() map[string]*EvalResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := make(map[string]*EvalResult, len(e.results))
	for k, v := range e.results {
		cp[k] = v
	}
	return cp
}

// RunEvaluation evaluates a model against all applicable test prompts.
// It filters prompts by the model's capability tier.
func (e *Evaluator) RunEvaluation(ctx context.Context, model string, modelSizeB int) (*EvalResult, error) {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil, fmt.Errorf("evaluation already running")
	}
	e.running = true
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.running = false
		e.mu.Unlock()
	}()

	applicable := filterPrompts(e.prompts, modelSizeB)
	log.Printf("EVALUATOR | model=%s | %d/%d prompts applicable for %dB", model, len(applicable), len(e.prompts), modelSizeB)

	result := &EvalResult{
		Model:      model,
		Categories: make(map[string]CategoryResult),
		StartedAt:  time.Now(),
	}

	var totalLatency int64
	for i, prompt := range applicable {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		log.Printf("EVALUATOR | [%d/%d] %s: %s", i+1, len(applicable), prompt.ID, truncate(prompt.Prompt, 60))

		tr := e.runSingleTest(ctx, model, prompt)
		result.Details = append(result.Details, tr)
		result.Total++
		totalLatency += tr.LatencyMs

		if tr.Passed {
			result.Passed++
		} else {
			result.Failed++
		}

		// Update category
		cat := result.Categories[prompt.Category]
		cat.Total++
		if tr.Passed {
			cat.Passed++
		} else {
			cat.Failed++
		}
		cat.PassRate = float64(cat.Passed) / float64(cat.Total)
		result.Categories[prompt.Category] = cat
	}

	result.CompletedAt = time.Now()
	if result.Total > 0 {
		result.PassRate = float64(result.Passed) / float64(result.Total)
		result.AvgLatencyMs = float64(totalLatency) / float64(result.Total)
	}

	e.mu.Lock()
	e.results[model] = result
	e.mu.Unlock()

	log.Printf("EVALUATOR | %s complete: %d/%d passed (%.1f%%) avg=%dms",
		model, result.Passed, result.Total, result.PassRate*100, int64(result.AvgLatencyMs))

	return result, nil
}

// CompareModels returns a comparison between two evaluated models.
func (e *Evaluator) CompareModels(modelA, modelB string) map[string]interface{} {
	e.mu.Lock()
	a := e.results[modelA]
	b := e.results[modelB]
	e.mu.Unlock()

	comparison := map[string]interface{}{
		"model_a": modelA,
		"model_b": modelB,
	}

	if a != nil {
		comparison["a_pass_rate"] = a.PassRate
		comparison["a_avg_latency"] = a.AvgLatencyMs
		comparison["a_categories"] = a.Categories
	}
	if b != nil {
		comparison["b_pass_rate"] = b.PassRate
		comparison["b_avg_latency"] = b.AvgLatencyMs
		comparison["b_categories"] = b.Categories
	}

	// Category-level regression check
	if a != nil && b != nil {
		regressions := []string{}
		for cat, catA := range a.Categories {
			if catB, ok := b.Categories[cat]; ok {
				if catB.PassRate < catA.PassRate-0.05 { // >5% drop = regression
					regressions = append(regressions, fmt.Sprintf("%s: %.0f%% → %.0f%%", cat, catA.PassRate*100, catB.PassRate*100))
				}
			}
		}
		comparison["regressions"] = regressions
		comparison["has_regressions"] = len(regressions) > 0
	}

	return comparison
}

func (e *Evaluator) runSingleTest(ctx context.Context, model string, prompt TestPrompt) TestResult {
	timeout := 120 * time.Second
	if prompt.Timeout > 0 {
		timeout = time.Duration(prompt.Timeout) * time.Millisecond
	}

	testCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	resp, err := e.backend.Generate(testCtx, ollama.GenerateRequest{
		Model:  model,
		Prompt: prompt.Prompt,
		Options: &ollama.Options{
			Temperature: 0.7,
			NumPredict:  2048,
		},
	})
	elapsed := time.Since(start).Milliseconds()

	if err != nil {
		return TestResult{
			ID:        prompt.ID,
			Category:  prompt.Category,
			Passed:    false,
			LatencyMs: elapsed,
			Error:     err.Error(),
		}
	}

	assertions := RunAssertions(resp.Response, resp.EvalCount, elapsed, prompt.Assertions)

	allPassed := true
	for _, a := range assertions {
		if !a.Passed {
			allPassed = false
			break
		}
	}

	return TestResult{
		ID:         prompt.ID,
		Category:   prompt.Category,
		Passed:     allPassed,
		LatencyMs:  elapsed,
		Tokens:     resp.EvalCount,
		Assertions: assertions,
	}
}

// filterPrompts filters test prompts based on model size capability.
func filterPrompts(prompts []TestPrompt, modelSizeB int) []TestPrompt {
	var filtered []TestPrompt
	for _, p := range prompts {
		switch p.Capability {
		case "ALL", "":
			filtered = append(filtered, p)
		case "3B+":
			if modelSizeB >= 3 {
				filtered = append(filtered, p)
			}
		case "7B+":
			if modelSizeB >= 7 {
				filtered = append(filtered, p)
			}
		case "8B+":
			if modelSizeB >= 8 {
				filtered = append(filtered, p)
			}
		case "14B+":
			if modelSizeB >= 14 {
				filtered = append(filtered, p)
			}
		case "32B+":
			if modelSizeB >= 32 {
				filtered = append(filtered, p)
			}
		case "72B+":
			if modelSizeB >= 72 {
				filtered = append(filtered, p)
			}
		case "THINKING", "CODER":
			// Skip specialized capability tests for now
		default:
			filtered = append(filtered, p)
		}
	}
	return filtered
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
