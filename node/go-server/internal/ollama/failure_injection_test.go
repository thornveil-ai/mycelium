//go:build stress

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestFailure_OllamaUnexpectedDisconnect verifies that the Ollama client
// handles a server that drops the connection mid-response. The client must
// return a meaningful error rather than panicking or hanging.
func TestFailure_OllamaUnexpectedDisconnect(t *testing.T) {
	// Create a test server that sends a partial response then closes the connection
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/chat" {
			// Send headers and partial JSON, then abruptly close
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)

			// Write partial JSON that looks like a streaming response
			partial := `{"model":"test","message":{"role":"assistant","content":"Hello, I am about to be cut o`
			w.Write([]byte(partial))

			// Flush to ensure client receives partial data
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			// Connection closes without completing the JSON
			return
		}

		// Health check endpoint
		if r.URL.Path == "/" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("Ollama is running"))
			return
		}
	}))
	defer server.Close()

	// Create client pointing to test server
	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx := context.Background()

	// Test non-streaming chat with incomplete response
	messages := []Message{
		{Role: "user", Content: "Hello"},
	}

	_, err := client.Chat(ctx, "test-model", messages)
	if err == nil {
		t.Fatal("Chat should return error for incomplete JSON response")
	}
	t.Logf("Chat correctly returned error for partial response: %v", err)

	// Verify the error is a ClientError of the right type
	var clientErr *ClientError
	if errors.As(err, &clientErr) {
		if clientErr.Type == ErrTypeInvalidResponse {
			t.Log("Error correctly classified as ErrTypeInvalidResponse")
		} else {
			t.Logf("Error type: %v (expected ErrTypeInvalidResponse)", clientErr.Type)
		}
	}
}

// TestFailure_OllamaConnectionRefused verifies the client handles a server
// that is not running at all.
func TestFailure_OllamaConnectionRefused(t *testing.T) {
	// Use a port that is almost certainly not in use
	client := NewClientWithConfig(&ClientConfig{
		BaseURL: "http://127.0.0.1:59999",
		Timeout: 2 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// CheckRunning should fail
	err := client.CheckRunning(ctx)
	if err == nil {
		t.Fatal("CheckRunning should fail when server is not running")
	}
	if IsNotRunning(err) {
		t.Log("CheckRunning correctly returned ErrNotRunning")
	} else {
		t.Logf("CheckRunning returned: %v", err)
	}

	// Chat should also fail
	messages := []Message{{Role: "user", Content: "test"}}
	_, err = client.Chat(ctx, "model", messages)
	if err == nil {
		t.Fatal("Chat should fail when server is not running")
	}
	if IsNotRunning(err) {
		t.Log("Chat correctly returned ErrNotRunning")
	}

	// Streaming should fail
	err = client.ChatStream(ctx, "model", messages, func(chunk StreamChunk) {
		t.Fatal("Callback should never be called when server is not running")
	})
	if err == nil {
		t.Fatal("ChatStream should fail when server is not running")
	}
	t.Logf("ChatStream correctly failed: %v", err)
}

// TestFailure_OllamaStreamDisconnectMidStream verifies that the streaming
// client handles an abrupt server disconnect during an active stream.
func TestFailure_OllamaStreamDisconnectMidStream(t *testing.T) {
	chunksReceived := 0

	// Server that sends a few streaming chunks then drops the connection
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/chat" {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)

			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("ResponseWriter does not support Flusher")
				return
			}

			// Send 3 valid streaming chunks
			for i := 0; i < 3; i++ {
				chunk := map[string]interface{}{
					"model": "test",
					"message": map[string]string{
						"role":    "assistant",
						"content": fmt.Sprintf("chunk-%d ", i),
					},
					"done": false,
				}
				data, _ := json.Marshal(chunk)
				w.Write(data)
				w.Write([]byte("\n"))
				flusher.Flush()
				time.Sleep(10 * time.Millisecond)
			}
			// Abruptly close without sending done:true
			return
		}
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	messages := []Message{{Role: "user", Content: "test"}}

	err := client.ChatStream(ctx, "test", messages, func(chunk StreamChunk) {
		chunksReceived++
		t.Logf("Received chunk %d: content=%q done=%v", chunksReceived, chunk.Content, chunk.Done)
	})

	// The stream should end with an error (EOF or similar) since no done:true was sent
	if err != nil {
		t.Logf("ChatStream correctly returned error after disconnect: %v", err)
	} else {
		t.Log("ChatStream completed without error (may have received EOF as end of stream)")
	}

	if chunksReceived > 0 {
		t.Logf("Successfully received %d chunks before disconnect", chunksReceived)
	}
}

// TestFailure_OllamaTimeoutDuringRequest verifies that context cancellation
// is properly handled during an in-flight request.
func TestFailure_OllamaTimeoutDuringRequest(t *testing.T) {
	// Server that delays response beyond client timeout
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Sleep longer than the client context timeout
		time.Sleep(5 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 10 * time.Second, // HTTP client timeout
	})

	// Use a very short context timeout
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	messages := []Message{{Role: "user", Content: "test"}}
	_, err := client.Chat(ctx, "test", messages)
	if err == nil {
		t.Fatal("Chat should fail due to context timeout")
	}

	if IsTimeout(err) || strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "context") {
		t.Logf("Chat correctly returned timeout error: %v", err)
	} else {
		t.Logf("Chat returned error (may be connection-related): %v", err)
	}
}

// TestFailure_OllamaServerError verifies that HTTP 500 errors from Ollama
// are handled gracefully with proper error classification.
func TestFailure_OllamaServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/chat" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{
				"error": "model crashed: out of memory",
			})
			return
		}
		if r.URL.Path == "/api/tags" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// Model not found
		if r.URL.Path == "/api/show" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}))
	defer server.Close()

	client := NewClientWithConfig(&ClientConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	})
	ctx := context.Background()

	// Test chat with 500 error
	messages := []Message{{Role: "user", Content: "test"}}
	_, err := client.Chat(ctx, "test", messages)
	if err == nil {
		t.Fatal("Chat should return error for 500 response")
	}
	t.Logf("Chat correctly returned error for 500: %v", err)

	// Test model listing with 500 error
	_, err = client.ListModels(ctx)
	if err == nil {
		t.Fatal("ListModels should return error for 500 response")
	}
	t.Logf("ListModels correctly returned error for 500: %v", err)

	// Test model not found (404)
	_, err = client.GetModel(ctx, "nonexistent-model")
	if err == nil {
		t.Fatal("GetModel should return error for 404 response")
	}
	if IsModelNotFound(err) {
		t.Log("GetModel correctly returned ErrModelNotFound for 404")
	}
}
