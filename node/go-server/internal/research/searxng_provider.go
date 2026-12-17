// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"context"
	"log"

	"github.com/jeranaias/mycelium/internal/offline"
	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// SEARXNG PROVIDER (T12-2)
//
// Wraps the existing tools.SearxNGSearchExecutor with a configurable base URL
// from SEARXNG_URL env var. Used as tertiary fallback in the search chain.
// Disabled when SEARXNG_URL is empty (default).
// =============================================================================

// SearXNGProvider implements web search using a SearxNG instance.
// Requires a configured base URL (SEARXNG_URL env var).
type SearXNGProvider struct {
	BaseURL    string // SearxNG instance URL (from SEARXNG_URL env var)
	MaxResults int
}

// Search performs a SearxNG search and returns parsed results.
// Returns nil, nil if BaseURL is empty (caller should skip).
func (s *SearXNGProvider) Search(ctx context.Context, query string) ([]SearchResult, error) {
	if s.BaseURL == "" {
		return nil, nil
	}

	if err := offline.CheckWebFetchAllowed(); err != nil {
		return nil, err
	}

	maxResults := s.MaxResults
	if maxResults == 0 {
		maxResults = 10
	}

	executor := &tools.SearxNGSearchExecutor{
		BaseURL:    s.BaseURL,
		MaxResults: maxResults,
	}

	result, err := executor.Execute(ctx, map[string]interface{}{
		"query":       query,
		"max_results": maxResults,
	})
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, nil
	}

	parsed := parseSearchOutput(result.Output, query)
	if len(parsed) > 0 {
		log.Printf("[research] searxng (%s): %d results for %q", s.BaseURL, len(parsed), query)
	}
	return parsed, nil
}
