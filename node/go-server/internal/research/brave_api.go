// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/config"
	"github.com/jeranaias/mycelium/internal/offline"
)

// =============================================================================
// BRAVE SEARCH API PROVIDER (T12-1)
//
// Uses the Brave Search API (api.search.brave.com) with an API key.
// Primary search provider when BRAVE_API_KEY is set.
// Falls back to DuckDuckGo when the key is missing or the API fails.
// =============================================================================

// BraveSearchProvider implements web search using the Brave Search API.
// Requires a valid API key (BRAVE_API_KEY env var).
type BraveSearchProvider struct {
	APIKey     string
	MaxResults int
	Timeout    time.Duration
}

// braveAPIResponse represents the JSON response from the Brave Search API.
type braveAPIResponse struct {
	Web *braveWebResults `json:"web"`
}

type braveWebResults struct {
	Results []braveWebResult `json:"results"`
}

type braveWebResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// Search performs a Brave Search API query and returns parsed results.
// Returns nil, nil if the API key is empty (caller should fall back).
func (b *BraveSearchProvider) Search(ctx context.Context, query string) ([]SearchResult, error) {
	if b.APIKey == "" {
		return nil, nil
	}

	if err := offline.CheckWebFetchAllowed(); err != nil {
		return nil, err
	}

	if b.MaxResults == 0 {
		b.MaxResults = 10
	}
	if b.Timeout == 0 {
		b.Timeout = 15 * time.Second
	}

	apiURL := fmt.Sprintf("%s?q=%s&count=%d",
		config.DefaultBraveSearchURL, url.QueryEscape(query), b.MaxResults)

	ctx, cancel := context.WithTimeout(ctx, b.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("brave API request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("X-Subscription-Token", b.APIKey)

	client := &http.Client{Timeout: b.Timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("brave API call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("brave API HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("brave API read: %w", err)
	}

	var apiResp braveAPIResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("brave API parse: %w", err)
	}

	if apiResp.Web == nil || len(apiResp.Web.Results) == 0 {
		return nil, nil
	}

	results := make([]SearchResult, 0, len(apiResp.Web.Results))
	for _, r := range apiResp.Web.Results {
		if r.URL == "" || r.Title == "" {
			continue
		}
		snippet := strings.TrimSpace(r.Description)
		if len(snippet) > 300 {
			snippet = snippet[:300] + "..."
		}
		results = append(results, SearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     r.URL,
			Snippet: snippet,
			Domain:  extractDomain(r.URL),
		})
	}

	log.Printf("[research] brave API: %d results for %q", len(results), query)
	return results, nil
}
