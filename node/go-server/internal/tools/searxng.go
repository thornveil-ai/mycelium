// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/config"
	"github.com/jeranaias/mycelium/internal/offline"
)

// =============================================================================
// SEARXNG SEARCH EXECUTOR
//
// Uses a local SearxNG instance (Docker) for meta-search across multiple
// engines (Google, Brave, DuckDuckGo, Startpage, etc.). Returns structured
// JSON results — no HTML scraping, no API keys, no rate limiting.
// =============================================================================

// SearxNGSearchExecutor implements web search using a SearxNG instance.
type SearxNGSearchExecutor struct {
	BaseURL    string        // SearxNG instance URL (default: http://localhost:8888)
	MaxResults int           // Max results to return (default: 10)
	Timeout    time.Duration // Request timeout (default: 15s)
}

// searxngResponse represents the JSON response from SearxNG /search?format=json.
type searxngResponse struct {
	Results []searxngResult `json:"results"`
}

type searxngResult struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Engine  string `json:"engine"`
}

// Execute performs a SearxNG search and returns formatted results.
func (e *SearxNGSearchExecutor) Execute(ctx context.Context, params map[string]interface{}) (Result, error) {
	if err := offline.CheckWebFetchAllowed(); err != nil {
		return Result{Success: false, Error: err.Error()}, nil
	}

	// Defaults
	if e.BaseURL == "" {
		e.BaseURL = config.DefaultSearxNGURL
	}
	if e.MaxResults == 0 {
		e.MaxResults = 10
	}
	if e.Timeout == 0 {
		e.Timeout = 20 * time.Second
	}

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

	if len(results) > e.MaxResults {
		results = results[:e.MaxResults]
	}

	return Result{
		Success: true,
		Output:  e.formatResults(query, results),
	}, nil
}

func (e *SearxNGSearchExecutor) search(ctx context.Context, query string) ([]SearchResult, error) {
	searchURL := fmt.Sprintf("%s/search?q=%s&format=json&categories=general",
		strings.TrimRight(e.BaseURL, "/"),
		url.QueryEscape(query),
	)

	ctx, cancel := context.WithTimeout(ctx, e.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: e.Timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SearxNG HTTP error: %d %s", resp.StatusCode, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5*1024*1024))
	if err != nil {
		return nil, err
	}

	var sr searxngResponse
	if err := json.Unmarshal(body, &sr); err != nil {
		return nil, fmt.Errorf("SearxNG JSON parse error: %w", err)
	}

	// Deduplicate by URL
	seen := make(map[string]bool)
	var results []SearchResult
	for _, r := range sr.Results {
		if r.URL == "" || r.Title == "" {
			continue
		}
		if seen[r.URL] {
			continue
		}
		seen[r.URL] = true

		snippet := strings.TrimSpace(r.Content)
		if len(snippet) > 300 {
			snippet = snippet[:300] + "..."
		}

		results = append(results, SearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     r.URL,
			Snippet: snippet,
		})
	}

	return results, nil
}

func (e *SearxNGSearchExecutor) formatResults(query string, results []SearchResult) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("=== SearxNG Search Results for: %s ===\n\n", query))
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
