// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// Compile-time interface check.
var _ FullBackend = (*MockBackend)(nil)

// MockBackend is a configurable mock implementation of FullBackend for tests.
// Each method delegates to its corresponding function field if non-nil,
// otherwise returns a sensible default.
type MockBackend struct {
	TypeFunc                   func() BackendType
	HealthCheckFunc            func(ctx context.Context) error
	ChatFunc                   func(ctx context.Context, model string, messages []ollama.Message) (*ollama.ChatResponse, error)
	ChatWithOptionsFunc        func(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options) (*ollama.ChatResponse, error)
	ChatWithFormatFunc         func(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, format string) (*ollama.ChatResponse, error)
	GenerateFunc               func(ctx context.Context, req ollama.GenerateRequest) (*ollama.GenerateResponse, error)
	GenerateEmbeddingFunc      func(ctx context.Context, model string, text string) ([]float64, error)
	GetDefaultModelFunc        func() string
	SetModelFunc               func(model string)
	ModelExistsFunc            func(ctx context.Context, model string) bool
	ChatStreamFunc             func(ctx context.Context, model string, messages []ollama.Message, callback ollama.StreamCallback) error
	ChatStreamWithOptionsFunc  func(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error
	ChatStreamWithThinkingFunc func(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error
	ChatStreamWithToolsFunc    func(ctx context.Context, model string, messages []ollama.Message, tools []ollama.Tool, callback ollama.StreamCallback) error
	ChatStreamChanFunc         func(ctx context.Context, model string, messages []ollama.Message) <-chan ollama.StreamChunk
	ListModelsFunc             func(ctx context.Context) ([]ollama.ModelInfo, error)
	GetModelFunc               func(ctx context.Context, name string) (*ollama.ShowModelResponse, error)
	ListRunningModelsFunc      func(ctx context.Context) ([]ollama.RunningModel, error)
	IsModelLoadedFunc          func(ctx context.Context, modelName string) (bool, error)
	FindFastestLoadedModelFunc func(ctx context.Context) string
	UnloadModelFunc            func(ctx context.Context, model string) error

	// DefaultModel is returned by GetDefaultModel when GetDefaultModelFunc is nil.
	DefaultModel string
}

// NewMockBackend creates a MockBackend with sensible defaults.
func NewMockBackend() *MockBackend {
	return &MockBackend{
		DefaultModel: "mock-model",
	}
}

func (m *MockBackend) Type() BackendType {
	if m.TypeFunc != nil {
		return m.TypeFunc()
	}
	return BackendType("mock")
}

func (m *MockBackend) HealthCheck(ctx context.Context) error {
	if m.HealthCheckFunc != nil {
		return m.HealthCheckFunc(ctx)
	}
	return nil
}

func (m *MockBackend) Chat(ctx context.Context, model string, messages []ollama.Message) (*ollama.ChatResponse, error) {
	if m.ChatFunc != nil {
		return m.ChatFunc(ctx, model, messages)
	}
	return &ollama.ChatResponse{
		Model:     model,
		CreatedAt: time.Now(),
		Message:   ollama.Message{Role: "assistant", Content: "mock response"},
		Done:      true,
	}, nil
}

func (m *MockBackend) ChatWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options) (*ollama.ChatResponse, error) {
	if m.ChatWithOptionsFunc != nil {
		return m.ChatWithOptionsFunc(ctx, model, messages, opts)
	}
	return m.Chat(ctx, model, messages)
}

func (m *MockBackend) ChatWithFormat(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, format string) (*ollama.ChatResponse, error) {
	if m.ChatWithFormatFunc != nil {
		return m.ChatWithFormatFunc(ctx, model, messages, opts, format)
	}
	return m.Chat(ctx, model, messages)
}

func (m *MockBackend) Generate(ctx context.Context, req ollama.GenerateRequest) (*ollama.GenerateResponse, error) {
	if m.GenerateFunc != nil {
		return m.GenerateFunc(ctx, req)
	}
	return &ollama.GenerateResponse{
		Model:     req.Model,
		CreatedAt: time.Now(),
		Response:  "mock generation",
		Done:      true,
	}, nil
}

func (m *MockBackend) GenerateEmbedding(ctx context.Context, model string, text string) ([]float64, error) {
	if m.GenerateEmbeddingFunc != nil {
		return m.GenerateEmbeddingFunc(ctx, model, text)
	}
	// Return a zero vector of dimension 768 (nomic-embed-text default)
	return make([]float64, 768), nil
}

func (m *MockBackend) GetDefaultModel() string {
	if m.GetDefaultModelFunc != nil {
		return m.GetDefaultModelFunc()
	}
	return m.DefaultModel
}

func (m *MockBackend) SetModel(model string) {
	if m.SetModelFunc != nil {
		m.SetModelFunc(model)
		return
	}
	m.DefaultModel = model
}

func (m *MockBackend) ModelExists(ctx context.Context, model string) bool {
	if m.ModelExistsFunc != nil {
		return m.ModelExistsFunc(ctx, model)
	}
	return true
}

func (m *MockBackend) ChatStream(ctx context.Context, model string, messages []ollama.Message, callback ollama.StreamCallback) error {
	if m.ChatStreamFunc != nil {
		return m.ChatStreamFunc(ctx, model, messages, callback)
	}
	callback(ollama.StreamChunk{Content: "mock stream", Done: true})
	return nil
}

func (m *MockBackend) ChatStreamWithOptions(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	if m.ChatStreamWithOptionsFunc != nil {
		return m.ChatStreamWithOptionsFunc(ctx, model, messages, opts, callback)
	}
	return m.ChatStream(ctx, model, messages, callback)
}

func (m *MockBackend) ChatStreamWithThinking(ctx context.Context, model string, messages []ollama.Message, opts *ollama.Options, callback ollama.StreamCallback) error {
	if m.ChatStreamWithThinkingFunc != nil {
		return m.ChatStreamWithThinkingFunc(ctx, model, messages, opts, callback)
	}
	return m.ChatStream(ctx, model, messages, callback)
}

func (m *MockBackend) ChatStreamWithTools(ctx context.Context, model string, messages []ollama.Message, tools []ollama.Tool, callback ollama.StreamCallback) error {
	if m.ChatStreamWithToolsFunc != nil {
		return m.ChatStreamWithToolsFunc(ctx, model, messages, tools, callback)
	}
	return m.ChatStream(ctx, model, messages, callback)
}

func (m *MockBackend) ChatStreamChan(ctx context.Context, model string, messages []ollama.Message) <-chan ollama.StreamChunk {
	if m.ChatStreamChanFunc != nil {
		return m.ChatStreamChanFunc(ctx, model, messages)
	}
	ch := make(chan ollama.StreamChunk, 1)
	ch <- ollama.StreamChunk{Content: "mock stream", Done: true}
	close(ch)
	return ch
}

func (m *MockBackend) ListModels(ctx context.Context) ([]ollama.ModelInfo, error) {
	if m.ListModelsFunc != nil {
		return m.ListModelsFunc(ctx)
	}
	return []ollama.ModelInfo{
		{Name: m.DefaultModel, Size: 1024 * 1024 * 1024, ModifiedAt: time.Now()},
	}, nil
}

func (m *MockBackend) GetModel(ctx context.Context, name string) (*ollama.ShowModelResponse, error) {
	if m.GetModelFunc != nil {
		return m.GetModelFunc(ctx, name)
	}
	return &ollama.ShowModelResponse{}, nil
}

func (m *MockBackend) ListRunningModels(ctx context.Context) ([]ollama.RunningModel, error) {
	if m.ListRunningModelsFunc != nil {
		return m.ListRunningModelsFunc(ctx)
	}
	return []ollama.RunningModel{
		{Name: m.DefaultModel, Model: m.DefaultModel},
	}, nil
}

func (m *MockBackend) IsModelLoaded(ctx context.Context, modelName string) (bool, error) {
	if m.IsModelLoadedFunc != nil {
		return m.IsModelLoadedFunc(ctx, modelName)
	}
	return true, nil
}

func (m *MockBackend) FindFastestLoadedModel(ctx context.Context) string {
	if m.FindFastestLoadedModelFunc != nil {
		return m.FindFastestLoadedModelFunc(ctx)
	}
	return m.DefaultModel
}

func (m *MockBackend) UnloadModel(ctx context.Context, model string) error {
	if m.UnloadModelFunc != nil {
		return m.UnloadModelFunc(ctx, model)
	}
	return nil
}
