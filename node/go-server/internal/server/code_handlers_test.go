// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// =============================================================================
// CODE BLOCK EXTRACTION LOGIC TESTS
// =============================================================================

func TestExtractCodeBlocks_SingleBlock(t *testing.T) {	t.Parallel()

	content := "Hello\n```python\nprint('hi')\n```\nBye"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}

	b := blocks[0]
	if b.Language != "python" {
		t.Errorf("language = %q, want python", b.Language)
	}
	if b.Code != "print('hi')" {
		t.Errorf("code = %q, want print('hi')", b.Code)
	}
	if b.LineStart != 2 {
		t.Errorf("line_start = %d, want 2", b.LineStart)
	}
	if b.LineEnd != 4 {
		t.Errorf("line_end = %d, want 4", b.LineEnd)
	}
}

func TestExtractCodeBlocks_MultipleBlocks(t *testing.T) {	t.Parallel()

	content := "```go\nfmt.Println()\n```\n\nSome text\n\n```rust\nprintln!(\"hi\");\n```"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(blocks))
	}

	if blocks[0].Language != "go" {
		t.Errorf("block[0].language = %q, want go", blocks[0].Language)
	}
	if blocks[1].Language != "rust" {
		t.Errorf("block[1].language = %q, want rust", blocks[1].Language)
	}
}

func TestExtractCodeBlocks_NoBlocks(t *testing.T) {	t.Parallel()

	content := "Just plain text without any code blocks."
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 0 {
		t.Errorf("expected 0 blocks, got %d", len(blocks))
	}
}

func TestExtractCodeBlocks_NoLanguage(t *testing.T) {	t.Parallel()

	content := "```\nsome code\n```"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}
	if blocks[0].Language != "" {
		t.Errorf("language = %q, want empty", blocks[0].Language)
	}
}

func TestExtractCodeBlocks_TildeFence(t *testing.T) {	t.Parallel()

	content := "~~~yaml\nkey: value\n~~~"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}
	if blocks[0].Language != "yaml" {
		t.Errorf("language = %q, want yaml", blocks[0].Language)
	}
}

func TestExtractCodeBlocks_UnterminatedBlock(t *testing.T) {	t.Parallel()

	content := "```python\nprint('hi')\nno closing fence"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 1 {
		t.Fatalf("expected 1 block (unterminated), got %d", len(blocks))
	}
	if blocks[0].Language != "python" {
		t.Errorf("language = %q, want python", blocks[0].Language)
	}
}

func TestExtractCodeBlocks_EmptyContent(t *testing.T) {	t.Parallel()

	blocks := ExtractCodeBlocks("")
	if len(blocks) != 0 {
		t.Errorf("expected 0 blocks for empty content, got %d", len(blocks))
	}
}

func TestExtractCodeBlocks_MultilineCode(t *testing.T) {	t.Parallel()

	content := "```go\nline1\nline2\nline3\n```"
	blocks := ExtractCodeBlocks(content)

	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}
	if blocks[0].Code != "line1\nline2\nline3" {
		t.Errorf("code = %q, want 'line1\\nline2\\nline3'", blocks[0].Code)
	}
}

// =============================================================================
// LANGUAGE DETECTION ENDPOINT TESTS
// =============================================================================

func TestHandleCodeDetectLanguage_Python(t *testing.T) {	t.Parallel()

	srv := NewServer(0)

	body := `{"code": "import os\ndef hello():\n    print('hi')\n"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/code/detect-language", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	srv.handleCodeDetectLanguage(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rr.Code, http.StatusOK, rr.Body.String())
	}

	var resp DetectLanguageResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if resp.Language != "python" {
		t.Errorf("language = %q, want python", resp.Language)
	}
	if resp.Confidence <= 0 {
		t.Errorf("confidence = %f, want > 0", resp.Confidence)
	}
}

func TestHandleCodeDetectLanguage_EmptyCode(t *testing.T) {	t.Parallel()

	srv := NewServer(0)

	body := `{"code": ""}`
	req := httptest.NewRequest(http.MethodPost, "/v1/code/detect-language", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	srv.handleCodeDetectLanguage(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusBadRequest)
	}
}

func TestHandleCodeDetectLanguage_InvalidJSON(t *testing.T) {	t.Parallel()

	srv := NewServer(0)

	req := httptest.NewRequest(http.MethodPost, "/v1/code/detect-language", bytes.NewBufferString("not json"))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	srv.handleCodeDetectLanguage(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusBadRequest)
	}
}

// =============================================================================
// CODE EXTRACT ENDPOINT TESTS
// =============================================================================

func TestHandleCodeExtract_MissingMessageID(t *testing.T) {	t.Parallel()

	srv := NewServer(0)

	req := httptest.NewRequest(http.MethodGet, "/v1/code/extract", nil)
	rr := httptest.NewRecorder()

	srv.handleCodeExtract(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusBadRequest)
	}
}

func TestHandleCodeExtract_NoStore(t *testing.T) {	t.Parallel()

	srv := NewServer(0)
	// conversationStore is nil by default on NewServer.

	req := httptest.NewRequest(http.MethodGet, "/v1/code/extract?message_id=msg-123", nil)
	rr := httptest.NewRecorder()

	srv.handleCodeExtract(rr, req)

	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusServiceUnavailable)
	}
}

// =============================================================================
// PYTHON CODE BLOCK REGEX TESTS (codegen_handler.go)
// =============================================================================

func TestPythonCodeBlockRegex_ValidBlock(t *testing.T) {	t.Parallel()

	content := "Here is an example:\n```python\nfrom docx import Document\nd = Document()\nd.save('test.docx')\n```\nDone."
	matches := pythonCodeBlockRegex.FindAllStringSubmatch(content, -1)
	if len(matches) != 1 {
		t.Fatalf("expected 1 match, got %d", len(matches))
	}
	code := matches[0][1]
	if !strings.Contains(code, "from docx import Document") {
		t.Errorf("expected code to contain 'from docx import Document', got %q", code)
	}
}

func TestPythonCodeBlockRegex_MidLineBackticksIgnored(t *testing.T) {	t.Parallel()

	// Regression test: model outputs backticks mid-sentence that should NOT
	// match as a code fence. Only fences at the start of a line should match.
	content := "To run this, you can use the ```python` tag as follows:\n\nCreate a new Word document\n```\n\nActual code:\n```python\nprint('hello')\n```"
	matches := pythonCodeBlockRegex.FindAllStringSubmatch(content, -1)
	if len(matches) != 1 {
		t.Fatalf("expected 1 match (only the real fence), got %d", len(matches))
	}
	code := matches[0][1]
	if code != "print('hello')" {
		t.Errorf("expected code = %q, got %q", "print('hello')", code)
	}
}

func TestPythonCodeBlockRegex_NoMatch(t *testing.T) {	t.Parallel()

	content := "Just some text with `python` inline code and no fences."
	matches := pythonCodeBlockRegex.FindAllStringSubmatch(content, -1)
	if len(matches) != 0 {
		t.Errorf("expected 0 matches, got %d", len(matches))
	}
}

func TestStripMarkdownFences(t *testing.T) {	t.Parallel()

	tests := []struct {
		input string
		want  string
	}{
		{"```python\nprint('hi')\n```", "print('hi')"},
		{"```py\ncode()\n```", "code()"},
		{"```\nplain\n```", "plain"},
		{"already clean code", "already clean code"},
	}
	for _, tt := range tests {
		got := stripMarkdownFences(tt.input)
		if got != tt.want {
			t.Errorf("stripMarkdownFences(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
