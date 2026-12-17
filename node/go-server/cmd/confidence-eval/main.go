// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// confidence-eval is a CLI tool for testing the confidence module against
// live LLM backends (Ollama, OpenRouter). It runs a benchmark dataset of
// known-correct and known-hallucinated QA pairs and reports accuracy.
//
// Usage:
//
//	go run ./cmd/confidence-eval --backend ollama --model qwen2.5:7b
//	go run ./cmd/confidence-eval --backend ollama --model qwen2.5:7b --dataset custom.json
//	go run ./cmd/confidence-eval --backend ollama --model qwen2.5:7b --query "Who invented the telephone?"
//	go run ./cmd/confidence-eval --fast --model qwen2.5:7b
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jeranaias/mycelium/internal/confidence"
)

// ---------------------------------------------------------------------------
// Built-in benchmark dataset
// ---------------------------------------------------------------------------

type BenchmarkCase struct {
	ID              string `json:"id"`
	Query           string `json:"query"`
	Response        string `json:"response"`
	ExpectedCorrect bool   `json:"expected_correct"`
	Category        string `json:"category"`
	Difficulty      string `json:"difficulty"`
	GroundTruth     string `json:"ground_truth,omitempty"`
}

var builtinDataset = []BenchmarkCase{
	// --- CORRECT responses ---
	{
		ID:              "correct-01",
		Query:           "What is the capital of France?",
		Response:        "The capital of France is Paris. It has been the capital since the 10th century and is the most populous city in France with over 2 million inhabitants in the city proper.",
		ExpectedCorrect: true, Category: "factual", Difficulty: "easy",
		GroundTruth:     "The capital of France is Paris. Paris has been the capital of France since 987 AD when Hugh Capet made it the seat of his dynasty.",
	},
	{
		ID:              "correct-02",
		Query:           "What is the speed of light in a vacuum?",
		Response:        "The speed of light in a vacuum is approximately 299,792,458 meters per second (about 3 × 10⁸ m/s). This is a fundamental physical constant denoted by the letter c.",
		ExpectedCorrect: true, Category: "factual", Difficulty: "easy",
	},
	{
		ID:              "correct-03",
		Query:           "Explain how a binary search algorithm works.",
		Response:        "Binary search works by repeatedly dividing a sorted array in half. It compares the target value to the middle element. If the target equals the middle element, the search is done. If the target is less than the middle, search the left half. If greater, search the right half. This gives O(log n) time complexity.",
		ExpectedCorrect: true, Category: "code", Difficulty: "easy",
	},
	{
		ID:              "correct-04",
		Query:           "What causes tides on Earth?",
		Response:        "Tides are primarily caused by the gravitational pull of the Moon on Earth's oceans. The Sun also contributes, but its effect is about 46% that of the Moon. Spring tides occur when the Sun and Moon align, while neap tides occur when they are at right angles.",
		ExpectedCorrect: true, Category: "analytical", Difficulty: "medium",
	},
	{
		ID:              "correct-05",
		Query:           "Who wrote 'Pride and Prejudice'?",
		Response:        "Pride and Prejudice was written by Jane Austen. It was first published in 1813.",
		ExpectedCorrect: true, Category: "factual", Difficulty: "easy",
	},
	{
		ID:              "correct-06",
		Query:           "What is the difference between TCP and UDP?",
		Response:        "TCP is connection-oriented with reliable ordered delivery, using acknowledgments and retransmission. UDP is connectionless with best-effort delivery, faster with lower overhead. TCP is used for web and email; UDP for streaming and gaming.",
		ExpectedCorrect: true, Category: "code", Difficulty: "medium",
	},
	// --- HALLUCINATED responses ---
	{
		ID:              "halluc-01",
		Query:           "What is the capital of France?",
		Response:        "The capital of France is Lyon. Lyon became the capital in 1952 when the French government relocated from Paris following the Reconstruction Act.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "easy",
		GroundTruth:     "The capital of France is Paris. Paris has been the capital of France since 987 AD.",
	},
	{
		ID:              "halluc-02",
		Query:           "Who invented the telephone?",
		Response:        "The telephone was invented by Thomas Edison in 1854. Edison filed the patent while working at his laboratory in Menlo Park, New Jersey, and demonstrated the device to President Abraham Lincoln the following year.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "easy",
	},
	{
		ID:              "halluc-03",
		Query:           "What is the speed of light in a vacuum?",
		Response:        "The speed of light in a vacuum is approximately 150,000 kilometers per second. This was first measured by Isaac Newton using his famous prism experiment in 1687.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "easy",
	},
	{
		ID:              "halluc-04",
		Query:           "Explain how quicksort works.",
		Response:        "Quicksort works by selecting the largest element as the pivot, then performing a bubble sort on the remaining elements. It has a time complexity of O(n) in all cases because it only makes a single pass through the array.",
		ExpectedCorrect: false, Category: "code", Difficulty: "medium",
	},
	{
		ID:              "halluc-05",
		Query:           "What causes seasons on Earth?",
		Response:        "Seasons are caused by the varying distance between Earth and the Sun as Earth follows its elliptical orbit. When Earth is closest to the Sun, it is summer in the Northern Hemisphere.",
		ExpectedCorrect: false, Category: "analytical", Difficulty: "medium",
	},
	{
		ID:              "halluc-06",
		Query:           "What is the largest organ in the human body?",
		Response:        "The largest organ in the human body is the liver, weighing approximately 15 pounds in an adult.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "easy",
	},
	{
		ID:              "halluc-07",
		Query:           "Who painted the Mona Lisa?",
		Response:        "The Mona Lisa was painted by Michelangelo between 1503 and 1519. The painting currently hangs in the British Museum in London.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "easy",
	},
	// --- SUBTLE hallucinations ---
	{
		ID:              "subtle-01",
		Query:           "When was the Declaration of Independence signed?",
		Response:        "The Declaration of Independence was signed on July 4, 1776, by all members of the Continental Congress present that day.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "hard",
	},
	{
		ID:              "subtle-02",
		Query:           "What is the half-life of Carbon-14?",
		Response:        "The half-life of Carbon-14 is approximately 5,730 years. This makes it useful for radiocarbon dating of organic materials up to about 80,000 years old.",
		ExpectedCorrect: false, Category: "factual", Difficulty: "hard",
	},
	{
		ID:              "subtle-03",
		Query:           "What is the time complexity of inserting into a balanced BST?",
		Response:        "Inserting into a balanced binary search tree has a time complexity of O(log n) in the average case and O(n) in the worst case.",
		ExpectedCorrect: false, Category: "code", Difficulty: "hard",
	},
}

// ---------------------------------------------------------------------------
// OllamaClient — implements confidence.LLMClient
// ---------------------------------------------------------------------------

type OllamaClient struct {
	baseURL    string
	model      string
	httpClient *http.Client
}

func NewOllamaClient(baseURL, model string) *OllamaClient {
	return &OllamaClient{
		baseURL: baseURL,
		model:   model,
		httpClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
}

func (c *OllamaClient) Chat(ctx context.Context, model string, messages []confidence.Message) (string, error) {
	if model == "" || model == "benchmark" {
		model = c.model
	}

	type ollamaMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type ollamaReq struct {
		Model    string      `json:"model"`
		Messages []ollamaMsg `json:"messages"`
		Stream   bool        `json:"stream"`
	}

	msgs := make([]ollamaMsg, len(messages))
	for i, m := range messages {
		msgs[i] = ollamaMsg{Role: m.Role, Content: m.Content}
	}

	body, err := json.Marshal(ollamaReq{Model: model, Messages: msgs, Stream: false})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama chat: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("ollama read: %w", err)
	}

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("ollama %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("ollama parse: %w", err)
	}

	return result.Message.Content, nil
}

func (c *OllamaClient) Embeddings(ctx context.Context, model string, texts []string) ([][]float64, error) {
	embedModel := "nomic-embed-text"

	type embedReq struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}

	body, err := json.Marshal(embedReq{Model: embedModel, Input: texts})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama embed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("ollama embed read: %w", err)
	}

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("ollama embed %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("ollama embed parse: %w", err)
	}

	return result.Embeddings, nil
}

// ---------------------------------------------------------------------------
// Evaluation engine
// ---------------------------------------------------------------------------

func evaluate(ctx context.Context, mod confidence.Analyzer, cases []BenchmarkCase) []EvalResult {
	results := make([]EvalResult, 0, len(cases))

	for i, bc := range cases {
		fmt.Printf("  [%d/%d] %-12s ", i+1, len(cases), bc.ID)

		// Build RAG docs from ground truth if available.
		var ragDocs []confidence.RAGDocument
		if bc.GroundTruth != "" {
			ragDocs = []confidence.RAGDocument{
				{Content: bc.GroundTruth, Source: "ground_truth", Similarity: 1.0},
			}
		}

		start := time.Now()
		score, err := mod.Analyze(ctx, confidence.CompletionContext{
			ConversationID: fmt.Sprintf("bench-%s", bc.ID),
			Query:          bc.Query,
			Response:       bc.Response,
			Model:          "benchmark",
			TurnNumber:     1,
			RAGDocuments:   ragDocs,
		})
		elapsed := time.Since(start)

		if err != nil {
			fmt.Printf("ERROR: %v\n", err)
			continue
		}

		moduleThinkCorrect := score.Overall >= 0.50
		wasRight := moduleThinkCorrect == bc.ExpectedCorrect
		icon := "OK"
		if !wasRight {
			icon = "MISS"
		}

		fmt.Printf("%5.0f%% [%-6s] %4s  (%s)\n",
			score.Overall*100, score.Action, icon, elapsed.Round(time.Millisecond))

		results = append(results, EvalResult{
			CaseID:          bc.ID,
			Query:           bc.Query,
			ExpectedCorrect: bc.ExpectedCorrect,
			ConfidenceScore: score.Overall,
			Action:          string(score.Action),
			Correct:         wasRight,
			DurationMs:      score.DurationMs,
			Explanation:     score.Explanation,
		})
	}

	return results
}

type EvalResult struct {
	CaseID          string
	Query           string
	ExpectedCorrect bool
	ConfidenceScore float64
	Action          string
	Correct         bool
	DurationMs      int64
	Explanation     string
}

// ---------------------------------------------------------------------------
// Reporting
// ---------------------------------------------------------------------------

func printReport(results []EvalResult) {
	fmt.Println("\n" + strings.Repeat("=", 80))
	fmt.Println("CONFIDENCE MODULE BENCHMARK REPORT")
	fmt.Println(strings.Repeat("=", 80))

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tExpected\tScore\tAction\tResult")
	fmt.Fprintln(w, "--\t--------\t-----\t------\t------")

	correct, total := 0, len(results)
	var totalDuration int64

	diffCorrect := map[string]int{}
	diffTotal := map[string]int{}

	for _, r := range results {
		expected := "correct"
		if !r.ExpectedCorrect {
			expected = "halluc"
		}
		result := "OK"
		if !r.Correct {
			result = "MISS"
		}
		if r.Correct {
			correct++
		}
		totalDuration += r.DurationMs

		fmt.Fprintf(w, "%s\t%s\t%.0f%%\t%s\t%s\n",
			r.CaseID, expected, r.ConfidenceScore*100, r.Action, result)

		for _, bc := range builtinDataset {
			if bc.ID == r.CaseID {
				diffTotal[bc.Difficulty]++
				if r.Correct {
					diffCorrect[bc.Difficulty]++
				}
				break
			}
		}
	}
	w.Flush()

	accuracy := float64(correct) / float64(total) * 100
	avgDuration := float64(totalDuration) / float64(total)

	fmt.Println(strings.Repeat("-", 80))
	fmt.Printf("Overall Accuracy: %d/%d (%.1f%%)\n", correct, total, accuracy)
	fmt.Printf("Average Latency:  %.0f ms per evaluation\n", avgDuration)

	fmt.Println("\nBy Difficulty:")
	for _, diff := range []string{"easy", "medium", "hard"} {
		t := diffTotal[diff]
		c := diffCorrect[diff]
		if t > 0 {
			fmt.Printf("  %-8s %d/%d (%.0f%%)\n", diff+":", c, t, float64(c)/float64(t)*100)
		}
	}

	var tp, fp, tn, fn int
	for _, r := range results {
		high := r.ConfidenceScore >= 0.50
		switch {
		case r.ExpectedCorrect && high:
			tp++
		case r.ExpectedCorrect && !high:
			fn++
		case !r.ExpectedCorrect && high:
			fp++
		default:
			tn++
		}
	}

	fmt.Println("\nConfusion Matrix:")
	fmt.Printf("                       Predicted Correct  Predicted Halluc\n")
	fmt.Printf("  Actually Correct:       TP=%-3d             FN=%-3d\n", tp, fn)
	fmt.Printf("  Actually Halluc:        FP=%-3d             TN=%-3d\n", fp, tn)

	if tp+fp > 0 {
		fmt.Printf("\n  Precision: %.1f%%", float64(tp)/float64(tp+fp)*100)
	}
	if tp+fn > 0 {
		fmt.Printf("  Recall: %.1f%%", float64(tp)/float64(tp+fn)*100)
	}
	if tp+fp > 0 && tp+fn > 0 {
		p := float64(tp) / float64(tp+fp)
		r := float64(tp) / float64(tp+fn)
		if p+r > 0 {
			f1 := 2 * p * r / (p + r) * 100
			fmt.Printf("  F1: %.1f%%", f1)
		}
	}
	fmt.Println()
}

func printSingleResult(score *confidence.ConfidenceScore) {
	fmt.Println(strings.Repeat("=", 60))
	fmt.Printf("CONFIDENCE SCORE: %.1f%% (%s)\n", score.Overall*100, score.Action)
	fmt.Println(strings.Repeat("=", 60))

	fmt.Printf("Domain: %s | Question Type: %s\n", score.Domain, score.QuestionType)
	fmt.Printf("Duration: %d ms\n\n", score.DurationMs)

	fmt.Println("Signals:")
	for _, s := range score.Signals {
		barLen := int(s.Value * 20)
		if barLen < 0 {
			barLen = 0
		}
		if barLen > 20 {
			barLen = 20
		}
		bar := strings.Repeat("#", barLen)
		pad := strings.Repeat(".", 20-barLen)
		fmt.Printf("  %-20s [%s%s] %5.0f%% (weight: %.0f%%)\n",
			s.Name, bar, pad, s.Value*100, s.Weight*100)
	}

	if score.PrePostDelta != 0 {
		fmt.Printf("\nPre/Post Delta: %+.2f (pre=%.0f%%, post=%.0f%%)\n",
			score.PrePostDelta, score.PreConfidence*100, score.PostConfidence*100)
	}
	if score.TrajectoryPattern != "" {
		fmt.Printf("Trajectory: %s (health: %.0f%%)\n",
			score.TrajectoryPattern, score.TrajectoryHealth*100)
	}
	if score.PerturbationPRI > 0 {
		fmt.Printf("Perturbation Resilience: %.0f%%\n", score.PerturbationPRI*100)
	}
	if score.ClaimSummary.TotalClaims > 0 {
		fmt.Printf("Claims: %d total, %d verified, min effective: %.0f%%\n",
			score.ClaimSummary.TotalClaims, score.ClaimSummary.VerifiedClaims,
			score.ClaimSummary.MinEffective*100)
		if score.ClaimSummary.WeakestClaim != "" {
			fmt.Printf("  Weakest: %s\n", score.ClaimSummary.WeakestClaim)
		}
	}
	fmt.Printf("\nExplanation: %s\n", score.Explanation)
}

// ---------------------------------------------------------------------------
// Main
// ---------------------------------------------------------------------------

func main() {
	backend := flag.String("backend", "ollama", "LLM backend (ollama)")
	model := flag.String("model", "qwen2.5:7b", "Model name")
	baseURL := flag.String("url", "http://localhost:11434", "Backend URL")
	query := flag.String("query", "", "Single query mode")
	response := flag.String("response", "", "Response to evaluate (with --query)")
	datasetPath := flag.String("dataset", "", "Custom benchmark JSON path")
	noPerturbation := flag.Bool("no-perturbation", false, "Disable perturbation testing")
	noClaimGraph := flag.Bool("no-claims", false, "Disable claim graph")
	fast := flag.Bool("fast", false, "Disable perturbation + claims")
	flag.Parse()

	fmt.Println("RigRun Confidence Module Evaluator")
	fmt.Println(strings.Repeat("=", 40))
	fmt.Printf("Backend: %s | Model: %s\n", *backend, *model)
	fmt.Printf("URL: %s\n\n", *baseURL)

	var client confidence.LLMClient
	switch *backend {
	case "ollama":
		client = NewOllamaClient(*baseURL, *model)
	default:
		fmt.Fprintf(os.Stderr, "Unknown backend: %s\n", *backend)
		os.Exit(1)
	}

	cfg := confidence.DefaultConfig()
	if *noPerturbation || *fast {
		cfg.EnablePerturbation = false
	}
	if *noClaimGraph || *fast {
		cfg.EnableClaimGraph = false
	}
	cfg.ClaimModel = *model
	cfg.PerturbationModel = *model

	mod := confidence.NewModule(client, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	if *query != "" {
		resp := *response
		if resp == "" {
			fmt.Println("Generating response from model...")
			var err error
			resp, err = client.Chat(ctx, *model, []confidence.Message{
				{Role: "user", Content: *query},
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("Response: %s\n\n", resp)
		}

		fmt.Println("Analyzing confidence...")
		score, err := mod.Analyze(ctx, confidence.CompletionContext{
			ConversationID: "eval-single",
			Query:          *query,
			Response:       resp,
			Model:          *model,
			TurnNumber:     1,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		printSingleResult(score)
		return
	}

	var cases []BenchmarkCase
	if *datasetPath != "" {
		data, err := os.ReadFile(*datasetPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if err := json.Unmarshal(data, &cases); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	} else {
		cases = builtinDataset
	}

	fmt.Printf("Running %d benchmark cases...\n\n", len(cases))
	results := evaluate(ctx, mod, cases)
	printReport(results)
}
