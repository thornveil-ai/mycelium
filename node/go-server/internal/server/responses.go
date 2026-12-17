// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"net/http"

	"github.com/jeranaias/mycelium/internal/httputil"
)

// ============================================================================
// RESPONSE TYPES
// ============================================================================

// PaginatedResponse is a type alias for httputil.PaginatedResponse.
type PaginatedResponse = httputil.PaginatedResponse

// ============================================================================
// RESPONSE HELPERS (bridge methods — delegate to httputil)
// ============================================================================

// writeProblem writes an RFC 7807 problem response with correct Content-Type.
func (s *Server) writeProblem(w http.ResponseWriter, p *ProblemDetails) {
	httputil.WriteProblem(w, p)
}

// ============================================================================
// UTILITY FUNCTIONS (bridge functions — delegate to httputil)
// ============================================================================

// parseIntParam parses an integer query parameter with a default and max value.
func parseIntParam(r *http.Request, name string, defaultVal int) int {
	return httputil.ParseIntParam(r, name, defaultVal)
}

// clamp returns val clamped to [min, max].
func clamp(val, min, max int) int {
	return httputil.Clamp(val, min, max)
}

// sanitizeLogValue strips control characters to prevent log injection.
func sanitizeLogValue(s string) string {
	return httputil.SanitizeLogValue(s)
}

// generateRequestID generates a unique request ID for tracing.
func generateRequestID() string {
	return httputil.GenerateRequestID()
}
