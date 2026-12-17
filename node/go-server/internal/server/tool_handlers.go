// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// TOOL HANDLER TYPES
// =============================================================================

// ToolSchemaResponse represents a tool's schema for the API response.
type ToolSchemaResponse struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	RiskLevel   string          `json:"risk_level"`
	Permission  string          `json:"permission"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// ToolExecutionRequest represents a tool execution request.
type ToolExecutionRequest struct {
	Input json.RawMessage `json:"input"`
}

// ToolExecutionResponse represents a tool execution response.
type ToolExecutionResponse struct {
	Name      string `json:"name"`
	Success   bool   `json:"success"`
	Output    string `json:"output"`
	Error     string `json:"error,omitempty"`
	Duration  string `json:"duration,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// MaxToolRequestBodySize is the max request body for tool execution (5MB).
const MaxToolRequestBodySize = 5 * 1024 * 1024

// =============================================================================
// TOOL HANDLERS
// =============================================================================

// handleListTools handles GET /v1/tools
// Returns all registered tools from the tool registry with their schemas.
func (s *Server) handleListTools(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	registry := s.toolRegistry
	s.mu.RUnlock()

	if registry == nil {
		s.writeJSON(w, http.StatusOK, []ToolSchemaResponse{})
		return
	}

	allTools := registry.All()
	schemas := make([]ToolSchemaResponse, 0, len(allTools))

	for _, tool := range allTools {
		schemas = append(schemas, toolToSchemaResponse(tool))
	}

	s.writeJSON(w, http.StatusOK, schemas)
}

// handleExecuteTool handles POST /v1/tools/{name}/execute
// Parses the request, validates classification, and executes via the tool executor.
func (s *Server) handleExecuteTool(w http.ResponseWriter, r *http.Request) {
	// IL5: Limit request body size to prevent DoS
	r.Body = http.MaxBytesReader(w, r.Body, MaxToolRequestBodySize)

	toolName := r.PathValue("name")
	if toolName == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Tool name is required",
			Instance: r.URL.Path,
		})
		return
	}

	// Classification guard (NIST AC-4, T-21): block tool execution for CLASSIFIED data.
	// Use server-side validated classification instead of trusting the client header alone.
	serverClassification := s.detectClassification(nil, r.Header.Get("X-Classification"))
	validatedClassStr := strings.ToLower(serverClassification.String())
	if validatedClassStr == "classified" || validatedClassStr == "secret" ||
		validatedClassStr == "top secret" || validatedClassStr == "top_secret" {
		log.Printf("TOOL_EXEC_BLOCKED | tool=%s classification=%s reason=classified_data",
			sanitizeLogValue(toolName), sanitizeLogValue(validatedClassStr))
		s.writeProblem(w, &ProblemDetails{
			Type:     "urn:rigrun:error:security:classification_blocked",
			Title:    "Forbidden",
			Status:   http.StatusForbidden,
			Detail:   "Tool execution is blocked for classified data",
			Instance: r.URL.Path,
		})
		return
	}

	// Get registry and executor
	s.mu.RLock()
	registry := s.toolRegistry
	executor := s.toolExecutor
	s.mu.RUnlock()

	if registry == nil || executor == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Tool infrastructure not initialized",
			Instance: r.URL.Path,
		})
		return
	}

	// Verify tool exists in registry
	tool := registry.Get(toolName)
	if tool == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Tool not found: " + toolName,
			Instance: r.URL.Path,
		})
		return
	}

	// Parse request body
	var req ToolExecutionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON: " + err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	// Parse input parameters from raw JSON
	var params map[string]interface{}
	if req.Input != nil && len(req.Input) > 0 {
		if err := json.Unmarshal(req.Input, &params); err != nil {
			s.writeProblem(w, &ProblemDetails{
				Type:     "about:blank",
				Title:    "Invalid Request",
				Status:   http.StatusBadRequest,
				Detail:   "Input must be a valid JSON object: " + err.Error(),
				Instance: r.URL.Path,
			})
			return
		}
	}
	if params == nil {
		params = make(map[string]interface{})
	}

	// Execute the tool
	toolCall := tools.ToolCall{
		Name:   toolName,
		Params: params,
	}

	log.Printf("TOOL_EXEC_START | tool=%s params_keys=%v", toolName, paramKeys(params))

	result := executor.Execute(r.Context(), toolCall)

	log.Printf("TOOL_EXEC_DONE | tool=%s success=%v duration=%v truncated=%v",
		toolName, result.Success, result.Duration, result.Truncated)

	// Build response
	resp := ToolExecutionResponse{
		Name:      toolName,
		Success:   result.Success,
		Output:    result.Output,
		Error:     result.Error,
		Duration:  result.Duration.String(),
		Truncated: result.Truncated,
	}

	status := http.StatusOK
	if !result.Success {
		status = http.StatusUnprocessableEntity
	}

	s.writeJSON(w, status, resp)
}

// handleGetToolSchema handles GET /v1/tools/{name}/schema
// Returns the schema for a specific tool from the registry.
func (s *Server) handleGetToolSchema(w http.ResponseWriter, r *http.Request) {
	toolName := r.PathValue("name")
	if toolName == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Tool name is required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	registry := s.toolRegistry
	s.mu.RUnlock()

	if registry == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Tool not found: " + toolName,
			Instance: r.URL.Path,
		})
		return
	}

	tool := registry.Get(toolName)
	if tool == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Tool not found: " + toolName,
			Instance: r.URL.Path,
		})
		return
	}

	s.writeJSON(w, http.StatusOK, toolToSchemaResponse(tool))
}

// =============================================================================
// HELPERS
// =============================================================================

// toolToSchemaResponse converts a tools.Tool to the API schema response format.
func toolToSchemaResponse(tool *tools.Tool) ToolSchemaResponse {
	// Build JSON Schema from the tool's parameter definitions
	properties := make(map[string]interface{})
	var required []string

	for _, param := range tool.Schema.Parameters {
		prop := map[string]interface{}{
			"type":        param.Type,
			"description": param.Description,
		}
		if param.Default != nil {
			prop["default"] = param.Default
		}
		if len(param.Enum) > 0 {
			prop["enum"] = param.Enum
		}
		properties[param.Name] = prop

		if param.Required {
			required = append(required, param.Name)
		}
	}

	schema := map[string]interface{}{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}

	schemaJSON, _ := json.Marshal(schema)

	return ToolSchemaResponse{
		Name:        tool.Name,
		Description: tool.GetShortDescription(),
		RiskLevel:   tool.RiskLevel.String(),
		Permission:  tool.Permission.String(),
		InputSchema: json.RawMessage(schemaJSON),
	}
}

// paramKeys extracts parameter keys for logging (not values, for security).
func paramKeys(params map[string]interface{}) []string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	return keys
}

// generateToolCallID creates a unique ID for tool call tracking.
func generateToolCallID() string {
	return "tc_" + time.Now().Format("20060102150405.000")
}
