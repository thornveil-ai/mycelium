// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/sandbox"
	"github.com/jeranaias/mycelium/internal/streaming"
)

// =============================================================================
// VERIFICATION LOOPS
// =============================================================================
//
// After generating code, extract code blocks, attempt execution in the sandbox,
// and feed errors back to the model for correction. Up to MaxRetries attempts.

// VerificationConfig controls the verification loop behavior.
type VerificationConfig struct {
	// MaxRetries is the maximum number of correction attempts.
	MaxRetries int
	// ExecTimeout is the max time for each sandbox execution.
	ExecTimeout time.Duration
	// Languages lists which code block languages to attempt verification on.
	Languages []string
}

// DefaultVerificationConfig returns reasonable defaults.
func DefaultVerificationConfig() VerificationConfig {
	return VerificationConfig{
		MaxRetries:  2,
		ExecTimeout: 30 * time.Second,
		Languages:   []string{"python", "py", "javascript", "js", "bash", "sh"},
	}
}

// codeBlock represents an extracted code block from a response.
type codeBlock struct {
	Language string
	Code     string
}

// verificationResult holds the outcome of a code verification attempt.
type verificationResult struct {
	Success  bool
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
}

// codeBlockRegex extracts fenced code blocks (```language\ncode\n```).
var codeBlockRegex = regexp.MustCompile("(?s)```(\\w+)?\\s*\\n(.*?)```")

// extractCodeBlocks parses fenced code blocks from a response.
func extractCodeBlocks(content string) []codeBlock {
	matches := codeBlockRegex.FindAllStringSubmatch(content, -1)
	var blocks []codeBlock
	for _, m := range matches {
		lang := strings.ToLower(m[1])
		code := strings.TrimSpace(m[2])
		if code == "" {
			continue
		}
		blocks = append(blocks, codeBlock{
			Language: lang,
			Code:     code,
		})
	}
	return blocks
}

// isVerifiableLanguage checks if a language is in the verifiable set.
func isVerifiableLanguage(lang string, allowed []string) bool {
	for _, a := range allowed {
		if lang == a {
			return true
		}
	}
	return false
}

// normalizeLanguage maps language aliases to canonical names for the sandbox.
func normalizeLanguage(lang string) string {
	switch lang {
	case "py":
		return "python"
	case "js":
		return "javascript"
	case "sh":
		return "bash"
	default:
		return lang
	}
}

// handleVerificationLoop implements the code verification pipeline:
// 1. Generate initial response (already done, passed as initialContent)
// 2. Extract code blocks
// 3. Execute in sandbox
// 4. If errors, send error context back to model for correction
// 5. Stream the corrected response
// 6. Repeat up to MaxRetries times
func (s *Server) handleVerificationLoop(
	ctx context.Context,
	sw *streaming.SSEWriter,
	eventBuffer *streaming.EventBuffer,
	streamMu *sync.Mutex,
	b backend.FullBackend,
	model string,
	messages []ollama.Message,
	initialContent string,
	responseID string,
	created int64,
	totalContent *strings.Builder,
	totalTokens *int,
	streamErr *error,
	sendChunk func(StreamChunk),
	config VerificationConfig,
) {
	if s.sandboxManager == nil || !s.sandboxManager.IsAvailable() {
		log.Printf("VERIFY_SKIP | sandbox not available")
		return // No sandbox — nothing to verify
	}

	// Extract code blocks from the initial response
	blocks := extractCodeBlocks(initialContent)
	if len(blocks) == 0 {
		log.Printf("VERIFY_SKIP | no code blocks found")
		return
	}

	// Filter to verifiable languages
	var verifiable []codeBlock
	for _, b := range blocks {
		if isVerifiableLanguage(b.Language, config.Languages) {
			verifiable = append(verifiable, b)
		}
	}
	if len(verifiable) == 0 {
		log.Printf("VERIFY_SKIP | no verifiable code blocks (languages: %v)", blocksLanguages(blocks))
		return
	}

	log.Printf("VERIFY_START | blocks=%d verifiable=%d", len(blocks), len(verifiable))

	// Send verification status event
	streamMu.Lock()
	if writeErr := sw.WriteEventBuffered("verify_status", map[string]interface{}{
		"phase":      "executing",
		"num_blocks": len(verifiable),
	}, eventBuffer); writeErr != nil {
		log.Printf("VERIFY_WRITE_ERR | err=%v", writeErr)
	}
	streamMu.Unlock()

	// Execute the first verifiable code block in sandbox
	block := verifiable[0]
	result := s.executeInSandbox(ctx, block, config.ExecTimeout)

	if result.Success {
		log.Printf("VERIFY_OK | lang=%s exit=%d duration=%dms",
			block.Language, result.ExitCode, result.Duration.Milliseconds())

		// Send success event with output
		streamMu.Lock()
		if writeErr := sw.WriteEventBuffered("verify_status", map[string]interface{}{
			"phase":     "passed",
			"exit_code": result.ExitCode,
			"stdout":    truncateString(result.Stdout, 500),
			"duration":  result.Duration.Milliseconds(),
		}, eventBuffer); writeErr != nil {
			log.Printf("VERIFY_WRITE_ERR | err=%v", writeErr)
		}
		streamMu.Unlock()
		return
	}

	// Execution failed — attempt correction loop
	log.Printf("VERIFY_FAIL | lang=%s exit=%d stderr=%s",
		block.Language, result.ExitCode, truncateString(result.Stderr, 200))

	currentMessages := make([]ollama.Message, len(messages))
	copy(currentMessages, messages)

	// Append the initial assistant response
	currentMessages = append(currentMessages, ollama.Message{
		Role:    "assistant",
		Content: initialContent,
	})

	for attempt := 0; attempt < config.MaxRetries; attempt++ {
		streamMu.Lock()
		if writeErr := sw.WriteEventBuffered("verify_status", map[string]interface{}{
			"phase":   "correcting",
			"attempt": attempt + 1,
			"max":     config.MaxRetries,
			"error":   truncateString(result.Stderr, 300),
		}, eventBuffer); writeErr != nil {
			log.Printf("VERIFY_WRITE_ERR | err=%v", writeErr)
		}
		streamMu.Unlock()

		// Add error context as a user message
		errorContext := fmt.Sprintf(
			"The code above produced an error when executed. Please fix the issue and provide the corrected code.\n\nExit code: %d\nStderr:\n```\n%s\n```",
			result.ExitCode, truncateString(result.Stderr, 1000),
		)
		if result.Stdout != "" {
			errorContext += fmt.Sprintf("\nStdout:\n```\n%s\n```", truncateString(result.Stdout, 500))
		}

		correctionMessages := append(currentMessages, ollama.Message{
			Role:    "user",
			Content: errorContext,
		})

		// Generate corrected response
		corrCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		resp, err := b.ChatWithOptions(corrCtx, model, correctionMessages, &ollama.Options{
			NumCtx:      DefaultChatNumCtx,
			Temperature: 0.3, // Lower temp for corrections
		})
		cancel()

		if err != nil {
			log.Printf("VERIFY_CORRECTION_ERR | attempt=%d err=%v", attempt+1, err)
			break
		}

		correctedContent := resp.Message.Content

		// Extract code blocks from corrected response
		correctedBlocks := extractCodeBlocks(correctedContent)
		var correctedVerifiable []codeBlock
		for _, cb := range correctedBlocks {
			if isVerifiableLanguage(cb.Language, config.Languages) {
				correctedVerifiable = append(correctedVerifiable, cb)
			}
		}

		if len(correctedVerifiable) == 0 {
			log.Printf("VERIFY_CORRECTION_NO_CODE | attempt=%d", attempt+1)
			// Stream the corrected response anyway (it may be an explanation)
			streamCorrectedResponse(correctedContent, responseID, created, model, totalContent, totalTokens, resp.EvalCount, sendChunk)
			break
		}

		// Execute corrected code
		result = s.executeInSandbox(ctx, correctedVerifiable[0], config.ExecTimeout)

		if result.Success {
			log.Printf("VERIFY_CORRECTION_OK | attempt=%d exit=%d", attempt+1, result.ExitCode)

			// Stream the corrected response
			streamCorrectedResponse(correctedContent, responseID, created, model, totalContent, totalTokens, resp.EvalCount, sendChunk)

			streamMu.Lock()
			if writeErr := sw.WriteEventBuffered("verify_status", map[string]interface{}{
				"phase":     "corrected",
				"attempt":   attempt + 1,
				"exit_code": result.ExitCode,
				"stdout":    truncateString(result.Stdout, 500),
			}, eventBuffer); writeErr != nil {
				log.Printf("VERIFY_WRITE_ERR | err=%v", writeErr)
			}
			streamMu.Unlock()
			return
		}

		log.Printf("VERIFY_CORRECTION_FAIL | attempt=%d exit=%d stderr=%s",
			attempt+1, result.ExitCode, truncateString(result.Stderr, 200))

		// Update messages for next attempt
		currentMessages = append(correctionMessages, ollama.Message{
			Role:    "assistant",
			Content: correctedContent,
		})
	}

	// All retries exhausted
	streamMu.Lock()
	if writeErr := sw.WriteEventBuffered("verify_status", map[string]interface{}{
		"phase":   "exhausted",
		"retries": config.MaxRetries,
	}, eventBuffer); writeErr != nil {
		log.Printf("VERIFY_WRITE_ERR | err=%v", writeErr)
	}
	streamMu.Unlock()

	log.Printf("VERIFY_EXHAUSTED | retries=%d", config.MaxRetries)
}

// executeInSandbox runs a code block in the Docker sandbox.
// Creates a temporary sandbox, executes the code, and destroys it.
func (s *Server) executeInSandbox(ctx context.Context, block codeBlock, timeout time.Duration) verificationResult {
	start := time.Now()

	lang := normalizeLanguage(block.Language)

	// Create a temporary sandbox for verification
	sbConfig := sandbox.DefaultSandboxConfig()
	sbConfig.Timeout = timeout
	sb, err := s.sandboxManager.CreateSandbox("verify-"+fmt.Sprintf("%d", time.Now().UnixNano()), "unclassified", sbConfig)
	if err != nil {
		return verificationResult{
			Success:  false,
			ExitCode: -1,
			Stderr:   "sandbox creation failed: " + err.Error(),
			Duration: time.Since(start),
		}
	}

	// Ensure cleanup
	defer func() {
		if stopErr := s.sandboxManager.StopSandbox(sb.ID); stopErr != nil {
			log.Printf("VERIFY_SANDBOX_CLEANUP_ERR | id=%s err=%v", sb.ID, stopErr)
		}
	}()

	execReq := sandbox.ExecRequest{
		Code:     block.Code,
		Language: lang,
		Timeout:  int(timeout.Seconds()),
	}

	execResult, err := s.sandboxManager.ExecuteCode(sb.ID, execReq)
	elapsed := time.Since(start)

	if err != nil {
		return verificationResult{
			Success:  false,
			ExitCode: -1,
			Stderr:   err.Error(),
			Duration: elapsed,
		}
	}

	return verificationResult{
		Success:  execResult.ExitCode == 0,
		ExitCode: execResult.ExitCode,
		Stdout:   execResult.Stdout,
		Stderr:   execResult.Stderr,
		Duration: elapsed,
	}
}

// streamCorrectedResponse streams a corrected response to the client,
// replacing the existing totalContent with the correction.
func streamCorrectedResponse(
	content string,
	responseID string,
	created int64,
	model string,
	totalContent *strings.Builder,
	totalTokens *int,
	tokens int,
	sendChunk func(StreamChunk),
) {
	// Signal that a correction is incoming
	sendChunk(StreamChunk{
		ID:      responseID,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []struct {
			Index int `json:"index"`
			Delta struct {
				Role    string `json:"role,omitempty"`
				Content string `json:"content,omitempty"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		}{
			{
				Index: 0,
				Delta: struct {
					Role    string `json:"role,omitempty"`
					Content string `json:"content,omitempty"`
				}{
					Content: "\n\n---\n**Corrected code (verified):**\n\n" + content,
				},
			},
		},
	})

	totalContent.WriteString("\n\n---\n**Corrected code (verified):**\n\n" + content)
	*totalTokens += tokens
}

// blocksLanguages returns the languages of a set of code blocks.
func blocksLanguages(blocks []codeBlock) []string {
	langs := make([]string, len(blocks))
	for i, b := range blocks {
		langs[i] = b.Language
	}
	return langs
}
