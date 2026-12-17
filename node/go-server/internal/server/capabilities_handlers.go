// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"net/http"

	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// MODEL CAPABILITIES
// =============================================================================

// ModelCapabilities describes the capabilities of a model.
type ModelCapabilities struct {
	Vision   bool `json:"vision"`
	Thinking bool `json:"thinking"`
	Tools    bool `json:"tools"`
}

// handleModelCapabilities handles GET /v1/models/{name}/capabilities.
// Returns the capabilities (vision, thinking, tools) for the requested model.
func (s *Server) handleModelCapabilities(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		s.writeProblem(w, ProblemValidationInvalidParameter("name", "model name is required"))
		return
	}

	caps := ModelCapabilities{
		Vision:   ollama.IsVisionCapableModel(name),
		Thinking: ollama.IsThinkingCapableModel(name),
		Tools:    tools.SupportsTools(name),
	}

	s.writeJSON(w, http.StatusOK, caps)
}
