// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/offline"
)

// =============================================================================
// PERFORMANCE: Pre-compiled regex for Brave Search HTML parsing
// =============================================================================

var (
	// Brave Search result patterns (2025+ HTML structure)
	// Each result is in: <div class="snippet svelte-..." data-pos="N" data-type="web">
	// Title+URL: <a href="URL" ... class="svelte-14r20fy l1"> ... <div class="title ...">Title</div>
	// Snippet:   <div class="content desktop-default-regular ...">Snippet</div>

	braveResultRegex  = regexp.MustCompile(`(?s)<div[^>]+class="snippet\s+svelte-[^"]*"[^>]+data-type="web"[^>]*>(.+?)</div>\s*</div>\s*</div>\s*</div>`)
	braveTitleRegex   = regexp.MustCompile(`(?s)<div[^>]+class="title[^"]*search-snippet-title[^"]*"[^>]*title="([^"]*)"[^>]*>`)
	braveURLRegex     = regexp.MustCompile(`<a\s+href="([^"]+)"[^>]+class="svelte-[^"]*\s*l1"`)
	braveSnippetRegex = regexp.MustCompile(`(?s)<div[^>]+class="content[^"]*line-clamp-dynamic[^"]*"[^>]*>(.+?)</div>`)
)

// =============================================================================
// BRAVE SEARCH EXECUTOR
// =============================================================================

// BraveSearchExecutor implements web search using Brave Search HTML scraping.
// No API key required — scrapes the public search results page.
type BraveSearchExecutor struct {
	MaxResults int
	Timeout    time.Duration
	UserAgent  string
}

// Execute performs a Brave search and returns formatted results.
func (e *BraveSearchExecutor) Execute(ctx context.Context, params map[string]interface{}) (Result, error) {
	if err := offline.CheckWebFetchAllowed(); err != nil {
		return Result{Success: false, Error: err.Error()}, nil
	}

	// Defaults
	if e.MaxResults == 0 {
		e.MaxResults = 8
	}
	if e.Timeout == 0 {
		e.Timeout = 15 * time.Second
	}
	if e.UserAgent == "" {
		e.UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	}

	// Extract query
	query, ok := params["query"].(string)
	if !ok || query == "" {
		return Result{Success: false, Error: "query parameter is required"}, nil
	}

	results, err := e.search(ctx, query)
	if err != nil {
		return Result{Success: false, Error: err.Error()}, nil
	}

	if len(results) == 0 {
		return Result{
			Success: true,
			Output:  fmt.Sprintf("No results found for: %s", query),
		}, nil
	}

	// Limit results
	if len(results) > e.MaxResults {
		results = results[:e.MaxResults]
	}

	return Result{
		Success: true,
		Output:  e.formatResults(query, results),
	}, nil
}

func (e *BraveSearchExecutor) search(ctx context.Context, query string) ([]SearchResult, error) {
	searchURL := "https://search.brave.com/search?q=" + url.QueryEscape(query)

	req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", e.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	client := &http.Client{Timeout: e.Timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP error: %d %s", resp.StatusCode, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5*1024*1024))
	if err != nil {
		return nil, err
	}

	return e.parseHTML(string(body)), nil
}

func (e *BraveSearchExecutor) parseHTML(html string) []SearchResult {
	var results []SearchResult

	// Strategy: Find all title divs and URL anchors, pair them with snippets.
	// Brave's structure per result:
	//   <div class="snippet" data-pos="N" data-type="web">
	//     <a href="URL" class="svelte-xxx l1">
	//       <div class="title search-snippet-title" title="Full Title">...</div>
	//     </a>
	//     <div class="content ... line-clamp-dynamic">Snippet text</div>
	//   </div>

	titleMatches := braveTitleRegex.FindAllStringSubmatch(html, 30)
	urlMatches := braveURLRegex.FindAllStringSubmatch(html, 30)
	snippetMatches := braveSnippetRegex.FindAllStringSubmatch(html, 30)

	// Use the minimum of title and URL matches
	count := len(titleMatches)
	if len(urlMatches) < count {
		count = len(urlMatches)
	}

	for i := 0; i < count; i++ {
		title := ""
		if len(titleMatches[i]) >= 2 {
			title = cleanHTML(titleMatches[i][1])
		}
		rawURL := ""
		if len(urlMatches[i]) >= 2 {
			rawURL = urlMatches[i][1]
		}

		// Skip non-http URLs (internal brave links, etc.)
		if rawURL == "" || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://")) {
			continue
		}

		snippet := ""
		if i < len(snippetMatches) && len(snippetMatches[i]) >= 2 {
			snippet = cleanHTML(snippetMatches[i][1])
			snippet = strings.TrimSpace(snippet)
			if len(snippet) > 300 {
				snippet = snippet[:300] + "..."
			}
		}

		if title != "" && rawURL != "" {
			results = append(results, SearchResult{
				Title:   title,
				URL:     rawURL,
				Snippet: snippet,
			})
		}
	}

	return results
}

func (e *BraveSearchExecutor) formatResults(query string, results []SearchResult) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("=== Brave Search Results for: %s ===\n\n", query))
	for i, r := range results {
		sb.WriteString(fmt.Sprintf("[%d] %s\n", i+1, r.Title))
		sb.WriteString(fmt.Sprintf("    URL: %s\n", r.URL))
		if r.Snippet != "" {
			sb.WriteString(fmt.Sprintf("    %s\n", r.Snippet))
		}
		sb.WriteString("\n")
	}
	sb.WriteString(fmt.Sprintf("Found %d results.\n", len(results)))
	return sb.String()
}
