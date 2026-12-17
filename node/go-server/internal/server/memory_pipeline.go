// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/memory"
)

// =============================================================================
// T11-1: MEMORY CONTEXT INJECTION
// =============================================================================

// injectMemoryContext queries the vector store for the top-3 relevant memory
// snippets and prepends them to the system prompt as a "## Relevant Context"
// section. Returns true if injection was attempted (even on soft failure).
// The caller should continue regardless of the return value.
func (s *Server) injectMemoryContext(ctx context.Context, req *ChatCompletionRequest, classificationLevel string) {
	s.mu.RLock()
	embedSvc := s.embeddingService
	vectorStore := s.vectorStore
	s.mu.RUnlock()

	if embedSvc == nil || vectorStore == nil {
		return // Memory services not configured — nothing to inject
	}

	// Extract the last user message as the search query.
	var query string
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			query = req.Messages[i].Content
			break
		}
	}
	if query == "" {
		return
	}

	// Generate embedding for the query.
	preparedQuery := memory.PrepareForEmbedding(query, 2048)
	queryEmbedding, err := embedSvc.Embed(ctx, preparedQuery)
	if err != nil {
		log.Printf("MEMORY_INJECT_ERR | embedding_failed: %v", err)
		return // Graceful degradation — continue without memory context
	}

	// Search for top-3 relevant snippets with classification filtering.
	opts := memory.DefaultSearchOptions()
	opts.TopK = 3
	if classificationLevel != "" {
		opts.FilterClassification = classificationLevel
	}

	results, err := vectorStore.Search(queryEmbedding, opts)
	if err != nil {
		log.Printf("MEMORY_INJECT_ERR | search_failed: %v", err)
		return
	}

	// Apply re-ranking for better relevance.
	results = memory.Rerank(results, query, memory.DefaultRerankConfig())

	if len(results) == 0 {
		return
	}

	// Build the context section.
	var sb strings.Builder
	sb.WriteString("## Relevant Context\n")
	sb.WriteString("The following snippets are from your memory of previous conversations:\n\n")
	for i, r := range results {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, r.Record.Text))
	}

	// Prepend as a system message.
	contextMsg := ChatMessage{
		Role:    "system",
		Content: sb.String(),
	}
	req.Messages = append([]ChatMessage{contextMsg}, req.Messages...)

	log.Printf("MEMORY_INJECT_OK | results=%d query_len=%d", len(results), len(query))
}

// =============================================================================
// T11-2: MEMORY WRITE-BACK (FACT EXTRACTION HEURISTIC)
// =============================================================================

// factExtractionPatterns are compiled regexps for sentences that likely contain
// memorable facts: proper nouns, numbers, or preference markers.
var factExtractionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:I prefer|I use|I like|I always|my )\b`),
	regexp.MustCompile(`(?i)\b(?:we use|we prefer|our team|our project)\b`),
	regexp.MustCompile(`\b[A-Z][a-z]+(?:\s+[A-Z][a-z]+)+\b`),             // Proper noun phrases (e.g. "Visual Studio Code")
	regexp.MustCompile(`\b\d{2,}\b`),                                       // Numbers with 2+ digits
	regexp.MustCompile(`(?i)\b(?:version|v)\s*\d+\.\d+`),                  // Version numbers
	regexp.MustCompile(`(?i)\b(?:always|never|must|should|require|need)\b`), // Strong assertions
}

// WriteBackMemory extracts key facts from an assistant response using simple
// heuristics (sentences with proper nouns, numbers, or preference patterns)
// and stores them in the vector store with timestamp and conversation ID.
// Runs asynchronously — safe to call from the request path.
func (s *Server) WriteBackMemory(conversationID string, userMsg string, assistantMsg string, classification string) {
	s.mu.RLock()
	embedSvc := s.embeddingService
	vectorStore := s.vectorStore
	s.mu.RUnlock()

	if embedSvc == nil || vectorStore == nil {
		return
	}

	// Run async — never block the response path.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// Combine user + assistant text for fact extraction.
		combined := userMsg + "\n" + assistantMsg
		facts := extractFactSentences(combined)

		if len(facts) == 0 {
			return
		}

		// Cap at 5 facts per response to avoid flooding memory.
		if len(facts) > 5 {
			facts = facts[:5]
		}

		stored := 0
		for _, fact := range facts {
			embedding, err := embedSvc.Embed(ctx, memory.PrepareForEmbedding(fact, 2048))
			if err != nil {
				log.Printf("MEMORY_WRITEBACK_ERR | embed: %v", err)
				continue
			}

			record := &memory.VectorRecord{
				SourceType:     memory.SourceTypeMemoryFact,
				SourceID:       conversationID,
				ConversationID: conversationID,
				Text:           fact,
				Embedding:      embedding,
				Classification: classification,
				CreatedAt:      time.Now(),
				Metadata: map[string]string{
					"source":    "write_back",
					"extracted": time.Now().Format(time.RFC3339),
				},
			}

			if err := vectorStore.Insert(record); err != nil {
				log.Printf("MEMORY_WRITEBACK_ERR | insert: %v", err)
				continue
			}
			stored++
		}

		if stored > 0 {
			if err := vectorStore.Flush(); err != nil {
				log.Printf("MEMORY_WRITEBACK_ERR | flush: %v", err)
			}
			log.Printf("MEMORY_WRITEBACK_OK | conversation=%s extracted=%d stored=%d", conversationID, len(facts), stored)
		}
	}()
}

// extractFactSentences splits text into sentences and returns those that match
// the fact extraction heuristic patterns.
func extractFactSentences(text string) []string {
	// Replace newlines with spaces for cleaner splitting.
	text = strings.ReplaceAll(text, "\n", " ")
	sentences := splitSentences(text)

	var facts []string
	seen := make(map[string]bool)
	for _, s := range sentences {
		s = strings.TrimSpace(s)
		if len(s) < 10 || len(s) > 500 {
			continue // Too short or too long to be useful
		}
		// Check if sentence matches any fact pattern.
		for _, pat := range factExtractionPatterns {
			if pat.MatchString(s) {
				normalized := strings.ToLower(strings.TrimSpace(s))
				if !seen[normalized] {
					seen[normalized] = true
					facts = append(facts, s)
				}
				break
			}
		}
	}
	return facts
}

// =============================================================================
// T11-3: CLASSIFICATION ENFORCEMENT HELPERS
// =============================================================================

// classificationForMemory converts a security.ClassificationLevel string to
// the memory store's classification tag. CUI+ sessions get the appropriate tag;
// Unclassified sessions get "unclassified".
func classificationForMemory(classificationStr string) string {
	switch strings.ToLower(classificationStr) {
	case "cui", "controlled unclassified information":
		return "cui"
	case "confidential":
		return "confidential"
	case "secret":
		return "secret"
	case "top secret", "top_secret":
		return "top_secret"
	default:
		return "unclassified"
	}
}

// memoryClassificationFilter returns the max classification level to use when
// querying memory for the given session classification. Unclassified sessions
// can only see unclassified memories. CUI+ sessions see up to their level.
func memoryClassificationFilter(sessionClassification string) string {
	c := classificationForMemory(sessionClassification)
	if c == "" {
		return "unclassified"
	}
	return c
}
