// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestLlamaCppClient creates a LlamaCppClient pointing at the given test server.
func newTestLlamaCppClient(t *testing.T, baseURL string) *LlamaCppClient {
	t.Helper()
	return NewLlamaCppClient(LlamaCppConfig{
		BaseURL:      baseURL,
		DefaultModel: "test-model",
		MaxRetries:   1, // Fast failures in tests
	})
}

func TestLlamaCppClient_Type(t *testing.T) {
	t.Parallel()

	c := newTestLlamaCppClient(t, "http://127.0.0.1:8080")
	assert.Equal(t, BackendLlamaCpp, c.Type())
}

func TestLlamaCppClient_HealthCheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		handler   http.HandlerFunc
		wantErr   bool
		errSubstr string
	}{
		{
			name: "200 OK",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			},
			wantErr: false,
		},
		{
			name: "503 with status",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				json.NewEncoder(w).Encode(map[string]string{"status": "loading model"})
			},
			wantErr:   true,
			errSubstr: "loading model",
		},
		{
			name: "503 without json body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte("not json"))
			},
			wantErr:   true,
			errSubstr: "unexpected status",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			c := newTestLlamaCppClient(t, srv.URL)
			err := c.HealthCheck(context.Background())

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			} else {
				assert.NoError(t, err)
			}
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		t.Parallel()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := listener.Addr().(*net.TCPAddr).Port
		listener.Close()

		c := newTestLlamaCppClient(t, fmt.Sprintf("http://127.0.0.1:%d", port))
		err = c.HealthCheck(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not reachable")
	})
}

func TestLlamaCppClient_Chat(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "POST", r.Method)

		var req openAIChatRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.False(t, req.Stream)
		assert.Equal(t, "test-model", req.Model)
		assert.Len(t, req.Messages, 1)
		assert.Equal(t, "user", req.Messages[0].Role)

		resp := openAIChatResponse{
			Model:   "test-model",
			Created: 1700000000,
			Choices: []openAIChoice{
				{
					Index: 0,
					Message: openAIChatMsg{
						Role:    "assistant",
						Content: "Hello!",
					},
					FinishReason: "stop",
				},
			},
			Usage: openAIUsage{
				PromptTokens:     10,
				CompletionTokens: 5,
				TotalTokens:      15,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	msgs := []ollama.Message{{Role: "user", Content: "Hi"}}
	resp, err := c.Chat(context.Background(), "test-model", msgs)
	require.NoError(t, err)
	require.NotNil(t, resp)

	assert.Equal(t, "test-model", resp.Model)
	assert.Equal(t, "assistant", resp.Message.Role)
	assert.Equal(t, "Hello!", resp.Message.Content)
	assert.True(t, resp.Done)
	assert.Equal(t, "stop", resp.DoneReason)
	assert.Equal(t, 10, resp.PromptEvalCount)
	assert.Equal(t, 5, resp.EvalCount)
}

func TestLlamaCppClient_ChatWithOptions(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openAIChatRequest
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &req))

		// Verify options are passed through
		require.NotNil(t, req.Temperature)
		assert.InDelta(t, 0.7, *req.Temperature, 0.001)
		require.NotNil(t, req.TopP)
		assert.InDelta(t, 0.9, *req.TopP, 0.001)
		require.NotNil(t, req.MaxTokens)
		assert.Equal(t, 100, *req.MaxTokens)

		resp := openAIChatResponse{
			Model: "test-model",
			Choices: []openAIChoice{
				{Message: openAIChatMsg{Role: "assistant", Content: "OK"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	opts := &ollama.Options{
		Temperature: 0.7,
		TopP:        0.9,
		NumPredict:  100,
	}
	msgs := []ollama.Message{{Role: "user", Content: "test"}}
	resp, err := c.ChatWithOptions(context.Background(), "test-model", msgs, opts)
	require.NoError(t, err)
	assert.Equal(t, "OK", resp.Message.Content)
}

func TestLlamaCppClient_ChatWithFormat_JSON(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openAIChatRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))

		// The system message should have JSON instruction appended
		foundJSONInstruction := false
		for _, m := range req.Messages {
			if m.Role == "system" && containsSubstring(m.Content, "valid JSON only") {
				foundJSONInstruction = true
			}
		}
		assert.True(t, foundJSONInstruction, "expected JSON instruction in system message")

		resp := openAIChatResponse{
			Model: "test-model",
			Choices: []openAIChoice{
				{Message: openAIChatMsg{Role: "assistant", Content: `{"key":"value"}`}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	msgs := []ollama.Message{
		{Role: "system", Content: "You are helpful."},
		{Role: "user", Content: "Give me JSON"},
	}
	resp, err := c.ChatWithFormat(context.Background(), "test-model", msgs, nil, "json")
	require.NoError(t, err)
	assert.Contains(t, resp.Message.Content, "key")
}

func TestLlamaCppClient_Generate(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/completions", r.URL.Path)

		var req openAICompletionRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "test-model", req.Model)
		assert.Equal(t, "Once upon a time", req.Prompt)
		assert.False(t, req.Stream)

		resp := openAICompletionResponse{
			Model:   "test-model",
			Created: 1700000000,
			Choices: []openAICompletionChoice{
				{
					Index:        0,
					Text:         " there was a dragon",
					FinishReason: "stop",
				},
			},
			Usage: openAIUsage{PromptTokens: 5, CompletionTokens: 6, TotalTokens: 11},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	resp, err := c.Generate(context.Background(), ollama.GenerateRequest{
		Model:  "test-model",
		Prompt: "Once upon a time",
	})
	require.NoError(t, err)
	assert.Equal(t, " there was a dragon", resp.Response)
	assert.True(t, resp.Done)
	assert.Equal(t, 5, resp.PromptEvalCount)
	assert.Equal(t, 6, resp.EvalCount)
}

func TestLlamaCppClient_GenerateEmbedding(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/embeddings", r.URL.Path)

		var req openAIEmbeddingRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "test-model", req.Model)
		assert.Equal(t, "hello world", req.Input)

		resp := openAIEmbeddingResponse{
			Data: []openAIEmbedding{
				{Embedding: []float64{0.1, 0.2, 0.3}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	vec, err := c.GenerateEmbedding(context.Background(), "test-model", "hello world")
	require.NoError(t, err)
	assert.Equal(t, []float64{0.1, 0.2, 0.3}, vec)
}

func TestLlamaCppClient_GenerateEmbedding_Empty(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := openAIEmbeddingResponse{Data: nil}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	_, err := c.GenerateEmbedding(context.Background(), "test-model", "hello")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no embedding returned")
}

func TestLlamaCppClient_GetSetModel(t *testing.T) {
	t.Parallel()

	c := newTestLlamaCppClient(t, "http://127.0.0.1:8080")
	assert.Equal(t, "test-model", c.GetDefaultModel())

	// Concurrent set/get to exercise locking
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			c.SetModel(fmt.Sprintf("model-%d", n))
			_ = c.GetDefaultModel()
		}(i)
	}
	wg.Wait()

	// Model should be one of the values we set
	model := c.GetDefaultModel()
	assert.NotEmpty(t, model)
}

func TestLlamaCppClient_ModelExists(t *testing.T) {
	t.Parallel()

	t.Run("found", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			resp := openAIModelList{
				Data: []openAIModel{
					{ID: "llama3"},
					{ID: "codellama"},
				},
			}
			json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		c := newTestLlamaCppClient(t, srv.URL)
		assert.True(t, c.ModelExists(context.Background(), "llama3"))
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			resp := openAIModelList{
				Data: []openAIModel{
					{ID: "llama3"},
				},
			}
			json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		c := newTestLlamaCppClient(t, srv.URL)
		// "nonexistent" is not in the list and is not the default model
		c.SetModel("different-default")
		assert.False(t, c.ModelExists(context.Background(), "nonexistent"))
	})

	t.Run("default model with models available", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			resp := openAIModelList{
				Data: []openAIModel{{ID: "some-model"}},
			}
			json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		c := newTestLlamaCppClient(t, srv.URL)
		// The default model "test-model" is not in list, but models > 0 and
		// we're asking for the default, so it should return true.
		assert.True(t, c.ModelExists(context.Background(), "test-model"))
	})
}

func TestLlamaCppClient_ChatStream(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)

		var req openAIChatRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.True(t, req.Stream)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		chunks := []string{
			`data: {"choices":[{"delta":{"content":"Hello"}}],"model":"test-model"}`,
			`data: {"choices":[{"delta":{"content":" world"}}],"model":"test-model"}`,
			`data: [DONE]`,
		}

		flusher, _ := w.(http.Flusher)
		for _, chunk := range chunks {
			fmt.Fprintln(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	var collected []string
	err := c.ChatStream(context.Background(), "test-model", []ollama.Message{
		{Role: "user", Content: "Hi"},
	}, func(chunk ollama.StreamChunk) {
		if chunk.Content != "" {
			collected = append(collected, chunk.Content)
		}
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"Hello", " world"}, collected)
}

func TestLlamaCppClient_ChatStream_Done(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}],"model":"m"}`)
		fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	var doneCount int
	err := c.ChatStream(context.Background(), "m", []ollama.Message{
		{Role: "user", Content: "test"},
	}, func(chunk ollama.StreamChunk) {
		if chunk.Done {
			doneCount++
		}
	})
	require.NoError(t, err)
	// One from finish_reason=stop, one from [DONE]
	assert.Equal(t, 2, doneCount)
}

func TestLlamaCppClient_ListModels(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, "GET", r.Method)

		resp := openAIModelList{
			Data: []openAIModel{
				{ID: "llama3", Created: 1700000000},
				{ID: "codellama", Created: 1700000001},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	models, err := c.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 2)
	assert.Equal(t, "llama3", models[0].Name)
	assert.Equal(t, "codellama", models[1].Name)
}

func TestLlamaCppClient_ListRunningModels(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/slots", r.URL.Path)

		slots := []llamaCppSlot{
			{ID: 0, Model: "llama3", State: 1},
			{ID: 1, Model: "llama3", State: 0}, // duplicate
			{ID: 2, Model: "codellama", State: 1},
		}
		json.NewEncoder(w).Encode(slots)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	models, err := c.ListRunningModels(context.Background())
	require.NoError(t, err)
	// Should be deduplicated
	require.Len(t, models, 2)
	assert.Equal(t, "llama3", models[0].Name)
	assert.Equal(t, "codellama", models[1].Name)
}

func TestLlamaCppClient_ListRunningModels_Unreachable(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	c := newTestLlamaCppClient(t, fmt.Sprintf("http://127.0.0.1:%d", port))
	// Should return nil, nil gracefully
	models, err := c.ListRunningModels(context.Background())
	assert.NoError(t, err)
	assert.Nil(t, models)
}

func TestLlamaCppClient_UnloadModel(t *testing.T) {
	t.Parallel()

	c := newTestLlamaCppClient(t, "http://127.0.0.1:8080")
	err := c.UnloadModel(context.Background(), "some-model")
	require.Error(t, err)

	var be *BackendError
	require.True(t, errors.As(err, &be))
	assert.Equal(t, BackendLlamaCpp, be.Backend)
	assert.Contains(t, be.Message, "not supported")
}

func TestLlamaCppClient_DefaultModel(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openAIChatRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		// When empty model is passed, default should be used
		assert.Equal(t, "test-model", req.Model)

		resp := openAIChatResponse{
			Model: "test-model",
			Choices: []openAIChoice{
				{Message: openAIChatMsg{Role: "assistant", Content: "ok"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestLlamaCppClient(t, srv.URL)
	// Pass empty model string - should use default
	resp, err := c.Chat(context.Background(), "", []ollama.Message{{Role: "user", Content: "hi"}})
	require.NoError(t, err)
	assert.Equal(t, "test-model", resp.Model)
}

func TestLlamaCppClient_NewDefaults(t *testing.T) {
	t.Parallel()

	c := NewLlamaCppClient(LlamaCppConfig{})
	assert.Equal(t, "http://127.0.0.1:8080", c.config.BaseURL)
	assert.Equal(t, "default", c.GetDefaultModel())
	assert.Equal(t, 3, c.config.MaxRetries)
}

// containsSubstring is a helper used in assertions.
func containsSubstring(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
