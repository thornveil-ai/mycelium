// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// GET /api/v1/conversations/{id}/export — Export conversation
// ============================================================================

// handleExportConversation exports a conversation in JSON, Markdown, or encrypted format.
//
// Query parameters:
//   - format: json|markdown (default: json)
//   - encrypted: true|false (default: false)
//   - passphrase: required if encrypted=true
//
// AC-3: Verifies user owns the conversation.
// AU-3: Audit logs the export event.
func (s *Server) handleExportConversation(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	userID := getUserID(r)
	convID := r.PathValue("id")

	// AC-3: verify user owns conversation
	conv, messages, err := svc.GetConversation(userID, convID)
	if err != nil {
		s.writeChatError(w, r, err)
		return
	}

	// Support both GET (query params) and POST (JSON body) for export.
	// POST is preferred when a passphrase is involved to avoid URL leakage.
	var format string
	var encrypted bool
	var passphrase string

	if r.Method == http.MethodPost {
		var body struct {
			Format     string `json:"format"`
			Encrypted  bool   `json:"encrypted"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.writeProblem(w, ProblemValidationInvalidParameter("body", "invalid JSON body"))
			return
		}
		format = body.Format
		encrypted = body.Encrypted
		passphrase = body.Passphrase
	} else {
		format = r.URL.Query().Get("format")
		encrypted = r.URL.Query().Get("encrypted") == "true"
		passphrase = r.Header.Get("X-Export-Passphrase")
		if passphrase == "" {
			passphrase = r.URL.Query().Get("passphrase")
		}
	}

	if format == "" {
		format = "json"
	}

	if encrypted && passphrase == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("passphrase", "passphrase is required when encrypted=true"))
		return
	}

	// Handle encrypted export
	if encrypted {
		data, err := chat.ExportEncrypted(conv, messages, passphrase)
		if err != nil {
			s.writeProblem(w, ProblemServerInternal(err))
			return
		}

		// AU-3: audit log
		log.Printf("[AUDIT] action=export_conversation user=%s conv=%s format=encrypted", userID, convID)

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%s.bin"`, convID))
		w.WriteHeader(http.StatusOK)
		w.Write(data)
		return
	}

	switch format {
	case "json":
		data, err := chat.ExportJSON(conv, messages)
		if err != nil {
			s.writeProblem(w, ProblemServerInternal(err))
			return
		}

		// AU-3: audit log
		log.Printf("[AUDIT] action=export_conversation user=%s conv=%s format=json", userID, convID)

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%s.json"`, convID))
		w.WriteHeader(http.StatusOK)
		w.Write(data)

	case "md", "markdown":
		data, err := chat.ExportMarkdown(conv, messages)
		if err != nil {
			s.writeProblem(w, ProblemServerInternal(err))
			return
		}

		// AU-3: audit log
		log.Printf("[AUDIT] action=export_conversation user=%s conv=%s format=markdown", userID, convID)

		w.Header().Set("Content-Type", "text/markdown")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%s.md"`, convID))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(data))

	default:
		s.writeProblem(w, ProblemValidationInvalidParameter("format", "must be 'json', 'md', or 'markdown'"))
	}
}
