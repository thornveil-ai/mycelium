// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"strings"
	"sync"
)

// CodeBlockState represents the parser state for fenced code block detection.
type CodeBlockState int

const (
	// OutsideCode indicates the parser is outside any fenced code block.
	OutsideCode CodeBlockState = iota
	// InsideCode indicates the parser is inside a fenced code block.
	InsideCode
)

// CodeBlockEvent represents a code block boundary event emitted during streaming.
type CodeBlockEvent struct {
	// Type is either "code_block_start" or "code_block_end".
	Type string `json:"type"`
	// Language is the language hint from the opening fence (empty if none).
	Language string `json:"language,omitempty"`
}

// CodeBlockDetector tracks fenced code block boundaries in streaming content.
// It processes chunks of text incrementally and emits CodeBlockEvent values
// when entering or leaving a fenced code block.
type CodeBlockDetector struct {
	mu       sync.Mutex
	state    CodeBlockState
	language string
	// pending holds a partial line that hasn't been terminated by a newline yet.
	pending string
}

// NewCodeBlockDetector creates a new CodeBlockDetector in the OutsideCode state.
func NewCodeBlockDetector() *CodeBlockDetector {
	return &CodeBlockDetector{
		state: OutsideCode,
	}
}

// State returns the current parser state.
func (d *CodeBlockDetector) State() CodeBlockState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

// Language returns the language of the current code block, or empty if outside.
func (d *CodeBlockDetector) Language() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.language
}

// Process feeds a chunk of streaming content to the detector and returns any
// code block boundary events. Chunks may be arbitrary slices of the stream;
// the detector handles fence markers that span chunk boundaries.
func (d *CodeBlockDetector) Process(chunk string) []CodeBlockEvent {
	d.mu.Lock()
	defer d.mu.Unlock()

	var events []CodeBlockEvent

	// Combine pending partial line with the new chunk.
	text := d.pending + chunk
	d.pending = ""

	// Split into lines, keeping track of whether the last segment is complete.
	lines := strings.Split(text, "\n")

	// If the text does not end with a newline, the last segment is incomplete.
	lastComplete := strings.HasSuffix(text, "\n")

	for i, line := range lines {
		isLast := i == len(lines)-1

		// If this is the last segment and the original text didn't end with
		// a newline, buffer it as pending for the next chunk.
		if isLast && !lastComplete {
			d.pending = line
			break
		}

		trimmed := strings.TrimSpace(line)
		if evt := d.processLine(trimmed); evt != nil {
			events = append(events, *evt)
		}
	}

	return events
}

// Flush processes any remaining pending content. Call this when the stream ends
// to handle a final fence marker that was not followed by a newline.
func (d *CodeBlockDetector) Flush() []CodeBlockEvent {
	d.mu.Lock()
	defer d.mu.Unlock()

	var events []CodeBlockEvent

	if d.pending != "" {
		trimmed := strings.TrimSpace(d.pending)
		d.pending = ""
		if evt := d.processLine(trimmed); evt != nil {
			events = append(events, *evt)
		}
	}

	// If we're still inside a code block at end-of-stream, emit an implicit close.
	if d.state == InsideCode {
		events = append(events, CodeBlockEvent{Type: "code_block_end"})
		d.state = OutsideCode
		d.language = ""
	}

	return events
}

// processLine checks a single trimmed line for a fence marker and returns an
// event if a state transition occurs. Must be called under d.mu.
func (d *CodeBlockDetector) processLine(trimmed string) *CodeBlockEvent {
	fence, lang := parseFence(trimmed)
	if !fence {
		return nil
	}

	switch d.state {
	case OutsideCode:
		d.state = InsideCode
		d.language = lang
		return &CodeBlockEvent{Type: "code_block_start", Language: lang}
	case InsideCode:
		// A closing fence must be a bare ``` (no language hint).
		// If the line has a language hint (e.g. ```python inside a block),
		// treat it as content (nested code block in markdown is just content).
		if lang != "" {
			return nil
		}
		d.state = OutsideCode
		evt := &CodeBlockEvent{Type: "code_block_end"}
		d.language = ""
		return evt
	}

	return nil
}

// parseFence checks whether a trimmed line is a fence marker (``` or ~~~).
// Returns (true, language) if it is a fence, (false, "") otherwise.
func parseFence(trimmed string) (bool, string) {
	// Check for backtick fence.
	if strings.HasPrefix(trimmed, "```") {
		lang := strings.TrimSpace(trimmed[3:])
		// Strip any trailing backticks from the language hint (e.g. ```python```)
		lang = strings.TrimRight(lang, "`")
		lang = strings.TrimSpace(lang)
		return true, lang
	}

	// Check for tilde fence.
	if strings.HasPrefix(trimmed, "~~~") {
		lang := strings.TrimSpace(trimmed[3:])
		lang = strings.TrimRight(lang, "~")
		lang = strings.TrimSpace(lang)
		return true, lang
	}

	return false, ""
}
