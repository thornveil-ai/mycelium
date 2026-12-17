// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// Compile-time interface checks.
var (
	_ FullBackend    = (*OllamaAdapter)(nil)
	_ ModelRegistrar = (*OllamaAdapter)(nil)
	_ ModelPuller    = (*OllamaAdapter)(nil)
	_ ProcessManager = (*OllamaAdapter)(nil)
)

// OllamaAdapter wraps an *ollama.Client to implement the backend interfaces.
// Every method delegates directly to the underlying client — this is a
// pass-through wrapper that adds no logic of its own.
type OllamaAdapter struct {
	client *ollama.Client
}

// WrapOllamaClient creates an OllamaAdapter wrapping an existing *ollama.Client.
func WrapOllamaClient(client *ollama.Client) *OllamaAdapter {
	return &OllamaAdapter{client: client}
}

// Inner returns the underlying *ollama.Client.
// This is an escape hatch for Ollama-specific operations that are not
// covered by the backend interfaces (e.g., GetBaseURL, GetConfig).
func (a *OllamaAdapter) Inner() *ollama.Client {
	return a.client
}

// =============================================================================
// InferenceBackend
// =============================================================================

func (a *OllamaAdapter) Type() BackendType {
	return BackendOllama
}

func (a *OllamaAdapter) HealthCheck(ctx context.Context) error {
	return a.client.CheckRunning(ctx)
}

func (a *OllamaAdapter) Chat(ctx context.Context, model string, messages []ollama.Message) (*ollama.ChatResponse, error) {
	return a.client.Chat(ctx, model, messages)
}

func (a *OllamaAdapter) ChatWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options) (*ollama.ChatResponse, error) {
	return a.client.ChatWithOptions(ctx, model, messages, opts)
}

func (a *OllamaAdapter) ChatWithFormat(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, format string) (*ollama.ChatResponse, error) {
	return a.client.ChatWithFormat(ctx, model, messages, opts, format)
}

func (a *OllamaAdapter) Generate(ctx context.Context, req ollama.GenerateRequest) (*ollama.GenerateResponse, error) {
	return a.client.Generate(ctx, req)
}

func (a *OllamaAdapter) GenerateEmbedding(ctx context.Context, model string, text string) ([]float64, error) {
	return a.client.GenerateEmbedding(ctx, model, text)
}

func (a *OllamaAdapter) GetDefaultModel() string {
	return a.client.GetDefaultModel()
}

func (a *OllamaAdapter) SetModel(model string) {
	a.client.SetModel(model)
}

func (a *OllamaAdapter) ModelExists(ctx context.Context, model string) bool {
	return a.client.ModelExists(ctx, model)
}

// =============================================================================
// StreamingBackend
// =============================================================================

func (a *OllamaAdapter) ChatStream(ctx context.Context, model string, messages []ollama.Message, callback ollama.StreamCallback) error {
	return a.client.ChatStream(ctx, model, messages, callback)
}

func (a *OllamaAdapter) ChatStreamWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	return a.client.ChatStreamWithOptions(ctx, model, messages, opts, callback)
}

func (a *OllamaAdapter) ChatStreamWithThinking(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	return a.client.ChatStreamWithThinking(ctx, model, messages, opts, callback)
}

func (a *OllamaAdapter) ChatStreamWithTools(ctx context.Context, model string, messages []ollama.Message, tools []ollama.Tool, callback ollama.StreamCallback) error {
	return a.client.ChatStreamWithTools(ctx, model, messages, tools, callback)
}

func (a *OllamaAdapter) ChatStreamChan(ctx context.Context, model string, messages []ollama.Message) <-chan ollama.StreamChunk {
	return a.client.ChatStreamChan(ctx, model, messages)
}

// =============================================================================
// ModelManager
// =============================================================================

func (a *OllamaAdapter) ListModels(ctx context.Context) ([]ollama.ModelInfo, error) {
	return a.client.ListModels(ctx)
}

func (a *OllamaAdapter) GetModel(ctx context.Context, name string) (*ollama.ShowModelResponse, error) {
	return a.client.GetModel(ctx, name)
}

func (a *OllamaAdapter) ListRunningModels(ctx context.Context) ([]ollama.RunningModel, error) {
	return a.client.ListRunningModels(ctx)
}

func (a *OllamaAdapter) IsModelLoaded(ctx context.Context, modelName string) (bool, error) {
	return a.client.IsModelLoaded(ctx, modelName)
}

func (a *OllamaAdapter) FindFastestLoadedModel(ctx context.Context) string {
	return a.client.FindFastestLoadedModel(ctx)
}

func (a *OllamaAdapter) UnloadModel(ctx context.Context, model string) error {
	return a.client.UnloadModel(ctx, model)
}

// =============================================================================
// ModelRegistrar
// =============================================================================

func (a *OllamaAdapter) RegisterModel(ctx context.Context, name string, modelfileContent string) error {
	return a.client.CreateModel(ctx, name, modelfileContent)
}

// =============================================================================
// ModelPuller
// =============================================================================

func (a *OllamaAdapter) PullModel(ctx context.Context, name string, callback func(ollama.PullProgress)) error {
	return a.client.PullModel(ctx, name, callback)
}

func (a *OllamaAdapter) DeleteModel(ctx context.Context, name string) error {
	return a.client.DeleteModel(ctx, name)
}

// =============================================================================
// ProcessManager
// =============================================================================

func (a *OllamaAdapter) EnsureRunning(ctx context.Context) error {
	return a.client.EnsureRunning(ctx)
}

func (a *OllamaAdapter) StartServer(ctx context.Context) error {
	return a.client.StartOllama(ctx)
}

func (a *OllamaAdapter) CheckRunning(ctx context.Context) error {
	return a.client.CheckRunning(ctx)
}
