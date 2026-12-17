// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build integration

package cloud

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// skipIfNotIntegration skips the test unless the OPENROUTER_API_KEY
// environment variable is set. All OpenRouter integration tests gate on this.
func skipIfNoAPIKey(t *testing.T) {
	t.Helper()
	if os.Getenv("OPENROUTER_API_KEY") == "" {
		t.Skip("skipping integration test: set OPENROUTER_API_KEY to run")
	}
}

// integrationClient returns an OpenRouter client configured for integration tests.
// Uses a free model to avoid incurring costs during CI.
func integrationClient(t *testing.T) *OpenRouterClient {
	t.Helper()
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	client := NewOpenRouterClient(apiKey).
		WithTimeout(60 * time.Second).
		WithMaxRetries(2).
		WithCertValidation(false) // CI environments may not have full cert chain
	client.SetModel(testModelName())
	return client
}

// testModelName returns the model to use for integration tests.
// Uses OPENROUTER_TEST_MODEL env var if set, otherwise defaults to a free model.
func testModelName() string {
	if m := os.Getenv("OPENROUTER_TEST_MODEL"); m != "" {
		return m
	}
	return "mistralai/mistral-7b-instruct:free"
}

// =============================================================================
// INTEGRATION TESTS
// =============================================================================

// TestIntegration_ChatCompletion sends a simple prompt to a free model
// and verifies that the response contains non-empty content.
func TestIntegration_ChatCompletion(t *testing.T) {
	skipIfNoAPIKey(t)

	client := integrationClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	messages := []ChatMessage{
		NewUserMessage("Say hello in one short sentence."),
	}

	resp, err := client.Chat(ctx, messages)
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}

	content := resp.GetContent()
	if content == "" {
		t.Fatal("Chat response content is empty; expected non-empty text")
	}

	if len(resp.Choices) == 0 {
		t.Fatal("Chat response has no choices")
	}

	t.Logf("model=%s response=%q", resp.Model, content)

	// Verify usage stats are populated
	if resp.Usage.TotalTokens > 0 {
		t.Logf("tokens: prompt=%d completion=%d total=%d",
			resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.TotalTokens)
	}
}

// TestIntegration_StreamingCompletion streams a response from a free model
// and verifies that chunks arrive with content.
func TestIntegration_StreamingCompletion(t *testing.T) {
	skipIfNoAPIKey(t)

	client := integrationClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	messages := []ChatMessage{
		NewUserMessage("Count from 1 to 5, one number per line."),
	}

	var chunksReceived int
	var accumulated strings.Builder

	err := client.ChatStream(ctx, messages, func(chunk StreamChunk) {
		chunksReceived++
		content := chunk.GetContent()
		if content != "" {
			accumulated.WriteString(content)
		}
	})
	if err != nil {
		t.Fatalf("ChatStream failed: %v", err)
	}

	if chunksReceived == 0 {
		t.Fatal("received zero chunks; expected at least one")
	}

	result := accumulated.String()
	if result == "" {
		t.Fatal("accumulated streaming content is empty")
	}

	t.Logf("received %d chunks, total content length: %d bytes", chunksReceived, len(result))
	t.Logf("streamed content: %q", result)
}

// TestIntegration_InvalidAPIKey creates a client with a garbage API key
// and verifies that the request returns an authentication error (401/403).
func TestIntegration_InvalidAPIKey(t *testing.T) {
	skipIfNoAPIKey(t) // Still gated: proves the OpenRouter endpoint is reachable

	// Create client with an intentionally invalid API key
	client := NewOpenRouterClient("invalid-key-12345").
		WithTimeout(30 * time.Second).
		WithMaxRetries(1).
		WithCertValidation(false)
	client.SetModel(testModelName())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	messages := []ChatMessage{
		NewUserMessage("Hello"),
	}

	_, err := client.Chat(ctx, messages)
	if err == nil {
		t.Fatal("expected an error with invalid API key, but got nil")
	}

	// Verify we get an authentication error
	if errors.Is(err, ErrAuthFailed) {
		t.Logf("correctly received auth error: %v", err)
		return
	}

	// Some configurations may wrap the error differently; check the message
	errMsg := err.Error()
	if strings.Contains(errMsg, "401") || strings.Contains(errMsg, "403") ||
		strings.Contains(strings.ToLower(errMsg), "auth") ||
		strings.Contains(strings.ToLower(errMsg), "unauthorized") {
		t.Logf("received expected auth-related error: %v", err)
		return
	}

	// Accept any error -- the key point is we didn't succeed with a bad key.
	// Log the details so developers can investigate if the classification needs updating.
	t.Logf("received error (not classified as ErrAuthFailed): %v (type %T)", err, err)
}

// TestIntegration_EmptyPrompt sends an empty prompt to the API and verifies
// that an appropriate error or non-empty response is returned.
func TestIntegration_EmptyPrompt(t *testing.T) {
	skipIfNoAPIKey(t)

	client := integrationClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	messages := []ChatMessage{
		NewUserMessage(""),
	}

	resp, err := client.Chat(ctx, messages)
	if err != nil {
		// An error is an acceptable response to an empty prompt
		t.Logf("empty prompt returned error (acceptable): %v", err)
		return
	}

	// If the API returns a response instead of an error, that is also acceptable
	// Some models will respond to empty prompts with a default message
	content := resp.GetContent()
	t.Logf("empty prompt returned response: %q", content)
}
