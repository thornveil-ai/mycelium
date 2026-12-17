// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package ollama provides the HTTP client for communicating with Ollama API.
package ollama

import (
	"fmt"
	"strings"
	"time"
)

// =============================================================================
// REQUEST TYPES
// =============================================================================

// Message represents a chat message in the conversation.
type Message struct {
	Role      string     `json:"role"`                  // "user", "assistant", "system", "tool"
	Content   string     `json:"content"`               // The message content
	Images    []string   `json:"images,omitempty"`      // Base64-encoded image data for vision models
	Thinking  string     `json:"thinking,omitempty"`    // Native thinking content (deepseek-r1, qwen3, etc.)
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`  // Tool calls requested by assistant
}

// ToolCall represents a tool invocation from the model.
type ToolCall struct {
	Function ToolFunction `json:"function"`
}

// ToolFunction contains the function name and arguments.
type ToolFunction struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments"`
}

// ChatRequest is the request body for /api/chat endpoint.
type ChatRequest struct {
	Model     string    `json:"model"`                // Model name (e.g., "qwen3:14b")
	Messages  []Message `json:"messages"`             // Conversation history
	Stream    bool      `json:"stream"`               // Enable streaming (default: true)
	Format    string    `json:"format,omitempty"`     // Response format (e.g., "json")
	Options   *Options  `json:"options,omitempty"`    // Model parameters
	Template  string    `json:"template,omitempty"`   // Custom prompt template
	Context   []int     `json:"context,omitempty"`    // Previous context for continuations
	Tools     []Tool    `json:"tools,omitempty"`      // Available tools for function calling
	Think     *bool     `json:"think,omitempty"`      // Enable native thinking (deepseek-r1, qwen3, etc.) — pointer to distinguish false from unset
	KeepAlive string    `json:"keep_alive,omitempty"` // How long to keep model in VRAM (e.g., "5m", "0" to unload immediately)
}

// Tool represents a tool definition for function calling.
type Tool struct {
	Type     string       `json:"type"`     // Always "function"
	Function ToolSchema   `json:"function"` // Function definition
}

// ToolSchema defines a tool's interface.
type ToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  ToolParameters `json:"parameters"`
}

// ToolParameters defines the parameters schema for a tool.
type ToolParameters struct {
	Type       string                    `json:"type"` // "object"
	Properties map[string]ToolProperty   `json:"properties"`
	Required   []string                  `json:"required,omitempty"`
}

// ToolProperty defines a single parameter property using JSON Schema.
type ToolProperty struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Enum        []string `json:"enum,omitempty"`    // Allowed values for string type
	Default     any      `json:"default,omitempty"` // Default value for the parameter
}

// Options contains model parameters for inference.
type Options struct {
	// Sampling parameters
	Temperature      float64 `json:"temperature,omitempty"`       // 0.0-2.0, default 0.8
	TopK             int     `json:"top_k,omitempty"`             // Default 40
	TopP             float64 `json:"top_p,omitempty"`             // 0.0-1.0, default 0.9
	RepeatPenalty    float64 `json:"repeat_penalty,omitempty"`    // Default 1.1
	PresencePenalty  float64 `json:"presence_penalty,omitempty"`  // Default 0.0
	FrequencyPenalty float64 `json:"frequency_penalty,omitempty"` // Default 0.0

	// Context parameters
	NumCtx    int `json:"num_ctx,omitempty"`    // Context window size, default 2048
	NumPredict int `json:"num_predict,omitempty"` // Max tokens to generate, -1 for unlimited

	// Performance parameters
	NumGPU     int `json:"num_gpu,omitempty"`     // Number of GPU layers to use
	NumThread  int `json:"num_thread,omitempty"`  // Number of threads for inference
	NumBatch   int `json:"num_batch,omitempty"`   // Batch size for prompt processing

	// Stopping
	Stop []string `json:"stop,omitempty"` // Stop sequences

	// Seed for reproducibility
	Seed int `json:"seed,omitempty"` // Random seed

	// DisableThinking disables reasoning/thinking mode for models like Qwen3.5.
	// Maps to reasoning_format: "none" in the OpenAI-compatible API.
	DisableThinking bool `json:"disable_thinking,omitempty"`

	// EnableLogprobs requests per-token log probabilities for entropy monitoring.
	EnableLogprobs bool `json:"enable_logprobs,omitempty"`
}

// GenerateRequest is the request body for /api/generate endpoint.
type GenerateRequest struct {
	Model     string   `json:"model"`
	Prompt    string   `json:"prompt"`
	Stream    bool     `json:"stream"`
	System    string   `json:"system,omitempty"`
	Options   *Options `json:"options,omitempty"`
	Context   []int    `json:"context,omitempty"`
	Raw       bool     `json:"raw,omitempty"`
	KeepAlive string   `json:"keep_alive,omitempty"` // How long to keep model in VRAM (e.g., "5m", "0" to unload)
}

// CreateModelRequest is the request body for /api/create endpoint.
// Used to register fine-tuned models with Ollama.
type CreateModelRequest struct {
	Name      string `json:"name"`                // Target model name (e.g., "rigrun-elite:v1")
	Modelfile string `json:"modelfile"`           // Modelfile content
	Stream    bool   `json:"stream"`              // Stream progress events
	Path      string `json:"path,omitempty"`      // Path to GGUF file (alternative to FROM in modelfile)
	Quantize  string `json:"quantize,omitempty"`  // Quantization level (e.g., "q4_k_m")
}

// EmbeddingRequest is the request body for /api/embeddings endpoint.
type EmbeddingRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

// =============================================================================
// RESPONSE TYPES
// =============================================================================

// ChatResponse is the response from /api/chat endpoint.
type ChatResponse struct {
	Model              string    `json:"model"`
	CreatedAt          time.Time `json:"created_at"`
	Message            Message   `json:"message"`
	Done               bool      `json:"done"`
	DoneReason         string    `json:"done_reason,omitempty"`
	Context            []int     `json:"context,omitempty"`
	TotalDuration      int64     `json:"total_duration,omitempty"`       // nanoseconds
	LoadDuration       int64     `json:"load_duration,omitempty"`        // nanoseconds
	PromptEvalCount    int       `json:"prompt_eval_count,omitempty"`    // number of tokens in prompt
	PromptEvalDuration int64     `json:"prompt_eval_duration,omitempty"` // nanoseconds
	EvalCount          int       `json:"eval_count,omitempty"`           // number of tokens generated
	EvalDuration       int64     `json:"eval_duration,omitempty"`        // nanoseconds
}

// GenerateResponse is the response from /api/generate endpoint.
type GenerateResponse struct {
	Model              string    `json:"model"`
	CreatedAt          time.Time `json:"created_at"`
	Response           string    `json:"response"`
	Done               bool      `json:"done"`
	DoneReason         string    `json:"done_reason,omitempty"`
	Context            []int     `json:"context,omitempty"`
	TotalDuration      int64     `json:"total_duration,omitempty"`
	LoadDuration       int64     `json:"load_duration,omitempty"`
	PromptEvalCount    int       `json:"prompt_eval_count,omitempty"`
	PromptEvalDuration int64     `json:"prompt_eval_duration,omitempty"`
	EvalCount          int       `json:"eval_count,omitempty"`
	EvalDuration       int64     `json:"eval_duration,omitempty"`
}

// EmbeddingResponse is the response from /api/embeddings endpoint.
type EmbeddingResponse struct {
	Embedding []float64 `json:"embedding"`
}

// =============================================================================
// MODEL TYPES
// =============================================================================

// ModelInfo contains information about a model.
type ModelInfo struct {
	Name       string    `json:"name"`
	ModifiedAt time.Time `json:"modified_at"`
	Size       int64     `json:"size"`
	Digest     string    `json:"digest"`
	Details    ModelDetails `json:"details,omitempty"`
}

// ModelDetails contains detailed information about a model.
type ModelDetails struct {
	Format            string   `json:"format"`
	Family            string   `json:"family"`
	Families          []string `json:"families"`
	ParameterSize     string   `json:"parameter_size"`
	QuantizationLevel string   `json:"quantization_level"`
}

// ListModelsResponse is the response from /api/tags endpoint.
type ListModelsResponse struct {
	Models []ModelInfo `json:"models"`
}

// ShowModelRequest is the request for /api/show endpoint.
type ShowModelRequest struct {
	Name string `json:"name"`
}

// ShowModelResponse is the response from /api/show endpoint.
type ShowModelResponse struct {
	License    string       `json:"license"`
	Modelfile  string       `json:"modelfile"`
	Parameters string       `json:"parameters"`
	Template   string       `json:"template"`
	Details    ModelDetails `json:"details"`
}

// PullRequest is the request body for /api/pull endpoint.
type PullRequest struct {
	Name   string `json:"name"`             // Model name to pull (e.g., "qwen3:14b")
	Stream bool   `json:"stream,omitempty"` // Enable streaming progress (default: true)
}

// PullProgress represents a progress update from /api/pull streaming endpoint.
type PullProgress struct {
	Status    string `json:"status"`              // "pulling manifest", "downloading <digest>", "verifying sha256", "writing manifest", "success"
	Digest    string `json:"digest,omitempty"`    // Layer digest being downloaded
	Total     int64  `json:"total,omitempty"`     // Total bytes for current layer
	Completed int64  `json:"completed,omitempty"` // Bytes completed for current layer
}

// DeleteRequest is the request body for /api/delete endpoint.
type DeleteRequest struct {
	Name string `json:"name"` // Model name to delete
}

// RunningModelsResponse is the response from /api/ps endpoint.
type RunningModelsResponse struct {
	Models []RunningModel `json:"models"`
}

// RunningModel represents a currently loaded model in Ollama.
type RunningModel struct {
	Name      string    `json:"name"`
	Model     string    `json:"model"`
	Size      int64     `json:"size"`
	Digest    string    `json:"digest"`
	ExpiresAt time.Time `json:"expires_at"`
	SizeVRAM  int64     `json:"size_vram"`
}

// =============================================================================
// STREAMING TYPES
// =============================================================================

// StreamChunk represents a single chunk from streaming response.
type StreamChunk struct {
	// Content from this chunk (for chat: message.content, for generate: response)
	Content string

	// Thinking from this chunk (native thinking models: message.thinking)
	Thinking string

	// Tool calls requested by the model (populated when model wants to call tools)
	ToolCalls []ToolCall

	// Timing information (only populated on final chunk)
	Done               bool
	DoneReason         string
	TotalDuration      time.Duration
	LoadDuration       time.Duration
	PromptEvalDuration time.Duration
	EvalDuration       time.Duration

	// Token counts (only populated on final chunk)
	PromptTokens     int
	CompletionTokens int

	// Model information
	Model string

	// Token-level logprob for entropy monitoring (negative log probability).
	// Only populated when logprobs are requested.
	Logprob *float64

	// Error if any occurred during streaming
	Error error
}

// =============================================================================
// ERROR TYPES
// =============================================================================

// OllamaError represents an error from the Ollama API.
type OllamaError struct {
	Error string `json:"error"`
}

// =============================================================================
// HELPER METHODS
// =============================================================================

// NewUserMessage creates a new user message.
func NewUserMessage(content string) Message {
	return Message{Role: "user", Content: content}
}

// NewAssistantMessage creates a new assistant message.
func NewAssistantMessage(content string) Message {
	return Message{Role: "assistant", Content: content}
}

// NewSystemMessage creates a new system message.
func NewSystemMessage(content string) Message {
	return Message{Role: "system", Content: content}
}

// NewToolResultMessage creates a tool result message.
func NewToolResultMessage(content string) Message {
	return Message{Role: "tool", Content: content}
}

// NewAssistantMessageWithTools creates an assistant message with tool calls.
func NewAssistantMessageWithTools(content string, toolCalls []ToolCall) Message {
	return Message{
		Role:      "assistant",
		Content:   content,
		ToolCalls: toolCalls,
	}
}

// NewUserMessageWithImages creates a new user message with base64-encoded images.
// Images should be raw base64 strings (no data URI prefix) for Ollama's API.
func NewUserMessageWithImages(content string, images []string) Message {
	return Message{Role: "user", Content: content, Images: images}
}

// HasToolCalls returns true if the message contains tool calls.
func (m *Message) HasToolCalls() bool {
	return len(m.ToolCalls) > 0
}

// HasImages returns true if the message contains image data.
func (m *Message) HasImages() bool {
	return len(m.Images) > 0
}

// TokensPerSecond calculates the generation speed from a response.
func (r *ChatResponse) TokensPerSecond() float64 {
	if r.EvalDuration == 0 {
		return 0
	}
	seconds := float64(r.EvalDuration) / 1e9
	return float64(r.EvalCount) / seconds
}

// TTFT returns the time to first token (prompt evaluation time).
func (r *ChatResponse) TTFT() time.Duration {
	return time.Duration(r.PromptEvalDuration)
}

// TotalTime returns the total generation time.
func (r *ChatResponse) TotalTime() time.Duration {
	return time.Duration(r.TotalDuration)
}

// FormatSize formats the model size in human-readable form.
func (m *ModelInfo) FormatSize() string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)

	switch {
	case m.Size >= GB:
		return formatFloat(float64(m.Size)/GB) + " GB"
	case m.Size >= MB:
		return formatFloat(float64(m.Size)/MB) + " MB"
	case m.Size >= KB:
		return formatFloat(float64(m.Size)/KB) + " KB"
	default:
		return formatFloat(float64(m.Size)) + " B"
	}
}

func formatFloat(f float64) string {
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%.1f", f)
}

// thinkingModelPrefixes lists model name prefixes that support native thinking
// via the Ollama `think: true` API. These models emit <think> tags internally
// and Ollama separates them into message.thinking vs message.content fields.
var thinkingModelPrefixes = []string{
	"deepseek-r1",
	"qwen3",
	"qwq",
	"phi4-mini-reasoning",
	"phi4-reasoning",
	"magistral",
}

// IsThinkingCapableModel returns true if the model supports native thinking
// via Ollama's `think: true` parameter. These models produce separate
// thinking and content streams without needing a simulated two-round approach.
func IsThinkingCapableModel(model string) bool {
	lower := strings.ToLower(model)
	// Embedding-only models never have thinking capability
	if strings.Contains(lower, "embedding") {
		return false
	}
	for _, prefix := range thinkingModelPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// visionModelPrefixes lists model name prefixes/substrings that support
// vision (image) input via Ollama's images field.
var visionModelPrefixes = []string{
	"llava",
	"bakllava",
	"llama3.2-vision",
	"moondream",
	"minicpm-v",
	"llava-llama3",
	"llava-phi3",
}

// IsVisionCapableModel returns true if the model supports image/vision input.
// Checks both prefix and substring matching to handle tagged model names
// (e.g., "llava:13b", "minicpm-v:8b-2.6-q4_K_M").
func IsVisionCapableModel(model string) bool {
	lower := strings.ToLower(model)
	for _, prefix := range visionModelPrefixes {
		if strings.HasPrefix(lower, prefix) || strings.Contains(lower, prefix) {
			return true
		}
	}
	return false
}
