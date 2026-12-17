// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"net/http"

	"github.com/jeranaias/mycelium/internal/tokens"
)

// TokenCountRequest is the request body for POST /v1/tokens/count.
type TokenCountRequest struct {
	Text  string `json:"text"`
	Model string `json:"model,omitempty"`
}

// TokenCountResponse is the response for POST /v1/tokens/count.
type TokenCountResponse struct {
	TokenCount int    `json:"token_count"`
	Encoding   string `json:"encoding"`
	CharCount  int    `json:"char_count"`
}

// handleTokenCount handles POST /v1/tokens/count.
func (s *Server) handleTokenCount(w http.ResponseWriter, r *http.Request) {
	var req TokenCountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON",
			Instance: r.URL.Path,
		})
		return
	}

	encoding := tokens.EncodingForModel(req.Model)
	count, err := tokens.CountTokens(req.Text, encoding)
	if err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Token Count Failed",
			Status:   http.StatusInternalServerError,
			Detail:   "Failed to count tokens",
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusOK, TokenCountResponse{
		TokenCount: count,
		Encoding:   encoding,
		CharCount:  len(req.Text),
	})
}
