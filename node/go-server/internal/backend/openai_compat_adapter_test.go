// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
)

func TestOpenAICompatClient_Type(t *testing.T) {
	c := NewOpenAICompatClient(LlamaCppConfig{BaseURL: "http://127.0.0.1:1"})
	if got := c.Type(); got != BackendOpenAICompat {
		t.Fatalf("Type() = %q, want %q", got, BackendOpenAICompat)
	}
}

func TestOpenAICompatClient_IgnoresLlamaCppOnlyFields(t *testing.T) {
	c := NewOpenAICompatClient(LlamaCppConfig{
		BaseURL:   "http://127.0.0.1:1",
		ModelsDir: "/should/be/ignored",
		MaxModels: 99,
	})
	if c.config.ModelsDir != "" {
		t.Errorf("ModelsDir should be cleared on openai-compat client, got %q", c.config.ModelsDir)
	}
	if c.config.MaxModels != 0 {
		t.Errorf("MaxModels should be cleared on openai-compat client, got %d", c.config.MaxModels)
	}
}

func TestOpenAICompatClient_DefaultsAppliedFromLlamaCpp(t *testing.T) {
	c := NewOpenAICompatClient(LlamaCppConfig{})
	if c.config.BaseURL == "" {
		t.Fatal("BaseURL default should have been applied")
	}
}

func TestFactory_NewOpenAICompat(t *testing.T) {
	be, err := New(Config{
		Type:    BackendOpenAICompat,
		BaseURL: "http://127.0.0.1:1",
	})
	if err != nil {
		t.Fatalf("factory.New: %v", err)
	}
	if be.Type() != BackendOpenAICompat {
		t.Fatalf("Type() = %q, want %q", be.Type(), BackendOpenAICompat)
	}
}

// TestOpenAICompatClient_HealthCheck spins up a minimal /health server
// and verifies the client probes it correctly.
func TestOpenAICompatClient_HealthCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	c := NewOpenAICompatClient(LlamaCppConfig{
		BaseURL: srv.URL,
		Timeout: 2 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.HealthCheck(ctx); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
}

// TestOpenAICompatClient_ChatRoundTrip verifies the client emits a
// well-formed OpenAI chat-completion request and parses the response.
func TestOpenAICompatClient_ChatRoundTrip(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "chat/completions") {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "chatcmpl-test",
			"object": "chat.completion",
			"created": 1735689600,
			"model": "test-model",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "hello back"},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}
		}`))
	}))
	defer srv.Close()

	c := NewOpenAICompatClient(LlamaCppConfig{
		BaseURL:      srv.URL,
		DefaultModel: "test-model",
		Timeout:      2 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := c.Chat(ctx, "test-model", []ollama.Message{
		{Role: "user", Content: "hello"},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp == nil {
		t.Fatal("response is nil")
	}
	if resp.Message.Content != "hello back" {
		t.Errorf("Message.Content = %q, want %q", resp.Message.Content, "hello back")
	}
	if !strings.Contains(capturedBody, `"role":"user"`) {
		t.Errorf("captured request body missing user role: %s", capturedBody)
	}

	// Sanity: the captured body parses as JSON.
	var probe map[string]any
	if err := json.Unmarshal([]byte(capturedBody), &probe); err != nil {
		t.Errorf("captured body is not valid JSON: %v", err)
	}
}
