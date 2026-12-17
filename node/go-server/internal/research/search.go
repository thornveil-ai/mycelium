// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/config"
	"github.com/jeranaias/mycelium/internal/offline"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// PARALLEL SEARCH EXECUTOR
//
// Executes multiple DuckDuckGo searches with rate limiting to avoid 429s.
// Max 3 concurrent requests, 500ms pacing between launches.
// =============================================================================

// SearchConfig controls the parallel search behavior.
type SearchConfig struct {
	MaxConcurrency int           // Max parallel requests (default: 3)
	Pacing         time.Duration // Delay between launches (default: 500ms)
	MaxResults     int           // Results per query (default: 8)
	MaxQueries     int           // Total query cap (default: 15)
	BraveAPIKey    string        // Brave Search API key (BRAVE_API_KEY env var) — primary when set
	SearXNGURL     string        // SearxNG base URL (SEARXNG_URL env var) — tertiary fallback when set
}

// DefaultSearchConfig returns sensible defaults for SearxNG meta-search.
// Serialized queries (concurrency=1) with 2s pacing prevents rate limiting
// from upstream search engines (Google, Bing, DuckDuckGo). With prior
// settings (concurrency=2, 800ms pacing), only ~5 queries per wave succeeded
// before engines started returning empty results.
func DefaultSearchConfig() SearchConfig {
	return SearchConfig{
		MaxConcurrency: 1,
		Pacing:         2000 * time.Millisecond,
		MaxResults:     10,
		MaxQueries:     80, // Total across all waves
	}
}

// SearchAllResult is the outcome of a batch search.
type SearchAllResult struct {
	Batches     []SearchBatch
	TotalSources int
}

// SearchAll executes all queries from the research plan in parallel with
// rate limiting. Calls the onProgress callback after each query completes.
func SearchAll(
	ctx context.Context,
	plan *ResearchPlan,
	config SearchConfig,
	onProgress func(query string, subTopicIndex int, resultCount int),
) (*SearchAllResult, error) {
	// Flatten all queries with their sub-topic index.
	type queryJob struct {
		subTopicIndex int
		query         string
	}
	var jobs []queryJob
	for i, st := range plan.SubTopics {
		for _, q := range st.Queries {
			jobs = append(jobs, queryJob{subTopicIndex: i, query: q})
			if len(jobs) >= config.MaxQueries {
				break
			}
		}
		if len(jobs) >= config.MaxQueries {
			break
		}
	}

	// Results collector.
	var (
		mu       sync.Mutex
		batches  []SearchBatch
		totalSrc int
	)

	// Semaphore for concurrency control.
	sem := make(chan struct{}, config.MaxConcurrency)

	var wg sync.WaitGroup
	for i, job := range jobs {
		// Pacing: delay between launches (skip first).
		if i > 0 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(config.Pacing):
			}
		}

		if ctx.Err() != nil {
			break
		}

		wg.Add(1)
		go func(j queryJob) {
			defer wg.Done()

			// Acquire semaphore.
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			results := executeSearch(ctx, j.query, config.MaxResults, config.BraveAPIKey, config.SearXNGURL)
			if len(results) == 0 {
				log.Printf("[research] search EMPTY for query %q", j.query)
			} else {
				log.Printf("[research] search OK: %d results for query %q", len(results), j.query)
			}

			mu.Lock()
			batches = append(batches, SearchBatch{
				SubTopicIndex: j.subTopicIndex,
				Query:         j.query,
				Results:       results,
			})
			totalSrc += len(results)
			mu.Unlock()

			if onProgress != nil {
				onProgress(j.query, j.subTopicIndex, len(results))
			}
		}(job)
	}

	wg.Wait()

	return &SearchAllResult{
		Batches:      batches,
		TotalSources: totalSrc,
	}, nil
}

// executeSearch runs a web search with a multi-provider fallback chain:
//
//  1. Brave Search API (primary, when BRAVE_API_KEY is set)
//  2. SearxNG (when SEARXNG_URL is set, or local Docker instance)
//  3. DuckDuckGo HTML scraping (always available)
//  4. Brave HTML scraping (last resort)
//
// Each provider gets one retry with backoff before falling through.
func executeSearch(ctx context.Context, query string, maxResults int, braveAPIKey, searxngURL string) []SearchResult {
	// Guard: no web searches in offline mode
	if err := offline.CheckWebFetchAllowed(); err != nil {
		log.Printf("[research] offline mode active, skipping web search for %q", query)
		return nil
	}

	// 1. Brave Search API (primary when key is set)
	if braveAPIKey != "" {
		provider := &BraveSearchProvider{APIKey: braveAPIKey, MaxResults: maxResults}
		results, err := provider.Search(ctx, query)
		if err == nil && len(results) > 0 {
			return filterLowQualityResults(results)
		}
		if err != nil {
			log.Printf("[research] brave API failed for %q: %v", query, err)
		}
	}

	// 2. SearxNG (when URL is configured or local Docker available)
	searxURL := searxngURL
	if searxURL == "" {
		// Try default local Docker instance
		searxURL = config.DefaultSearxNGURL
	}
	searxExecutor := &tools.SearxNGSearchExecutor{
		BaseURL:    searxURL,
		MaxResults: maxResults,
	}
	result, err := searxExecutor.Execute(ctx, map[string]interface{}{
		"query":       query,
		"max_results": maxResults,
	})
	if err == nil && result.Success {
		parsed := filterLowQualityResults(parseSearchOutput(result.Output, query))
		if len(parsed) > 0 {
			return parsed
		}
	}

	// SearxNG retry with backoff (rate limiting recovery).
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(5 * time.Second):
	}
	result, err = searxExecutor.Execute(ctx, map[string]interface{}{
		"query":       query,
		"max_results": maxResults,
	})
	if err == nil && result.Success {
		parsed := filterLowQualityResults(parseSearchOutput(result.Output, query))
		if len(parsed) > 0 {
			return parsed
		}
	}

	// 3. DuckDuckGo HTML scraping (always available)
	ddgExecutor := &tools.DuckDuckGoSearchExecutor{
		MaxResults: maxResults,
	}
	result, err = ddgExecutor.Execute(ctx, map[string]interface{}{
		"query":       query,
		"max_results": maxResults,
	})
	if err == nil && result.Success {
		parsed := filterLowQualityResults(parseSearchOutput(result.Output, query))
		if len(parsed) > 0 {
			return parsed
		}
	}

	// 4. Brave HTML scraping (last resort)
	braveHTMLExecutor := &tools.BraveSearchExecutor{
		MaxResults: maxResults,
	}
	result, err = braveHTMLExecutor.Execute(ctx, map[string]interface{}{
		"query":       query,
		"max_results": maxResults,
	})
	if err != nil {
		log.Printf("[research] all search providers failed for %q: %v", query, err)
		return nil
	}
	if !result.Success {
		// Retry once after 2s backoff.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
		result, err = braveHTMLExecutor.Execute(ctx, map[string]interface{}{
			"query":       query,
			"max_results": maxResults,
		})
		if err != nil || !result.Success {
			log.Printf("[research] search retry failed for %q", query)
			return nil
		}
	}

	return filterLowQualityResults(parseSearchOutput(result.Output, query))
}

// parseSearchOutput extracts SearchResult structs from DuckDuckGo formatted output.
// Format:
//   [1] Title
//       URL: https://example.com
//       Snippet text...
func parseSearchOutput(output, query string) []SearchResult {
	var results []SearchResult
	lines := strings.Split(output, "\n")

	var current *SearchResult
	for _, line := range lines {
		line = strings.TrimSpace(line)

		// Match "[N] Title"
		if len(line) > 3 && line[0] == '[' {
			idx := strings.Index(line, "]")
			if idx > 0 && idx < len(line)-1 {
				title := strings.TrimSpace(line[idx+1:])
				if title != "" {
					if current != nil {
						results = append(results, *current)
					}
					current = &SearchResult{Title: title}
				}
			}
			continue
		}

		// Match "URL: https://..."
		if strings.HasPrefix(line, "URL:") && current != nil {
			u := strings.TrimSpace(strings.TrimPrefix(line, "URL:"))
			current.URL = u
			current.Domain = extractDomain(u)
			continue
		}

		// Everything else is snippet (if we have a current result).
		if current != nil && line != "" && !strings.HasPrefix(line, "=") &&
			!strings.HasPrefix(line, "DuckDuckGo") && !strings.HasPrefix(line, "Found") {
			if current.Snippet == "" {
				current.Snippet = line
			}
		}
	}

	if current != nil {
		results = append(results, *current)
	}

	return results
}

// lowQualityDomains contains domains that produce unreliable or low-quality
// research citations. Results from these domains are filtered out before
// entering the digest pipeline. User-generated content sites, content farms,
// and social media are excluded because they lack editorial review and
// produce weak citations in formal reports.
var lowQualityDomains = map[string]bool{
	// Social media / user-generated content
	"reddit.com":      true,
	"quora.com":       true,
	"medium.com":      true,
	"twitter.com":     true,
	"x.com":           true,
	"facebook.com":    true,
	"linkedin.com":    true,
	"tiktok.com":      true,
	"instagram.com":   true,
	"pinterest.com":   true,
	"tumblr.com":      true,
	"threads.net":     true,
	// Content farms / SEO spam
	"ehow.com":        true,
	"buzzfeed.com":    true,
	"screenrant.com":  true,
	"cbr.com":         true,
	"gamerant.com":    true,
	"distractify.com": true,
	// AI-generated / low editorial
	"vetromebel.com":  true, // showed up in fusion report as dubious source
}

// isLowQualityDomain checks if a domain (or any of its parent domains) is
// in the blocklist. Handles subdomains: "old.reddit.com" matches "reddit.com".
func isLowQualityDomain(domain string) bool {
	domain = strings.TrimPrefix(domain, "www.")
	// Check exact match first.
	if lowQualityDomains[domain] {
		return true
	}
	// Check if it's a subdomain of a blocked domain.
	// e.g., "old.reddit.com" → check "reddit.com"
	parts := strings.Split(domain, ".")
	for i := 1; i < len(parts)-1; i++ {
		parent := strings.Join(parts[i:], ".")
		if lowQualityDomains[parent] {
			return true
		}
	}
	return false
}

// filterLowQualityResults removes search results from unreliable domains.
func filterLowQualityResults(results []SearchResult) []SearchResult {
	filtered := make([]SearchResult, 0, len(results))
	for _, r := range results {
		if isLowQualityDomain(r.Domain) {
			log.Printf("[research] filtered low-quality source: %s (%s)", r.Domain, r.Title)
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

// extractDomain gets the domain from a URL string.
func extractDomain(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := parsed.Hostname()
	// Strip "www." prefix.
	host = strings.TrimPrefix(host, "www.")
	return host
}

// =============================================================================
// REFINED SEARCH (Feature 5: Enhanced Deep Research)
//
// Iterative query refinement that uses initial results to generate better
// follow-up queries. Budgets 20-30% of search capacity for refined queries.
// =============================================================================

// RefinedSearchResult holds original and refined search batches together
// with metadata about query refinement.
type RefinedSearchResult struct {
	OriginalBatches []SearchBatch
	RefinedBatches  []SearchBatch
	Refinements     []QueryRefinement
	TotalSources    int
}

// RefinedSearch executes an initial search, then generates and executes
// refined queries based on initial results. Uses 70-80% of budget for
// original queries and 20-30% for refined ones.
func RefinedSearch(
	ctx context.Context,
	plan *ResearchPlan,
	strategy *ResearchStrategy,
	config SearchConfig,
	ollamaURL string,
	model string,
	onProgress func(query string, subTopicIndex int, resultCount int),
) (*RefinedSearchResult, error) {
	result := &RefinedSearchResult{}

	// Budget: 75% for original, 25% for refined.
	originalBudget := config.MaxQueries * 3 / 4
	refinedBudget := config.MaxQueries - originalBudget

	if refinedBudget < 3 {
		refinedBudget = 3
		originalBudget = config.MaxQueries - refinedBudget
	}

	// Phase 1: Run original searches with reduced budget.
	originalConfig := config
	originalConfig.MaxQueries = originalBudget

	originalResult, err := SearchAll(ctx, plan, originalConfig, onProgress)
	if err != nil {
		return nil, err
	}

	result.OriginalBatches = originalResult.Batches
	result.TotalSources = originalResult.TotalSources

	// Skip refinement if context cancelled or strategy is nil.
	if ctx.Err() != nil || strategy == nil {
		return result, nil
	}

	// Phase 2: Generate refined queries based on initial results.
	refinedQueries := generateRefinedQueries(ctx, strategy.Topic, originalResult, ollamaURL, model)
	if len(refinedQueries) == 0 {
		return result, nil
	}

	result.Refinements = refinedQueries

	// Phase 3: Execute refined queries.
	// Build a temporary plan from refined queries.
	refinedPlan := &ResearchPlan{
		Title: strategy.Topic + " (refined)",
		SubTopics: []SubTopic{
			{
				Name:    "Refined search",
				Queries: make([]string, 0, len(refinedQueries)),
			},
		},
	}
	for _, rq := range refinedQueries {
		refinedPlan.SubTopics[0].Queries = append(refinedPlan.SubTopics[0].Queries, rq.Refined)
		if len(refinedPlan.SubTopics[0].Queries) >= refinedBudget {
			break
		}
	}

	refinedConfig := config
	refinedConfig.MaxQueries = refinedBudget

	refinedResult, err := SearchAll(ctx, refinedPlan, refinedConfig, onProgress)
	if err != nil {
		log.Printf("[research] refined search failed, continuing with original results: %v", err)
		return result, nil
	}

	result.RefinedBatches = refinedResult.Batches
	result.TotalSources += refinedResult.TotalSources

	return result, nil
}

// generateRefinedQueries uses the LLM to generate refined queries from initial results.
func generateRefinedQueries(ctx context.Context, topic string, initial *SearchAllResult, ollamaURL string, model string) []QueryRefinement {
	// Summarize what was found per query.
	var queryResults strings.Builder
	seen := map[string]bool{}
	for _, batch := range initial.Batches {
		if seen[batch.Query] {
			continue
		}
		seen[batch.Query] = true
		queryResults.WriteString(fmt.Sprintf("- Query: \"%s\" → %d results", batch.Query, len(batch.Results)))
		if len(batch.Results) > 0 {
			queryResults.WriteString(" (e.g., " + batch.Results[0].Title + ")")
		}
		queryResults.WriteString("\n")
		if queryResults.Len() > 2000 {
			break
		}
	}

	prompt := fmt.Sprintf(QueryRefinementPrompt, topic, queryResults.String())

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    model,
		Messages: messages,
		Stream:   false,
		Format:   "json",
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  512,
		},
	}

	resp, err := ollamaChatDirect(ctx, ollamaURL, reqBody)
	if err != nil {
		log.Printf("[research] query refinement LLM call failed: %v", err)
		return nil
	}

	var refinements []QueryRefinement
	if err := json.Unmarshal([]byte(resp), &refinements); err != nil {
		// Try extracting JSON array.
		cleaned := extractJSON(resp)
		if cleanErr := json.Unmarshal([]byte(cleaned), &refinements); cleanErr != nil {
			log.Printf("[research] query refinement parse failed: %v", err)
			return nil
		}
	}

	log.Printf("[research] generated %d refined queries", len(refinements))
	return refinements
}
