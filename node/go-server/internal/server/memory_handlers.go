// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/jeranaias/mycelium/internal/memory"
)

// =============================================================================
// MEMORY SEARCH TYPES
// =============================================================================

// MemorySearchRequest is the request body for POST /api/v1/memory/search.
type MemorySearchRequest struct {
	Query                 string   `json:"query"`
	TopK                  int      `json:"top_k,omitempty"`
	MinSimilarity         float64  `json:"min_similarity,omitempty"`
	SourceTypes           []string `json:"source_types,omitempty"`
	ExcludeConversationID string   `json:"exclude_conversation_id,omitempty"`
	Classification        string   `json:"classification,omitempty"`
}

// MemorySearchResponse is the response for memory search.
type MemorySearchResponse struct {
	Results        []MemorySearchResult `json:"results"`
	SearchLatencyMs int64              `json:"search_latency_ms"`
	TotalResults   int                 `json:"total_results"`
}

// MemorySearchResult is a single result in the memory search response.
type MemorySearchResult struct {
	ID             string            `json:"id"`
	SourceType     string            `json:"source_type"`
	SourceID       string            `json:"source_id"`
	ConversationID string            `json:"conversation_id,omitempty"`
	Text           string            `json:"text"`
	Similarity     float64           `json:"similarity"`
	Rank           int               `json:"rank"`
	CreatedAt      time.Time         `json:"created_at"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// =============================================================================
// MEMORY SEARCH HANDLER
// =============================================================================

// handleMemorySearch handles POST /api/v1/memory/search.
func (s *Server) handleMemorySearch(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()

	// Check that memory services are configured
	s.mu.RLock()
	embedSvc := s.embeddingService
	vectorStore := s.vectorStore
	s.mu.RUnlock()

	if embedSvc == nil || vectorStore == nil {
		s.writeMemoryError(w, http.StatusServiceUnavailable,
			"urn:rigrun:error:memory:not_configured",
			"Memory Not Configured",
			"Memory search services are not initialized")
		return
	}

	// Parse request body
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req MemorySearchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeMemoryError(w, http.StatusBadRequest,
			"urn:rigrun:error:memory:invalid_request",
			"Invalid Request",
			"Failed to parse request body")
		return
	}

	// Validate query
	if req.Query == "" {
		s.writeMemoryError(w, http.StatusBadRequest,
			"urn:rigrun:error:memory:empty_query",
			"Empty Query",
			"Search query must not be empty")
		return
	}

	if len(req.Query) > MaxQueryLength {
		s.writeMemoryError(w, http.StatusBadRequest,
			"urn:rigrun:error:memory:query_too_long",
			"Query Too Long",
			fmt.Sprintf("Query exceeds maximum length of %d characters", MaxQueryLength))
		return
	}

	// Generate embedding for the query
	ctx := r.Context()
	preparedQuery := memory.PrepareForEmbedding(req.Query, 2048)

	queryEmbedding, err := embedSvc.Embed(ctx, preparedQuery)
	if err != nil {
		log.Printf("MEMORY_SEARCH_ERROR | embedding_failed: %v", err)
		s.writeMemoryError(w, http.StatusInternalServerError,
			"urn:rigrun:error:memory:embedding_failed",
			"Embedding Failed",
			"Failed to generate query embedding")
		return
	}

	// Build search options
	opts := memory.DefaultSearchOptions()
	if req.TopK > 0 {
		opts.TopK = req.TopK
	}
	if req.MinSimilarity > 0 {
		opts.MinSimilarity = req.MinSimilarity
	}
	if req.ExcludeConversationID != "" {
		opts.ExcludeConversationID = req.ExcludeConversationID
	}
	if req.Classification != "" {
		opts.FilterClassification = req.Classification
	}
	// Use first source type filter if provided
	if len(req.SourceTypes) > 0 {
		opts.FilterSourceType = memory.SourceType(req.SourceTypes[0])
	}

	// Execute search
	searchResults, err := vectorStore.Search(queryEmbedding, opts)
	if err != nil {
		log.Printf("MEMORY_SEARCH_ERROR | search_failed: %v", err)
		s.writeMemoryError(w, http.StatusInternalServerError,
			"urn:rigrun:error:memory:search_failed",
			"Search Failed",
			"Failed to search vector store")
		return
	}

	// Apply re-ranking
	rerankConfig := memory.DefaultRerankConfig()
	searchResults = memory.Rerank(searchResults, req.Query, rerankConfig)

	// Build response
	latencyMs := time.Since(startTime).Milliseconds()

	results := make([]MemorySearchResult, len(searchResults))
	for i, sr := range searchResults {
		results[i] = MemorySearchResult{
			ID:             sr.Record.ID,
			SourceType:     string(sr.Record.SourceType),
			SourceID:       sr.Record.SourceID,
			ConversationID: sr.Record.ConversationID,
			Text:           sr.Record.Text,
			Similarity:     sr.Similarity,
			Rank:           sr.Rank,
			CreatedAt:      sr.Record.CreatedAt,
			Metadata:       sr.Record.Metadata,
		}
	}

	log.Printf("MEMORY_SEARCH | query_len=%d results=%d latency=%dms", len(req.Query), len(results), latencyMs)

	s.writeJSON(w, http.StatusOK, MemorySearchResponse{
		Results:         results,
		SearchLatencyMs: latencyMs,
		TotalResults:    len(results),
	})
}

// =============================================================================
// T11-4: MEMORY LIST HANDLER — GET /v1/memory
// =============================================================================

// MemoryListResponse is the response for GET /v1/memory.
type MemoryListResponse struct {
	Records []MemoryListRecord `json:"records"`
	Total   int                `json:"total"`
	Offset  int                `json:"offset"`
	Limit   int                `json:"limit"`
}

// MemoryListRecord is a single entry in the memory list.
type MemoryListRecord struct {
	ID             string            `json:"id"`
	SourceType     string            `json:"source_type"`
	SourceID       string            `json:"source_id"`
	ConversationID string            `json:"conversation_id,omitempty"`
	Text           string            `json:"text"`
	Classification string            `json:"classification,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// handleMemoryList handles GET /v1/memory — paginated memory listing.
func (s *Server) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	vectorStore := s.vectorStore
	s.mu.RUnlock()

	if vectorStore == nil {
		s.writeMemoryError(w, http.StatusServiceUnavailable,
			"urn:rigrun:error:memory:not_configured",
			"Memory Not Configured",
			"Memory services are not initialized")
		return
	}

	// Parse pagination params.
	offset := 0
	limit := 20
	if o := r.URL.Query().Get("offset"); o != "" {
		if v, err := strconv.Atoi(o); err == nil && v >= 0 {
			offset = v
		}
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	if limit > 100 {
		limit = 100
	}

	// Classification filter (T-21): Server-side validated classification.
	// Do not trust the client-supplied X-Classification header alone — use
	// detectClassification to ensure a malicious client cannot downgrade.
	headerClassification := r.Header.Get("X-Classification")
	serverClassification := s.detectClassification(nil, headerClassification)
	classFilter := memoryClassificationFilter(serverClassification.String())

	records, total := vectorStore.List(offset, limit, classFilter)

	out := make([]MemoryListRecord, len(records))
	for i, rec := range records {
		out[i] = MemoryListRecord{
			ID:             rec.ID,
			SourceType:     string(rec.SourceType),
			SourceID:       rec.SourceID,
			ConversationID: rec.ConversationID,
			Text:           rec.Text,
			Classification: rec.Classification,
			CreatedAt:      rec.CreatedAt,
			Metadata:       rec.Metadata,
		}
	}

	s.writeJSON(w, http.StatusOK, MemoryListResponse{
		Records: out,
		Total:   total,
		Offset:  offset,
		Limit:   limit,
	})
}

// =============================================================================
// T11-4: MEMORY DELETE HANDLER — DELETE /v1/memory/{id}
// =============================================================================

// handleMemoryDelete handles DELETE /v1/memory/{id}.
func (s *Server) handleMemoryDelete(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	vectorStore := s.vectorStore
	s.mu.RUnlock()

	if vectorStore == nil {
		s.writeMemoryError(w, http.StatusServiceUnavailable,
			"urn:rigrun:error:memory:not_configured",
			"Memory Not Configured",
			"Memory services are not initialized")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		s.writeMemoryError(w, http.StatusBadRequest,
			"urn:rigrun:error:memory:missing_id",
			"Missing ID",
			"Memory record ID is required")
		return
	}

	if err := vectorStore.Delete(id); err != nil {
		s.writeMemoryError(w, http.StatusNotFound,
			"urn:rigrun:error:memory:not_found",
			"Not Found",
			fmt.Sprintf("Memory record not found: %s", id))
		return
	}

	// Persist deletion to disk.
	if err := vectorStore.Flush(); err != nil {
		log.Printf("MEMORY_DELETE_FLUSH_ERR | id=%s err=%v", id, err)
	}

	log.Printf("MEMORY_DELETE | id=%s", id)
	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// T11-4: MEMORY SEARCH HANDLER — POST /v1/memory/search (alias)
// =============================================================================

// handleMemorySearchV1 handles POST /v1/memory/search — delegates to the
// existing handleMemorySearch but is registered under the /v1/ prefix.
func (s *Server) handleMemorySearchV1(w http.ResponseWriter, r *http.Request) {
	s.handleMemorySearch(w, r)
}

// writeMemoryError writes an RFC 7807 ProblemDetails error response.
func (s *Server) writeMemoryError(w http.ResponseWriter, status int, errType, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(&ProblemDetails{
		Type:   errType,
		Title:  title,
		Status: status,
		Detail: detail,
	}); err != nil {
		log.Printf("MEMORY_ENCODE_ERROR | status=%d err=%v", status, err)
	}
}
