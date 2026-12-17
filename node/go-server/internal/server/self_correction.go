// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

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
// SELF-CORRECTION LOOP (Phase 8.5)
// =============================================================================
//
// After generating a response for Complex+ queries, runs a quick self-check
// prompt asking the model to review its own output for errors, hallucinations,
// or incomplete answers. If issues are found, auto-regenerates with corrections.
//
// Only triggered for Complex/Expert tier queries to avoid wasting compute
// on simple conversational queries.

// selfCheckSystemPrompt is used for the self-review pass.
// /no_think disables Qwen3.5 thinking mode so the model doesn't waste tokens on <think> tags.
const selfCheckSystemPrompt = `You are a response quality checker. Review the following AI response for:
1. Factual errors or incorrect statements
2. Logical inconsistencies
3. Missing important information or incomplete answers
4. Code bugs or syntax errors

Respond with ONLY a JSON object:
{"ok": true} if the response is correct and complete.
{"ok": false, "issues": ["issue1", "issue2"]} if there are problems.

Be conservative — only flag clear errors, not style preferences.
/no_think`

// selfCheckResult holds the outcome of a self-check.
type selfCheckResult struct {
	OK     bool     `json:"ok"`
	Issues []string `json:"issues,omitempty"`
}

// selfCheck runs the model's self-review on a generated response.
// Returns (needsCorrection, issues, error).
func (s *Server) selfCheck(
	ctx context.Context,
	b backend.FullBackend,
	model string,
	originalQuery string,
	response string,
) (bool, []string, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// Truncate long responses to avoid blowing context window on the review
	reviewResponse := response
	if len(reviewResponse) > 4000 {
		reviewResponse = reviewResponse[:4000] + "\n\n[... truncated for review ...]"
	}

	messages := []ollama.Message{
		ollama.NewSystemMessage(selfCheckSystemPrompt),
		ollama.NewUserMessage("Original question: " + originalQuery + "\n\nAI response to check:\n" + reviewResponse),
	}

	opts := &ollama.Options{
		Temperature:     0.1,
		NumPredict:      1000, // Must accommodate thinking (~700 tok) + JSON output
		NumCtx:          DefaultChatNumCtx,
		DisableThinking: true, // Keeps reasoning in content field for stripping
	}

	log.Printf("SELF_CHECK_START | model=%s query_len=%d response_len=%d", model, len(originalQuery), len(reviewResponse))

	resp, err := b.ChatWithOptions(checkCtx, model, messages, opts)
	if err != nil {
		log.Printf("SELF_CHECK_ERR | err=%v", err)
		return false, nil, err
	}

	content := strings.TrimSpace(resp.Message.Content)
	log.Printf("SELF_CHECK_RAW | content_len=%d raw=%q", len(content), truncateString(content, 300))

	// Strip thinking tokens if present
	if idx := strings.Index(content, "</think>"); idx >= 0 {
		content = strings.TrimSpace(content[idx+len("</think>"):])
	}

	// Extract JSON if embedded in text
	if !strings.HasPrefix(content, "{") {
		if start := strings.Index(content, "{"); start >= 0 {
			if end := strings.LastIndex(content, "}"); end > start {
				content = content[start : end+1]
			}
		}
	}

	var result selfCheckResult
	if err := json.Unmarshal([]byte(content), &result); err != nil {
		log.Printf("SELF_CHECK_PARSE_ERR | content=%q err=%v", truncateString(content, 100), err)
		return false, nil, nil // Parse failure = assume OK
	}

	if !result.OK && len(result.Issues) > 0 {
		log.Printf("SELF_CHECK_ISSUES | issues=%d: %v", len(result.Issues), result.Issues)
		return true, result.Issues, nil
	}

	log.Printf("SELF_CHECK_OK | response passed self-review")
	return false, nil, nil
}

// generateCorrectedResponse generates a corrected response given identified issues.
func (s *Server) generateCorrectedResponse(
	ctx context.Context,
	b backend.FullBackend,
	model string,
	messages []ollama.Message,
	originalResponse string,
	issues []string,
) (string, int, error) {
	correctionCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// Build correction prompt
	issueList := strings.Join(issues, "\n- ")
	correctionMsg := ollama.NewUserMessage(
		"Your previous response had the following issues:\n- " + issueList +
			"\n\nPlease provide a corrected response that addresses these issues. " +
			"Do NOT mention the issues or that this is a correction — just give the improved answer.",
	)

	correctionMessages := make([]ollama.Message, len(messages))
	copy(correctionMessages, messages)
	correctionMessages = append(correctionMessages,
		ollama.Message{Role: "assistant", Content: originalResponse},
		correctionMsg,
	)

	opts := &ollama.Options{
		Temperature: 0.3,
		NumCtx:      DefaultChatNumCtx,
	}

	resp, err := b.ChatWithOptions(correctionCtx, model, correctionMessages, opts)
	if err != nil {
		return "", 0, err
	}

	return resp.Message.Content, resp.EvalCount, nil
}
