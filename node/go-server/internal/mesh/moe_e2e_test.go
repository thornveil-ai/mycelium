// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestMoE_E2E_ChatHandlerStreamsViaCoordinator is the resilience-demo end
// to end proof: a real httptest.Server fronts a chat completions
// handler whose request opts into ":moe" via the model suffix; the
// handler routes through coordinator.Generate; the coordinator
// dispatches per-token expert calls to four real httptest.Server
// stub workers; tokens stream back as SSE deltas in OpenAI chat-
// completion format.
//
// THIS test passing == the resilience demo is real.
func TestMoE_E2E_ChatHandlerStreamsViaCoordinator(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 4, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 32,
		MaxTokens: 6, LayerTimeout: 5 * time.Second, MinQuorumExperts: 1,
	}
	// 4 expert workers, each hosting one layer (Toughbook-class
	// distribution). Real TCP listeners on real ports.
	w0 := newStubExpertWorker(t, "node-toughbook-1", []int{0}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w1 := newStubExpertWorker(t, "node-toughbook-2", []int{1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w2 := newStubExpertWorker(t, "node-toughbook-3", []int{2}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w3 := newStubExpertWorker(t, "node-toughbook-4", []int{3}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w0, w1, w2, w3})

	// Build a Mesh that owns this coordinator + the chat handler.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Mesh{
		config:    DefaultConfig("coordinator-node"),
		registry:  NewRegistry(90*time.Second, logger),
		moe:       env.coord,
		deadman:   nil, // not exercised here
		logger:    logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL: "", // no local backend; force MoE path
		Mesh:       m,
		Logger:     logger,
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Operator opts in to MoE via the model suffix.
	body := []byte(`{"model":"gemma-4-26b:moe","messages":[{"role":"user","content":"what is the team status"}],"stream":true}`)
	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, bodyBytes)
	}
	if resp.Header.Get("X-Mycelium-Source") != "moe-coordinator" {
		t.Errorf("X-Mycelium-Source=%q want moe-coordinator (proves MoE path took effect)",
			resp.Header.Get("X-Mycelium-Source"))
	}

	// Parse the SSE stream. Each "data: {...}" line carries a
	// chat-completion delta. Concatenate the content across
	// deltas to recover the full generated text.
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var content strings.Builder
	deltaCount := 0
	gotDone := false
	for scanner.Scan() {
		line := scanner.Text()
		if line == "data: [DONE]" {
			gotDone = true
			continue
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		payload := strings.TrimPrefix(line, "data: ")
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		for _, ch := range ev.Choices {
			if ch.Delta.Content != "" {
				content.WriteString(ch.Delta.Content)
				deltaCount++
			}
		}
	}
	if !gotDone {
		t.Error("did not see [DONE] terminator in stream")
	}
	if deltaCount == 0 {
		t.Fatal("no deltas streamed back")
	}
	if content.Len() == 0 {
		t.Fatal("generated content is empty")
	}

	// Each worker must have served at least one expert call across
	// the run (proves real distribution: 6 tokens * 4 layers * top-2
	// = 48 dispatches across 4 workers).
	for i, w := range []*stubExpertWorker{w0, w1, w2, w3} {
		if w.calls.Load() == 0 {
			t.Errorf("worker %d (layer %d) served zero calls; mesh did not distribute", i, i)
		}
	}
	tokens, calls, subs := env.coord.Stats()
	t.Logf("MoE stream: %d deltas, %d tokens via coord, %d expert calls, %d substitutions, content=%q",
		deltaCount, tokens, calls, subs, content.String())
}

func TestMoE_E2E_DegradedStreamWhenWorkerDrops(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 2, TopK: 2, HiddenDim: 16,
		MaxTokens: 3, LayerTimeout: 2 * time.Second,
		FailureMode: FailureSubstitute, MinQuorumExperts: 1,
	}
	// Build with two workers split per-expert at each layer; one drops.
	wAlive := &stubExpertWorker{
		nodeID: "alive", hosted: map[expertKey]bool{
			{LayerID: 0, ExpertID: 0}: true,
			{LayerID: 1, ExpertID: 0}: true,
		},
		hiddenDim: cfg.HiddenDim,
	}
	wDrop := &stubExpertWorker{
		nodeID: "flaky", hosted: map[expertKey]bool{
			{LayerID: 0, ExpertID: 1}: true,
			{LayerID: 1, ExpertID: 1}: true,
		},
		hiddenDim: cfg.HiddenDim,
	}
	wDrop.dropForever.Store(true)
	wAlive.server = mustStubExpertServer(t, wAlive)
	wAlive.addr = strings.TrimPrefix(wAlive.server.URL, "http://")
	wDrop.server = mustStubExpertServer(t, wDrop)
	wDrop.addr = strings.TrimPrefix(wDrop.server.URL, "http://")
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{wAlive, wDrop})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Mesh{
		config:   DefaultConfig("coord"),
		registry: NewRegistry(90*time.Second, logger),
		moe:      env.coord,
		logger:   logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		Mesh: m, Logger: logger,
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := []byte(`{"model":"gemma:moe","messages":[{"role":"user","content":"x"}],"stream":true}`)
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	// We expect substitutions to fire + tokens to still stream.
	if !strings.Contains(string(out), `"delta":{"content"`) {
		t.Errorf("no token deltas in stream: %s", out)
	}
	if !strings.Contains(string(out), "[DONE]") {
		t.Error("missing [DONE]")
	}
	_, _, subs := env.coord.Stats()
	if subs == 0 {
		t.Error("expected substitutions > 0 with one worker dropping")
	}
}

func TestMoE_SuffixHelpers(t *testing.T) {
	cases := map[string]bool{
		"":              false,
		"gemma":         false,
		"gemma:moe":     true,
		"gemma:moe:tak": true,
		"gemma:moe,x":   true,
		"abc-moe":       false,
	}
	for in, want := range cases {
		if got := HasMoESuffix(in); got != want {
			t.Errorf("HasMoESuffix(%q)=%v want %v", in, got, want)
		}
	}
	stripCases := map[string]string{
		"gemma":         "gemma",
		"gemma:moe":     "gemma",
		"gemma:moe:tak": "gemma:tak",
	}
	for in, want := range stripCases {
		if got := StripMoESuffix(in); got != want {
			t.Errorf("StripMoESuffix(%q)=%q want %q", in, got, want)
		}
	}
}
