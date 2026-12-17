// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestMeshE2E_TwoNodeInference is the W1.3 mesh-proof: two real Mesh
// instances are wired together, an inference request lands on Node A
// (which has no local backend) and is forwarded over the mesh to Node B
// (which proxies to a stub backend). The streamed response from Node B
// must arrive at the original caller intact.
//
// This is the canonical "the mesh actually exchanges inference" test that
// gates the Mycelium v1.0 release. If this test passes, the load-bearing
// claim of the product is true: install on two boxes, they pool inference.
func TestMeshE2E_TwoNodeInference(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// --- Stub backend: returns a 3-chunk SSE stream identifying itself. ---
	backendCallCount := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCallCount++
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("backend ResponseWriter is not a Flusher")
		}
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"hello "}}]}`,
			`data: {"choices":[{"delta":{"content":"from "}}]}`,
			`data: {"choices":[{"delta":{"content":"node-b"}}]}`,
			`data: [DONE]`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "%s\n\n", c)
			flusher.Flush()
		}
	}))
	defer backend.Close()

	// --- Node B: serves /v1/chat/completions backed by the stub backend. ---
	nodeBCfg := DefaultConfig("node-b")
	nodeBCfg.ListenPort = 8787 // placeholder; httptest binds its own port
	nodeBCfg.Model = "stub-llm"
	nodeBCfg.ContextWindow = 32768
	nodeBCfg.ThroughputTPS = 100
	nodeBCfg.Classification = "UNCLASS"
	nodeB, err := New(ctx, nodeBCfg, logger)
	if err != nil {
		t.Fatalf("start node-b mesh: %v", err)
	}
	defer nodeB.Stop()

	nodeBMux := http.NewServeMux()
	nodeB.RegisterRoutes(nodeBMux)
	nodeBMux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL:     backend.URL,
		Classification: "UNCLASS",
		Mesh:           nil,
		Logger:         logger,
	}))
	nodeBSrv := httptest.NewServer(nodeBMux)
	defer nodeBSrv.Close()
	nodeBAddr := strings.TrimPrefix(nodeBSrv.URL, "http://")

	// --- Node A: NO local backend, must forward via mesh. ---
	nodeACfg := DefaultConfig("node-a")
	nodeACfg.ListenPort = 8788 // placeholder
	nodeACfg.Model = "no-local"
	nodeACfg.ContextWindow = 4096
	nodeACfg.ThroughputTPS = 0
	nodeACfg.Classification = "UNCLASS"
	nodeA, err := New(ctx, nodeACfg, logger)
	if err != nil {
		t.Fatalf("start node-a mesh: %v", err)
	}
	defer nodeA.Stop()

	nodeAMux := http.NewServeMux()
	nodeA.RegisterRoutes(nodeAMux)
	nodeAMux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL:     "",
		Classification: "UNCLASS",
		Mesh:           nodeA,
		Logger:         logger,
	}))
	nodeASrv := httptest.NewServer(nodeAMux)
	defer nodeASrv.Close()

	// --- Register Node B as a peer of Node A. ---
	nodeA.Registry().Register(&Peer{
		NodeID:         "node-b",
		Address:        nodeBAddr,
		Model:          "stub-llm",
		ContextWindow:  32768,
		ThroughputTPS:  100,
		Classification: "UNCLASS",
		LastSeen:       time.Now(),
		Reputation:     0.9,
	})

	// --- Send chat completion to Node A; expect mesh-forwarded response. ---
	reqBody := []byte(`{"model":"stub-llm","messages":[{"role":"user","content":"who are you"}],"stream":true}`)
	req, err := http.NewRequestWithContext(ctx, "POST",
		nodeASrv.URL+"/v1/chat/completions",
		bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST node-a: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 from node-a, got %d body=%s", resp.StatusCode, body)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	bodyStr := string(body)

	// --- Assert the response actually came from node-b's backend. ---
	for _, want := range []string{"hello ", "from ", "node-b", "[DONE]"} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("response missing %q; got: %s", want, bodyStr)
		}
	}

	// --- Assert the backend was hit exactly once (no double-forwarding loop). ---
	if backendCallCount != 1 {
		t.Errorf("expected backend hit exactly once, got %d", backendCallCount)
	}

	t.Logf("response: status=%d bytes=%d backend_calls=%d", resp.StatusCode, len(body), backendCallCount)
}

// TestMeshE2E_NoBackendNoPeer asserts that with no local backend AND no
// mesh peer, the chat endpoint returns 503 with a diagnostic body, not a
// hung request or panic. Required for graceful failure under DDIL.
func TestMeshE2E_NoBackendNoPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := DefaultConfig("solo")
	cfg.ListenPort = 8787
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("start mesh: %v", err)
	}
	defer m.Stop()

	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	mux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL: "",
		Mesh:       m,
		Logger:     logger,
	}))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json",
		bytes.NewReader([]byte(`{"messages":[{"role":"user","content":"x"}]}`)))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "no inference path") {
		t.Errorf("expected diagnostic body, got: %s", body)
	}
}

// TestMeshE2E_PeerUnreachableFallsThroughTo503 asserts that a registered
// but unreachable peer does NOT hang the request: forwarder fails fast,
// the handler returns 502 (peer error path) cleanly. tactical SOF operators
// must never see a wedged request when SATCOM drops mid-call.
func TestMeshE2E_PeerUnreachableFallsThroughTo503(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := DefaultConfig("solo")
	cfg.ListenPort = 8787
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("start mesh: %v", err)
	}
	defer m.Stop()

	// Register a peer at an address that is definitely not listening.
	// Port 1 on loopback is reserved/closed on every standard host.
	m.Registry().Register(&Peer{
		NodeID:         "ghost-peer",
		Address:        "127.0.0.1:1",
		Model:          "ghost",
		ContextWindow:  32768,
		ThroughputTPS:  50,
		Classification: "UNCLASS",
		LastSeen:       time.Now(),
		Reputation:     0.9,
	})

	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	mux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL: "",
		Mesh:       m,
		Logger:     logger,
	}))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	start := time.Now()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json",
		bytes.NewReader([]byte(`{"model":"ghost","messages":[{"role":"user","content":"x"}],"stream":true}`)))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	// Forwarder returns 502 (Bad Gateway) when peer connect fails.
	// We accept 502 OR 503 (some platforms surface ECONNREFUSED differently).
	if resp.StatusCode != http.StatusBadGateway && resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected 502 or 503 from unreachable peer, got %d", resp.StatusCode)
	}

	// Hard upper bound: must fail fast, not hang. 6 seconds is generous
	// (forwarder ResponseHeaderTimeout is 30s default; we expect connect
	// refusal in milliseconds since port 1 actively rejects).
	if elapsed > 6*time.Second {
		t.Errorf("unreachable-peer request took %v; expected <6s fast-fail", elapsed)
	}

	t.Logf("unreachable-peer request fast-failed in %v with status %d", elapsed, resp.StatusCode)
}

// freePort returns a free TCP port on 127.0.0.1 by binding briefly and
// then closing the listener. Kept for backwards-compatible callers; new
// tests should use httptest.NewServer instead, which avoids the close-
// then-rebind TOCTOU window.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// waitListenReady polls a TCP port until something is accepting, or the
// timeout fires. Kept for callers that need to gate test execution on a
// goroutine-launched http.Server actually being ready to serve.
func waitListenReady(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("port %d not listening within %v", port, timeout)
}
