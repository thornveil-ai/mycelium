// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package ollama provides the HTTP client for communicating with Ollama API.
package ollama

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"
)

// thinkTagRe matches <think>...</think> blocks (including multiline) that
// Qwen3 and similar models may leak into the content field even when thinking
// is handled via the separate `thinking` field. Stripping these prevents raw
// reasoning text from appearing in the user-visible response.
var thinkTagRe = regexp.MustCompile(`(?s)<think>.*?</think>\s*`)

// hallucinatedSourcesRe matches trailing "Sources:", "References:", "Further Reading:",
// etc. sections that local models hallucinate. These contain fabricated URLs since
// the model has no internet access. The pattern matches from the section header to
// the end of the string, including any URLs, numbered lists, or bullet points.
var hallucinatedSourcesRe = regexp.MustCompile(`(?mi)\n---\n\s*\*{0,2}(?:sources?|references?|further reading|citations?|bibliography|links?)\b.*$` +
	`|\n\*{0,2}(?:sources?|references?|further reading|citations?|bibliography)\*{0,2}\s*:?\s*\n(?:[-*\d].*\n?)*$` +
	`|\n#+\s*(?:sources?|references?|further reading|citations?|bibliography)\s*\n(?:.*\n?)*$`)

// StripHallucinatedSources removes trailing source/reference sections that local
// models fabricate. Only strips sections at the END of the content to avoid
// false positives in the middle of legitimate responses.
func StripHallucinatedSources(content string) string {
	if len(content) == 0 {
		return content
	}
	// Fast path: skip regex if no source-like keywords near the end
	lower := strings.ToLower(content)
	tail := lower
	if len(tail) > 500 {
		tail = tail[len(tail)-500:]
	}
	if !strings.Contains(tail, "source") &&
		!strings.Contains(tail, "reference") &&
		!strings.Contains(tail, "further reading") &&
		!strings.Contains(tail, "citation") &&
		!strings.Contains(tail, "bibliography") {
		return content
	}
	cleaned := hallucinatedSourcesRe.ReplaceAllString(content, "")
	return strings.TrimRight(cleaned, "\n\r\t ")
}

// =============================================================================
// STREAM READER
// =============================================================================

// StreamReader handles line-by-line JSON parsing of streaming responses.
type StreamReader struct {
	reader      *bufio.Reader
	// PERFORMANCE: strings.Builder avoids quadratic allocations
	accumulator strings.Builder
	tokenCount  int
	model       string
	firstToken  bool
	startTime   time.Time
	decoder     *json.Decoder // Reusable JSON decoder for optimization
}

// NewStreamReader creates a new stream reader from an io.Reader.
func NewStreamReader(r io.Reader) *StreamReader {
	return &StreamReader{
		reader:     bufio.NewReader(r),
		firstToken: true,
		startTime:  time.Now(),
	}
}

// Process reads the stream and calls the callback for each chunk.
// Blocks until the stream is complete or the context is cancelled.
func (s *StreamReader) Process(ctx context.Context, callback StreamCallback) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			chunk, err := s.readChunk()
			if err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}

			if chunk != nil {
				callback(*chunk)
				if chunk.Done {
					return nil
				}
			}
		}
	}
}

// readChunk reads and parses a single line from the stream.
func (s *StreamReader) readChunk() (*StreamChunk, error) {
	line, err := s.reader.ReadBytes('\n')
	if err != nil {
		if err == io.EOF && len(line) == 0 {
			return nil, io.EOF
		}
		// Try to process the last line even on EOF
		if len(line) == 0 {
			return nil, err
		}
	}

	// Skip empty lines
	if len(line) == 0 {
		return nil, nil
	}

	// Parse the JSON response - use a generic struct to capture tool_calls and thinking
	var response struct {
		Model              string    `json:"model"`
		CreatedAt          time.Time `json:"created_at"`
		Message            struct {
			Role      string     `json:"role"`
			Content   string     `json:"content"`
			Thinking  string     `json:"thinking,omitempty"`
			ToolCalls []ToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
		Done               bool      `json:"done"`
		DoneReason         string    `json:"done_reason,omitempty"`
		TotalDuration      int64     `json:"total_duration,omitempty"`
		LoadDuration       int64     `json:"load_duration,omitempty"`
		PromptEvalCount    int       `json:"prompt_eval_count,omitempty"`
		PromptEvalDuration int64     `json:"prompt_eval_duration,omitempty"`
		EvalCount          int       `json:"eval_count,omitempty"`
		EvalDuration       int64     `json:"eval_duration,omitempty"`
	}
	if err := json.Unmarshal(line, &response); err != nil {
		// Skip malformed lines
		return nil, nil
	}

	// Track the model
	if response.Model != "" {
		s.model = response.Model
	}

	// Extract content and thinking
	content := response.Message.Content
	thinking := response.Message.Thinking

	// Strip <think>...</think> tags that Qwen3 may leak into the content field.
	// These should only appear in the thinking field, not content.
	if content != "" {
		content = stripThinkTags(content)
	}
	if content != "" {
		s.accumulator.WriteString(content)
		s.tokenCount++
	}

	// Build the chunk
	chunk := &StreamChunk{
		Content:     content,
		Thinking:    thinking,
		ToolCalls:   response.Message.ToolCalls,
		Done:        response.Done,
		Model:       s.model,
		DoneReason:  response.DoneReason,
	}

	// Record first token timing
	if s.firstToken && content != "" {
		s.firstToken = false
	}

	// On completion, extract statistics
	if response.Done {
		chunk.TotalDuration = time.Duration(response.TotalDuration)
		chunk.LoadDuration = time.Duration(response.LoadDuration)
		chunk.PromptEvalDuration = time.Duration(response.PromptEvalDuration)
		chunk.EvalDuration = time.Duration(response.EvalDuration)
		chunk.PromptTokens = response.PromptEvalCount
		chunk.CompletionTokens = response.EvalCount
	}

	return chunk, nil
}

// stripThinkTags removes <think>...</think> blocks from content.
// Qwen3 and similar models may produce these in the content field even when
// native thinking is enabled via the separate thinking field.
// For streaming chunks, partial tags (e.g. just "<think>" without "</think>")
// won't match and pass through — they'll be cleaned up in subsequent chunks
// when the full block is accumulated. This is acceptable because the main
// fix (disabling auto-thinking) prevents the vast majority of cases.
func stripThinkTags(s string) string {
	if !strings.Contains(s, "<think>") {
		return s
	}
	return strings.TrimSpace(thinkTagRe.ReplaceAllString(s, ""))
}

// GetAccumulated returns all accumulated content.
func (s *StreamReader) GetAccumulated() string {
	return s.accumulator.String()
}

// GetTokenCount returns the number of tokens received.
func (s *StreamReader) GetTokenCount() int {
	return s.tokenCount
}

// GetModel returns the model name from the stream.
func (s *StreamReader) GetModel() string {
	return s.model
}

// =============================================================================
// STREAM STATISTICS
// =============================================================================

// StreamStats holds statistics collected during streaming.
type StreamStats struct {
	// Timing
	StartTime          time.Time
	FirstTokenTime     time.Time
	EndTime            time.Time

	// Durations (from Ollama response)
	TotalDuration      time.Duration
	LoadDuration       time.Duration
	PromptEvalDuration time.Duration
	EvalDuration       time.Duration

	// Token counts
	PromptTokens       int
	CompletionTokens   int

	// Computed
	TTFT              time.Duration // Time to first token
	TokensPerSecond   float64
}

// NewStreamStats creates a new StreamStats with start time set.
func NewStreamStats() *StreamStats {
	return &StreamStats{
		StartTime: time.Now(),
	}
}

// RecordFirstToken marks the time of first token arrival.
func (s *StreamStats) RecordFirstToken() {
	if s.FirstTokenTime.IsZero() {
		s.FirstTokenTime = time.Now()
		s.TTFT = s.FirstTokenTime.Sub(s.StartTime)
	}
}

// Finalize computes final statistics from the last chunk.
func (s *StreamStats) Finalize(chunk StreamChunk) {
	s.EndTime = time.Now()
	s.TotalDuration = chunk.TotalDuration
	s.LoadDuration = chunk.LoadDuration
	s.PromptEvalDuration = chunk.PromptEvalDuration
	s.EvalDuration = chunk.EvalDuration
	s.PromptTokens = chunk.PromptTokens
	s.CompletionTokens = chunk.CompletionTokens

	// Calculate tokens per second
	if s.EvalDuration > 0 {
		seconds := s.EvalDuration.Seconds()
		s.TokensPerSecond = float64(s.CompletionTokens) / seconds
	}
}

// Format returns a formatted string representation.
func (s *StreamStats) Format() string {
	totalSec := s.TotalDuration.Seconds()
	ttftMs := s.TTFT.Milliseconds()

	return formatStatsDuration(totalSec) + " | " +
		formatStatsInt(s.CompletionTokens) + " tokens | " +
		formatStatsFloat(s.TokensPerSecond) + " tok/s | " +
		"TTFT " + formatStatsInt(int(ttftMs)) + "ms"
}

// =============================================================================
// HELPER FUNCTIONS
// =============================================================================

// formatStatsInt formats an integer without using fmt.
func formatStatsInt(n int) string {
	if n == 0 {
		return "0"
	}

	negative := n < 0
	if negative {
		n = -n
	}

	// Build digits in reverse, then reverse once — O(n) instead of O(n²).
	var buf [20]byte // enough for int64
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}

	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// formatStatsFloat formats a float with one decimal place.
func formatStatsFloat(f float64) string {
	whole := int(f)
	frac := int((f - float64(whole)) * 10)
	if frac < 0 {
		frac = -frac
	}
	return formatStatsInt(whole) + "." + formatStatsInt(frac)
}

// formatStatsDuration formats seconds as a nice duration string.
func formatStatsDuration(seconds float64) string {
	if seconds < 1 {
		ms := int(seconds * 1000)
		return formatStatsInt(ms) + "ms"
	}
	return formatStatsFloat(seconds) + "s"
}

// =============================================================================
// STREAM ACCUMULATOR
// =============================================================================

// StreamAccumulator collects streaming chunks and builds statistics.
type StreamAccumulator struct {
	// PERFORMANCE: strings.Builder avoids quadratic allocations
	content       strings.Builder
	Stats         *StreamStats
	Done          bool
	Error         error
}

// NewStreamAccumulator creates a new accumulator.
func NewStreamAccumulator() *StreamAccumulator {
	return &StreamAccumulator{
		Stats: NewStreamStats(),
	}
}

// Add processes a new chunk.
func (a *StreamAccumulator) Add(chunk StreamChunk) {
	if chunk.Error != nil {
		a.Error = chunk.Error
		a.Done = true
		return
	}

	// Record first token
	if chunk.Content != "" && a.content.Len() == 0 {
		a.Stats.RecordFirstToken()
	}

	// Accumulate content
	a.content.WriteString(chunk.Content)

	// Check if done
	if chunk.Done {
		a.Done = true
		a.Stats.Finalize(chunk)
	}
}

// GetContent returns the accumulated content.
func (a *StreamAccumulator) GetContent() string {
	return a.content.String()
}

// IsDone returns whether streaming is complete.
func (a *StreamAccumulator) IsDone() bool {
	return a.Done
}

// GetError returns any error that occurred.
func (a *StreamAccumulator) GetError() error {
	return a.Error
}

// GetStats returns the collected statistics.
func (a *StreamAccumulator) GetStats() *StreamStats {
	return a.Stats
}
