// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package ollama

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// =============================================================================
// NETWORK FAILURE TESTS (TRL 5)
//
// These tests verify that the Ollama client handles network-level failures
// gracefully: no panics, no hangs, errors returned cleanly.
// All tests use net/http/httptest -- no integration build tag required.
// =============================================================================

// TestOllama_ConnectionClosed verifies the client handles a server that closes
// the connection after sending a partial HTTP response.
func TestOllama_ConnectionClosed(t *testing.T) {
	// Create a server that sends partial response headers then closes
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Hijack the connection so we can close it abruptly
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("server does not support hijacking")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatalf("hijack failed: %v", err)
			return
		}
		// Write a partial HTTP response then slam the connection shut
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n{\"model\":")
		buf.Flush()
		conn.Close()
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Non-streaming Chat should return an error, not panic
	_, err := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	if err == nil {
		t.Fatal("expected error from connection closed mid-response, got nil")
	}
	t.Logf("got expected error: %v", err)
}

// TestOllama_SlowResponse verifies the client respects its timeout when the
// server is extremely slow. Server delays 5s per response, client has 2s timeout.
func TestOllama_SlowResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Delay longer than the client timeout
		time.Sleep(5 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"model":"test","message":{"role":"assistant","content":"late"},"done":true}`)
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL:    server.URL,
		Timeout:    2 * time.Second,
		MaxRetries: 1, // 1 total attempt, no retries — tests single-request timeout
	})

	ctx := context.Background()

	start := time.Now()
	_, err := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}

	// Should have timed out well before the 5s server delay
	if elapsed > 4*time.Second {
		t.Errorf("client took %v, expected timeout around 2s", elapsed)
	}

	t.Logf("timed out after %v with error: %v", elapsed, err)
}

// TestOllama_MalformedJSON verifies that the client handles invalid JSON
// from the server without panicking.
func TestOllama_MalformedJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Intentionally invalid JSON
		fmt.Fprint(w, `{"model": "test", "message": {BROKEN JSON HERE}}`)
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx := context.Background()

	_, err := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	if err == nil {
		t.Fatal("expected error from malformed JSON, got nil")
	}

	// Verify it is an invalid response error
	var clientErr *ClientError
	if ok := isClientError(err, &clientErr); ok {
		if clientErr.Type != ErrTypeInvalidResponse {
			t.Errorf("expected ErrTypeInvalidResponse, got %v", clientErr.Type)
		}
	}

	t.Logf("got expected error: %v", err)
}

// TestOllama_EmptyResponse verifies the client handles a 200 OK with an
// empty body gracefully.
func TestOllama_EmptyResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Write nothing -- empty body
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx := context.Background()

	_, err := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	if err == nil {
		t.Fatal("expected error from empty response body, got nil")
	}
	t.Logf("got expected error: %v", err)
}

// TestOllama_HTTP500 verifies that server errors are propagated to the caller.
func TestOllama_HTTP500(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":"internal server error"}`)
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx := context.Background()

	// Test Chat endpoint
	_, err := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	if err == nil {
		t.Fatal("expected error from HTTP 500, got nil")
	}
	t.Logf("Chat error: %v", err)

	// Test ListModels endpoint
	_, err = client.ListModels(ctx)
	if err == nil {
		t.Fatal("expected error from HTTP 500 on ListModels, got nil")
	}
	t.Logf("ListModels error: %v", err)

	// Test CheckRunning endpoint -- 500 should not be treated as "running"
	err = client.CheckRunning(ctx)
	if err == nil {
		t.Fatal("expected error from HTTP 500 on CheckRunning, got nil")
	}
	t.Logf("CheckRunning error: %v", err)
}

// TestOllama_ConnectionRefused verifies the client handles connection refused
// (no listener on the target port) with a clean error.
func TestOllama_ConnectionRefused(t *testing.T) {
	// Find a port that is definitely not listening by binding and immediately closing
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to find free port: %v", err)
	}
	addr := listener.Addr().String()
	listener.Close() // Now nothing is listening on this port

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: "http://" + addr,
		Timeout: 3 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Chat should fail with connection error
	_, chatErr := client.Chat(ctx, "test-model", []Message{NewUserMessage("hello")})
	if chatErr == nil {
		t.Fatal("expected connection refused error from Chat, got nil")
	}
	t.Logf("Chat connection refused: %v", chatErr)

	// CheckRunning should report not running
	runErr := client.CheckRunning(ctx)
	if runErr == nil {
		t.Fatal("expected error from CheckRunning with no server, got nil")
	}
	t.Logf("CheckRunning error: %v", runErr)

	// Streaming should also fail cleanly
	streamErr := client.ChatStream(ctx, "test-model", []Message{NewUserMessage("hello")}, func(chunk StreamChunk) {
		t.Error("callback should never be called on connection refused")
	})
	if streamErr == nil {
		t.Fatal("expected error from ChatStream with no server, got nil")
	}
	t.Logf("ChatStream error: %v", streamErr)
}

// TestOllama_PartialStreamJSON verifies the client handles a stream where
// the server sends valid JSON for 3 chunks then garbage data.
func TestOllama_PartialStreamJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("server does not support flushing")
			return
		}

		// Send 3 valid NDJSON chunks
		for i := 0; i < 3; i++ {
			chunk := fmt.Sprintf(`{"model":"test","message":{"role":"assistant","content":"word%d "},"done":false}`, i)
			fmt.Fprintln(w, chunk)
			flusher.Flush()
		}

		// Send garbage data
		fmt.Fprintln(w, `THIS IS NOT VALID JSON AT ALL!!!`)
		flusher.Flush()

		// Send a done signal (valid JSON) to ensure the stream terminates
		fmt.Fprintln(w, `{"model":"test","message":{"role":"assistant","content":""},"done":true}`)
		flusher.Flush()
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL:       server.URL,
		Timeout:       5 * time.Second,
		StreamTimeout: 5 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var receivedChunks []string
	err := client.ChatStream(ctx, "test-model", []Message{NewUserMessage("hello")}, func(chunk StreamChunk) {
		if chunk.Content != "" {
			receivedChunks = append(receivedChunks, chunk.Content)
		}
	})

	// The stream reader skips malformed JSON lines (returns nil, nil from readChunk),
	// so the stream should complete without error when it hits the done chunk.
	if err != nil {
		t.Logf("stream returned error (acceptable): %v", err)
	}

	// We should have received the 3 valid chunks
	if len(receivedChunks) < 3 {
		t.Errorf("expected at least 3 valid chunks, got %d: %v", len(receivedChunks), receivedChunks)
	}

	// Verify the valid content was received
	combined := strings.Join(receivedChunks, "")
	if !strings.Contains(combined, "word0") || !strings.Contains(combined, "word1") || !strings.Contains(combined, "word2") {
		t.Errorf("missing expected content in received chunks: %q", combined)
	}

	t.Logf("received %d chunks, content: %q", len(receivedChunks), combined)
}

// =============================================================================
// HELPER FUNCTIONS
// =============================================================================

// isClientError attempts to unwrap err as a *ClientError and stores it in target.
// Returns true if successful.
func isClientError(err error, target **ClientError) bool {
	if err == nil {
		return false
	}
	ce, ok := err.(*ClientError)
	if ok {
		*target = ce
		return true
	}
	return false
}
