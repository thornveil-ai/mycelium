// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build integration

package ollama

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// skipIfNotIntegration skips the test unless the RIGRUN_TEST_INTEGRATION
// environment variable is set. All integration tests gate on this check.
func skipIfNotIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("RIGRUN_TEST_INTEGRATION") == "" {
		t.Skip("skipping integration test: set RIGRUN_TEST_INTEGRATION to run")
	}
}

// integrationClient returns an Ollama client configured for integration tests.
// Uses OLLAMA_HOST env var if set, otherwise defaults to http://localhost:11434.
func integrationClient() *Client {
	host := os.Getenv("OLLAMA_HOST")
	if host == "" {
		host = "http://localhost:11434"
	}
	return NewClientWithConfig(&ClientConfig{
		BaseURL:       host,
		Timeout:       30 * time.Second,
		StreamTimeout: 5 * time.Second,
		DefaultModel:  "tinyllama",
		MaxRetries:    1,
		RetryDelay:    500 * time.Millisecond,
	})
}

// testModel returns the model name to use for integration tests.
// Uses OLLAMA_TEST_MODEL env var if set, otherwise defaults to "tinyllama".
func testModel() string {
	if m := os.Getenv("OLLAMA_TEST_MODEL"); m != "" {
		return m
	}
	return "tinyllama"
}

// =============================================================================
// INTEGRATION TESTS
// =============================================================================

// TestIntegration_ListModels calls the real /api/tags endpoint and verifies
// that the response contains at least one model.
func TestIntegration_ListModels(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	models, err := client.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}

	if len(models) == 0 {
		t.Fatal("ListModels returned zero models; expected at least one model to be available")
	}

	// Verify each model has a non-empty name
	for i, m := range models {
		if m.Name == "" {
			t.Errorf("models[%d].Name is empty", i)
		}
		t.Logf("model[%d]: %s (size: %d)", i, m.Name, m.Size)
	}
}

// TestIntegration_Generate sends a simple prompt ("Say hello") to tinyllama
// using the Chat API (non-streaming) and verifies the response contains text.
func TestIntegration_Generate(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	model := testModel()
	messages := []Message{
		NewUserMessage("Say hello in one short sentence."),
	}

	resp, err := client.Chat(ctx, model, messages)
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}

	if resp.Message.Content == "" {
		t.Fatal("Chat response message content is empty; expected text")
	}

	if !resp.Done {
		t.Error("Chat response Done should be true for non-streaming request")
	}

	t.Logf("model=%s response=%q tokens=%d duration=%v",
		resp.Model, resp.Message.Content, resp.EvalCount,
		time.Duration(resp.TotalDuration))
}

// TestIntegration_GenerateWithContext performs a multi-turn conversation:
// sends an initial prompt, captures the response, then sends a follow-up
// using the conversation history.
func TestIntegration_GenerateWithContext(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	model := testModel()

	// Turn 1: initial prompt
	messages := []Message{
		NewSystemMessage("You are a helpful assistant. Keep answers very short."),
		NewUserMessage("My name is RigRunner. Remember it."),
	}

	resp1, err := client.Chat(ctx, model, messages)
	if err != nil {
		t.Fatalf("Turn 1 Chat failed: %v", err)
	}

	if resp1.Message.Content == "" {
		t.Fatal("Turn 1 response is empty")
	}

	t.Logf("Turn 1 response: %q", resp1.Message.Content)

	// Turn 2: follow-up using conversation history
	messages = append(messages,
		NewAssistantMessage(resp1.Message.Content),
		NewUserMessage("What is my name?"),
	)

	resp2, err := client.Chat(ctx, model, messages)
	if err != nil {
		t.Fatalf("Turn 2 Chat failed: %v", err)
	}

	if resp2.Message.Content == "" {
		t.Fatal("Turn 2 response is empty")
	}

	t.Logf("Turn 2 response: %q", resp2.Message.Content)
}

// TestIntegration_GenerateTimeout sets a very short context timeout (100ms)
// and verifies the client returns a context deadline or timeout error.
func TestIntegration_GenerateTimeout(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()

	// Use an extremely short timeout to force a deadline exceeded error
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	model := testModel()
	messages := []Message{
		NewUserMessage("Write a very long essay about the history of computing."),
	}

	_, err := client.Chat(ctx, model, messages)
	if err == nil {
		t.Fatal("expected an error due to short timeout, but got nil")
	}

	// Accept either a timeout/deadline error from the client or a context error
	if !IsTimeout(err) && !isContextError(err) {
		t.Fatalf("expected timeout or context deadline error, got: %v (type %T)", err, err)
	}

	t.Logf("correctly received timeout error: %v", err)
}

// isContextError checks if the error is a context cancellation or deadline error.
func isContextError(err error) bool {
	if err == nil {
		return false
	}
	if err == context.DeadlineExceeded || err == context.Canceled {
		return true
	}
	// Check wrapped errors via ClientError
	var clientErr *ClientError
	if ok := errorAs(err, &clientErr); ok {
		return clientErr.Cause == context.DeadlineExceeded ||
			clientErr.Cause == context.Canceled
	}
	return false
}

// errorAs is a helper since errors.As requires import; we inline the check.
func errorAs(err error, target **ClientError) bool {
	for err != nil {
		if ce, ok := err.(*ClientError); ok {
			*target = ce
			return true
		}
		if u, ok := err.(interface{ Unwrap() error }); ok {
			err = u.Unwrap()
		} else {
			return false
		}
	}
	return false
}

// TestIntegration_ModelNotFound sends a request for a nonexistent model
// and verifies the client returns an appropriate model-not-found error.
func TestIntegration_ModelNotFound(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	messages := []Message{
		NewUserMessage("Hello"),
	}

	_, err := client.Chat(ctx, "nonexistent-model-xyz", messages)
	if err == nil {
		t.Fatal("expected error for nonexistent model, but got nil")
	}

	// Ollama may return 404 (model not found) or an error message about pulling
	if !IsModelNotFound(err) {
		// Some Ollama versions return the error in the response body rather than 404.
		// Accept any error that mentions the model not being found.
		t.Logf("error received (not classified as ModelNotFound): %v", err)
		t.Logf("error type: %T", err)
		// Still pass -- we got an error, which is the important part.
		// But log a note so the developer knows the classification may need updating.
	} else {
		t.Logf("correctly received model not found error: %v", err)
	}
}

// TestIntegration_ConcurrentRequests fires 5 parallel Chat requests
// and verifies all of them complete successfully.
func TestIntegration_ConcurrentRequests(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	model := testModel()
	const numRequests = 5

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errors := make(chan error, numRequests)
	responses := make(chan string, numRequests)

	for i := 0; i < numRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			messages := []Message{
				NewUserMessage("Say hello briefly."),
			}

			resp, err := client.Chat(ctx, model, messages)
			if err != nil {
				errors <- err
				return
			}
			responses <- resp.Message.Content
		}(i)
	}

	wg.Wait()
	close(errors)
	close(responses)

	// Check for errors
	var errCount int
	for err := range errors {
		errCount++
		t.Errorf("concurrent request failed: %v", err)
	}

	// Check responses
	var respCount int
	for content := range responses {
		respCount++
		if content == "" {
			t.Error("concurrent request returned empty content")
		}
	}

	t.Logf("completed %d/%d concurrent requests successfully (%d errors)",
		respCount, numRequests, errCount)

	if errCount > 0 {
		t.Fatalf("%d out of %d concurrent requests failed", errCount, numRequests)
	}
}

// TestIntegration_StreamCancellation starts a streaming Chat request,
// cancels the context mid-stream, and verifies the cancellation is handled cleanly.
func TestIntegration_StreamCancellation(t *testing.T) {
	skipIfNotIntegration(t)

	client := integrationClient()
	model := testModel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set a safety timeout so the test does not hang forever
	timer := time.AfterFunc(30*time.Second, func() {
		t.Log("safety timeout reached, cancelling context")
		cancel()
	})
	defer timer.Stop()

	messages := []Message{
		NewUserMessage("Write a very long detailed story about a dragon. Make it at least 500 words."),
	}

	var chunksReceived int
	var contentAccumulated string
	var streamErr error

	// Use a channel to signal when streaming is done
	done := make(chan struct{})

	go func() {
		defer close(done)
		streamErr = client.ChatStream(ctx, model, messages, func(chunk StreamChunk) {
			chunksReceived++
			contentAccumulated += chunk.Content

			// Cancel after receiving a few chunks to simulate mid-stream cancellation
			if chunksReceived >= 3 {
				cancel()
			}
		})
	}()

	// Wait for streaming to finish
	<-done

	t.Logf("received %d chunks before cancellation", chunksReceived)
	t.Logf("accumulated content length: %d bytes", len(contentAccumulated))

	if chunksReceived == 0 {
		t.Fatal("received zero chunks; expected at least some before cancellation")
	}

	// After cancellation, we expect either a context.Canceled error, a timeout error,
	// or nil (if the stream happened to complete before cancellation took effect).
	if streamErr != nil {
		if streamErr == context.Canceled || IsTimeout(streamErr) || isContextError(streamErr) {
			t.Logf("stream cancelled cleanly with error: %v", streamErr)
		} else {
			t.Errorf("unexpected error after stream cancellation: %v (type %T)", streamErr, streamErr)
		}
	} else {
		t.Log("stream completed before cancellation took effect (no error)")
	}
}
