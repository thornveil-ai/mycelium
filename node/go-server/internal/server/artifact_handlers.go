// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// ARTIFACT HANDLERS (Feature 3: Artifacts System)
//
// REST endpoints for managing artifacts within conversations.
// ============================================================================

// CreateArtifactRequest is the request body for creating an artifact.
type CreateArtifactRequest struct {
	Type           chat.ArtifactType `json:"type"`
	Title          string            `json:"title"`
	Content        string            `json:"content"`
	Language       string            `json:"language,omitempty"`
	Classification string            `json:"classification,omitempty"`
	MessageID      string            `json:"message_id,omitempty"`
	Metadata       json.RawMessage   `json:"metadata,omitempty"`
}

// UpdateArtifactRequest is the request body for updating an artifact (adding a new version).
type UpdateArtifactRequest struct {
	Content   string          `json:"content"`
	Language  string          `json:"language,omitempty"`
	Title     string          `json:"title,omitempty"`
	MessageID string          `json:"message_id,omitempty"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
}

// ============================================================================
// VALIDATION
// ============================================================================

// isValidConversationID checks that a conversation ID has no path traversal characters.
func isValidConversationID(id string) bool {
	if id == "" {
		return false
	}
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		return false
	}
	return true
}

// isValidArtifactID checks that an artifact ID has no path traversal characters
// and starts with the expected prefix.
func isValidArtifactID(id string) bool {
	if !strings.HasPrefix(id, "art_") {
		return false
	}
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		return false
	}
	return true
}

// ============================================================================
// GET /v1/conversations/{id}/artifacts — List artifacts for conversation
// ============================================================================

func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	artifacts, err := svc.GetConversationArtifacts(getUserID(r), convID)
	if err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"artifacts": artifacts,
		"total":     len(artifacts),
	})
}

// ============================================================================
// GET /v1/conversations/{id}/artifacts/{aid} — Get artifact with all versions
// ============================================================================

func (s *Server) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	aid := r.PathValue("aid")
	if !isValidArtifactID(aid) {
		s.writeProblem(w, ProblemValidationInvalidParameter("aid", "invalid artifact ID"))
		return
	}

	artifact, err := svc.GetArtifact(getUserID(r), convID, aid)
	if err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, artifact)
}

// ============================================================================
// POST /v1/conversations/{id}/artifacts — Create artifact
// ============================================================================

func (s *Server) handleCreateArtifact(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	// Limit request body size.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req CreateArtifactRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	// Validate artifact type.
	if !chat.ValidArtifactTypes[req.Type] {
		s.writeProblem(w, ProblemValidationInvalidParameter("type", "invalid artifact type"))
		return
	}

	if req.Title == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("title", "title is required"))
		return
	}

	if req.Content == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("content", "content is required"))
		return
	}

	artifact := chat.NewArtifact(convID, req.Title, req.Type, req.Classification)
	artifact.Metadata = req.Metadata
	artifact.AddVersion(req.Content, req.Language, req.Title, req.MessageID)

	if err := svc.SaveArtifact(getUserID(r), convID, artifact); err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusCreated, artifact)
}

// ============================================================================
// PATCH /v1/conversations/{id}/artifacts/{aid} — Update (add new version)
// ============================================================================

func (s *Server) handleUpdateArtifact(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	aid := r.PathValue("aid")
	if !isValidArtifactID(aid) {
		s.writeProblem(w, ProblemValidationInvalidParameter("aid", "invalid artifact ID"))
		return
	}

	// Limit request body size.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req UpdateArtifactRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.Content == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("content", "content is required"))
		return
	}

	userID := getUserID(r)

	artifact, err := svc.GetArtifact(userID, convID, aid)
	if err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	// Update metadata if provided.
	if req.Metadata != nil {
		artifact.Metadata = req.Metadata
	}

	artifact.AddVersion(req.Content, req.Language, req.Title, req.MessageID)

	if err := svc.SaveArtifact(userID, convID, artifact); err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, artifact)
}

// ============================================================================
// DELETE /v1/conversations/{id}/artifacts/{aid} — Delete artifact
// ============================================================================

func (s *Server) handleDeleteArtifact(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	aid := r.PathValue("aid")
	if !isValidArtifactID(aid) {
		s.writeProblem(w, ProblemValidationInvalidParameter("aid", "invalid artifact ID"))
		return
	}

	if err := svc.DeleteArtifact(getUserID(r), convID, aid); err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// ============================================================================
// GET /v1/conversations/{id}/artifacts/{aid}/export — Export artifact
// ============================================================================

func (s *Server) handleExportArtifact(w http.ResponseWriter, r *http.Request) {
	svc := s.getChatService(w, r)
	if svc == nil {
		return
	}

	convID := r.PathValue("id")
	if !isValidConversationID(convID) {
		s.writeProblem(w, ProblemValidationInvalidParameter("id", "invalid conversation ID"))
		return
	}

	aid := r.PathValue("aid")
	if !isValidArtifactID(aid) {
		s.writeProblem(w, ProblemValidationInvalidParameter("aid", "invalid artifact ID"))
		return
	}

	artifact, err := svc.GetArtifact(getUserID(r), convID, aid)
	if err != nil {
		s.writeArtifactError(w, r, err)
		return
	}

	if len(artifact.Versions) == 0 {
		s.writeProblem(w, &ProblemDetails{
			Type:   "urn:rigrun:error:resource:empty",
			Title:  "No Versions",
			Status: http.StatusNotFound,
			Detail: "Artifact has no versions to export.",
		})
		return
	}

	// Export the current (latest) version.
	latest := artifact.Versions[len(artifact.Versions)-1]

	// Determine content type and filename based on artifact type.
	contentType, filename := exportContentType(artifact.Type, artifact.Title, latest.Language)

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("X-Artifact-ID", artifact.ID)
	w.Header().Set("X-Artifact-Version", fmt.Sprintf("%d", latest.Version))
	w.Header().Set("X-Artifact-Created", artifact.CreatedAt.Format(time.RFC3339))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(latest.Content))
}

// exportContentType returns the MIME type and filename for an artifact export.
func exportContentType(artType chat.ArtifactType, title, language string) (string, string) {
	// Sanitize title for filename.
	safeTitle := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' ||
			r == '"' || r == '<' || r == '>' || r == '|' {
			return '_'
		}
		return r
	}, title)
	if safeTitle == "" {
		safeTitle = "artifact"
	}

	switch artType {
	case chat.ArtifactCode:
		ext := langToExt(language)
		return "text/plain; charset=utf-8", safeTitle + ext
	case chat.ArtifactDocument:
		return "text/markdown; charset=utf-8", safeTitle + ".md"
	case chat.ArtifactMermaid:
		return "text/plain; charset=utf-8", safeTitle + ".mmd"
	case chat.ArtifactHTML:
		return "text/html; charset=utf-8", safeTitle + ".html"
	case chat.ArtifactSVG:
		return "image/svg+xml", safeTitle + ".svg"
	case chat.ArtifactReact:
		return "text/plain; charset=utf-8", safeTitle + ".jsx"
	default:
		return "application/octet-stream", safeTitle + ".txt"
	}
}

// langToExt maps programming language names to file extensions.
func langToExt(language string) string {
	switch strings.ToLower(language) {
	case "python", "py":
		return ".py"
	case "javascript", "js":
		return ".js"
	case "typescript", "ts":
		return ".ts"
	case "go", "golang":
		return ".go"
	case "rust", "rs":
		return ".rs"
	case "java":
		return ".java"
	case "c":
		return ".c"
	case "cpp", "c++":
		return ".cpp"
	case "csharp", "c#", "cs":
		return ".cs"
	case "ruby", "rb":
		return ".rb"
	case "php":
		return ".php"
	case "swift":
		return ".swift"
	case "kotlin", "kt":
		return ".kt"
	case "shell", "bash", "sh":
		return ".sh"
	case "sql":
		return ".sql"
	case "html":
		return ".html"
	case "css":
		return ".css"
	case "json":
		return ".json"
	case "yaml", "yml":
		return ".yaml"
	case "xml":
		return ".xml"
	case "markdown", "md":
		return ".md"
	default:
		return ".txt"
	}
}

// ============================================================================
// ERROR HELPER
// ============================================================================

// writeArtifactError maps chat package errors to RFC 7807 problem responses
// for artifact operations.
func (s *Server) writeArtifactError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, chat.ErrConversationNotFound) {
		s.writeProblem(w, ProblemResourceNotFound("Conversation", r.PathValue("id")))
		return
	}
	if errors.Is(err, chat.ErrArtifactNotFound) {
		s.writeProblem(w, ProblemResourceNotFound("Artifact", r.PathValue("aid")))
		return
	}
	if errors.Is(err, chat.ErrAccessDenied) {
		s.writeProblem(w, ProblemResourceNotFound("Conversation", r.PathValue("id")))
		return
	}
	s.writeProblem(w, ProblemServerInternal(err))
}

// ============================================================================
// STREAMING INTEGRATION: Detect <artifact> tags in LLM output
// ============================================================================

// processArtifactBlocks scans completed LLM output for <artifact> tags,
// persists detected artifacts, and emits SSE events for the frontend.
// Called after streaming completes (post-processing, similar to processCodegenBlocks).
func (s *Server) processArtifactBlocks(w http.ResponseWriter, flusher http.Flusher, content string, r *http.Request, conversationID string) {
	// Quick check: if no artifact tags exist, skip entirely.
	if !strings.Contains(content, "<artifact") {
		return
	}

	userID := getUserID(r)

	// Get chat service for persistence (optional — artifacts still emit SSE events
	// even if persistence is unavailable).
	s.mu.RLock()
	svc := s.chatService
	s.mu.RUnlock()

	type artifactAccum struct {
		id       string
		artType  chat.ArtifactType
		title    string
		language string
		content  strings.Builder
	}

	var artifacts []artifactAccum
	var current *artifactAccum

	parser := NewArtifactParser(ArtifactParserCallbacks{
		OnArtifactStart: func(id string, artType chat.ArtifactType, title string, language string) {
			current = &artifactAccum{
				id:       id,
				artType:  artType,
				title:    title,
				language: language,
			}
			// Emit artifact_start SSE event.
			_ = s.emitArtifactEvent(w, flusher, "artifact_start", map[string]interface{}{
				"artifact_id": id,
				"type":        string(artType),
				"title":       title,
				"language":    language,
			})
		},
		OnArtifactDelta: func(id string, contentDelta string) {
			if current != nil {
				current.content.WriteString(contentDelta)
			}
			// Emit artifact_delta SSE event.
			_ = s.emitArtifactEvent(w, flusher, "artifact_delta", map[string]interface{}{
				"artifact_id": id,
				"content":     contentDelta,
			})
		},
		OnArtifactStop: func(id string) {
			if current != nil {
				artifacts = append(artifacts, *current)
				current = nil
			}
			// Emit artifact_stop SSE event.
			_ = s.emitArtifactEvent(w, flusher, "artifact_stop", map[string]interface{}{
				"artifact_id": id,
				"version":     1,
			})
		},
		OnTextDelta: func(_ string) {
			// Text outside artifacts is already sent as content_delta during streaming.
			// No action needed in post-processing.
		},
	})

	parser.Feed(content)
	parser.Flush()

	// Persist artifacts if we have a conversation ID and chat service.
	if svc != nil && conversationID != "" && len(artifacts) > 0 {
		for _, acc := range artifacts {
			artifact := chat.NewArtifact(conversationID, acc.title, acc.artType, "unclassified")
			artifact.ID = acc.id // Use the same ID emitted in SSE events.
			artifact.AddVersion(acc.content.String(), acc.language, acc.title, "")

			if err := svc.SaveArtifact(userID, conversationID, artifact); err != nil {
				log.Printf("ARTIFACT_PERSIST_ERROR | artifact=%s conv=%s err=%v", acc.id, conversationID, err)
			} else {
				log.Printf("ARTIFACT_PERSISTED | artifact=%s conv=%s type=%s title=%s",
					acc.id, conversationID, acc.artType, sanitizeLogValue(acc.title))
			}
		}
	}
}

// emitArtifactEvent sends a named SSE event for artifact streaming.
// Returns an error if the write fails (client disconnected).
func (s *Server) emitArtifactEvent(w http.ResponseWriter, flusher http.Flusher, eventName string, data map[string]interface{}) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, jsonData); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
