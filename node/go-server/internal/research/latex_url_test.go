// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
package research

import (
	"strings"
	"testing"
)

func TestLatexEscapeBackslash(t *testing.T) {
	// The old code would produce \textbackslash\{\} (double-escaped braces)
	result := latexEscape(`path\to\file`)
	if strings.Contains(result, `\textbackslash\{`) {
		t.Errorf("Backslash braces got double-escaped: %s", result)
	}
	if !strings.Contains(result, `\textbackslash{}`) {
		t.Errorf("Expected \\textbackslash{} but got: %s", result)
	}
	t.Logf("latexEscape backslash result: %s", result)
}

func TestSanitizeURL(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"plain URL", "https://example.com/page", "https://example.com/page"},
		{"URL with braces", "https://example.com/{id}/page", "https://example.com/%7Bid%7D/page"},
		{"URL with spaces", "https://example.com/my page", "https://example.com/my%20page"},
		{"complex URL", "https://news.com/article?q={topic}&f=1", "https://news.com/article?q=%7Btopic%7D&f=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeURL(tt.input)
			if got != tt.want {
				t.Errorf("sanitizeURL(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestInlineToLatexCitation(t *testing.T) {
	sources := []Source{
		{ID: 1, Title: "Quantum Computing: 2025 & Beyond", URL: "https://example.com/quantum{2025}", Domain: "example.com"},
		{ID: 2, Title: "Test with % sign", URL: "https://example.com/page%20test", Domain: "example.com"},
	}

	// Test citation — should use domain-only format, no \url{}
	result := inlineToLatex("Some text [^cite:1] more text", sources)
	t.Logf("Citation result: %s", result)

	// Should NOT have \url{} in footnotes (domain-only format)
	if strings.Contains(result, `\url{`) {
		t.Error("Footnotes should not contain \\url{} — use domain-only format")
	}
	// Should have domain in \texttt{}
	if !strings.Contains(result, `\texttt{example.com}`) {
		t.Error("Expected domain name in footnote")
	}

	// Test citation with % in URL — should not appear in footnote at all
	result2 := inlineToLatex("Another [^cite:2] reference", sources)
	t.Logf("Citation result 2: %s", result2)
	if strings.Contains(result2, `%20`) {
		t.Error("URL with percent-encoding should not appear in footnote")
	}
}
