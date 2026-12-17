// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stubExpertWorker spins up an in-process HTTP server that answers
// /expert/compute deterministically. The output for a (layer, expert)
// pair is a fixed-magnitude vector seeded by (layer, expert), so
// tests can assert deterministic dispatch + verify the coordinator
// actually called the right peers.
type stubExpertWorker struct {
	server     *httptest.Server
	addr       string
	nodeID     string
	hosted     map[expertKey]bool // (layer, expert) pairs hosted
	hiddenDim  int
	calls      atomic.Uint64
	mu         sync.Mutex
	failNext   atomic.Bool   // if true, next /expert/compute returns 500
	dropForever atomic.Bool  // if true, every /expert/compute returns 500
}

func newStubExpertWorker(t *testing.T, nodeID string, layers []int, expertsPerLayer, hiddenDim int) *stubExpertWorker {
	t.Helper()
	w := &stubExpertWorker{
		nodeID:    nodeID,
		hosted:    make(map[expertKey]bool),
		hiddenDim: hiddenDim,
	}
	// This worker hosts ALL experts in the listed layers (simplest
	// assignment for unit tests; real deploy would shard).
	for _, l := range layers {
		for e := 0; e < expertsPerLayer; e++ {
			w.hosted[expertKey{LayerID: l, ExpertID: e}] = true
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/expert/compute", w.handleCompute)
	mux.HandleFunc("/expert/inventory", w.handleInventory)
	mux.HandleFunc("/expert/health", w.handleHealth)
	w.server = httptest.NewServer(mux)
	w.addr = strings.TrimPrefix(w.server.URL, "http://")
	t.Cleanup(w.server.Close)
	return w
}

func (w *stubExpertWorker) Stop() { w.server.Close() }

// handleCompute reads the request, returns a deterministic per-(layer,
// expert) output vector or a 500 if a failure flag is set.
func (w *stubExpertWorker) handleCompute(rw http.ResponseWriter, r *http.Request) {
	w.calls.Add(1)
	if w.dropForever.Load() {
		http.Error(rw, "stub: dropForever", http.StatusInternalServerError)
		return
	}
	if w.failNext.Swap(false) {
		http.Error(rw, "stub: failNext", http.StatusInternalServerError)
		return
	}
	var req expertComputeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(rw, "bad request", http.StatusBadRequest)
		return
	}
	// Deterministic output: fill HiddenDim floats with a value that
	// encodes the (layer, expert) identity. Tests assert by checking
	// the layer/expert echo + presence of computed bytes.
	out := make([]float32, w.hiddenDim)
	for i := range out {
		out[i] = float32(req.LayerID*1000+req.ExpertID) / 1000.0
	}
	encoded := base64.StdEncoding.EncodeToString(floatsToBytes(out))
	resp := expertComputeResponse{
		Output:    encoded,
		ComputeMs: 0.5,
		LayerID:   req.LayerID,
		ExpertID:  req.ExpertID,
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(resp)
}

func (w *stubExpertWorker) handleInventory(rw http.ResponseWriter, r *http.Request) {
	resp := inventoryResponse{NodeID: w.nodeID}
	for k := range w.hosted {
		resp.Experts = append(resp.Experts, inventoryExpert{
			LayerID: k.LayerID, ExpertID: k.ExpertID,
		})
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(resp)
}

func (w *stubExpertWorker) handleHealth(rw http.ResponseWriter, r *http.Request) {
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, `{"healthy":true}`)
}

// =====================================================================
// Test scaffold helper: builds a fully-wired coordinator pointed at a
// set of stub workers via the existing ExpertRegistry.
// =====================================================================

type coordinatorEnv struct {
	coord    *Coordinator
	registry *ExpertRegistry
	proxy    *ExpertProxy
	workers  []*stubExpertWorker
}

func newCoordinatorEnv(t *testing.T, cfg CoordinatorConfig, workers []*stubExpertWorker) *coordinatorEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := NewExpertRegistry(logger)
	for _, w := range workers {
		for k := range w.hosted {
			reg.Register(ExpertCapability{
				LayerID:    k.LayerID,
				ExpertID:   k.ExpertID,
				NodeID:     w.nodeID,
				Address:    w.addr,
				LatencyMs: 0.5,
				LastSeen:  time.Now(),
			})
		}
	}
	proxy := NewExpertProxy(reg, logger)
	c, err := NewCoordinator(cfg, proxy, reg, logger)
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	return &coordinatorEnv{coord: c, registry: reg, proxy: proxy, workers: workers}
}

// =====================================================================
// TESTS
// =====================================================================

func TestCoordinator_ConfigValidation(t *testing.T) {
	logger := slog.Default()
	cases := []struct {
		name string
		cfg  CoordinatorConfig
	}{
		{"missing NumLayers", CoordinatorConfig{ExpertsPerLayer: 4, TopK: 2, HiddenDim: 32}},
		{"missing ExpertsPerLayer", CoordinatorConfig{NumLayers: 2, TopK: 2, HiddenDim: 32}},
		{"missing TopK", CoordinatorConfig{NumLayers: 2, ExpertsPerLayer: 4, HiddenDim: 32}},
		{"missing HiddenDim", CoordinatorConfig{NumLayers: 2, ExpertsPerLayer: 4, TopK: 2}},
		{"TopK > ExpertsPerLayer", CoordinatorConfig{NumLayers: 2, ExpertsPerLayer: 4, TopK: 5, HiddenDim: 32}},
	}
	reg := NewExpertRegistry(logger)
	proxy := NewExpertProxy(reg, logger)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := NewCoordinator(c.cfg, proxy, reg, logger); err == nil {
				t.Errorf("expected validation error for %s, got nil", c.name)
			}
		})
	}
}

func TestCoordinator_QuorumBlocksWhenNoExperts(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 32,
		MinQuorumExperts: 1,
	}
	env := newCoordinatorEnv(t, cfg, nil) // zero workers
	_, err := env.coord.Generate(context.Background(), GenerateOptions{
		Prompt:    "hello",
		MaxTokens: 1,
		OnToken:   func(t string) error { return nil },
	})
	if !errors.Is(err, ErrInsufficientQuorum) {
		t.Errorf("got %v, want ErrInsufficientQuorum", err)
	}
}

func TestCoordinator_GeneratesTokenAcrossMultipleWorkers(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 4, ExpertsPerLayer: 8, TopK: 2, HiddenDim: 32,
		MaxTokens: 3, LayerTimeout: 5 * time.Second, MinQuorumExperts: 1,
	}
	// Three workers, each hosts a different range of layers.
	w1 := newStubExpertWorker(t, "worker-1", []int{0}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w2 := newStubExpertWorker(t, "worker-2", []int{1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w3 := newStubExpertWorker(t, "worker-3", []int{2, 3}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w1, w2, w3})

	var tokens []string
	res, err := env.coord.Generate(context.Background(), GenerateOptions{
		Prompt:    "what does the team know about target X",
		MaxTokens: 3,
		OnToken: func(tok string) error {
			tokens = append(tokens, tok)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.TokensGenerated != 3 {
		t.Errorf("tokens=%d want 3", res.TokensGenerated)
	}
	if len(tokens) != 3 {
		t.Errorf("OnToken called %d times, want 3", len(tokens))
	}
	if res.Substitutions != 0 {
		t.Errorf("substitutions=%d want 0 (no failures injected)", res.Substitutions)
	}
	if res.Degraded {
		t.Error("Degraded should be false on a clean run")
	}
	// Each worker should have served at least one expert call across
	// 3 tokens * 4 layers * topK=2 = 24 dispatches.
	totalCalls := w1.calls.Load() + w2.calls.Load() + w3.calls.Load()
	if totalCalls != 24 {
		t.Errorf("totalCalls=%d want 24 (3 tokens * 4 layers * top-2)", totalCalls)
	}
	// Each worker must have served at least one call (proves real
	// distribution across the mesh, not just one worker doing it all).
	if w1.calls.Load() == 0 || w2.calls.Load() == 0 || w3.calls.Load() == 0 {
		t.Errorf("at least one worker idle: w1=%d w2=%d w3=%d",
			w1.calls.Load(), w2.calls.Load(), w3.calls.Load())
	}
}

func TestCoordinator_SubstitutesOnExpertDrop(t *testing.T) {
	// Set up so each layer has 2 experts and topK=2: every dispatch
	// fires both. Worker A hosts expert 0 (alive), worker B hosts
	// expert 1 (drops every call). One success + one substitute per
	// layer per token; generation stays alive, Substitutions > 0,
	// Degraded == true.
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 2, TopK: 2, HiddenDim: 16,
		MaxTokens: 2, LayerTimeout: 2 * time.Second,
		FailureMode: FailureSubstitute, MinQuorumExperts: 1,
	}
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

	res, err := env.coord.Generate(context.Background(), GenerateOptions{
		Prompt:    "test",
		MaxTokens: 2,
		OnToken:   func(t string) error { return nil },
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.TokensGenerated != 2 {
		t.Errorf("tokens=%d want 2 (substitute keeps generation alive)", res.TokensGenerated)
	}
	if res.Substitutions == 0 {
		t.Errorf("expected substitutions > 0 when half the experts drop")
	}
	if !res.Degraded {
		t.Error("Degraded should be true when any substitution occurred")
	}
}

// mustStubExpertServer is the constructor body of newStubExpertWorker
// extracted so tests with custom hosted-set assignments can use it.
func mustStubExpertServer(t *testing.T, w *stubExpertWorker) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/expert/compute", w.handleCompute)
	mux.HandleFunc("/expert/inventory", w.handleInventory)
	mux.HandleFunc("/expert/health", w.handleHealth)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestCoordinator_AbortModeFailsHardOnDrop(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 16,
		MaxTokens: 5, LayerTimeout: 2 * time.Second,
		FailureMode: FailureAbort, MinQuorumExperts: 1,
	}
	// Single worker that drops everything; FailureAbort returns
	// ErrCoordinatorAborted on first failure.
	w := newStubExpertWorker(t, "doomed", []int{0, 1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	w.dropForever.Store(true)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w})
	_, err := env.coord.Generate(context.Background(), GenerateOptions{
		Prompt:    "test",
		MaxTokens: 5,
		OnToken:   func(t string) error { return nil },
	})
	if !errors.Is(err, ErrCoordinatorAborted) {
		t.Errorf("got %v, want ErrCoordinatorAborted", err)
	}
}

func TestCoordinator_OnTokenCanHaltGeneration(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 16,
		MaxTokens: 100, LayerTimeout: 2 * time.Second, MinQuorumExperts: 1,
	}
	w := newStubExpertWorker(t, "w", []int{0, 1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w})

	count := 0
	res, err := env.coord.Generate(context.Background(), GenerateOptions{
		Prompt:    "test",
		MaxTokens: 100,
		OnToken: func(t string) error {
			count++
			if count >= 5 {
				return errors.New("client done")
			}
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "halted") {
		t.Errorf("expected OnToken-halted error, got %v", err)
	}
	if res.TokensGenerated != 5 {
		t.Errorf("tokens=%d want 5 (halted after 5)", res.TokensGenerated)
	}
}

func TestCoordinator_ContextCancellationStopsLoop(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 16,
		MaxTokens: 1000, LayerTimeout: 2 * time.Second, MinQuorumExperts: 1,
	}
	w := newStubExpertWorker(t, "w", []int{0, 1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w})

	ctx, cancel := context.WithCancel(context.Background())

	tokenCount := 0
	go func() {
		// Cancel after the first few tokens have streamed back.
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := env.coord.Generate(ctx, GenerateOptions{
		Prompt:    "test",
		MaxTokens: 1000,
		OnToken: func(t string) error {
			tokenCount++
			return nil
		},
	})
	if !errors.Is(err, ErrCoordinatorCancelled) {
		t.Errorf("got %v, want ErrCoordinatorCancelled", err)
	}
	if tokenCount >= 1000 {
		t.Errorf("cancellation did not bound generation; got %d tokens", tokenCount)
	}
}

func TestCoordinator_StatsAreAccurate(t *testing.T) {
	cfg := CoordinatorConfig{
		NumLayers: 2, ExpertsPerLayer: 4, TopK: 2, HiddenDim: 16,
		MaxTokens: 3, LayerTimeout: 2 * time.Second, MinQuorumExperts: 1,
	}
	w := newStubExpertWorker(t, "w", []int{0, 1}, cfg.ExpertsPerLayer, cfg.HiddenDim)
	env := newCoordinatorEnv(t, cfg, []*stubExpertWorker{w})
	_, _ = env.coord.Generate(context.Background(), GenerateOptions{
		Prompt: "x", MaxTokens: 3,
		OnToken: func(t string) error { return nil },
	})
	tokens, calls, subs := env.coord.Stats()
	if tokens != 3 {
		t.Errorf("Stats tokens=%d want 3", tokens)
	}
	// 3 tokens * 2 layers * top-2 = 12 expert calls.
	if calls != 12 {
		t.Errorf("Stats calls=%d want 12", calls)
	}
	if subs != 0 {
		t.Errorf("Stats subs=%d want 0", subs)
	}
}

// =====================================================================
// Stub function unit tests (deterministic helpers used by Generate)
// =====================================================================

func TestCoordinator_StubRouteDeterministic(t *testing.T) {
	a := stubRoute(7, 3, 8, 2)
	b := stubRoute(7, 3, 8, 2)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("stubRoute not deterministic: %v vs %v", a, b)
	}
	if len(a) != 2 {
		t.Errorf("stubRoute returned %d ids, want 2", len(a))
	}
	for _, id := range a {
		if id < 0 || id >= 8 {
			t.Errorf("expert id out of range: %d", id)
		}
	}
}

func TestCoordinator_StubRouteAllExpertsWhenTopKEqualsTotal(t *testing.T) {
	out := stubRoute(0, 0, 4, 4)
	if len(out) != 4 {
		t.Errorf("got %d, want 4", len(out))
	}
}

func TestCoordinator_FloatsRoundTrip(t *testing.T) {
	in := []float32{0.0, 1.5, -2.25, 0.0001, 99999.0}
	enc := floatsToBytes(in)
	if len(enc) != 4*len(in) {
		t.Errorf("encoded len=%d want %d", len(enc), 4*len(in))
	}
	out := bytesToFloats(enc, len(in))
	for i := range in {
		if in[i] != out[i] {
			t.Errorf("round-trip [%d]: %v != %v", i, in[i], out[i])
		}
	}
}

func TestCoordinator_BytesToFloatsHandlesShortInput(t *testing.T) {
	out := bytesToFloats([]byte{1, 2, 3}, 8)
	if len(out) != 8 {
		t.Errorf("got len=%d want 8", len(out))
	}
	for _, v := range out {
		if v != 0 {
			t.Errorf("expected zero on length mismatch, got %v", v)
		}
	}
}

func TestCoordinator_StubEmbedPromptStable(t *testing.T) {
	a := stubEmbedPrompt("the same prompt", 64)
	b := stubEmbedPrompt("the same prompt", 64)
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("embedding not deterministic at [%d]: %v vs %v", i, a[i], b[i])
		}
	}
	c := stubEmbedPrompt("different", 64)
	identical := true
	for i := range a {
		if a[i] != c[i] {
			identical = false
			break
		}
	}
	if identical {
		t.Error("different prompts produced identical embeddings")
	}
}
