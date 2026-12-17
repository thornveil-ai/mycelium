// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// LLM CLASSIFIER CONFIG
// =============================================================================

// LLMClassifierConfig holds configuration for the LLM-assisted classifier.
type LLMClassifierConfig struct {
	// Model is the Ollama model to use for classification (e.g. "qwen3:0.6b").
	Model string
	// Timeout is the hard deadline for a classification call.
	Timeout time.Duration
	// NumPredict is the max tokens the classifier can generate.
	NumPredict int
	// Temperature controls randomness (low = near-deterministic).
	Temperature float64
}

// DefaultClassifierConfig returns sensible defaults for the LLM classifier.
func DefaultClassifierConfig() LLMClassifierConfig {
	return LLMClassifierConfig{
		Model:       "qwen3:0.6b",
		Timeout:     500 * time.Millisecond,
		NumPredict:  80,
		Temperature: 0.1,
	}
}

// =============================================================================
// CLASSIFIER SYSTEM PROMPT
// =============================================================================

// classifierSystemPrompt is sent once to the 1B model and cached in KV.
// Kept short (~175 tokens) to minimize prompt eval time.
const classifierSystemPrompt = `You classify user queries. Output ONLY a single JSON object. No text before or after.
{"c":N,"t":[...],"m":S,"g":B}

c = complexity 0-4: 0=trivial(greeting,thanks), 1=simple(lookup,fact), 2=moderate(how/why,debug), 3=complex(analysis,implement,explain), 4=expert(architecture,tradeoffs)
t = needed capabilities, array of: "chat","code","file","web","vision","diagram","math","research"
m = minimum model size: 1,3,7,8,14
g = needs file generation: true/false

Examples:
"hi" -> {"c":0,"t":["chat"],"m":1,"g":false}
"make me a Word doc about dogs" -> {"c":2,"t":["code","file"],"m":7,"g":true}
"explain quicksort" -> {"c":3,"t":["chat","code"],"m":7,"g":false}
"create an excel spreadsheet" -> {"c":2,"t":["code","file"],"m":7,"g":true}
"draw a flowchart of auth" -> {"c":2,"t":["diagram"],"m":7,"g":false}
"what is 2+2" -> {"c":0,"t":["chat","math"],"m":1,"g":false}
/no_think`

// =============================================================================
// LLM CLASSIFIER
// =============================================================================

// LLMClassifier uses a small/fast LLM to classify queries with structured JSON.
// Falls back to keyword-based classification on timeout or parse failure.
type LLMClassifier struct {
	backend backend.InferenceBackend
	config  LLMClassifierConfig
	cache   *ClassificationCache
}

// NewLLMClassifier creates a new LLM-assisted classifier.
func NewLLMClassifier(b backend.InferenceBackend, config LLMClassifierConfig) *LLMClassifier {
	return &LLMClassifier{
		backend: b,
		config:  config,
		cache:   NewClassificationCache(1000, 30*time.Minute),
	}
}

// ClassifyWithFallback is the full classification pipeline:
// 1. Trivial pre-filter (< 1ms)
// 2. Cache check
// 3. LLM classifier (~100-150ms)
// 4. Keyword fallback (if LLM fails)
//
// Always returns a non-nil classification.
func (lc *LLMClassifier) ClassifyWithFallback(ctx context.Context, query string) *LLMClassification {
	// Layer 1: Trivial pre-filter — skip LLM for obvious cases
	if result := isTrivialPreFilter(query); result != nil {
		return result
	}

	// Layer 2: Cache check
	if cached := lc.cache.Get(query); cached != nil {
		return cached
	}

	// Layer 3: LLM classification
	result, ok := lc.classify(ctx, query)
	if ok {
		lc.cache.Put(query, result)
		log.Printf("[LLM_CLASSIFY_OK] q=%q c=%d m=%d g=%v t=%v",
			truncate(query, 60), result.C, result.M, result.G, result.T)
		return result
	}

	// Layer 4: Keyword fallback
	fallback := KeywordFallback(query)
	log.Printf("[LLM_CLASSIFY_FALLBACK] q=%q c=%d m=%d g=%v",
		truncate(query, 60), fallback.C, fallback.M, fallback.G)
	return fallback
}

// classify sends the query to the 1B model and parses the JSON response.
func (lc *LLMClassifier) classify(ctx context.Context, query string) (*LLMClassification, bool) {
	if lc.backend == nil {
		return nil, false
	}

	// Create timeout context
	classCtx, cancel := context.WithTimeout(ctx, lc.config.Timeout)
	defer cancel()

	messages := []ollama.Message{
		ollama.NewSystemMessage(classifierSystemPrompt),
		ollama.NewUserMessage(query),
	}

	opts := &ollama.Options{
		Temperature: lc.config.Temperature,
		NumPredict:  lc.config.NumPredict,
		NumCtx:      512, // Small context for classifier
	}

	resp, err := lc.backend.ChatWithFormat(classCtx, lc.config.Model, messages, opts, "json")
	if err != nil {
		log.Printf("[LLM_CLASSIFY_ERR] model=%s err=%v", lc.config.Model, err)
		return nil, false
	}

	return parseClassifierResponse(resp.Message.Content)
}

// Warmup sends a dummy query to load the classifier model into VRAM.
// Should be called once at startup in a background goroutine.
// Uses a generous 30s timeout since this is a cold model load, not a per-query call.
func (lc *LLMClassifier) Warmup(ctx context.Context) {
	log.Printf("[LLM_CLASSIFY] Warming up classifier model %s...", lc.config.Model)
	start := time.Now()

	// Use a longer timeout for warmup (cold model load from disk to VRAM).
	// The per-query timeout (300ms) assumes the model is already hot.
	warmupCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	messages := []ollama.Message{
		ollama.NewSystemMessage(classifierSystemPrompt),
		ollama.NewUserMessage("hello"),
	}

	opts := &ollama.Options{
		Temperature: lc.config.Temperature,
		NumPredict:  lc.config.NumPredict,
		NumCtx:      512,
	}

	resp, err := lc.backend.ChatWithFormat(warmupCtx, lc.config.Model, messages, opts, "json")
	elapsed := time.Since(start)
	if err != nil {
		log.Printf("[LLM_CLASSIFY] Warmup failed in %dms: %v — will use keyword fallback until model loads", elapsed.Milliseconds(), err)
		return
	}

	result, ok := parseClassifierResponse(resp.Message.Content)
	if ok {
		log.Printf("[LLM_CLASSIFY] Warmup complete in %dms (c=%d) — classifier ready", elapsed.Milliseconds(), result.C)
		// Cache the warmup result
		lc.cache.Put("hello", result)
	} else {
		log.Printf("[LLM_CLASSIFY] Warmup parse failed in %dms — will use keyword fallback", elapsed.Milliseconds())
	}
}

// =============================================================================
// PRE-FILTER
// =============================================================================

// trivialGreetings are exact-match strings that bypass the LLM entirely.
var trivialGreetings = map[string]bool{
	"hi": true, "hello": true, "hey": true, "yo": true,
	"thanks": true, "thank you": true, "thx": true, "ty": true,
	"ok": true, "okay": true, "sure": true, "yes": true, "no": true,
	"bye": true, "goodbye": true, "good morning": true, "good evening": true,
	"good night": true, "gm": true, "gn": true,
}

// commandKeywords are words that indicate intent even in short queries.
// If any of these appear, the pre-filter will NOT shortcircuit.
var commandKeywords = []string{
	"make", "create", "write", "generate", "build", "draw",
	"excel", "word", "powerpoint", "pdf", "docx", "xlsx", "pptx",
	"spreadsheet", "document", "presentation", "image", "chart",
	"code", "script", "function", "program",
	"explain", "analyze", "compare", "implement", "debug", "fix",
	"file", "upload", "download",
}

// isTrivialPreFilter returns a classification for obviously trivial queries,
// or nil if the query should go to the LLM classifier.
func isTrivialPreFilter(query string) *LLMClassification {
	q := strings.ToLower(strings.TrimSpace(query))

	// Exact match on known greetings
	if trivialGreetings[q] {
		return &LLMClassification{C: 0, T: []string{"chat"}, M: 1, G: false}
	}

	// Short queries (1-2 words) without command keywords
	words := strings.Fields(q)
	if len(words) <= 2 {
		for _, kw := range commandKeywords {
			if strings.Contains(q, kw) {
				return nil // Has intent — let LLM classify
			}
		}
		return &LLMClassification{C: 0, T: []string{"chat"}, M: 1, G: false}
	}

	return nil // Not trivial — needs LLM classification
}

// =============================================================================
// KEYWORD FALLBACK
// =============================================================================

// KeywordFallback wraps the existing ClassifyComplexity and ClassifyType
// into an LLMClassification struct. Used when the LLM classifier is not
// available or fails. Exported for use by server.go when no classifier is wired.
func KeywordFallback(query string) *LLMClassification {
	complexity := ClassifyComplexity(query)
	qType := ClassifyType(query)

	result := &LLMClassification{
		T: []string{},
		G: false,
	}

	// Map QueryComplexity to C value
	switch complexity {
	case ComplexityTrivial:
		result.C = 0
		result.M = 1
	case ComplexitySimple:
		result.C = 1
		result.M = 1
	case ComplexityModerate:
		result.C = 2
		result.M = 7
	case ComplexityComplex:
		result.C = 3
		result.M = 7
	case ComplexityExpert:
		result.C = 4
		result.M = 14
	}

	// Map QueryType to capabilities
	switch qType {
	case QueryTypeCodeGeneration:
		result.T = []string{"code"}
	case QueryTypeRefactoring, QueryTypeDebugging:
		result.T = []string{"code"}
	case QueryTypeArchitecture, QueryTypePlanning:
		result.T = []string{"chat", "code"}
	case QueryTypeExplanation:
		result.T = []string{"chat"}
	case QueryTypeReview:
		result.T = []string{"code"}
	default:
		result.T = []string{"chat"}
	}

	// Heuristic: detect file generation intent from keywords
	q := strings.ToLower(query)
	fileKeywords := []string{
		"word doc", "docx", "spreadsheet", "xlsx", "excel",
		"powerpoint", "pptx", "presentation", "pdf",
		"generate a file", "create a file", "make a file",
		"generate a document", "create a document", "make a document",
		"make me a", "create me a", "generate me a",
	}
	for _, kw := range fileKeywords {
		if strings.Contains(q, kw) {
			result.G = true
			result.T = appendUnique(result.T, "file")
			result.T = appendUnique(result.T, "code")
			if result.M < 7 {
				result.M = 7
			}
			if result.C < 2 {
				result.C = 2
			}
			break
		}
	}

	return result
}

// =============================================================================
// RESPONSE PARSING
// =============================================================================

// parseClassifierResponse parses the JSON output from the classifier model.
// Returns (classification, true) on success, (nil, false) on failure.
// Handles Qwen3 models that emit <think>...</think> blocks before JSON output.
func parseClassifierResponse(content string) (*LLMClassification, bool) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, false
	}

	// Strip Qwen3 thinking tokens: <think>...</think> blocks before JSON
	if idx := strings.Index(content, "</think>"); idx >= 0 {
		content = strings.TrimSpace(content[idx+len("</think>"):])
	}

	// Extract JSON object if surrounded by other text (e.g., markdown fences)
	if !strings.HasPrefix(content, "{") {
		if start := strings.Index(content, "{"); start >= 0 {
			if end := strings.LastIndex(content, "}"); end > start {
				content = content[start : end+1]
			}
		}
	}

	var result LLMClassification
	if err := json.Unmarshal([]byte(content), &result); err != nil {
		log.Printf("[LLM_CLASSIFY_PARSE_ERR] content=%q err=%v", truncate(content, 100), err)
		return nil, false
	}

	// Validate and clamp values
	if result.C < 0 {
		result.C = 0
	}
	if result.C > 4 {
		result.C = 4
	}
	if result.M < 1 {
		result.M = 1
	}
	if result.M > 14 {
		result.M = 14
	}
	if result.T == nil {
		result.T = []string{"chat"}
	}

	return &result, true
}

// =============================================================================
// HELPERS
// =============================================================================

// truncate shortens a string to maxLen characters for logging.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// appendUnique appends a value to a slice only if it's not already present.
func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}
