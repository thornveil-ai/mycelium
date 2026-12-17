// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/storage"
)

// OllamaSummarizer adapts a backend to the chat.LLMClient interface
// for use with the existing MessageSummarizer. Uses a fast, small model
// (e.g. qwen3:4b) to minimize latency and token cost.
type OllamaSummarizer struct {
	backend backend.InferenceBackend
	model   string
}

// NewOllamaSummarizer creates a summarizer backed by the given backend.
// model should be a fast model like "qwen3:4b" for low latency.
func NewOllamaSummarizer(b backend.InferenceBackend, model string) *OllamaSummarizer {
	if model == "" {
		model = "qwen3:4b"
	}
	return &OllamaSummarizer{
		backend: b,
		model:   model,
	}
}

// Complete implements chat.LLMClient by sending a single-turn prompt to the backend.
func (s *OllamaSummarizer) Complete(ctx context.Context, prompt string) (string, error) {
	if s.backend == nil {
		return "", fmt.Errorf("inference backend not available")
	}

	messages := []ollama.Message{
		{Role: "system", Content: "You are a concise summarizer. Respond only with the summary, no preamble."},
		{Role: "user", Content: prompt},
	}

	resp, err := s.backend.Chat(ctx, s.model, messages)
	if err != nil {
		return "", fmt.Errorf("summarize: %w", err)
	}

	return resp.Message.Content, nil
}

// SummarizeIfNeeded checks whether a conversation has exceeded the message
// threshold (20 messages) and, if so, launches a background goroutine that
// generates a summary and stores it on the conversation's Summary field.
// This is fire-and-forget — errors are logged but do not propagate.
func (s *OllamaSummarizer) SummarizeIfNeeded(ctx context.Context, conversationID string, messageCount int, convStore *storage.ConversationStore) {
	if messageCount <= 20 || convStore == nil {
		return
	}

	go func() {
		conv, err := convStore.Load(conversationID)
		if err != nil {
			log.Printf("SUMMARIZE_ERR | conv=%s load: %v", conversationID, err)
			return
		}

		// Skip if already summarized (non-empty summary that isn't the default title)
		if conv.Summary != "" && !strings.HasPrefix(conv.Summary, "New ") {
			return
		}

		// Build a prompt from the conversation messages
		var sb strings.Builder
		sb.WriteString("Summarize the following conversation in 2-3 sentences:\n\n")
		for _, msg := range conv.Messages {
			if msg.Role == "user" || msg.Role == "assistant" {
				sb.WriteString(msg.Role)
				sb.WriteString(": ")
				content := msg.Content
				if len(content) > 500 {
					content = content[:500] + "..."
				}
				sb.WriteString(content)
				sb.WriteString("\n")
			}
		}

		summary, err := s.Complete(ctx, sb.String())
		if err != nil {
			log.Printf("SUMMARIZE_ERR | conv=%s complete: %v", conversationID, err)
			return
		}

		conv.Summary = strings.TrimSpace(summary)
		if _, err := convStore.Save(conv); err != nil {
			log.Printf("SUMMARIZE_ERR | conv=%s save: %v", conversationID, err)
			return
		}
		log.Printf("SUMMARIZE_OK | conv=%s messages=%d summary_len=%d", conversationID, messageCount, len(conv.Summary))
	}()
}
