// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOllamaMessagesToOpenAI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    []ollama.Message
		expected []openAIChatMsg
	}{
		{
			name:     "empty",
			input:    nil,
			expected: []openAIChatMsg{},
		},
		{
			name: "basic messages",
			input: []ollama.Message{
				{Role: "system", Content: "You are helpful."},
				{Role: "user", Content: "Hello"},
				{Role: "assistant", Content: "Hi there"},
			},
			expected: []openAIChatMsg{
				{Role: "system", Content: "You are helpful."},
				{Role: "user", Content: "Hello"},
				{Role: "assistant", Content: "Hi there"},
			},
		},
		{
			name: "with tool calls",
			input: []ollama.Message{
				{
					Role:    "assistant",
					Content: "",
					ToolCalls: []ollama.ToolCall{
						{Function: ollama.ToolFunction{Name: "get_weather"}},
						{Function: ollama.ToolFunction{Name: "search"}},
					},
				},
			},
			expected: []openAIChatMsg{
				{
					Role:    "assistant",
					Content: "",
					ToolCalls: []openAIToolCall{
						{Type: "function", Function: openAIFunctionCall{Name: "get_weather"}},
						{Type: "function", Function: openAIFunctionCall{Name: "search"}},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := ollamaMessagesToOpenAI(tt.input)
			require.Len(t, result, len(tt.expected))
			for i := range tt.expected {
				assert.Equal(t, tt.expected[i].Role, result[i].Role)
				assert.Equal(t, tt.expected[i].Content, result[i].Content)
				assert.Len(t, result[i].ToolCalls, len(tt.expected[i].ToolCalls))
				for j := range tt.expected[i].ToolCalls {
					assert.Equal(t, tt.expected[i].ToolCalls[j].Type, result[i].ToolCalls[j].Type)
					assert.Equal(t, tt.expected[i].ToolCalls[j].Function.Name, result[i].ToolCalls[j].Function.Name)
				}
			}
		})
	}
}

func TestOllamaToolsToOpenAI(t *testing.T) {
	t.Parallel()

	tools := []ollama.Tool{
		{
			Type: "function",
			Function: ollama.ToolSchema{
				Name:        "get_weather",
				Description: "Get current weather",
				Parameters: ollama.ToolParameters{
					Type:       "object",
					Properties: map[string]ollama.ToolProperty{"city": {Type: "string", Description: "City name"}},
					Required:   []string{"city"},
				},
			},
		},
	}

	result := ollamaToolsToOpenAI(tools)
	require.Len(t, result, 1)
	assert.Equal(t, "function", result[0].Type)
	assert.Equal(t, "get_weather", result[0].Function.Name)
	assert.Equal(t, "Get current weather", result[0].Function.Description)
	assert.NotNil(t, result[0].Function.Parameters)
}

func TestOllamaToolsToOpenAI_Empty(t *testing.T) {
	t.Parallel()

	result := ollamaToolsToOpenAI(nil)
	assert.Len(t, result, 0)
}

func TestOllamaOptsToOpenAI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		opts       *ollama.Options
		wantTemp   bool
		wantTopP   bool
		wantMaxTok bool
		wantStop   bool
		wantSeed   bool
	}{
		{
			name: "nil opts",
			opts: nil,
		},
		{
			name: "all fields set",
			opts: &ollama.Options{
				Temperature: 0.7,
				TopP:        0.9,
				NumPredict:  100,
				Stop:        []string{"<|end|>"},
				Seed:        42,
			},
			wantTemp:   true,
			wantTopP:   true,
			wantMaxTok: true,
			wantStop:   true,
			wantSeed:   true,
		},
		{
			name:     "zero values produce nil pointers",
			opts:     &ollama.Options{},
			wantTemp: false, wantTopP: false, wantMaxTok: false, wantStop: false, wantSeed: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			temp, topP, maxTok, stop, seed := ollamaOptsToOpenAI(tt.opts)

			if tt.wantTemp {
				require.NotNil(t, temp)
				assert.InDelta(t, 0.7, *temp, 0.001)
			} else {
				assert.Nil(t, temp)
			}

			if tt.wantTopP {
				require.NotNil(t, topP)
				assert.InDelta(t, 0.9, *topP, 0.001)
			} else {
				assert.Nil(t, topP)
			}

			if tt.wantMaxTok {
				require.NotNil(t, maxTok)
				assert.Equal(t, 100, *maxTok)
			} else {
				assert.Nil(t, maxTok)
			}

			if tt.wantStop {
				assert.Equal(t, []string{"<|end|>"}, stop)
			} else {
				assert.Nil(t, stop)
			}

			if tt.wantSeed {
				require.NotNil(t, seed)
				assert.Equal(t, 42, *seed)
			} else {
				assert.Nil(t, seed)
			}
		})
	}
}

func TestOpenAIResponseToOllamaChat(t *testing.T) {
	t.Parallel()

	t.Run("full response", func(t *testing.T) {
		t.Parallel()
		resp := openAIChatResponse{
			Model:   "llama3",
			Created: 1700000000,
			Choices: []openAIChoice{
				{
					Index: 0,
					Message: openAIChatMsg{
						Role:    "assistant",
						Content: "Hello!",
						ToolCalls: []openAIToolCall{
							{
								Type:     "function",
								Function: openAIFunctionCall{Name: "search"},
							},
						},
					},
					FinishReason: "stop",
				},
			},
			Usage: openAIUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		}

		result := openAIResponseToOllamaChat(resp)
		assert.Equal(t, "llama3", result.Model)
		assert.Equal(t, time.Unix(1700000000, 0), result.CreatedAt)
		assert.True(t, result.Done)
		assert.Equal(t, "stop", result.DoneReason)
		assert.Equal(t, "assistant", result.Message.Role)
		assert.Equal(t, "Hello!", result.Message.Content)
		assert.Equal(t, 10, result.PromptEvalCount)
		assert.Equal(t, 5, result.EvalCount)
		require.Len(t, result.Message.ToolCalls, 1)
		assert.Equal(t, "search", result.Message.ToolCalls[0].Function.Name)
	})

	t.Run("empty choices", func(t *testing.T) {
		t.Parallel()
		resp := openAIChatResponse{
			Model:   "llama3",
			Choices: nil,
		}
		result := openAIResponseToOllamaChat(resp)
		assert.Equal(t, "llama3", result.Model)
		assert.True(t, result.Done)
		assert.Empty(t, result.Message.Content)
	})
}

func TestOpenAIResponseToOllamaGenerate(t *testing.T) {
	t.Parallel()

	t.Run("full response", func(t *testing.T) {
		t.Parallel()
		resp := openAICompletionResponse{
			Model:   "codellama",
			Created: 1700000000,
			Choices: []openAICompletionChoice{
				{Index: 0, Text: "func main() {}", FinishReason: "stop"},
			},
			Usage: openAIUsage{PromptTokens: 8, CompletionTokens: 4, TotalTokens: 12},
		}
		result := openAIResponseToOllamaGenerate(resp)
		assert.Equal(t, "codellama", result.Model)
		assert.Equal(t, "func main() {}", result.Response)
		assert.True(t, result.Done)
		assert.Equal(t, "stop", result.DoneReason)
		assert.Equal(t, 8, result.PromptEvalCount)
		assert.Equal(t, 4, result.EvalCount)
	})

	t.Run("empty choices", func(t *testing.T) {
		t.Parallel()
		resp := openAICompletionResponse{Model: "m"}
		result := openAIResponseToOllamaGenerate(resp)
		assert.Empty(t, result.Response)
		assert.True(t, result.Done)
	})
}

func TestOpenAIStreamChunkToOllamaChunk(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		chunk      openAIStreamChunk
		wantContent string
		wantDone   bool
		wantReason string
		wantTools  int
		wantPrompt int
		wantCompl  int
	}{
		{
			name: "content delta",
			chunk: openAIStreamChunk{
				Model:   "m",
				Choices: []openAIStreamChoice{{Delta: openAIChatMsg{Content: "hi"}}},
			},
			wantContent: "hi",
		},
		{
			name: "stop finish reason",
			chunk: openAIStreamChunk{
				Model:   "m",
				Choices: []openAIStreamChoice{{Delta: openAIChatMsg{Content: "."}, FinishReason: "stop"}},
			},
			wantContent: ".",
			wantDone:    true,
			wantReason:  "stop",
		},
		{
			name: "length finish reason",
			chunk: openAIStreamChunk{
				Model:   "m",
				Choices: []openAIStreamChoice{{FinishReason: "length"}},
			},
			wantDone:   true,
			wantReason: "length",
		},
		{
			name: "tool calls in delta",
			chunk: openAIStreamChunk{
				Model: "m",
				Choices: []openAIStreamChoice{
					{
						Delta: openAIChatMsg{
							ToolCalls: []openAIToolCall{
								{Type: "function", Function: openAIFunctionCall{Name: "calc"}},
							},
						},
					},
				},
			},
			wantTools: 1,
		},
		{
			name: "usage in final chunk",
			chunk: openAIStreamChunk{
				Model: "m",
				Usage: &openAIUsage{PromptTokens: 20, CompletionTokens: 30},
			},
			wantPrompt: 20,
			wantCompl:  30,
		},
		{
			name:  "empty choices",
			chunk: openAIStreamChunk{Model: "m"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := openAIStreamChunkToOllamaChunk(tt.chunk)
			assert.Equal(t, "m", result.Model)
			assert.Equal(t, tt.wantContent, result.Content)
			assert.Equal(t, tt.wantDone, result.Done)
			assert.Equal(t, tt.wantReason, result.DoneReason)
			assert.Len(t, result.ToolCalls, tt.wantTools)
			assert.Equal(t, tt.wantPrompt, result.PromptTokens)
			assert.Equal(t, tt.wantCompl, result.CompletionTokens)
		})
	}
}

func TestOpenAIModelsToOllamaModels(t *testing.T) {
	t.Parallel()

	models := openAIModelList{
		Data: []openAIModel{
			{ID: "llama3", Created: 1700000000},
			{ID: "codellama", Created: 1700000001},
		},
	}

	result := openAIModelsToOllamaModels(models)
	require.Len(t, result, 2)
	assert.Equal(t, "llama3", result[0].Name)
	assert.Equal(t, time.Unix(1700000000, 0), result[0].ModifiedAt)
	assert.Equal(t, "codellama", result[1].Name)
	assert.Equal(t, time.Unix(1700000001, 0), result[1].ModifiedAt)
}

func TestOpenAIModelsToOllamaModels_Empty(t *testing.T) {
	t.Parallel()

	result := openAIModelsToOllamaModels(openAIModelList{})
	assert.Len(t, result, 0)
}
