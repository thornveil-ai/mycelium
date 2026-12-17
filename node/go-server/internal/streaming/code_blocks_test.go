// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"testing"
)

// =============================================================================
// BASIC FENCE DETECTION
// =============================================================================

func TestCodeBlockDetector_SingleBlock(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	events := d.Process("```python\nprint('hello')\n```\n")
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d: %+v", len(events), events)
	}
	if events[0].Type != "code_block_start" || events[0].Language != "python" {
		t.Errorf("event[0] = %+v, want code_block_start with python", events[0])
	}
	if events[1].Type != "code_block_end" {
		t.Errorf("event[1] = %+v, want code_block_end", events[1])
	}
	if d.State() != OutsideCode {
		t.Errorf("state = %v, want OutsideCode", d.State())
	}
}

func TestCodeBlockDetector_NoLanguage(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	events := d.Process("```\nsome code\n```\n")
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[0].Language != "" {
		t.Errorf("language = %q, want empty", events[0].Language)
	}
}

// =============================================================================
// LANGUAGE EXTRACTION
// =============================================================================

func TestCodeBlockDetector_LanguageExtraction(t *testing.T) {	t.Parallel()

	languages := []string{"python", "go", "rust", "javascript", "typescript", "java", "sql", "yaml", "json", "html", "css", "shell", "bash"}

	for _, lang := range languages {
		d := NewCodeBlockDetector()
		events := d.Process("```" + lang + "\ncode\n```\n")
		if len(events) != 2 {
			t.Errorf("lang=%s: expected 2 events, got %d", lang, len(events))
			continue
		}
		if events[0].Language != lang {
			t.Errorf("lang=%s: got language %q", lang, events[0].Language)
		}
	}
}

func TestCodeBlockDetector_LanguageWithWhitespace(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()
	events := d.Process("```  python  \ncode\n```\n")
	if len(events) < 1 {
		t.Fatal("expected at least 1 event")
	}
	if events[0].Language != "python" {
		t.Errorf("language = %q, want 'python'", events[0].Language)
	}
}

// =============================================================================
// CHUNKED INPUT (STREAMING SIMULATION)
// =============================================================================

func TestCodeBlockDetector_ChunkedFence(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	// Send opening fence across two chunks.
	events := d.Process("``")
	if len(events) != 0 {
		t.Fatalf("no events expected from partial fence, got %d", len(events))
	}

	events = d.Process("`python\n")
	if len(events) != 1 {
		t.Fatalf("expected 1 event after completing fence, got %d", len(events))
	}
	if events[0].Type != "code_block_start" || events[0].Language != "python" {
		t.Errorf("event = %+v, want code_block_start python", events[0])
	}

	// Content
	events = d.Process("x = 1\n")
	if len(events) != 0 {
		t.Errorf("expected no events for content, got %d", len(events))
	}

	// Closing fence split across chunks.
	events = d.Process("``")
	if len(events) != 0 {
		t.Fatalf("no events expected from partial closing fence, got %d", len(events))
	}
	events = d.Process("`\n")
	if len(events) != 1 {
		t.Fatalf("expected 1 event for close, got %d", len(events))
	}
	if events[0].Type != "code_block_end" {
		t.Errorf("event = %+v, want code_block_end", events[0])
	}
}

func TestCodeBlockDetector_TokenByToken(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()
	input := "```go\nfmt.Println()\n```\n"

	var allEvents []CodeBlockEvent
	for _, ch := range input {
		events := d.Process(string(ch))
		allEvents = append(allEvents, events...)
	}

	if len(allEvents) != 2 {
		t.Fatalf("expected 2 events from token-by-token, got %d: %+v", len(allEvents), allEvents)
	}
	if allEvents[0].Type != "code_block_start" || allEvents[0].Language != "go" {
		t.Errorf("event[0] = %+v", allEvents[0])
	}
	if allEvents[1].Type != "code_block_end" {
		t.Errorf("event[1] = %+v", allEvents[1])
	}
}

// =============================================================================
// NESTED CODE BLOCKS (TREATED AS CONTENT)
// =============================================================================

func TestCodeBlockDetector_NestedFenceAsContent(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	// Open a block, then encounter ```python inside (like a markdown example).
	// The inner ```python has a language hint, so it should NOT close the block.
	events := d.Process("```markdown\n")
	if len(events) != 1 || events[0].Type != "code_block_start" {
		t.Fatalf("expected code_block_start, got %+v", events)
	}

	events = d.Process("```python\n")
	if len(events) != 0 {
		t.Errorf("nested fence with language should be treated as content, got %+v", events)
	}

	// Still inside the block.
	if d.State() != InsideCode {
		t.Errorf("state = %v, want InsideCode", d.State())
	}

	// Only a bare ``` closes the block.
	events = d.Process("```\n")
	if len(events) != 1 || events[0].Type != "code_block_end" {
		t.Fatalf("expected code_block_end, got %+v", events)
	}
}

// =============================================================================
// TILDE FENCES
// =============================================================================

func TestCodeBlockDetector_TildeFence(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()
	events := d.Process("~~~ruby\nputs 'hi'\n~~~\n")
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[0].Language != "ruby" {
		t.Errorf("language = %q, want ruby", events[0].Language)
	}
}

// =============================================================================
// MULTIPLE BLOCKS
// =============================================================================

func TestCodeBlockDetector_MultipleBlocks(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	input := "text\n```python\nprint(1)\n```\nmore text\n```go\nfmt.Println()\n```\n"
	events := d.Process(input)
	if len(events) != 4 {
		t.Fatalf("expected 4 events (2 blocks), got %d: %+v", len(events), events)
	}
	if events[0].Language != "python" {
		t.Errorf("first block language = %q, want python", events[0].Language)
	}
	if events[2].Language != "go" {
		t.Errorf("second block language = %q, want go", events[2].Language)
	}
}

// =============================================================================
// FLUSH (END OF STREAM)
// =============================================================================

func TestCodeBlockDetector_FlushUnterminatedBlock(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	events := d.Process("```python\ncode")
	// The "code" part is pending (no trailing newline), no close event yet.

	flushEvents := d.Flush()
	// Flush should emit code_block_end for the unterminated block.
	found := false
	for _, e := range flushEvents {
		if e.Type == "code_block_end" {
			found = true
		}
	}
	_ = events
	if !found {
		t.Error("Flush did not emit code_block_end for unterminated block")
	}
}

func TestCodeBlockDetector_FlushPendingFence(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	// Send a fence without trailing newline.
	events := d.Process("```go")
	if len(events) != 0 {
		t.Fatalf("expected no events before newline, got %d", len(events))
	}

	flushEvents := d.Flush()
	// Should see code_block_start from the pending line, then code_block_end from implicit close.
	startFound := false
	endFound := false
	for _, e := range flushEvents {
		if e.Type == "code_block_start" {
			startFound = true
		}
		if e.Type == "code_block_end" {
			endFound = true
		}
	}
	if !startFound {
		t.Error("Flush did not emit code_block_start for pending fence")
	}
	if !endFound {
		t.Error("Flush did not emit code_block_end for implicit close")
	}
}

// =============================================================================
// STATE QUERIES
// =============================================================================

func TestCodeBlockDetector_StateAndLanguage(t *testing.T) {	t.Parallel()

	d := NewCodeBlockDetector()

	if d.State() != OutsideCode {
		t.Errorf("initial state = %v, want OutsideCode", d.State())
	}
	if d.Language() != "" {
		t.Errorf("initial language = %q, want empty", d.Language())
	}

	d.Process("```rust\n")
	if d.State() != InsideCode {
		t.Errorf("state after open = %v, want InsideCode", d.State())
	}
	if d.Language() != "rust" {
		t.Errorf("language = %q, want rust", d.Language())
	}

	d.Process("```\n")
	if d.State() != OutsideCode {
		t.Errorf("state after close = %v, want OutsideCode", d.State())
	}
	if d.Language() != "" {
		t.Errorf("language after close = %q, want empty", d.Language())
	}
}
