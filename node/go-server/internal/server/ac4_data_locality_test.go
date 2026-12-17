// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//
// AC-4 Data Locality Integration Tests
// Per NIST SP 800-53 AC-4: Information Flow Enforcement
//
// These tests verify that CUI/Secret/TopSecret data NEVER reaches cloud
// endpoints, and that paranoid mode blocks all cloud model aliases.

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/cloud"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// TestAC4_CUI_DataNeverReachesCloud
//
// Verifies that requests with CUI, SECRET, or TOP_SECRET classification
// headers are NEVER forwarded to the cloud endpoint. A fake cloud server
// records all incoming requests and fails the test if any arrive.
// =============================================================================

func TestAC4_CUI_DataNeverReachesCloud(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	// -------------------------------------------------------------------------
	// 1. Create a fake cloud server that records requests and fails if hit
	// -------------------------------------------------------------------------
	var cloudHits atomic.Int32
	var cloudBodies []string
	var cloudMu sync.Mutex

	fakeCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		cloudMu.Lock()
		cloudBodies = append(cloudBodies, string(body))
		cloudMu.Unlock()

		// Return a valid OpenAI-format response so the server doesn't error
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"choices": []map[string]interface{}{
				{
					"index": 0,
					"message": map[string]string{
						"role":    "assistant",
						"content": "CLOUD RESPONSE - THIS SHOULD NEVER BE SEEN FOR CUI",
					},
					"finish_reason": "stop",
				},
			},
		})
	}))
	defer fakeCloud.Close()

	// -------------------------------------------------------------------------
	// 2. Create a mock Ollama server (local) that returns a simple response
	// -------------------------------------------------------------------------
	var localHits atomic.Int32

	mockOllama := mockOllamaServer(t, func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		defaultMockChatHandler(t)(w, r)
	})
	defer mockOllama.Close()

	// -------------------------------------------------------------------------
	// 3. Create a Server with both local and cloud clients
	// -------------------------------------------------------------------------
	ollamaClient := ollama.NewClientWithConfig(&ollama.ClientConfig{
		BaseURL:      mockOllama.URL,
		DefaultModel: "qwen3:4b",
		Timeout:      5 * time.Second,
		MaxRetries:   1,
		RetryDelay:   10 * time.Millisecond,
	})

	cloudClient := cloud.NewOpenRouterClient("test-api-key-fake").
		WithBaseURL(fakeCloud.URL)

	srv := NewServer(0)
	srv.mu.Lock()
	srv.backend = backend.WrapOllamaClient(ollamaClient)
	srv.cloud = cloudClient
	srv.mu.Unlock()
	srv.WithAuth(DefaultAuthConfig())

	ts := httptest.NewServer(srv.router)
	defer ts.Close()

	// -------------------------------------------------------------------------
	// 4. Send requests with CUI, SECRET, TOP_SECRET classifications
	// -------------------------------------------------------------------------
	classifications := []struct {
		name   string
		header string
		level  security.ClassificationLevel
	}{
		{"CUI", "CUI", security.ClassificationCUI},
		{"SECRET", "SECRET", security.ClassificationSecret},
		{"TOP_SECRET", "TOP SECRET", security.ClassificationTopSecret},
	}

	queries := []string{
		"What is the deployment schedule for the classified system?",
		"Explain the vulnerability in the defense network architecture",
		"Review the SECRET intelligence briefing",
	}

	for _, cls := range classifications {
		for _, query := range queries {
			t.Run(cls.name+"_"+query[:20], func(t *testing.T) {
				body := chatRequest([]ChatMessage{
					{Role: "user", Content: query},
				})

				req, err := http.NewRequest("POST", ts.URL+"/v1/chat/completions",
					bytes.NewReader(body))
				if err != nil {
					t.Fatalf("failed to create request: %v", err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Classification", cls.header)

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				defer resp.Body.Close()

				// Drain the response body
				io.ReadAll(resp.Body)

				// Verify routing tier header says Local
				routingTier := resp.Header.Get("X-Routing-Tier")
				if routingTier != "" && routingTier != "Local" {
					t.Errorf("X-Routing-Tier = %q, want 'Local' for %s classification",
						routingTier, cls.name)
				}
			})
		}
	}

	// -------------------------------------------------------------------------
	// 5. Verify cloud server received 0 requests
	// -------------------------------------------------------------------------
	if hits := cloudHits.Load(); hits != 0 {
		cloudMu.Lock()
		defer cloudMu.Unlock()
		t.Fatalf("SECURITY VIOLATION: Cloud server received %d requests for classified data. "+
			"Bodies: %v", hits, cloudBodies)
	}

	// Verify local Ollama WAS called (sanity check)
	if localHits.Load() == 0 {
		t.Error("local Ollama was never called — test may be misconfigured")
	}

	// Verify cloud stats are zero
	stats := srv.stats.GetStats()
	if stats.CloudRequests != 0 {
		t.Errorf("CloudRequests = %d, want 0 for classified requests", stats.CloudRequests)
	}

	t.Logf("AC4 data locality OK: cloud_hits=%d local_hits=%d",
		cloudHits.Load(), localHits.Load())
}

// =============================================================================
// TestParanoidMode_BlocksAllCloudModels
//
// Verifies that when paranoidMode is enabled, ALL cloud model aliases
// (cloud, haiku, sonnet, opus, gpt4, gpt4o) are routed to local.
// Also exercises concurrent Set/Get for race detector coverage.
// =============================================================================

func TestParanoidMode_BlocksAllCloudModels(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	// -------------------------------------------------------------------------
	// 1. Create servers and set up paranoid mode
	// -------------------------------------------------------------------------
	var cloudHits atomic.Int32

	fakeCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"choices": []map[string]interface{}{
				{
					"index": 0,
					"message": map[string]string{
						"role":    "assistant",
						"content": "CLOUD RESPONSE",
					},
					"finish_reason": "stop",
				},
			},
		})
	}))
	defer fakeCloud.Close()

	var localHits atomic.Int32

	mockOllama := mockOllamaServer(t, func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		defaultMockChatHandler(t)(w, r)
	})
	defer mockOllama.Close()

	ollamaClient := ollama.NewClientWithConfig(&ollama.ClientConfig{
		BaseURL:      mockOllama.URL,
		DefaultModel: "qwen3:4b",
		Timeout:      5 * time.Second,
		MaxRetries:   1,
		RetryDelay:   10 * time.Millisecond,
	})

	cloudClient := cloud.NewOpenRouterClient("test-api-key-fake").
		WithBaseURL(fakeCloud.URL)

	srv := NewServer(0)
	srv.mu.Lock()
	srv.backend = backend.WrapOllamaClient(ollamaClient)
	srv.cloud = cloudClient
	srv.mu.Unlock()
	srv.WithAuth(DefaultAuthConfig())

	// Enable paranoid mode
	srv.SetParanoidMode(true)

	ts := httptest.NewServer(srv.router)
	defer ts.Close()

	// -------------------------------------------------------------------------
	// 2. Test all cloud model aliases
	// -------------------------------------------------------------------------
	cloudModels := []string{"cloud", "haiku", "sonnet", "opus", "gpt4", "gpt4o"}

	for _, model := range cloudModels {
		t.Run("ParanoidBlocks_"+model, func(t *testing.T) {
			reqBody := ChatCompletionRequest{
				Model: model,
				Messages: []ChatMessage{
					{Role: "user", Content: "Hello, this should stay local"},
				},
				Stream: true,
			}
			body, _ := json.Marshal(reqBody)

			resp, err := http.Post(ts.URL+"/v1/chat/completions",
				"application/json", bytes.NewReader(body))
			if err != nil {
				t.Fatalf("POST failed: %v", err)
			}
			defer resp.Body.Close()

			// Drain response
			io.ReadAll(resp.Body)

			// Verify routing went to Local, not cloud
			routingTier := resp.Header.Get("X-Routing-Tier")
			if routingTier != "" && routingTier != "Local" {
				t.Errorf("model=%s: X-Routing-Tier = %q, want 'Local' in paranoid mode",
					model, routingTier)
			}
		})
	}

	// -------------------------------------------------------------------------
	// 3. Verify cloud received 0 requests
	// -------------------------------------------------------------------------
	if hits := cloudHits.Load(); hits != 0 {
		t.Fatalf("SECURITY VIOLATION: paranoid mode enabled but cloud received %d requests", hits)
	}

	// -------------------------------------------------------------------------
	// 4. Concurrent Set/Get race detector coverage
	// -------------------------------------------------------------------------
	t.Run("ConcurrentSetGet", func(t *testing.T) {
		var wg sync.WaitGroup
		const goroutines = 20

		// Half set paranoid mode, half read it
		wg.Add(goroutines)
		for i := 0; i < goroutines; i++ {
			go func(id int) {
				defer wg.Done()
				if id%2 == 0 {
					srv.SetParanoidMode(id%4 == 0)
				} else {
					_ = srv.paranoidMode.Load()
				}
			}(i)
		}
		wg.Wait()

		// Reset to true for final check
		srv.SetParanoidMode(true)
		if !srv.paranoidMode.Load() {
			t.Error("paranoidMode should be true after reset")
		}
	})

	t.Logf("paranoid mode OK: cloud_hits=%d local_hits=%d",
		cloudHits.Load(), localHits.Load())
}
