// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/cloud"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// AGENTIC TOOL STREAM HANDLER
//
// Feature 2: Agentic Tool Use
//
// Handles tools_enabled=true requests by running an iterative agentic loop
// that streams text + tool events over SSE.
//
// SSE Event sequence:
//   routing_info -> agentic_step (×N: tool_use -> [tool_pending_approval] -> tool_result) ->
//   content_delta (×N) -> agentic_complete -> content_stop -> [DONE]
//
// New SSE event types:
//   - tool_use:              Model requested a tool call (name, params)
//   - tool_pending_approval: Tool requires user approval before execution (PermissionAsk)
//   - tool_result:           Tool execution completed (output/error)
//   - agentic_step:          Progress event for each agentic iteration
//   - agentic_complete:      Agentic loop finished (final iteration count)
// =============================================================================

// agenticStepEvent is the SSE payload for agentic_step events.
type agenticStepEvent struct {
	Step      int    `json:"step"`
	MaxSteps  int    `json:"max_steps"`
	Status    string `json:"status"` // "tool_calling", "responding", "complete"
	ElapsedMs int64  `json:"elapsed_ms"`
}

// toolUseEvent is the SSE payload for tool_use events.
type toolUseEvent struct {
	ToolCallID string                 `json:"tool_call_id"`
	ToolName   string                 `json:"tool_name"`
	ToolInput  map[string]interface{} `json:"tool_input"`
	Iteration  int                    `json:"iteration"`
}

// toolPendingApprovalEvent is the SSE payload for tool_pending_approval events.
// Emitted when a tool requires user approval before execution (PermissionAsk).
type toolPendingApprovalEvent struct {
	ToolCallID string                 `json:"tool_call_id"`
	ToolName   string                 `json:"tool_name"`
	ToolInput  map[string]interface{} `json:"tool_input"`
}

// toolResultEvent is the SSE payload for tool_result events.
type toolResultEvent struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	IsError    bool   `json:"is_error"`
	Output     string `json:"output,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Truncated  bool   `json:"truncated,omitempty"`
	Iteration  int    `json:"iteration"`
}

// agenticCompleteEvent is the SSE payload for agentic_complete events.
type agenticCompleteEvent struct {
	TotalSteps      int   `json:"total_steps"`
	ToolCallsTotal  int   `json:"tool_calls_total"`
	TotalDurationMs int64 `json:"total_duration_ms"`
}

// ---------------------------------------------------------------------------
// Shared SSE setup helper (T-30: deduplicate SSE boilerplate)
// ---------------------------------------------------------------------------

// agenticSSE bundles the shared state needed by both local and cloud agentic
// handlers after SSE headers have been written and the routing_info event sent.
type agenticSSE struct {
	flusher  http.Flusher
	streamMu sync.Mutex
}

// writeSSE marshals data as JSON and writes it as a named SSE event.
// It is safe to call from multiple goroutines.
func (a *agenticSSE) writeSSE(w http.ResponseWriter, event string, data interface{}) error {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()

	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(jsonData)); err != nil {
		return err
	}
	a.flusher.Flush()
	return nil
}

// sendDoneSequence writes the content_stop chunk and [DONE] marker.
func (a *agenticSSE) sendDoneSequence(s *Server, w http.ResponseWriter, responseID string, created int64, model string) {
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
	a.streamMu.Lock()
	s.sendStreamChunk(w, a.flusher, stopChunk)
	fmt.Fprint(w, "data: [DONE]\n\n")
	a.flusher.Flush()
	a.streamMu.Unlock()
}

// initAgenticSSE configures SSE response headers, validates the flusher,
// sends the initial routing_info event, and starts a heartbeat goroutine.
// Returns nil and writes an HTTP error if the response does not support flushing.
//
// The caller must close heartbeatDone when the agentic loop finishes to stop
// the heartbeat goroutine, and must call agentCancel to release the timeout context.
func (s *Server) initAgenticSSE(
	w http.ResponseWriter,
	tierStr string,
	reqModel string,
) (*agenticSSE, error) {
	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Routing-Tier", tierStr)
	w.Header().Set("X-Routing-Reason", "agentic_tools")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "Streaming not supported")
		return nil, fmt.Errorf("streaming not supported")
	}

	sse := &agenticSSE{flusher: flusher}

	// Send routing info event
	routingData, _ := json.Marshal(map[string]interface{}{
		"tier":            tierStr,
		"reason":          "agentic_tools",
		"override":        false,
		"requested_model": reqModel,
	})
	sse.streamMu.Lock()
	if _, err := fmt.Fprintf(w, "event: routing_info\ndata: %s\n\n", routingData); err != nil {
		sse.streamMu.Unlock()
		return nil, err
	}
	flusher.Flush()
	sse.streamMu.Unlock()

	return sse, nil
}

// startHeartbeat launches a background goroutine that sends periodic SSE
// heartbeat events until heartbeatDone is closed. If a write fails, cancelFn
// is called to abort the agentic loop.
func (a *agenticSSE) startHeartbeat(w http.ResponseWriter, heartbeatDone chan struct{}, cancelFn context.CancelFunc, logPrefix string) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("%s_HEARTBEAT_PANIC | recovered=%v", logPrefix, r)
			}
		}()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatDone:
				return
			case <-ticker.C:
				if err := a.writeSSE(w, "heartbeat", map[string]string{}); err != nil {
					log.Printf("%s_HEARTBEAT_ERR | err=%v", logPrefix, err)
					cancelFn()
					return
				}
			}
		}
	}()
}

// handleAgenticToolStream runs the agentic tool loop with SSE streaming.
// This is called from handleStreamingCompletion when tools_enabled=true.
func (s *Server) handleAgenticToolStream(
	w http.ResponseWriter,
	r *http.Request,
	req ChatCompletionRequest,
	responseID string,
	created int64,
) {
	ctx := r.Context()

	// Classification enforcement (NIST AC-4)
	headerClassification := r.Header.Get("X-Classification")
	classification := s.detectClassification(req.Messages, headerClassification)

	// Determine if routing to cloud or local
	var cacheKey string
	if len(req.Messages) > 0 {
		cacheKey = req.Messages[len(req.Messages)-1].Content
	}
	tier := s.routeRequest(req.Model, cacheKey, classification)
	isCloudTier := !tier.IsLocal()
	tierStr := tier.String()

	log.Printf("AGENTIC_STREAM_START | model=%s tier=%s classification=%s tools_enabled=true",
		req.Model, tierStr, classification.String())

	// Get tool infrastructure
	s.mu.RLock()
	registry := s.toolRegistry
	executor := s.toolExecutor
	ollamaClient := s.backend
	s.mu.RUnlock()

	if registry == nil || executor == nil {
		s.writeError(w, http.StatusServiceUnavailable, "Tool infrastructure not initialized")
		return
	}

	// Filter tools by classification (NIST AC-4)
	classStr := strings.ToLower(classification.String())
	availableTools := tools.FilterToolsByClassification(registry, classStr, isCloudTier)

	if availableTools == nil {
		// Classified data — no tools allowed. Fall back to normal chat.
		log.Printf("AGENTIC_BLOCKED | classification=%s reason=classified_no_tools", classification.String())
		s.writeError(w, http.StatusForbidden, "Tool use is blocked for classified data")
		return
	}

	// Cloud/OpenRouter agentic tool calling (Wave 9 T9-1)
	if isCloudTier {
		s.handleCloudAgenticStream(w, r, req, responseID, created, availableTools,
			executor, registry, classStr, tier, tierStr)
		return
	}

	if ollamaClient == nil {
		s.writeError(w, http.StatusServiceUnavailable, "Ollama client not available")
		return
	}

	// Resolve model name
	model := req.Model
	switch model {
	case "", "local", "auto", "cache", "cloud", "haiku", "sonnet", "opus", "gpt4", "gpt4o":
		model = ollamaClient.GetDefaultModel()
	}

	// Check if model supports tools
	if !tools.SupportsTools(model) {
		log.Printf("AGENTIC_MODEL_NO_TOOLS | model=%s", model)
		// Don't block — some models may still work, just log a warning
	}

	// Build Ollama tool definitions from filtered tools
	ollamaTools := make([]ollama.Tool, 0, len(availableTools))
	for _, t := range availableTools {
		ollamaTools = append(ollamaTools, tools.ToolToOllama(t))
	}

	toolNames := make([]string, len(availableTools))
	for i, t := range availableTools {
		toolNames[i] = t.Name
	}
	log.Printf("AGENTIC_TOOLS | count=%d tools=%v model=%s", len(ollamaTools), toolNames, model)

	// Initialize shared SSE plumbing (headers, flusher, routing_info event)
	sse, err := s.initAgenticSSE(w, tierStr, req.Model)
	if err != nil {
		log.Printf("AGENTIC_WRITE_ERR | routing_info err=%v", err)
		return
	}

	// Convenience closure matching the old signature used throughout this function.
	writeSSE := func(event string, data interface{}) error {
		return sse.writeSSE(w, event, data)
	}

	// Build conversation messages for the agentic loop
	ollamaMessages := make([]ollama.Message, len(req.Messages))
	for i, msg := range req.Messages {
		ollamaMessages[i] = ollama.Message{
			Role:    msg.Role,
			Content: msg.Content,
		}
	}

	// Inject tool-aware system prompt if no system message exists
	hasSystem := false
	for _, msg := range ollamaMessages {
		if msg.Role == "system" {
			hasSystem = true
			break
		}
	}
	if !hasSystem {
		toolPrompt := tools.GenerateToolSystemPrompt(registry)
		if toolPrompt != "" {
			ollamaMessages = append([]ollama.Message{{
				Role:    "system",
				Content: toolPrompt,
			}}, ollamaMessages...)
		}
	}

	// Cancellable context for the agentic loop
	agentCtx, agentCancel := context.WithTimeout(ctx, tools.DefaultLoopTimeout)
	defer agentCancel()

	// Heartbeat goroutine
	heartbeatDone := make(chan struct{})
	sse.startHeartbeat(w, heartbeatDone, agentCancel, "AGENTIC")
	defer close(heartbeatDone)

	// Run the agentic loop manually (not using AgenticLoop.Run because we
	// need fine-grained SSE event emission at each step).
	const maxIterations = tools.DefaultMaxIterations
	const maxConsecutiveErrors = tools.DefaultMaxConsecutiveErrors
	loopStart := time.Now()
	totalToolCalls := 0
	consecutiveErrors := 0
	var finalResponse string

	for iteration := 1; iteration <= maxIterations; iteration++ {
		// Check context
		select {
		case <-agentCtx.Done():
			log.Printf("AGENTIC_CANCELLED | iteration=%d", iteration)
			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration - 1,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			goto done
		default:
		}

		// Emit agentic_step event
		writeSSE("agentic_step", agenticStepEvent{
			Step:      iteration,
			MaxSteps:  maxIterations,
			Status:    "tool_calling",
			ElapsedMs: time.Since(loopStart).Milliseconds(),
		})

		// Call Ollama with tools — stream the text response and collect tool calls
		var responseText strings.Builder
		var toolCalls []ollama.ToolCall

		err := ollamaClient.ChatStreamWithTools(agentCtx, model, ollamaMessages, ollamaTools,
			func(chunk ollama.StreamChunk) {
				if chunk.Error != nil {
					return
				}

				// Collect tool calls from the final chunk
				if len(chunk.ToolCalls) > 0 {
					toolCalls = append(toolCalls, chunk.ToolCalls...)
				}

				// Stream text content to the client
				if chunk.Content != "" {
					responseText.WriteString(chunk.Content)

					// Emit as content_delta SSE event
					sendData := StreamChunk{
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
								}{
									Content: chunk.Content,
								},
							},
						},
					}
					sse.streamMu.Lock()
					if sErr := s.sendStreamChunk(w, sse.flusher, sendData); sErr != nil {
						log.Printf("AGENTIC_CHUNK_ERR | err=%v", sErr)
						agentCancel()
					}
					sse.streamMu.Unlock()
				}
			})

		if err != nil {
			log.Printf("AGENTIC_CHAT_ERR | iteration=%d err=%v", iteration, err)
			writeSSE("error", map[string]string{
				"message": "Chat error: " + err.Error(),
			})
			break
		}

		// No tool calls — model is done, loop terminates
		if len(toolCalls) == 0 {
			finalResponse = responseText.String()
			log.Printf("AGENTIC_COMPLETE | iteration=%d total_tool_calls=%d response_len=%d",
				iteration, totalToolCalls, len(finalResponse))

			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			break
		}

		// Add assistant message with text + tool calls to conversation history
		assistantMsg := ollama.Message{
			Role:      "assistant",
			Content:   responseText.String(),
			ToolCalls: toolCalls,
		}
		ollamaMessages = append(ollamaMessages, assistantMsg)

		// Execute each tool call
		allFailed := true
		for _, tc := range toolCalls {
			totalToolCalls++

			callID := fmt.Sprintf("call_%d_%d", iteration, totalToolCalls)

			// Emit tool_use event
			writeSSE("tool_use", toolUseEvent{
				ToolCallID: callID,
				ToolName:   tc.Function.Name,
				ToolInput:  tc.Function.Arguments,
				Iteration:  iteration,
			})

			// Check classification for this specific tool
			if !tools.IsToolAllowedForClassification(tc.Function.Name, classStr, isCloudTier) {
				log.Printf("AGENTIC_TOOL_BLOCKED | tool=%s classification=%s",
					tc.Function.Name, classStr)
				writeSSE("tool_result", toolResultEvent{
					ToolCallID: callID,
					ToolName:   tc.Function.Name,
					IsError:    true,
					Output:     "Tool blocked by classification policy",
					Iteration:  iteration,
				})
				// Add tool result to conversation
				ollamaMessages = append(ollamaMessages, ollama.Message{
					Role:    "tool",
					Content: fmt.Sprintf("Tool '%s' blocked by classification policy", tc.Function.Name),
				})
				continue
			}

			// Check if this tool requires user approval (PermissionAsk flow)
			if registry.NeedsPermissionWithParams(tc.Function.Name, tc.Function.Arguments) {
				log.Printf("AGENTIC_TOOL_APPROVAL_NEEDED | tool=%s call_id=%s", tc.Function.Name, callID)

				// Emit tool_pending_approval SSE event to the client
				writeSSE("tool_pending_approval", toolPendingApprovalEvent{
					ToolCallID: callID,
					ToolName:   tc.Function.Name,
					ToolInput:  tc.Function.Arguments,
				})

				// Block until the user responds via POST /v1/tools/approve (60s timeout)
				s.mu.RLock()
				approvalReg := s.toolApprovalRegistry
				s.mu.RUnlock()

				approved, alwaysAllow := approvalReg.RequestApproval(callID)
				if alwaysAllow {
					registry.SetAlwaysAllow(tc.Function.Name, true)
					log.Printf("AGENTIC_TOOL_ALWAYS_ALLOW | tool=%s", tc.Function.Name)
				}

				if !approved {
					log.Printf("AGENTIC_TOOL_REJECTED | tool=%s call_id=%s", tc.Function.Name, callID)
					writeSSE("tool_result", toolResultEvent{
						ToolCallID: callID,
						ToolName:   tc.Function.Name,
						IsError:    true,
						Output:     "Tool execution rejected by user",
						Iteration:  iteration,
					})
					ollamaMessages = append(ollamaMessages, ollama.Message{
						Role:    "tool",
						Content: fmt.Sprintf("Tool '%s' execution was rejected by the user", tc.Function.Name),
					})
					continue
				}
				log.Printf("AGENTIC_TOOL_APPROVED | tool=%s call_id=%s", tc.Function.Name, callID)
			}

			// Execute the tool
			toolCall := tools.ToolCall{
				Name:   tc.Function.Name,
				Params: tc.Function.Arguments,
			}

			result := executor.Execute(agentCtx, toolCall)

			if result.Success {
				allFailed = false
			}

			// Emit tool_result event
			var toolOutput string
			if result.Success {
				toolOutput = truncateToolOutput(result.Output, 8000)
			} else {
				toolOutput = result.Error
			}
			writeSSE("tool_result", toolResultEvent{
				ToolCallID: callID,
				ToolName:   tc.Function.Name,
				IsError:    !result.Success,
				Output:     toolOutput,
				DurationMs: result.Duration.Milliseconds(),
				Truncated:  result.Truncated,
				Iteration:  iteration,
			})

			// Add tool result to conversation for the next model call
			var resultContent string
			if result.Success {
				resultContent = result.Output
				if result.Truncated {
					resultContent += "\n(output was truncated)"
				}
			} else {
				resultContent = "Error: " + result.Error
			}

			ollamaMessages = append(ollamaMessages, ollama.Message{
				Role:    "tool",
				Content: resultContent,
			})

			log.Printf("AGENTIC_TOOL_DONE | tool=%s success=%v duration=%v iteration=%d",
				tc.Function.Name, result.Success, result.Duration, iteration)
		}

		// Track consecutive failures
		if allFailed && len(toolCalls) > 0 {
			consecutiveErrors++
		} else {
			consecutiveErrors = 0
		}

		if consecutiveErrors >= maxConsecutiveErrors {
			log.Printf("AGENTIC_CONSECUTIVE_ERRORS | count=%d limit=%d", consecutiveErrors, maxConsecutiveErrors)
			writeSSE("error", map[string]string{
				"message": fmt.Sprintf("Stopped: %d consecutive tool failures", consecutiveErrors),
			})
			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			break
		}

		// Continue to next iteration (model will see tool results)
	}

done:
	// Send content_stop and [DONE] markers
	sse.sendDoneSequence(s, w, responseID, created, model)

	// Record stats (local tier, 0 cost)
	s.stats.RecordRequest(router.TierLocal, 0, 0.0)

	_ = finalResponse // Used for logging; response was already streamed
}

// truncateToolOutput limits tool output size for SSE events.
// The full output is still sent to the model; this is only for the
// frontend event payload.
func truncateToolOutput(output string, maxLen int) string {
	if len(output) <= maxLen {
		return output
	}
	return output[:maxLen] + "\n... (truncated)"
}

// =============================================================================
// CLOUD AGENTIC TOOL STREAM (Wave 9 T9-1)
//
// Handles agentic tool calling for cloud/OpenRouter models. Uses the
// Anthropic content_block_start/delta/stop SSE format for tool_use events.
// =============================================================================

// handleCloudAgenticStream runs the agentic tool loop against a cloud model.
func (s *Server) handleCloudAgenticStream(
	w http.ResponseWriter,
	r *http.Request,
	req ChatCompletionRequest,
	responseID string,
	created int64,
	availableTools []*tools.Tool,
	executor *tools.Executor,
	registry *tools.Registry,
	classStr string,
	tier router.Tier,
	tierStr string,
) {
	ctx := r.Context()

	// Get cloud client
	s.mu.RLock()
	cloudClient := s.cloud
	s.mu.RUnlock()

	if cloudClient == nil || !cloudClient.IsConfigured() {
		s.writeError(w, http.StatusServiceUnavailable, "Cloud client not available or not configured")
		return
	}

	if executor == nil {
		s.writeError(w, http.StatusServiceUnavailable, "Tool executor not initialized")
		return
	}

	// Resolve cloud model name
	model := req.Model
	if m, ok := cloud.OpenRouterModels[model]; ok {
		model = m
	}

	// Build OpenRouter tool definitions
	cloudTools := make([]cloud.OpenRouterTool, 0, len(availableTools))
	for _, t := range availableTools {
		cloudTools = append(cloudTools, toolToOpenRouter(t))
	}

	toolNames := make([]string, len(availableTools))
	for i, t := range availableTools {
		toolNames[i] = t.Name
	}
	log.Printf("AGENTIC_CLOUD_TOOLS | count=%d tools=%v model=%s", len(cloudTools), toolNames, model)

	// Initialize shared SSE plumbing (headers, flusher, routing_info event)
	sse, err := s.initAgenticSSE(w, tierStr, req.Model)
	if err != nil {
		log.Printf("AGENTIC_CLOUD_WRITE_ERR | routing_info err=%v", err)
		return
	}

	// Convenience closure matching the old signature used throughout this function.
	writeSSE := func(event string, data interface{}) error {
		return sse.writeSSE(w, event, data)
	}

	// Build cloud conversation messages
	cloudMessages := make([]cloud.ChatMessage, len(req.Messages))
	for i, msg := range req.Messages {
		cloudMessages[i] = cloud.ChatMessage{
			Role:    msg.Role,
			Content: msg.Content,
		}
	}

	// Inject tool-aware system prompt if no system message exists
	hasSystem := false
	for _, msg := range cloudMessages {
		if msg.Role == "system" {
			hasSystem = true
			break
		}
	}
	if !hasSystem && registry != nil {
		toolPrompt := tools.GenerateToolSystemPrompt(registry)
		if toolPrompt != "" {
			cloudMessages = append([]cloud.ChatMessage{{
				Role:    "system",
				Content: toolPrompt,
			}}, cloudMessages...)
		}
	}

	// Cancellable context for the agentic loop
	agentCtx, agentCancel := context.WithTimeout(ctx, tools.DefaultLoopTimeout)
	defer agentCancel()

	// Heartbeat goroutine
	heartbeatDone := make(chan struct{})
	sse.startHeartbeat(w, heartbeatDone, agentCancel, "AGENTIC_CLOUD")
	defer close(heartbeatDone)

	// Run the cloud agentic loop
	const maxIterations = tools.DefaultMaxIterations
	const maxConsecutiveErrors = tools.DefaultMaxConsecutiveErrors
	loopStart := time.Now()
	totalToolCalls := 0
	consecutiveErrors := 0
	var finalResponse string

	for iteration := 1; iteration <= maxIterations; iteration++ {
		// Check context
		select {
		case <-agentCtx.Done():
			log.Printf("AGENTIC_CLOUD_CANCELLED | iteration=%d", iteration)
			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration - 1,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			goto done
		default:
		}

		// Emit agentic_step event
		writeSSE("agentic_step", agenticStepEvent{
			Step:      iteration,
			MaxSteps:  maxIterations,
			Status:    "tool_calling",
			ElapsedMs: time.Since(loopStart).Milliseconds(),
		})

		// Call cloud model with tools — stream text and collect tool calls
		var responseText strings.Builder
		var cloudToolCalls []cloud.ToolUseData

		err := cloudClient.ChatStreamWithTools(agentCtx, model, cloudMessages, cloudTools,
			func(chunk cloud.StreamChunk) {
				if chunk.HasError() {
					return
				}
				content := chunk.GetContent()
				if content != "" {
					responseText.WriteString(content)

					// Emit as content_delta SSE event
					sendData := StreamChunk{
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
								}{
									Content: content,
								},
							},
						},
					}
					sse.streamMu.Lock()
					if sErr := s.sendStreamChunk(w, sse.flusher, sendData); sErr != nil {
						log.Printf("AGENTIC_CLOUD_CHUNK_ERR | err=%v", sErr)
						agentCancel()
					}
					sse.streamMu.Unlock()
				}
			},
			func(toolData cloud.ToolUseData) {
				cloudToolCalls = append(cloudToolCalls, toolData)
			},
		)

		if err != nil {
			log.Printf("AGENTIC_CLOUD_CHAT_ERR | iteration=%d err=%v", iteration, err)
			writeSSE("error", map[string]string{
				"message": "Cloud chat error: " + err.Error(),
			})
			break
		}

		// No tool calls — model is done, loop terminates
		if len(cloudToolCalls) == 0 {
			finalResponse = responseText.String()
			log.Printf("AGENTIC_CLOUD_COMPLETE | iteration=%d total_tool_calls=%d response_len=%d",
				iteration, totalToolCalls, len(finalResponse))

			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			break
		}

		// Add assistant message with tool calls to conversation history
		assistantToolCalls := make([]cloud.ChatToolCall, len(cloudToolCalls))
		for i, tc := range cloudToolCalls {
			argsJSON, _ := json.Marshal(tc.ToolInput)
			assistantToolCalls[i] = cloud.ChatToolCall{
				ID:   tc.ToolCallID,
				Type: "function",
				Function: cloud.ChatToolFunction{
					Name:      tc.ToolName,
					Arguments: string(argsJSON),
				},
			}
		}
		cloudMessages = append(cloudMessages, cloud.ChatMessage{
			Role:      "assistant",
			Content:   responseText.String(),
			ToolCalls: assistantToolCalls,
		})

		// Execute each tool call
		allFailed := true
		for _, tc := range cloudToolCalls {
			totalToolCalls++

			callID := tc.ToolCallID
			if callID == "" {
				callID = fmt.Sprintf("call_%d_%d", iteration, totalToolCalls)
			}

			// Emit tool_use event
			writeSSE("tool_use", toolUseEvent{
				ToolCallID: callID,
				ToolName:   tc.ToolName,
				ToolInput:  tc.ToolInput,
				Iteration:  iteration,
			})

			// Check classification for this specific tool
			if !tools.IsToolAllowedForClassification(tc.ToolName, classStr, true) {
				log.Printf("AGENTIC_CLOUD_TOOL_BLOCKED | tool=%s classification=%s",
					tc.ToolName, classStr)
				writeSSE("tool_result", toolResultEvent{
					ToolCallID: callID,
					ToolName:   tc.ToolName,
					IsError:    true,
					Output:     "Tool blocked by classification policy",
					Iteration:  iteration,
				})
				cloudMessages = append(cloudMessages, cloud.ChatMessage{
					Role:       "tool",
					Content:    fmt.Sprintf("Tool '%s' blocked by classification policy", tc.ToolName),
					ToolCallID: callID,
				})
				continue
			}

			// Check if this tool requires user approval (PermissionAsk flow)
			if registry.NeedsPermissionWithParams(tc.ToolName, tc.ToolInput) {
				log.Printf("AGENTIC_CLOUD_TOOL_APPROVAL_NEEDED | tool=%s call_id=%s", tc.ToolName, callID)

				// Emit tool_pending_approval SSE event to the client
				writeSSE("tool_pending_approval", toolPendingApprovalEvent{
					ToolCallID: callID,
					ToolName:   tc.ToolName,
					ToolInput:  tc.ToolInput,
				})

				// Block until the user responds via POST /v1/tools/approve (60s timeout)
				s.mu.RLock()
				approvalReg := s.toolApprovalRegistry
				s.mu.RUnlock()

				approved, alwaysAllow := approvalReg.RequestApproval(callID)
				if alwaysAllow {
					registry.SetAlwaysAllow(tc.ToolName, true)
					log.Printf("AGENTIC_CLOUD_TOOL_ALWAYS_ALLOW | tool=%s", tc.ToolName)
				}

				if !approved {
					log.Printf("AGENTIC_CLOUD_TOOL_REJECTED | tool=%s call_id=%s", tc.ToolName, callID)
					writeSSE("tool_result", toolResultEvent{
						ToolCallID: callID,
						ToolName:   tc.ToolName,
						IsError:    true,
						Output:     "Tool execution rejected by user",
						Iteration:  iteration,
					})
					cloudMessages = append(cloudMessages, cloud.ChatMessage{
						Role:       "tool",
						Content:    fmt.Sprintf("Tool '%s' execution was rejected by the user", tc.ToolName),
						ToolCallID: callID,
					})
					continue
				}
				log.Printf("AGENTIC_CLOUD_TOOL_APPROVED | tool=%s call_id=%s", tc.ToolName, callID)
			}

			// Execute the tool
			toolCall := tools.ToolCall{
				Name:   tc.ToolName,
				Params: tc.ToolInput,
			}

			result := executor.Execute(agentCtx, toolCall)

			if result.Success {
				allFailed = false
			}

			// Emit tool_result event
			var toolOutput string
			if result.Success {
				toolOutput = truncateToolOutput(result.Output, 8000)
			} else {
				toolOutput = result.Error
			}
			writeSSE("tool_result", toolResultEvent{
				ToolCallID: callID,
				ToolName:   tc.ToolName,
				IsError:    !result.Success,
				Output:     toolOutput,
				DurationMs: result.Duration.Milliseconds(),
				Truncated:  result.Truncated,
				Iteration:  iteration,
			})

			// Add tool result to conversation for the next model call
			var resultContent string
			if result.Success {
				resultContent = result.Output
				if result.Truncated {
					resultContent += "\n(output was truncated)"
				}
			} else {
				resultContent = "Error: " + result.Error
			}

			cloudMessages = append(cloudMessages, cloud.ChatMessage{
				Role:       "tool",
				Content:    resultContent,
				ToolCallID: callID,
			})

			log.Printf("AGENTIC_CLOUD_TOOL_DONE | tool=%s success=%v duration=%v iteration=%d",
				tc.ToolName, result.Success, result.Duration, iteration)
		}

		// Track consecutive failures
		if allFailed && len(cloudToolCalls) > 0 {
			consecutiveErrors++
		} else {
			consecutiveErrors = 0
		}

		if consecutiveErrors >= maxConsecutiveErrors {
			log.Printf("AGENTIC_CLOUD_CONSECUTIVE_ERRORS | count=%d limit=%d", consecutiveErrors, maxConsecutiveErrors)
			writeSSE("error", map[string]string{
				"message": fmt.Sprintf("Stopped: %d consecutive tool failures", consecutiveErrors),
			})
			writeSSE("agentic_complete", agenticCompleteEvent{
				TotalSteps:      iteration,
				ToolCallsTotal:  totalToolCalls,
				TotalDurationMs: time.Since(loopStart).Milliseconds(),
			})
			break
		}

		// Continue to next iteration (model will see tool results)
	}

done:
	// Send content_stop and [DONE] markers
	sse.sendDoneSequence(s, w, responseID, created, model)

	// Record stats
	s.stats.RecordRequest(tier, 0, 0.0)

	_ = finalResponse // Used for logging; response was already streamed
}

// toolToOpenRouter converts an internal Tool definition to OpenRouter format.
func toolToOpenRouter(t *tools.Tool) cloud.OpenRouterTool {
	properties := make(map[string]interface{})
	var required []string

	for _, param := range t.Schema.Parameters {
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

	return cloud.OpenRouterTool{
		Type: "function",
		Function: cloud.OpenRouterFunction{
			Name:        t.Name,
			Description: t.GetShortDescription(),
			Parameters: map[string]interface{}{
				"type":       "object",
				"properties": properties,
				"required":   required,
			},
		},
	}
}
