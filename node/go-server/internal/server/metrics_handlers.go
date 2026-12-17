// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"
)

// ============================================================================
// ERROR TELEMETRY (Phase 3.2)
//
// Receives crash reports from the frontend ErrorBoundary and stores them
// locally. In production deployments this can optionally forward to an
// external error tracking service.
// ============================================================================

// TelemetryErrorRequest is the request body for POST /v1/telemetry/error.
type TelemetryErrorRequest struct {
	// Error message from the caught exception.
	Message string `json:"message"`

	// JavaScript stack trace (if available).
	Stack string `json:"stack,omitempty"`

	// Component tree path where the error was caught (React ErrorBoundary).
	ComponentStack string `json:"component_stack,omitempty"`

	// URL/route where the error occurred.
	URL string `json:"url,omitempty"`

	// Timestamp from the client (ISO 8601).
	Timestamp string `json:"timestamp,omitempty"`

	// Client-generated error ID for deduplication.
	ErrorID string `json:"error_id,omitempty"`

	// Severity level: "fatal", "error", "warning".
	Severity string `json:"severity,omitempty"`

	// Arbitrary metadata (browser version, OS, etc.)
	Metadata map[string]string `json:"metadata,omitempty"`
}

// TelemetryErrorResponse is the response body for POST /v1/telemetry/error.
type TelemetryErrorResponse struct {
	Received bool   `json:"received"`
	ErrorID  string `json:"error_id,omitempty"`
}

// storedError is an error report with server-side metadata.
type storedError struct {
	TelemetryErrorRequest
	ReceivedAt time.Time `json:"received_at"`
	UserID     string    `json:"user_id,omitempty"`
	RemoteAddr string    `json:"remote_addr,omitempty"`
}

// errorTelemetryStore holds recent error reports in memory.
// In production this would be backed by persistent storage.
type errorTelemetryStore struct {
	mu     sync.Mutex
	errors []storedError
	// Cap at 1000 errors to prevent unbounded memory growth.
	maxErrors int
}

var globalErrorTelemetry = &errorTelemetryStore{
	errors:    make([]storedError, 0, 100),
	maxErrors: 1000,
}

func (s *errorTelemetryStore) add(e storedError) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.errors) >= s.maxErrors {
		// Drop oldest 10% to make room
		drop := s.maxErrors / 10
		s.errors = s.errors[drop:]
	}
	s.errors = append(s.errors, e)
}

func (s *errorTelemetryStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.errors)
}

// handleTelemetryError handles POST /v1/telemetry/error.
// Receives error reports from the frontend and stores them locally.
func (s *Server) handleTelemetryError(w http.ResponseWriter, r *http.Request) {
	// Limit request body size to prevent DoS from large error reports.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req TelemetryErrorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	if req.Message == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("message", "error message is required"))
		return
	}

	// Default severity
	if req.Severity == "" {
		req.Severity = "error"
	}

	userID := getUserIDFromContext(r)

	stored := storedError{
		TelemetryErrorRequest: req,
		ReceivedAt:            time.Now(),
		UserID:                userID,
		RemoteAddr:            r.RemoteAddr,
	}

	globalErrorTelemetry.add(stored)

	log.Printf("[TELEMETRY] error received: severity=%s message=%q user=%s url=%s",
		sanitizeLogValue(req.Severity), truncate(sanitizeLogValue(req.Message), 100), sanitizeLogValue(userID), sanitizeLogValue(req.URL))

	s.writeJSON(w, http.StatusOK, TelemetryErrorResponse{
		Received: true,
		ErrorID:  req.ErrorID,
	})
}

// truncate shortens a string to maxLen characters, appending "..." if truncated.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

// handlePrometheusMetrics handles GET /metrics — returns metrics in Prometheus
// text exposition format for scraping by Prometheus, Grafana Agent, etc.
func (s *Server) handlePrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	if s.httpMetrics != nil {
		w.Write([]byte(s.httpMetrics.FormatPrometheus()))
	}
	if s.costGauge != nil {
		w.Write([]byte(s.costGauge.FormatPrometheus()))
	}
}
