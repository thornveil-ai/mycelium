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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/research"
)

// sanitizeFilename strips unsafe characters from a user-supplied filename.
var unsafeFilenameChars = regexp.MustCompile(`[^a-zA-Z0-9 ._\-]`)

func sanitizeFilename(raw string) string {
	clean := unsafeFilenameChars.ReplaceAllString(raw, "")
	if len(clean) > 200 {
		clean = clean[:200]
	}
	if clean == "" {
		clean = "research-report.pdf"
	}
	return clean
}

// =============================================================================
// PDF STORE & HANDLER
//
// Stores generated PDFs on disk (survives server restarts) with an in-memory
// cache for fast serving. PDF compilation happens asynchronously after research
// completes. Frontend fetches PDF when ready via GET /v1/research/pdf/{id}.
//
// The store also retains the original Report for each response ID so that the
// regenerate endpoint can retry PDF compilation without re-running the research
// pipeline.
// =============================================================================

// pdfDir returns the directory where PDFs are persisted.
func pdfDir() string {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".rigrun", "pdfs")
	os.MkdirAll(dir, 0700)
	return dir
}

// pdfStore caches PDFs in memory and persists to disk.
// Uses LRU eviction based on last-access timestamps to keep the most
// recently used entries in cache (T-24 audit fix).
type pdfStore struct {
	mu         sync.RWMutex
	cache      map[string][]byte             // responseID -> PDF bytes (hot cache)
	errs       map[string]*pdfErrorInfo      // responseID -> error details (if compilation failed)
	reports    map[string]*research.Report    // responseID -> original report (for regeneration)
	accessTime map[string]time.Time          // responseID -> last access time (for LRU eviction)
}

// pdfErrorInfo holds detailed error information about a failed PDF compilation,
// including which methods were attempted.
type pdfErrorInfo struct {
	Message  string                     `json:"message"`
	Method   research.PDFMethod         `json:"method_used,omitempty"`
	IsHTML   bool                       `json:"is_html"`
	HTMLData []byte                     `json:"-"`
	Errors   []research.FallbackError   `json:"fallback_errors,omitempty"`
}

var globalPDFStore = &pdfStore{
	cache:      make(map[string][]byte),
	errs:       make(map[string]*pdfErrorInfo),
	reports:    make(map[string]*research.Report),
	accessTime: make(map[string]time.Time),
}

// maxPDFCacheEntries is the maximum number of PDFs to keep in memory.
// Oldest entries are evicted when the limit is exceeded.
const maxPDFCacheEntries = 100

// maxReportCacheEntries is the maximum number of reports to keep for regeneration.
// This is separate from PDF cache to avoid unbounded memory growth.
const maxReportCacheEntries = 50

// storePDF stores a compiled PDF both in cache and on disk.
func (ps *pdfStore) storePDF(id string, data []byte) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// LRU eviction: remove the least-recently-accessed entry when cache is full.
	if len(ps.cache) >= maxPDFCacheEntries {
		ps.evictLRU()
	}

	ps.cache[id] = data
	ps.accessTime[id] = time.Now()
	delete(ps.errs, id)

	// Persist to disk so PDFs survive server restarts.
	path := filepath.Join(pdfDir(), id+".pdf")
	if err := os.WriteFile(path, data, 0600); err != nil {
		log.Printf("[pdf] failed to persist %s to disk: %v", id, err)
	}
}

// storeError records a PDF compilation error with full fallback chain details.
func (ps *pdfStore) storeError(id string, info *pdfErrorInfo) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.errs[id] = info
}

// storeErrorSimple records a simple error message (backward compat helper).
func (ps *pdfStore) storeErrorSimple(id string, errMsg string) {
	ps.storeError(id, &pdfErrorInfo{Message: errMsg})
}

// storeReport saves the original research report for potential regeneration.
func (ps *pdfStore) storeReport(id string, report *research.Report) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// Evict oldest report if at capacity.
	if len(ps.reports) >= maxReportCacheEntries {
		var oldestID string
		var oldestTime time.Time
		for rid := range ps.reports {
			if at, ok := ps.accessTime[rid]; ok {
				if oldestID == "" || at.Before(oldestTime) {
					oldestID = rid
					oldestTime = at
				}
			} else {
				// No access time means it's very old -- evict it.
				oldestID = rid
				break
			}
		}
		if oldestID != "" {
			delete(ps.reports, oldestID)
		}
	}

	ps.reports[id] = report
}

// getReport retrieves a stored report for regeneration.
func (ps *pdfStore) getReport(id string) (*research.Report, bool) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	report, ok := ps.reports[id]
	return report, ok
}

// getPDF retrieves a PDF by response ID. Checks memory cache first, then disk.
// Updates the LRU access timestamp on cache hits.
func (ps *pdfStore) getPDF(id string) ([]byte, *pdfErrorInfo, bool) {
	// Try cache first -- upgrade to write lock to update access time on hit.
	ps.mu.Lock()
	if data, ok := ps.cache[id]; ok {
		ps.accessTime[id] = time.Now()
		ps.mu.Unlock()
		return data, nil, true
	}
	if errInfo, ok := ps.errs[id]; ok {
		ps.mu.Unlock()
		return nil, errInfo, true
	}
	ps.mu.Unlock()

	// Check disk (cold path -- PDF was compiled in a previous server session).
	path := filepath.Join(pdfDir(), id+".pdf")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, false // not found anywhere
	}

	// Warm the cache for subsequent requests, applying LRU eviction.
	ps.mu.Lock()
	if len(ps.cache) >= maxPDFCacheEntries {
		ps.evictLRU()
	}
	ps.cache[id] = data
	ps.accessTime[id] = time.Now()
	ps.mu.Unlock()
	log.Printf("[pdf] loaded %s from disk cache: %d bytes", id, len(data))
	return data, nil, true
}

// clearError removes a stored error for an ID (used before regeneration).
func (ps *pdfStore) clearError(id string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	delete(ps.errs, id)
}

// evictLRU removes the least-recently-accessed entry from the cache.
// Caller must hold ps.mu in write mode.
func (ps *pdfStore) evictLRU() {
	var oldestID string
	var oldestTime time.Time

	for id, at := range ps.accessTime {
		if oldestID == "" || at.Before(oldestTime) {
			oldestID = id
			oldestTime = at
		}
	}

	if oldestID != "" {
		delete(ps.cache, oldestID)
		delete(ps.accessTime, oldestID)
	}
}

// compilePDFAsync starts PDF compilation in a background goroutine using the
// full fallback chain (pdflatex -> pandoc -> wkhtmltopdf -> HTML).
// Called after research pipeline completes. Has a 5-minute timeout to prevent
// hanging indefinitely.
func compilePDFAsync(responseID string, report *research.Report) {
	// Store the report so it can be used for regeneration later.
	globalPDFStore.storeReport(responseID, report)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[pdf] PANIC during compilation for %s: %v", responseID, r)
				globalPDFStore.storeErrorSimple(responseID, "PDF compilation panicked")
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		compiler := research.DefaultPDFCompiler()

		// Run compilation with fallback chain in a sub-goroutine with timeout.
		type result struct {
			pdfResult *research.PDFResult
		}
		ch := make(chan result, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[pdf] PANIC in CompileReportWithFallback for %s: %v", responseID, r)
					ch <- result{&research.PDFResult{
						Method: research.PDFMethodHTMLOnly,
						IsHTML: true,
						Errors: []research.FallbackError{
							{Method: research.PDFMethod("panic"), Error: fmt.Sprintf("compilation panicked: %v", r)},
						},
					}}
				}
			}()
			pdfResult := compiler.CompileReportWithFallback(report)
			ch <- result{pdfResult}
		}()

		select {
		case <-ctx.Done():
			log.Printf("[pdf] compilation timed out for %s after 5m", responseID)
			globalPDFStore.storeErrorSimple(responseID, "PDF compilation timed out (all methods)")
		case r := <-ch:
			res := r.pdfResult
			if res.IsHTML {
				// All PDF methods failed. Store the HTML fallback and error details.
				log.Printf("[pdf] all methods failed for %s, storing HTML fallback (%d bytes)",
					responseID, len(res.Data))
				globalPDFStore.storeError(responseID, &pdfErrorInfo{
					Message:  "All PDF generation methods failed",
					Method:   res.Method,
					IsHTML:   true,
					HTMLData: res.Data,
					Errors:   res.Errors,
				})
				return
			}
			log.Printf("[pdf] compiled %s via %s: %d bytes (%d pages est.)",
				responseID, res.Method, len(res.Data), len(res.Data)/50000+1)
			if len(res.Errors) > 0 {
				log.Printf("[pdf] %s: %d earlier methods failed before %s succeeded",
					responseID, len(res.Errors), res.Method)
				for _, e := range res.Errors {
					log.Printf("[pdf]   - %s: %s", e.Method, truncateLogMsg(e.Error, 120))
				}
			}
			globalPDFStore.storePDF(responseID, res.Data)
		}
	}()
}

// handleResearchPDF serves a generated PDF for a research response.
// GET /v1/research/pdf/{id}
//
// Returns:
//   - 200 + PDF bytes on success
//   - 200 + HTML bytes if all PDF methods failed but HTML fallback is available
//   - 202 if still compiling
//   - 500 with detailed error JSON if compilation failed without HTML fallback
func (s *Server) handleResearchPDF(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "Missing research ID")
		return
	}

	// Validate ID to prevent path traversal in PDF file lookups.
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		s.writeError(w, http.StatusBadRequest, "Invalid research ID format")
		return
	}

	data, errInfo, found := globalPDFStore.getPDF(id)
	if !found {
		// Still compiling -- return 202 Accepted.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"compiling","message":"PDF is being generated. Retry in a few seconds."}`))
		return
	}
	if errInfo != nil {
		// PDF compilation failed. If we have HTML fallback, serve it.
		if errInfo.IsHTML && len(errInfo.HTMLData) > 0 {
			log.Printf("[pdf] serving HTML fallback for %s (%d bytes)", id, len(errInfo.HTMLData))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Length", strconv.Itoa(len(errInfo.HTMLData)))
			w.Header().Set("X-PDF-Fallback", "html")
			w.Header().Set("X-PDF-Method", string(errInfo.Method))
			w.WriteHeader(http.StatusOK)
			if _, err := w.Write(errInfo.HTMLData); err != nil {
				log.Printf("[pdf] HTML fallback write failed for %s: %v", id, err)
			}
			return
		}

		// No HTML fallback available -- return detailed error.
		errorResp := map[string]interface{}{
			"error":   "PDF compilation failed",
			"message": errInfo.Message,
		}
		if len(errInfo.Errors) > 0 {
			errorResp["fallback_errors"] = errInfo.Errors
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(errorResp)
		return
	}

	// Use title from ?filename= query param if provided; otherwise generic name.
	filename := "research-report.pdf"
	if qf := r.URL.Query().Get("filename"); qf != "" {
		filename = sanitizeFilename(qf)
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	safeName := strings.ReplaceAll(filename, `"`, `\"`)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeName))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if _, err := w.Write(data); err != nil {
		log.Printf("[pdf] write failed for %s: %v", id, err)
	}
}

// =============================================================================
// REGENERATE PDF ENDPOINT
//
// POST /v1/research/pdf/{id}/regenerate
//
// Retries PDF generation for a research report whose initial compilation failed.
// Uses the stored Report to run the full fallback chain again. This is useful
// after installing a missing tool (Docker, pandoc, wkhtmltopdf).
//
// Returns:
//   - 202 {"status":"regenerating"} on success (compilation starts in background)
//   - 400 if ID is missing or invalid
//   - 404 if the original report is not available for regeneration
//   - 409 if a valid PDF already exists (no need to regenerate)
// =============================================================================

// handleRegeneratePDF retries PDF compilation for a previously failed research report.
func (s *Server) handleRegeneratePDF(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "Missing research ID")
		return
	}

	// Validate ID to prevent path traversal.
	if strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		s.writeError(w, http.StatusBadRequest, "Invalid research ID format")
		return
	}

	log.Printf("[pdf] regenerate requested for %s", id)

	// Check if a valid PDF already exists.
	data, errInfo, found := globalPDFStore.getPDF(id)
	if found && data != nil && errInfo == nil {
		log.Printf("[pdf] regenerate skipped for %s: valid PDF already exists (%d bytes)", id, len(data))
		s.writeJSON(w, http.StatusConflict, map[string]interface{}{
			"status":  "already_exists",
			"message": "A valid PDF already exists for this report.",
			"size":    len(data),
		})
		return
	}

	// Retrieve the stored report.
	report, ok := globalPDFStore.getReport(id)
	if !ok {
		log.Printf("[pdf] regenerate failed for %s: report not found in store", id)
		s.writeJSON(w, http.StatusNotFound, map[string]interface{}{
			"error":   "report_not_found",
			"message": "The original research report is no longer available for regeneration. Reports are only retained in memory during the current server session.",
		})
		return
	}

	// Clear the previous error and start fresh compilation.
	globalPDFStore.clearError(id)

	log.Printf("[pdf] starting regeneration for %s (title: %s, sources: %d)",
		id, truncateLogMsg(report.Title, 50), report.SourceCount)

	// Start async compilation with the full fallback chain.
	compilePDFAsync(id, report)

	s.writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"status":  "regenerating",
		"message": "PDF regeneration started. Poll GET /v1/research/pdf/" + id + " for the result.",
		"id":      id,
	})
}

// truncateLogMsg truncates a string for safe log output.
func truncateLogMsg(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
