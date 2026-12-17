// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package rag provides a thin orchestration layer over the existing memory
// infrastructure (VectorStore, EmbeddingService, Reranker) to retrieve
// relevant context for the streaming handler.
//
// SECURITY: All searches are classification-filtered. SECRET chunks never
// appear in CUI context. This is enforced by VectorStore.Search via
// SearchOptions.FilterClassification.
package rag

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/memory"
)

// DefaultTopK is the initial candidate set size before reranking.
const DefaultTopK = 20

// DefaultFinalK is the number of chunks returned after reranking.
const DefaultFinalK = 5

// DefaultMinSimilarity is the minimum cosine similarity for candidates.
const DefaultMinSimilarity = 0.65

// MaxRetrievalTimeout is the maximum time allowed for a single RAG retrieval.
const MaxRetrievalTimeout = 3 * time.Second

// RetrievedChunk represents a single piece of context retrieved for injection.
type RetrievedChunk struct {
	Text       string  `json:"text"`
	SourceType string  `json:"source_type"`
	SourceID   string  `json:"source_id"`
	Score      float64 `json:"score"`
}

// Pipeline orchestrates the existing memory components to retrieve relevant
// context for a user query. It does NOT own or manage the lifecycle of the
// underlying services — those are managed by the Server.
type Pipeline struct {
	embedder    *memory.EmbeddingService
	vectorStore *memory.VectorStore
	rerankCfg   *memory.RerankConfig
}

// NewPipeline creates a RAG pipeline from existing memory services.
// Returns nil if any required service is missing (graceful degradation).
func NewPipeline(embedder *memory.EmbeddingService, vs *memory.VectorStore) *Pipeline {
	if embedder == nil || vs == nil {
		return nil
	}
	return &Pipeline{
		embedder:    embedder,
		vectorStore: vs,
		rerankCfg:   memory.DefaultRerankConfig(),
	}
}

// MaxChunksForModelSize returns the appropriate chunk limit based on model size.
// Small models get fewer chunks to prevent context overflow.
// Guideline: <=1B → 1 chunk, 2-4B → 2 chunks, 5-8B → 3 chunks, 14B+ → 5 (default).
func MaxChunksForModelSize(modelSizeB int) int {
	switch {
	case modelSizeB >= 1 && modelSizeB <= 1:
		return 1
	case modelSizeB >= 2 && modelSizeB <= 4:
		return 2
	case modelSizeB >= 5 && modelSizeB <= 8:
		return 3
	default:
		return DefaultFinalK // 5 for 14B+ and unknown/cloud models
	}
}

// RetrieveContext finds the most relevant chunks for a query, filtered by
// classification level for security compliance. maxChunks overrides the default
// chunk limit (pass 0 to use DefaultFinalK). This is safe for concurrent use.
//
// Flow: embed query → search vectors (top-20) → rerank to top-K → format.
//
// SECURITY: classification parameter MUST be the lowercase classification
// string (e.g. "unclassified", "cui", "secret") matching the vector store's
// classificationAllowed() levels. Never retrieve across classification boundaries.
func (p *Pipeline) RetrieveContext(ctx context.Context, query string, conversationID string, classification string, maxChunks int) ([]RetrievedChunk, error) {
	if p == nil {
		return nil, nil
	}

	// Enforce retrieval timeout to avoid blocking the streaming path
	ctx, cancel := context.WithTimeout(ctx, MaxRetrievalTimeout)
	defer cancel()

	start := time.Now()

	// Step 1: Embed the query
	embedding, err := p.embedder.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("rag embed: %w", err)
	}

	// Step 2: Search vector store with classification filter
	opts := &memory.SearchOptions{
		TopK:                 DefaultTopK,
		MinSimilarity:        DefaultMinSimilarity,
		FilterClassification: classification,
	}
	// Exclude current conversation to avoid echoing back the user's own message
	if conversationID != "" {
		opts.ExcludeConversationID = conversationID
	}

	results, err := p.vectorStore.Search(embedding, opts)
	if err != nil {
		return nil, fmt.Errorf("rag search: %w", err)
	}

	if len(results) == 0 {
		return nil, nil
	}

	// Step 3: Rerank with multi-signal scoring
	reranked := memory.Rerank(results, query, p.rerankCfg)

	// Step 4: Take top-K after reranking (respects per-request limit)
	finalK := DefaultFinalK
	if maxChunks > 0 {
		finalK = maxChunks
	}
	if len(reranked) < finalK {
		finalK = len(reranked)
	}
	reranked = reranked[:finalK]

	// Step 5: Convert to RetrievedChunks
	chunks := make([]RetrievedChunk, 0, len(reranked))
	for _, r := range reranked {
		chunks = append(chunks, RetrievedChunk{
			Text:       r.Record.Text,
			SourceType: string(r.Record.SourceType),
			SourceID:   r.Record.SourceID,
			Score:      r.Similarity,
		})
	}

	log.Printf("RAG_RETRIEVE_OK | query_len=%d candidates=%d final=%d classification=%s duration_ms=%d",
		len(query), len(results), len(chunks), classification, time.Since(start).Milliseconds())

	return chunks, nil
}

// =============================================================================
// A-RAG HIERARCHICAL RETRIEVAL (ArXiv 2602.03442)
// =============================================================================
//
// Exposes keyword_search, semantic_search, and chunk_read as separate
// retrieval strategies. Models can call these as tools to perform targeted
// retrieval, achieving ~25% accuracy improvement over single-strategy RAG.

// KeywordSearch performs exact keyword matching against stored chunks.
// This is fast and precise — best for finding specific terms, code identifiers,
// or proper nouns that semantic search may miss.
func (p *Pipeline) KeywordSearch(ctx context.Context, keywords []string, classification string, maxResults int) ([]RetrievedChunk, error) {
	if p == nil {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, MaxRetrievalTimeout)
	defer cancel()

	start := time.Now()
	query := strings.Join(keywords, " ")

	// Use vector store's keyword search capability
	opts := &memory.SearchOptions{
		TopK:                 maxResults,
		MinSimilarity:        0.0, // Keyword matching doesn't use similarity threshold
		FilterClassification: classification,
		KeywordMode:          true,
		Keywords:             keywords,
	}

	results, err := p.vectorStore.Search(nil, opts)
	if err != nil {
		// Fallback to semantic search with keywords as query
		return p.SemanticSearch(ctx, query, classification, maxResults)
	}

	chunks := make([]RetrievedChunk, 0, len(results))
	for _, r := range results {
		chunks = append(chunks, RetrievedChunk{
			Text:       r.Record.Text,
			SourceType: string(r.Record.SourceType),
			SourceID:   r.Record.SourceID,
			Score:      r.Similarity,
		})
	}

	log.Printf("ARAG_KEYWORD | keywords=%d results=%d classification=%s duration_ms=%d",
		len(keywords), len(chunks), classification, time.Since(start).Milliseconds())
	return chunks, nil
}

// SemanticSearch performs embedding-based similarity search.
// Best for finding conceptually related content even when exact terms differ.
func (p *Pipeline) SemanticSearch(ctx context.Context, query string, classification string, maxResults int) ([]RetrievedChunk, error) {
	if p == nil {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, MaxRetrievalTimeout)
	defer cancel()

	start := time.Now()

	embedding, err := p.embedder.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("arag semantic embed: %w", err)
	}

	opts := &memory.SearchOptions{
		TopK:                 maxResults * 2, // Over-fetch for reranking
		MinSimilarity:        DefaultMinSimilarity,
		FilterClassification: classification,
	}

	results, err := p.vectorStore.Search(embedding, opts)
	if err != nil {
		return nil, fmt.Errorf("arag semantic search: %w", err)
	}

	// Rerank and truncate
	reranked := memory.Rerank(results, query, p.rerankCfg)
	if len(reranked) > maxResults {
		reranked = reranked[:maxResults]
	}

	chunks := make([]RetrievedChunk, 0, len(reranked))
	for _, r := range reranked {
		chunks = append(chunks, RetrievedChunk{
			Text:       r.Record.Text,
			SourceType: string(r.Record.SourceType),
			SourceID:   r.Record.SourceID,
			Score:      r.Similarity,
		})
	}

	log.Printf("ARAG_SEMANTIC | query_len=%d results=%d classification=%s duration_ms=%d",
		len(query), len(chunks), classification, time.Since(start).Milliseconds())
	return chunks, nil
}

// ChunkRead retrieves a specific chunk by its source ID.
// This allows the model to "drill down" into a specific source after
// discovering it via keyword or semantic search.
func (p *Pipeline) ChunkRead(ctx context.Context, sourceID string, classification string) (*RetrievedChunk, error) {
	if p == nil {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, MaxRetrievalTimeout)
	defer cancel()

	record, err := p.vectorStore.GetBySourceID(sourceID, classification)
	if err != nil {
		return nil, fmt.Errorf("arag chunk read: %w", err)
	}
	if record == nil {
		return nil, nil
	}

	return &RetrievedChunk{
		Text:       record.Text,
		SourceType: string(record.SourceType),
		SourceID:   record.SourceID,
		Score:      1.0, // Direct lookup, perfect match
	}, nil
}

// HierarchicalRetrieve combines keyword and semantic search, then deduplicates.
// This is the full A-RAG pipeline: keyword catches exact matches, semantic
// catches related concepts, dedup merges results.
func (p *Pipeline) HierarchicalRetrieve(ctx context.Context, query string, keywords []string, classification string, maxResults int) ([]RetrievedChunk, error) {
	if p == nil {
		return nil, nil
	}

	start := time.Now()

	// Run keyword and semantic in parallel
	type result struct {
		chunks []RetrievedChunk
		err    error
	}

	kwCh := make(chan result, 1)
	semCh := make(chan result, 1)

	go func() {
		c, e := p.KeywordSearch(ctx, keywords, classification, maxResults)
		kwCh <- result{c, e}
	}()
	go func() {
		c, e := p.SemanticSearch(ctx, query, classification, maxResults)
		semCh <- result{c, e}
	}()

	kwResult := <-kwCh
	semResult := <-semCh

	// Merge and deduplicate by source ID
	seen := make(map[string]bool)
	merged := make([]RetrievedChunk, 0, maxResults)

	// Keywords first (higher precision)
	if kwResult.err == nil {
		for _, c := range kwResult.chunks {
			if !seen[c.SourceID] {
				seen[c.SourceID] = true
				merged = append(merged, c)
			}
		}
	}

	// Then semantic (broader recall)
	if semResult.err == nil {
		for _, c := range semResult.chunks {
			if !seen[c.SourceID] && len(merged) < maxResults {
				seen[c.SourceID] = true
				merged = append(merged, c)
			}
		}
	}

	log.Printf("ARAG_HIERARCHICAL | query_len=%d keywords=%d merged=%d classification=%s duration_ms=%d",
		len(query), len(keywords), len(merged), classification, time.Since(start).Milliseconds())

	return merged, nil
}

// FormatForInjection formats retrieved chunks into a system message string
// suitable for prepending to the conversation. Returns empty string if no
// chunks are available.
func FormatForInjection(chunks []RetrievedChunk) string {
	if len(chunks) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("<memory>\nRelevant context from previous conversations:\n\n")

	for i, chunk := range chunks {
		sb.WriteString(fmt.Sprintf("--- Context %d ---\n%s\n\n", i+1, chunk.Text))
	}

	sb.WriteString("</memory>")
	return sb.String()
}
