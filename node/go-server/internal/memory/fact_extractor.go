// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
)

// DefaultFactExtractionInterval is how many exchanges between extractions.
const DefaultFactExtractionInterval = 5

// MaxFactsPerExtraction is the maximum number of facts to extract per run.
const MaxFactsPerExtraction = 10

// Fact represents a persistent piece of knowledge extracted from conversation.
type Fact struct {
	Text       string `json:"text"`
	Category   string `json:"category,omitempty"` // "preference", "technical", "personal", "project"
	Confidence float64 `json:"confidence,omitempty"`
}

// FactExtractor extracts persistent facts from conversation history and stores
// them in the vector store for future retrieval. Runs asynchronously in the
// background to avoid blocking the streaming path.
//
// IMPORTANT: Never run synchronously in the request path.
type FactExtractor struct {
	backend     backend.InferenceBackend
	vectorStore *VectorStore
	embedSvc    *EmbeddingService
	model       string // fast model for extraction (e.g. qwen3:4b)

	mu           sync.Mutex
	extractCount int // tracks exchanges since last extraction
}

// NewFactExtractor creates a new fact extractor.
func NewFactExtractor(b backend.InferenceBackend, vs *VectorStore, embedSvc *EmbeddingService, model string) *FactExtractor {
	if model == "" {
		model = "qwen3:4b"
	}
	return &FactExtractor{
		backend:     b,
		vectorStore: vs,
		embedSvc:    embedSvc,
		model:       model,
	}
}

// MaybeExtract checks if enough exchanges have occurred and triggers async
// extraction if so. Safe to call from the streaming handler — extraction
// runs in a background goroutine.
func (fe *FactExtractor) MaybeExtract(ctx context.Context, conversationID string, recentMessages []ConversationMessage) {
	fe.mu.Lock()
	fe.extractCount++
	shouldExtract := fe.extractCount >= DefaultFactExtractionInterval
	if shouldExtract {
		fe.extractCount = 0
	}
	fe.mu.Unlock()

	if !shouldExtract {
		return
	}

	// Run extraction async — never block the streaming path
	go func() {
		extractCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		facts, err := fe.ExtractFacts(extractCtx, recentMessages)
		if err != nil {
			log.Printf("FACT_EXTRACT_ERR | conversation=%s error=%v", conversationID, err)
			return
		}

		if len(facts) == 0 {
			return
		}

		stored := 0
		for _, fact := range facts {
			if err := fe.storeFact(extractCtx, conversationID, fact); err != nil {
				log.Printf("FACT_STORE_ERR | error=%v", err)
				continue
			}
			stored++
		}

		log.Printf("FACT_EXTRACT_OK | conversation=%s extracted=%d stored=%d", conversationID, len(facts), stored)
	}()
}

// ConversationMessage is a simplified message type for fact extraction input.
type ConversationMessage struct {
	Role    string
	Content string
}

// ExtractFacts uses the LLM to extract persistent facts from recent messages.
func (fe *FactExtractor) ExtractFacts(ctx context.Context, messages []ConversationMessage) ([]Fact, error) {
	if len(messages) == 0 {
		return nil, nil
	}

	// Build conversation text
	var sb strings.Builder
	for _, m := range messages {
		sb.WriteString(fmt.Sprintf("%s: %s\n", m.Role, m.Content))
	}

	prompt := fmt.Sprintf(`Extract persistent facts from this conversation that would be useful to remember for future interactions. Focus on:
- User preferences (coding style, tools, languages)
- Technical details (project names, architectures, configurations)
- Personal context (name, role, interests)
- Decisions made

Return a JSON array of facts. Each fact should have "text" (the fact) and "category" (one of: preference, technical, personal, project).
Return at most %d facts. If no facts are worth remembering, return an empty array [].
Only extract facts that are clearly stated, not implied.

Conversation:
%s

JSON array of facts:`, MaxFactsPerExtraction, sb.String())

	ollamaMessages := []ollama.Message{
		{Role: "system", Content: "You extract structured facts from conversations. Respond only with valid JSON."},
		{Role: "user", Content: prompt},
	}

	resp, err := fe.backend.Chat(ctx, fe.model, ollamaMessages)
	if err != nil {
		return nil, fmt.Errorf("fact extraction llm call: %w", err)
	}

	// Parse JSON response
	content := strings.TrimSpace(resp.Message.Content)
	// Strip markdown code fences if present
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	var facts []Fact
	if err := json.Unmarshal([]byte(content), &facts); err != nil {
		// Try to extract from the response even if it's not perfect JSON
		log.Printf("FACT_PARSE_WARN | raw=%s error=%v", truncate(content, 200), err)
		return nil, nil // Graceful degradation — skip this extraction
	}

	// Cap at max
	if len(facts) > MaxFactsPerExtraction {
		facts = facts[:MaxFactsPerExtraction]
	}

	return facts, nil
}

// storeFact embeds and stores a single fact in the vector store.
func (fe *FactExtractor) storeFact(ctx context.Context, conversationID string, fact Fact) error {
	embedding, err := fe.embedSvc.Embed(ctx, fact.Text)
	if err != nil {
		return fmt.Errorf("embed fact: %w", err)
	}

	record := &VectorRecord{
		ID:             fmt.Sprintf("fact-%s-%d", conversationID, time.Now().UnixNano()),
		SourceType:     SourceTypeMemoryFact,
		SourceID:       conversationID,
		ConversationID: conversationID,
		Text:           fact.Text,
		Embedding:      embedding,
		CreatedAt:      time.Now(),
		Metadata: map[string]string{
			"category":   fact.Category,
			"confidence": fmt.Sprintf("%.2f", fact.Confidence),
		},
	}

	return fe.vectorStore.Insert(record)
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
