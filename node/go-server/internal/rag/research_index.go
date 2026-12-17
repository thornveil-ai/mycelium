// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package rag

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/memory"
)

// IndexResearchReport indexes a research report into the RAG vector store
// so that future chat queries can retrieve research context.
//
// The report text is embedded and stored with metadata containing the
// original query, timestamp, and source URLs. This enables semantic
// retrieval of prior research results during subsequent conversations.
func (p *Pipeline) IndexResearchReport(ctx context.Context, query, reportContent string, sourceURLs []string, reportTime time.Time) error {
	if p == nil {
		return nil
	}

	// Truncate report content for embedding — most embedding models have
	// a context window of ~8192 tokens. Keep the first ~4000 chars which
	// typically covers the executive summary and key findings.
	text := reportContent
	if len(text) > 4000 {
		text = text[:4000]
	}

	// Prefix with the query for better semantic matching.
	embeddingText := fmt.Sprintf("Research report: %s\n\n%s", query, text)

	embedding, err := p.embedder.Embed(ctx, embeddingText)
	if err != nil {
		return fmt.Errorf("rag research embed: %w", err)
	}

	// Build source metadata.
	sourceMeta := strings.Join(sourceURLs, ",")
	if len(sourceMeta) > 2000 {
		sourceMeta = sourceMeta[:2000]
	}

	record := &memory.VectorRecord{
		SourceType:     memory.SourceTypeResearch,
		SourceID:       fmt.Sprintf("research_%d", reportTime.UnixMilli()),
		Text:           embeddingText,
		Embedding:      embedding,
		Classification: "unclassified",
		CreatedAt:      reportTime,
		Metadata: map[string]string{
			"query":       query,
			"timestamp":   reportTime.Format(time.RFC3339),
			"sources":     sourceMeta,
			"source_count": fmt.Sprintf("%d", len(sourceURLs)),
			"type":        "research_report",
		},
	}

	if err := p.vectorStore.Insert(record); err != nil {
		return fmt.Errorf("rag research insert: %w", err)
	}

	if err := p.vectorStore.Flush(); err != nil {
		log.Printf("[rag] research index flush warning: %v", err)
	}

	log.Printf("RAG_RESEARCH_INDEX | query=%q sources=%d text_len=%d",
		query, len(sourceURLs), len(embeddingText))
	return nil
}
