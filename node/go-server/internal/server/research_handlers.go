// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/files"
	"github.com/jeranaias/mycelium/internal/research"
	"github.com/jeranaias/mycelium/internal/security"
	"github.com/jeranaias/mycelium/internal/storage"
)

// =============================================================================
// RESEARCH MODE HANDLER
//
// Handles research_mode=true requests by running the multi-step research
// pipeline and streaming progress events via SSE.
//
// Event sequence:
//   routing_info -> research_start -> research_plan -> research_progress (×N)
//   -> research_complete -> content_delta (×N) -> content_stop -> [DONE]
// =============================================================================

func (s *Server) handleResearchMode(w http.ResponseWriter, r *http.Request, req ChatCompletionRequest) {
	ctx := r.Context()
	responseID := generateResponseID()
	created := time.Now().Unix()

	// Extract the user's query (last user message).
	var userQuery string
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			userQuery = req.Messages[i].Content
			break
		}
	}
	if userQuery == "" {
		s.writeError(w, http.StatusBadRequest, "No user message found for research")
		return
	}

	// Strip "Research:" prefix that the frontend may prepend.
	for _, prefix := range []string{"Research: ", "Research:", "Deep Research: ", "Deep Research:"} {
		if strings.HasPrefix(userQuery, prefix) {
			userQuery = strings.TrimSpace(userQuery[len(prefix):])
			break
		}
	}

	// Resolve attached file content and prepend to user query.
	// This allows research mode to read uploaded documents (e.g. research requests).
	if len(req.FileIDs) > 0 {
		fileContent := s.resolveFileContent(req.FileIDs, getUserID(r))
		if fileContent != "" {
			userQuery = fileContent + "\n\n" + userQuery
			log.Printf("[research-handler] prepended %d chars of file content from %d files",
				len(fileContent), len(req.FileIDs))
		}
	}

	// Classification enforcement (NIST AC-4).
	headerClassification := r.Header.Get("X-Classification")
	classification := s.detectClassification(req.Messages, headerClassification)
	if classification >= security.ClassificationCUI {
		log.Printf("AUDIT: research_mode classification=%s forced=local", classification.String())
	}

	// Set SSE headers.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Routing-Tier", "local")
	w.Header().Set("X-Routing-Reason", "research_mode")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "Streaming not supported")
		return
	}

	// Send routing_info event.
	routingData, _ := json.Marshal(map[string]interface{}{
		"tier":            "local",
		"reason":          "research_mode",
		"override":        false,
		"requested_model": req.Model,
	})
	if _, err := fmt.Fprintf(w, "event: routing_info\ndata: %s\n\n", routingData); err != nil {
		log.Printf("[research-handler] SSE routing_info write failed: %v", err)
		return
	}
	flusher.Flush()

	// Create progress channel and pipeline.
	progressCh := make(chan research.ProgressEvent, 50)

	pipeline := research.DefaultPipeline(progressCh)

	// Pass the user's selected model so the pipeline can use it directly
	// instead of swapping to a different model and thrashing VRAM.
	pipeline.PreferredModel = req.Model

	// Determine Ollama URL from the server's backend config.
	s.mu.RLock()
	if s.backend != nil {
		// Use the same endpoint the server uses. For Ollama, extract
		// the base URL via the adapter's escape hatch.
		if adapter, ok := s.backend.(*backend.OllamaAdapter); ok {
			pipeline.OllamaURL = adapter.Inner().GetBaseURL()
		}
	}
	s.mu.RUnlock()

	// Adapt pipeline models to whatever is actually installed on this system.
	// VRAM-aware: prefers the user's model (already loaded) to avoid swaps.
	if err := pipeline.AdaptModelsToAvailable(ctx); err != nil {
		log.Printf("[research-handler] model adaptation failed (using defaults): %v", err)
	}

	// Run pipeline in goroutine, stream progress events from main goroutine.
	// Use a detached context so the pipeline keeps running even if the SSE
	// client disconnects temporarily. The pipeline has its own internal
	// timeouts (900s per Ollama call). This prevents premature cancellation
	// when the frontend safety timeout fires before the pipeline finishes.
	type pipelineResult struct {
		report *research.Report
		err    error
	}
	resultCh := make(chan pipelineResult, 1)

	// Derive from the request context so that client disconnection propagates
	// cancellation to the pipeline, preventing orphaned goroutines.
	pipelineCtx, pipelineCancel := context.WithTimeout(r.Context(), 15*time.Minute)

	go func() {
		defer close(progressCh)
		defer pipelineCancel()
		report, err := pipeline.Run(pipelineCtx, userQuery)
		resultCh <- pipelineResult{report: report, err: err}
	}()

	// Stream progress events as SSE with heartbeats to keep the connection alive.
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	progressDone := false
	for !progressDone {
		select {
		case event, ok := <-progressCh:
			if !ok {
				log.Printf("[research-handler] progressCh closed, exiting event loop")
				progressDone = true
				break
			}
			// Skip events with nil Data — the frontend expects valid JSON objects.
			if event.Data == nil {
				continue
			}
			sseEventName := mapPhaseToSSEEvent(event.Phase)
			if event.Phase == "complete" || event.Phase == "report" || event.Phase == "wave" {
				log.Printf("[research-handler] SSE event: %s (%s)", sseEventName, event.Status)
			}

			// Inject pdf_url and report_markdown into the complete event.
			if event.Phase == "complete" {
				if completeData, ok := event.Data.(research.CompleteData); ok {
					completeData.PDFURL = fmt.Sprintf("/research/pdf/%s", responseID)
					completeData.ResponseID = responseID
					event.Data = completeData
				}
			}

			data, err := json.Marshal(event.Data)
			if err != nil {
				data = []byte(fmt.Sprintf(`{"status":"%s"}`, event.Status))
			}
			if _, werr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", sseEventName, string(data)); werr != nil {
				log.Printf("[research-handler] SSE progress write failed: %v", werr)
				progressDone = true
				break
			}
			flusher.Flush()

		case <-heartbeat.C:
			// Keep SSE connection alive during long operations (digest, report generation).
			// Must be a proper SSE event (not a comment) so the frontend parser yields it.
			if _, err := fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n"); err != nil {
				log.Printf("[research-handler] SSE heartbeat write failed: %v", err)
				progressDone = true
				break
			}
			flusher.Flush()

		case <-ctx.Done():
			log.Printf("[research-handler] context canceled: %v", ctx.Err())
			progressDone = true
		}
	}

	// Wait for pipeline result.
	log.Printf("[research-handler] waiting for pipeline result...")
	result := <-resultCh
	log.Printf("[research-handler] pipeline result received, err=%v", result.err)
	if result.err != nil {
		log.Printf("RESEARCH_ERROR | query=%s error=%v", truncateString(userQuery, 50), result.err)
		// Send error as content.
		errorContent := fmt.Sprintf("Research failed: %v. Please try again.", result.err)
		s.streamReportContent(w, flusher, responseID, created, req.Model, errorContent)
		return
	}

	// Start PDF compilation in background.
	compilePDFAsync(responseID, result.report)

	// Index research report into RAG for future retrieval (T12-4).
	if s.ragPipeline != nil && result.report.Content != "" {
		sourceURLs := make([]string, len(result.report.Sources))
		for i, src := range result.report.Sources {
			sourceURLs[i] = src.URL
		}
		go func() {
			indexCtx, indexCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer indexCancel()
			if err := s.ragPipeline.IndexResearchReport(indexCtx, userQuery, result.report.Content, sourceURLs, time.Now()); err != nil {
				log.Printf("[research-handler] RAG indexing failed: %v", err)
			}
		}()
	}

	// Send the report markdown as a dedicated SSE event so the frontend can store it
	// without displaying it inline in chat. The report is viewed via the panel.
	reportCompleteData := research.CompleteData{
		Title:          result.report.Title,
		TotalSources:   result.report.SourceCount,
		TotalQueries:   result.report.QueryCount,
		ReportMarkdown: result.report.Content,
		PDFURL:         fmt.Sprintf("/research/pdf/%s", responseID),
		ResponseID:     responseID,
	}
	reportJSON, err := json.Marshal(reportCompleteData)
	if err != nil {
		log.Printf("[research-handler] failed to marshal report data: %v", err)
		return
	}
	if _, err := fmt.Fprintf(w, "event: research_report\ndata: %s\n\n", string(reportJSON)); err != nil {
		log.Printf("[research-handler] SSE report write failed: %v", err)
		return
	}
	flusher.Flush()

	log.Printf("RESEARCH_COMPLETE | query=%s sources=%d queries=%d time=%s pdf_id=%s",
		truncateString(userQuery, 50), result.report.SourceCount, result.report.QueryCount, result.report.TotalTime, responseID)

	// Stream a concise prose summary so the chat message isn't blank.
	summary := fmt.Sprintf("I completed my research on **%s** and found %d sources across %d search queries in %s. Click the report panel on the right to read the full analysis.",
		result.report.Title, result.report.SourceCount, result.report.QueryCount, result.report.TotalTime)
	s.streamReportContent(w, flusher, responseID, created, req.Model, summary)
}

// streamReportContent streams the report content using standard OpenAI-compatible
// content_delta events, so the existing frontend streaming infrastructure handles it.
func (s *Server) streamReportContent(w http.ResponseWriter, flusher http.Flusher,
	responseID string, created int64, model string, content string) {

	// Send MESSAGE_START (role chunk).
	startChunk := StreamChunk{
		ID:      responseID,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []struct {
			Index int `json:"index"`
			Delta struct {
				Role    string `json:"role,omitempty"`
				Content string `json:"content,omitempty"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		}{
			{
				Index: 0,
				Delta: struct {
					Role    string `json:"role,omitempty"`
					Content string `json:"content,omitempty"`
				}{Role: "assistant"},
				FinishReason: nil,
			},
		},
	}
	if err := s.sendStreamChunk(w, flusher, startChunk); err != nil {
		log.Printf("[research-handler] SSE write failed: %v", err)
		return
	}

	// Stream content in chunks (~50 chars each to simulate token-by-token).
	chunkSize := 50
	for i := 0; i < len(content); i += chunkSize {
		end := i + chunkSize
		if end > len(content) {
			end = len(content)
		}
		chunk := content[i:end]

		contentChunk := StreamChunk{
			ID:      responseID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []struct {
				Index int `json:"index"`
				Delta struct {
					Role    string `json:"role,omitempty"`
					Content string `json:"content,omitempty"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			}{
				{
					Index: 0,
					Delta: struct {
						Role    string `json:"role,omitempty"`
						Content string `json:"content,omitempty"`
					}{Content: chunk},
					FinishReason: nil,
				},
			},
		}
		if err := s.sendStreamChunk(w, flusher, contentChunk); err != nil {
			log.Printf("[research-handler] SSE content write failed: %v", err)
			return
		}

		// Small delay to simulate streaming.
		time.Sleep(10 * time.Millisecond)
	}

	// Send CONTENT_STOP.
	stopReason := "stop"
	stopChunk := StreamChunk{
		ID:      responseID,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []struct {
			Index int `json:"index"`
			Delta struct {
				Role    string `json:"role,omitempty"`
				Content string `json:"content,omitempty"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		}{
			{
				Index:        0,
				FinishReason: &stopReason,
			},
		},
	}
	_ = s.sendStreamChunk(w, flusher, stopChunk)

	// Send [DONE].
	if _, err := fmt.Fprintf(w, "data: [DONE]\n\n"); err != nil {
		log.Printf("[research-handler] SSE [DONE] write failed: %v", err)
	}
	flusher.Flush()
}

// mapPhaseToSSEEvent converts pipeline phase names to SSE event names.
func mapPhaseToSSEEvent(phase string) string {
	switch phase {
	case "start":
		return "research_start"
	case "plan":
		return "research_plan"
	case "search", "digest":
		return "research_progress"
	case "wave":
		return "research_wave"
	case "report":
		return "research_progress"
	case "complete":
		return "research_complete"
	// Feature 5: Enhanced Deep Research events
	case "strategy":
		return "research_strategy"
	case "query_refinement":
		return "research_query_refinement"
	case "credibility":
		return "research_credibility"
	case "synthesis_progress":
		return "research_synthesis_progress"
	case "followup":
		return "research_followup"
	default:
		return "research_progress"
	}
}

// handleListResearchSessions returns a list of past research sessions.
// GET /v1/research/sessions
func (s *Server) handleListResearchSessions(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	store := s.researchSessionStore
	s.mu.RUnlock()

	if store == nil {
		s.writeJSON(w, http.StatusOK, []interface{}{})
		return
	}

	sessions, err := store.List(50)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to list research sessions: "+err.Error())
		return
	}

	if sessions == nil {
		sessions = []storage.ResearchSessionMeta{}
	}

	s.writeJSON(w, http.StatusOK, sessions)
}

// handleGetResearchSession returns a single research session by ID.
// GET /v1/research/sessions/{id}
func (s *Server) handleGetResearchSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "Missing session ID")
		return
	}

	s.mu.RLock()
	store := s.researchSessionStore
	s.mu.RUnlock()

	if store == nil {
		s.writeError(w, http.StatusNotFound, "Research session store not initialized")
		return
	}

	session, err := store.Get(id)
	if err != nil {
		s.writeError(w, http.StatusNotFound, "Research session not found: "+err.Error())
		return
	}

	s.writeJSON(w, http.StatusOK, session)
}

// mapPhaseToSSEEvent and other helpers use types from server.go in the same package.

// textMimeTypes lists MIME types whose content can be read as plain text
// and prepended to research queries.
var textMimeTypes = map[string]bool{
	"text/plain":      true,
	"text/markdown":   true,
	"text/csv":        true,
	"text/html":       true,
	"text/x-python":   true,
	"text/x-go":       true,
	"text/x-java":     true,
	"text/x-c":        true,
	"text/x-c++":      true,
	"text/x-rust":     true,
	"text/javascript":  true,
	"text/typescript":  true,
	"text/x-yaml":     true,
	"text/x-toml":     true,
	"application/json": true,
	"application/xml":  true,
}

// resolveFileContent reads the text content of uploaded files by their IDs.
// Returns the concatenated file content with filename headers, or "" if no
// readable content was found. Silently skips binary files and missing files.
func (s *Server) resolveFileContent(fileIDs []string, userID string) string {
	s.mu.RLock()
	store := s.fileStore
	storagePath := s.fileStoragePath
	s.mu.RUnlock()

	if store == nil || storagePath == "" {
		return ""
	}

	var parts []string
	for _, fileID := range fileIDs {
		meta, err := store.Get(fileID)
		if err != nil {
			log.Printf("[research-handler] file %s not found: %v", fileID, err)
			continue
		}

		// Verify ownership
		if userID != "" && meta.UserID != userID {
			log.Printf("[research-handler] file %s ownership mismatch", fileID)
			continue
		}

		// Resolve file path on disk.
		ext := filepath.Ext(meta.Filename)
		filePath := filepath.Join(storagePath, meta.UserID, meta.ID+ext)

		var content string

		// Binary format extraction (PDF, DOCX, PPTX, XLSX).
		if files.HasExtractor(meta.MimeType) {
			text, err := files.ExtractText(filePath, meta.MimeType)
			if err != nil {
				log.Printf("[research-handler] extraction failed for %s (%s): %v", fileID, meta.MimeType, err)
				continue
			}
			content = text
		} else if textMimeTypes[meta.MimeType] {
			// Text-based files: read raw bytes.
			data, err := os.ReadFile(filePath)
			if err != nil {
				log.Printf("[research-handler] failed to read file %s: %v", fileID, err)
				continue
			}
			content = string(data)
		} else {
			log.Printf("[research-handler] skipping unsupported file %s (%s)", fileID, meta.MimeType)
			continue
		}

		if len(content) > 100_000 {
			content = content[:100_000] + "\n... [truncated]"
		}

		parts = append(parts, fmt.Sprintf("=== Attached file: %s ===\n%s",
			meta.OriginalFilename, content))
	}

	return strings.Join(parts, "\n\n")
}
