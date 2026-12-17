// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/security/audit"
	"github.com/jeranaias/mycelium/internal/storage"
)

// =============================================================================
// GET /v1/conversations/{id}/export - Export conversation
// =============================================================================

// handleExportConversationV1 exports a conversation in JSON, Markdown, or plain text (PDF-like) format.
//
// Query parameters:
//   - format: json|md|pdf (default: json)
//
// Sets Content-Disposition header for file download.
// Audit logs the export event.
func (s *Server) handleExportConversationV1(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "conversation ID is required"))
		return
	}

	convStore := s.getConvStore(w, r)
	if convStore == nil {
		return
	}

	conv, err := convStore.Load(id)
	if err != nil {
		if errors.Is(err, storage.ErrConversationNotFound) {
			s.writeProblem(w, ProblemResourceNotFound("Conversation", id))
			return
		}
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	format := r.URL.Query().Get("format")
	if format == "" {
		format = "json"
	}

	// Audit log
	audit.LogEvent("", "conversation.export", map[string]string{
		"conversation_id": id,
		"format":          format,
	})

	switch format {
	case "json":
		s.exportJSON(w, conv)
	case "md", "markdown":
		s.exportMarkdown(w, conv)
	case "pdf":
		s.exportPlainText(w, conv)
	default:
		s.writeProblem(w, ProblemValidationInvalidParameter("format", "must be 'json', 'md', or 'pdf'"))
	}
}

// =============================================================================
// EXPORT: JSON
// =============================================================================

func (s *Server) exportJSON(w http.ResponseWriter, conv *storage.StoredConversation) {
	data, err := json.MarshalIndent(conv, "", "  ")
	if err != nil {
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="conversation-%s.json"`, conv.ID))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// =============================================================================
// EXPORT: MARKDOWN
// =============================================================================

func (s *Server) exportMarkdown(w http.ResponseWriter, conv *storage.StoredConversation) {
	var sb strings.Builder

	// Frontmatter
	sb.WriteString("---\n")
	sb.WriteString(fmt.Sprintf("title: %s\n", conv.Summary))
	sb.WriteString(fmt.Sprintf("date: %s\n", conv.CreatedAt.Format(time.RFC3339)))
	sb.WriteString(fmt.Sprintf("model: %s\n", conv.Model))
	sb.WriteString(fmt.Sprintf("tokens: %d\n", conv.TokensUsed))
	sb.WriteString(fmt.Sprintf("messages: %d\n", len(conv.Messages)))
	sb.WriteString("---\n\n")

	// Title
	sb.WriteString(fmt.Sprintf("# %s\n\n", conv.Summary))

	// Messages
	for _, msg := range conv.Messages {
		role := roleLabel(msg.Role)
		timestamp := msg.Timestamp.Format("15:04:05")

		sb.WriteString(fmt.Sprintf("## %s (%s)\n\n", role, timestamp))

		// Check if content contains code blocks - if so, write as-is
		// Otherwise, wrap in paragraph
		content := strings.TrimSpace(msg.Content)
		if content != "" {
			sb.WriteString(content)
			sb.WriteString("\n\n")
		}

		sb.WriteString("---\n\n")
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="conversation-%s.md"`, conv.ID))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(sb.String()))
}

// =============================================================================
// EXPORT: PDF (Plain text formatted, no external dependency)
// =============================================================================

func (s *Server) exportPlainText(w http.ResponseWriter, conv *storage.StoredConversation) {
	var sb strings.Builder

	// Cover page
	sb.WriteString(strings.Repeat("=", 72) + "\n")
	sb.WriteString(centerText(conv.Summary, 72) + "\n")
	sb.WriteString(strings.Repeat("=", 72) + "\n\n")
	sb.WriteString(fmt.Sprintf("  Date:     %s\n", conv.CreatedAt.Format("2006-01-02 15:04:05")))
	sb.WriteString(fmt.Sprintf("  Model:    %s\n", conv.Model))
	sb.WriteString(fmt.Sprintf("  Messages: %d\n", len(conv.Messages)))
	sb.WriteString(fmt.Sprintf("  Tokens:   %d\n", conv.TokensUsed))
	sb.WriteString("\n" + strings.Repeat("=", 72) + "\n\n")

	// Messages
	for i, msg := range conv.Messages {
		role := strings.ToUpper(roleLabel(msg.Role))
		timestamp := msg.Timestamp.Format("2006-01-02 15:04:05")

		sb.WriteString(fmt.Sprintf("[%s] %s\n", role, timestamp))
		sb.WriteString(strings.Repeat("-", 72) + "\n")

		// Format content with word wrapping for non-code sections
		content := strings.TrimSpace(msg.Content)
		if content != "" {
			sb.WriteString(content)
			sb.WriteString("\n")
		}

		if i < len(conv.Messages)-1 {
			sb.WriteString("\n" + strings.Repeat("-", 72) + "\n\n")
		}
	}

	sb.WriteString("\n" + strings.Repeat("=", 72) + "\n")
	sb.WriteString(centerText("End of Conversation", 72) + "\n")
	sb.WriteString(strings.Repeat("=", 72) + "\n")

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="conversation-%s.txt"`, conv.ID))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(sb.String()))
}

// =============================================================================
// HELPERS
// =============================================================================

func roleLabel(role string) string {
	switch role {
	case "user":
		return "User"
	case "assistant":
		return "Assistant"
	case "system":
		return "System"
	case "tool":
		return "Tool"
	default:
		return role
	}
}

func centerText(text string, width int) string {
	if len(text) >= width {
		return text
	}
	padding := (width - len(text)) / 2
	return strings.Repeat(" ", padding) + text
}
