// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"strings"
	"testing"
)

func TestDuckDuckGoSearchExecutor_EmptyQuery(t *testing.T) {	t.Parallel()

	exec := &DuckDuckGoSearchExecutor{}
	result, _ := exec.Execute(nil, map[string]interface{}{"query": ""})
	if result.Success { t.Error("expected failure") }
}

func TestDuckDuckGoSearchExecutor_ParseHTML(t *testing.T) {	t.Parallel()

	exec := &DuckDuckGoSearchExecutor{}
	html := "<a class=\"result__a\" href=\"//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com\">Example Title</a>"
	results := exec.parseHTML(html)
	if len(results) < 1 { t.Fatal("expected results") }
	if results[0].Title != "Example Title" { t.Errorf("got %q", results[0].Title) }
}

func TestExtractActualURL(t *testing.T) {	t.Parallel()

	got := extractActualURL("//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com")
	if got != "https://example.com" { t.Errorf("got %q", got) }
	got = extractActualURL("https://example.com/page")
	if got != "https://example.com/page" { t.Errorf("got %q", got) }
}

func TestCleanHTML(t *testing.T) {	t.Parallel()

	result := cleanHTML("<b>Bold</b> &amp; <em>italic</em>")
	if strings.Contains(result, "<") { t.Error("should strip tags") }
	if !strings.Contains(result, "&") { t.Error("should decode entities") }
}

func TestFormatSearchResults(t *testing.T) {	t.Parallel()

	exec := &DuckDuckGoSearchExecutor{}
	results := []SearchResult{{Title: "Test", URL: "https://example.com", Snippet: "A test"}}
	output := exec.formatResults("test", results)
	if !strings.Contains(output, "Test") { t.Error("should contain title") }
}

func TestFormatSearchResultsEmpty(t *testing.T) {	t.Parallel()

	exec := &DuckDuckGoSearchExecutor{}
	output := exec.formatResults("test", nil)
	if !strings.Contains(output, "No results") { t.Error("should say no results") }
}
