// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"strings"
)

// =============================================================================
// TEXT PREPROCESSING
// =============================================================================

// MessagePair represents a user-assistant message pair for embedding.
type MessagePair struct {
	UserContent      string
	AssistantContent string
}

// PrepareForEmbedding normalizes whitespace and truncates text for embedding.
func PrepareForEmbedding(text string, maxChars int) string {
	text = normalizeWhitespace(text)
	if maxChars > 0 && len(text) > maxChars {
		text = text[:maxChars]
	}
	return text
}

// PrepareMessageForEmbedding formats a single message with a role-based prefix
// and caps at 2048 characters.
func PrepareMessageForEmbedding(role, content string) string {
	const maxChars = 2048

	content = normalizeWhitespace(content)

	var prefix string
	switch role {
	case "user":
		prefix = "User asked: "
	case "assistant":
		prefix = "Assistant answered: "
	case "system":
		prefix = "System instruction: "
	default:
		prefix = role + ": "
	}

	result := prefix + content
	if len(result) > maxChars {
		result = result[:maxChars]
	}
	return result
}

// PrepareConversationChunk formats a series of message pairs as Q:/A: pairs
// and caps at 4096 characters.
func PrepareConversationChunk(messages []MessagePair) string {
	const maxChars = 4096

	var sb strings.Builder

	for i, pair := range messages {
		if i > 0 {
			sb.WriteString("\n")
		}

		userContent := normalizeWhitespace(pair.UserContent)
		assistantContent := normalizeWhitespace(pair.AssistantContent)

		sb.WriteString("Q: ")
		sb.WriteString(userContent)
		sb.WriteString("\nA: ")
		sb.WriteString(assistantContent)

		if sb.Len() > maxChars {
			break
		}
	}

	result := sb.String()
	if len(result) > maxChars {
		result = result[:maxChars]
	}
	return result
}

// normalizeWhitespace collapses runs of whitespace into single spaces and trims.
func normalizeWhitespace(s string) string {
	var sb strings.Builder
	inSpace := false

	s = strings.TrimSpace(s)

	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
		} else {
			sb.WriteRune(r)
			inSpace = false
		}
	}

	return sb.String()
}
