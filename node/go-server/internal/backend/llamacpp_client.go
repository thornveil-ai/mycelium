// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// Compile-time interface checks.
var (
	_ FullBackend = (*LlamaCppClient)(nil)
)

// LlamaCppConfig holds configuration specific to the llama.cpp server backend.
type LlamaCppConfig struct {
	// BaseURL is the llama.cpp server URL (default: http://127.0.0.1:8080).
	BaseURL string

	// DefaultModel is the model name to use when none is specified.
	// For llama.cpp, this is typically the filename stem of the loaded GGUF.
	DefaultModel string

	// Timeout for non-streaming requests.
	Timeout time.Duration

	// StreamTimeout for establishing streaming connections.
	StreamTimeout time.Duration

	// MaxRetries for transient failures.
	MaxRetries int

	// RetryDelay between retries.
	RetryDelay time.Duration

	// ModelsDir is the directory containing GGUF model files.
	ModelsDir string

	// MaxModels is the maximum number of concurrently loaded models.
	MaxModels int
}

// LlamaCppClient is an HTTP client for the llama.cpp server's
// OpenAI-compatible API. It translates between OpenAI response format
// and ollama.* types so consumers see the same interface.
type LlamaCppClient struct {
	config     LlamaCppConfig
	httpClient *http.Client
	model      string
	mu         sync.RWMutex
}

// NewLlamaCppClient creates a new llama.cpp server client.
func NewLlamaCppClient(cfg LlamaCppConfig) *LlamaCppClient {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://127.0.0.1:8080"
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.StreamTimeout == 0 {
		cfg.StreamTimeout = 5 * time.Second
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 3
	}
	if cfg.RetryDelay == 0 {
		cfg.RetryDelay = 1 * time.Second
	}
	if cfg.DefaultModel == "" {
		cfg.DefaultModel = "default"
	}

	return &LlamaCppClient{
		config: cfg,
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
		},
		model: cfg.DefaultModel,
	}
}

// =============================================================================
// InferenceBackend
// =============================================================================

func (c *LlamaCppClient) Type() BackendType {
	return BackendLlamaCpp
}

func (c *LlamaCppClient) HealthCheck(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.config.BaseURL+"/health", nil)
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "failed to create request", Cause: err}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "server not reachable", Cause: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var health llamaCppHealth
		if decErr := json.NewDecoder(resp.Body).Decode(&health); decErr == nil && health.Status != "" {
			return &BackendError{Backend: BackendLlamaCpp, Message: "server status: " + health.Status}
		}
		return &BackendError{Backend: BackendLlamaCpp, Message: "unexpected status: " + resp.Status}
	}

	return nil
}

func (c *LlamaCppClient) Chat(ctx context.Context, model string, messages []ollama.Message) (*ollama.ChatResponse, error) {
	return c.ChatWithOptions(ctx, model, messages, nil)
}

func (c *LlamaCppClient) ChatWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options) (*ollama.ChatResponse, error) {
	if model == "" {
		model = c.GetDefaultModel()
	}

	temp, topP, maxTok, stop, seed := ollamaOptsToOpenAI(opts)
	oaiReq := openAIChatRequest{
		Model:       model,
		Messages:    ollamaMessagesToOpenAI(messages),
		Stream:      false,
		Temperature: temp,
		TopP:        topP,
		MaxTokens:   maxTok,
		Stop:        stop,
		Seed:        seed,
	}
	if opts != nil && opts.DisableThinking {
		oaiReq.ReasoningFormat = "none"
	}

	var oaiResp openAIChatResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/chat/completions", oaiReq, &oaiResp); err != nil {
		return nil, err
	}

	return openAIResponseToOllamaChat(oaiResp), nil
}

func (c *LlamaCppClient) ChatWithFormat(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, format string) (*ollama.ChatResponse, error) {
	// llama.cpp server supports response_format but we keep this simple:
	// for JSON format, add an instruction to the system message.
	if format == "json" {
		messages = appendJSONInstruction(messages)
	}
	return c.ChatWithOptions(ctx, model, messages, opts)
}

func (c *LlamaCppClient) Generate(ctx context.Context, req ollama.GenerateRequest) (*ollama.GenerateResponse, error) {
	model := req.Model
	if model == "" {
		model = c.GetDefaultModel()
	}

	var temp *float64
	var maxTok *int
	var stop []string
	if req.Options != nil {
		if req.Options.Temperature != 0 {
			t := req.Options.Temperature
			temp = &t
		}
		if req.Options.NumPredict != 0 {
			n := req.Options.NumPredict
			maxTok = &n
		}
		stop = req.Options.Stop
	}

	oaiReq := openAICompletionRequest{
		Model:       model,
		Prompt:      req.Prompt,
		Stream:      false,
		Temperature: temp,
		MaxTokens:   maxTok,
		Stop:        stop,
	}

	var oaiResp openAICompletionResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/completions", oaiReq, &oaiResp); err != nil {
		return nil, err
	}

	return openAIResponseToOllamaGenerate(oaiResp), nil
}

func (c *LlamaCppClient) GenerateEmbedding(ctx context.Context, model string, text string) ([]float64, error) {
	if model == "" {
		model = c.GetDefaultModel()
	}

	oaiReq := openAIEmbeddingRequest{
		Model: model,
		Input: text,
	}

	var oaiResp openAIEmbeddingResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/embeddings", oaiReq, &oaiResp); err != nil {
		return nil, err
	}

	if len(oaiResp.Data) == 0 {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "no embedding returned"}
	}

	return oaiResp.Data[0].Embedding, nil
}

func (c *LlamaCppClient) GetDefaultModel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.model
}

func (c *LlamaCppClient) SetModel(model string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.model = model
}

func (c *LlamaCppClient) ModelExists(ctx context.Context, model string) bool {
	models, err := c.ListModels(ctx)
	if err != nil {
		return false
	}
	for _, m := range models {
		if m.Name == model {
			return true
		}
	}
	// llama.cpp might only have one model loaded; if we asked for the
	// default model and there's at least one model, it "exists".
	return len(models) > 0 && model == c.GetDefaultModel()
}

// =============================================================================
// StreamingBackend
// =============================================================================

func (c *LlamaCppClient) ChatStream(ctx context.Context, model string, messages []ollama.Message, callback ollama.StreamCallback) error {
	return c.ChatStreamWithOptions(ctx, model, messages, nil, callback)
}

func (c *LlamaCppClient) ChatStreamWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	if model == "" {
		model = c.GetDefaultModel()
	}

	temp, topP, maxTok, stop, seed := ollamaOptsToOpenAI(opts)
	oaiReq := openAIChatRequest{
		Model:       model,
		Messages:    ollamaMessagesToOpenAI(messages),
		Stream:      true,
		Temperature: temp,
		TopP:        topP,
		MaxTokens:   maxTok,
		Stop:        stop,
		Seed:        seed,
	}
	if opts != nil {
		if opts.DisableThinking {
			oaiReq.ReasoningFormat = "none"
		}
		if opts.EnableLogprobs {
			oaiReq.Logprobs = true
			oaiReq.TopLogprobs = 1
		}
	}

	return c.doSSE(ctx, "/v1/chat/completions", oaiReq, callback)
}

func (c *LlamaCppClient) ChatStreamWithThinking(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	// llama.cpp doesn't have native thinking support like Ollama.
	// Fall back to normal streaming — the thinking tokens will appear in content.
	return c.ChatStreamWithOptions(ctx, model, messages, opts, callback)
}

func (c *LlamaCppClient) ChatStreamWithTools(ctx context.Context, model string, messages []ollama.Message, tools []ollama.Tool, callback ollama.StreamCallback) error {
	if model == "" {
		model = c.GetDefaultModel()
	}

	temp, topP, maxTok, stop, seed := ollamaOptsToOpenAI(nil)
	oaiReq := openAIChatRequest{
		Model:       model,
		Messages:    ollamaMessagesToOpenAI(messages),
		Stream:      true,
		Temperature: temp,
		TopP:        topP,
		MaxTokens:   maxTok,
		Stop:        stop,
		Seed:        seed,
		Tools:       ollamaToolsToOpenAI(tools),
	}

	return c.doSSE(ctx, "/v1/chat/completions", oaiReq, callback)
}

func (c *LlamaCppClient) ChatStreamChan(ctx context.Context, model string, messages []ollama.Message) <-chan ollama.StreamChunk {
	ch := make(chan ollama.StreamChunk)

	go func() {
		defer close(ch)

		err := c.ChatStream(ctx, model, messages, func(chunk ollama.StreamChunk) {
			select {
			case ch <- chunk:
			case <-ctx.Done():
				return
			}
		})

		if err != nil {
			select {
			case ch <- ollama.StreamChunk{Error: err, Done: true}:
			case <-ctx.Done():
			}
		}
	}()

	return ch
}

// =============================================================================
// ModelManager
// =============================================================================

func (c *LlamaCppClient) ListModels(ctx context.Context) ([]ollama.ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.config.BaseURL+"/v1/models", nil)
	if err != nil {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "failed to create request", Cause: err}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "server not reachable", Cause: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "list models failed: " + resp.Status}
	}

	var models openAIModelList
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "failed to decode response", Cause: err}
	}

	return openAIModelsToOllamaModels(models), nil
}

func (c *LlamaCppClient) GetModel(ctx context.Context, name string) (*ollama.ShowModelResponse, error) {
	// llama.cpp doesn't have a per-model show endpoint.
	// Return a minimal response if the model is listed.
	models, err := c.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		if m.Name == name {
			return &ollama.ShowModelResponse{
				Details: m.Details,
			}, nil
		}
	}
	return nil, &BackendError{Backend: BackendLlamaCpp, Message: "model not found: " + name}
}

func (c *LlamaCppClient) ListRunningModels(ctx context.Context) ([]ollama.RunningModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.config.BaseURL+"/slots", nil)
	if err != nil {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "failed to create request", Cause: err}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// /slots may not be available in all builds; return empty list
		return nil, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil // Gracefully return empty
	}

	var slots []llamaCppSlot
	if err := json.NewDecoder(resp.Body).Decode(&slots); err != nil {
		return nil, nil
	}

	// Deduplicate by model name
	seen := make(map[string]bool)
	var result []ollama.RunningModel
	for _, slot := range slots {
		if slot.Model == "" || seen[slot.Model] {
			continue
		}
		seen[slot.Model] = true
		result = append(result, ollama.RunningModel{
			Name:  slot.Model,
			Model: slot.Model,
		})
	}

	return result, nil
}

func (c *LlamaCppClient) IsModelLoaded(ctx context.Context, modelName string) (bool, error) {
	running, err := c.ListRunningModels(ctx)
	if err != nil {
		return false, err
	}
	lower := strings.ToLower(modelName)
	for _, m := range running {
		if strings.ToLower(m.Name) == lower || strings.ToLower(m.Model) == lower {
			return true, nil
		}
	}
	return false, nil
}

func (c *LlamaCppClient) FindFastestLoadedModel(ctx context.Context) string {
	running, err := c.ListRunningModels(ctx)
	if err != nil || len(running) == 0 {
		return ""
	}
	// With llama.cpp, models don't report size — return the first one.
	return running[0].Name
}

func (c *LlamaCppClient) UnloadModel(ctx context.Context, model string) error {
	// llama.cpp server doesn't support dynamic model unloading via API.
	return NewNotSupportedError(BackendLlamaCpp, "UnloadModel")
}

// =============================================================================
// HTTP helpers
// =============================================================================

// doJSON makes an HTTP request with a JSON body and decodes the JSON response.
func (c *LlamaCppClient) doJSON(ctx context.Context, method, path string, reqBody, respBody interface{}) error {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "failed to marshal request", Cause: err}
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, c.config.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "failed to create request", Cause: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")

	var lastErr error
	for attempt := 0; attempt < c.config.MaxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.config.RetryDelay):
			}
		}

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			lastErr = &BackendError{Backend: BackendLlamaCpp, Message: "request failed", Cause: err}
			continue
		}

		if resp.StatusCode != http.StatusOK {
			respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			lastErr = &BackendError{
				Backend: BackendLlamaCpp,
				Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBytes)),
			}
			continue
		}

		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(respBody); err != nil {
			return &BackendError{Backend: BackendLlamaCpp, Message: "failed to decode response", Cause: err}
		}
		return nil
	}

	return lastErr
}

// doSSE makes a streaming HTTP request, parses SSE events, and calls the callback.
func (c *LlamaCppClient) doSSE(ctx context.Context, path string, reqBody interface{}, callback ollama.StreamCallback) error {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "failed to marshal request", Cause: err}
	}

	// Use a client without global timeout for streaming (context controls cancellation).
	streamClient := &http.Client{}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "failed to create request", Cause: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := streamClient.Do(httpReq)
	if err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "stream request failed", Cause: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return &BackendError{
			Backend: BackendLlamaCpp,
			Message: fmt.Sprintf("stream HTTP %d: %s", resp.StatusCode, string(respBytes)),
		}
	}

	// Parse SSE: lines starting with "data: " contain JSON chunks.
	// "data: [DONE]" signals the end of the stream.
	scanner := bufio.NewScanner(resp.Body)
	// Increase scanner buffer for large chunks
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")
		data = strings.TrimSpace(data)

		if data == "[DONE]" {
			// Send final done chunk
			callback(ollama.StreamChunk{Done: true})
			return nil
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// Skip malformed chunks
			continue
		}

		ollamaChunk := openAIStreamChunkToOllamaChunk(chunk)
		callback(ollamaChunk)
	}

	if err := scanner.Err(); err != nil {
		return &BackendError{Backend: BackendLlamaCpp, Message: "stream read error", Cause: err}
	}

	return nil
}

// appendJSONInstruction adds a system-level instruction to request JSON output.
func appendJSONInstruction(messages []ollama.Message) []ollama.Message {
	// Clone to avoid mutating the caller's slice
	result := make([]ollama.Message, len(messages))
	copy(result, messages)

	// Find and augment the system message, or prepend one
	for i, m := range result {
		if m.Role == "system" {
			result[i].Content += "\n\nIMPORTANT: Respond with valid JSON only. No markdown, no explanation, just JSON."
			return result
		}
	}

	// No system message found; prepend one
	jsonSys := ollama.Message{
		Role:    "system",
		Content: "Respond with valid JSON only. No markdown, no explanation, just JSON.",
	}
	return append([]ollama.Message{jsonSys}, result...)
}
