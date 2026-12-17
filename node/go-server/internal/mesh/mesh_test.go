// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// --- 1. Registry Tests ---

func TestRegistry_ConcurrentOperations(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	var wg sync.WaitGroup
	numGoroutines := 50

	// Test concurrent Register and Remove
	for i := 0; i < numGoroutines; i++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			peer := &Peer{
				NodeID:         fmt.Sprintf("peer-%d", id),
				Address:        fmt.Sprintf("127.0.0.1:%d", 9000+id),
				Model:          "test-model",
				ContextWindow:  4096,
				ThroughputTPS:  50.0,
				Classification: "UNCLASS",
				Reputation:     0.5,
			}
			r.Register(peer)
		}(i)

		go func(id int) {
			defer wg.Done()
			// Attempt to remove a peer that might not exist or was just added
			r.Remove(fmt.Sprintf("peer-%d", id))
		}(i)
	}

	wg.Wait()
}

func TestRegistry_GetCapableClassification(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	// Register peers with different classification levels and context windows
	peers := []*Peer{
		{NodeID: "peer-1", Address: "127.0.0.1:9001", Classification: "UNCLASS", ContextWindow: 4096, ThroughputTPS: 50, Reputation: 0.5},
		{NodeID: "peer-2", Address: "127.0.0.1:9002", Classification: "CUI", ContextWindow: 8192, ThroughputTPS: 60, Reputation: 0.5},
		{NodeID: "peer-3", Address: "127.0.0.1:9003", Classification: "SECRET", ContextWindow: 16384, ThroughputTPS: 70, Reputation: 0.5},
		{NodeID: "peer-4", Address: "127.0.0.1:9004", Classification: "TS", ContextWindow: 32768, ThroughputTPS: 80, Reputation: 0.5},
	}

	for _, p := range peers {
		r.Register(p)
	}

	tests := []struct {
		name           string
		classification string
		minContext     int
		expectedCount  int
	}{
		{
			name:           "Get UNCLASS peers with minContext 4096",
			classification: "UNCLASS",
			minContext:     4096,
			expectedCount:  4, // All peers satisfy UNCLASS (all are >= UNCLASS)
		},
		{
			name:           "Get CUI peers with minContext 4096",
			classification: "CUI",
			minContext:     4096,
			expectedCount:  3, // CUI, SECRET, TS
		},
		{
			name:           "Get SECRET peers with minContext 4096",
			classification: "SECRET",
			minContext:     4096,
			expectedCount:  2, // SECRET, TS
		},
		{
			name:           "Get TS peers with minContext 4096",
			classification: "TS",
			minContext:     4096,
			expectedCount:  1, // TS only
		},
		{
			name:           "Get UNCLASS peers with high minContext",
			classification: "UNCLASS",
			minContext:     32768,
			expectedCount:  1, // Only peer-4 has >= 32768 context
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := r.GetCapable(tt.minContext, tt.classification)
			if len(result) != tt.expectedCount {
				t.Errorf("Expected %d peers, got %d", tt.expectedCount, len(result))
			}
		})
	}
}

func TestRegistry_SelectBest(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	// Register peers with different throughput, load, and reputation.
	// The scoring formula in peerScore weights:
	//   ThroughputTPS (30%), Load inverted (30%), Reputation (25%), ContextWindow (15%)
	peers := []*Peer{
		{
			NodeID: "peer-1", Address: "127.0.0.1:9001",
			Classification: "UNCLASS", ContextWindow: 8192,
			ThroughputTPS: 50, Load: 0.8, Reputation: 0.3,
		},
		{
			NodeID: "peer-2", Address: "127.0.0.1:9002",
			Classification: "SECRET", ContextWindow: 8192,
			ThroughputTPS: 150, Load: 0.1, Reputation: 0.9,
		},
		{
			NodeID: "peer-3", Address: "127.0.0.1:9003",
			Classification: "TS", ContextWindow: 8192,
			ThroughputTPS: 80, Load: 0.5, Reputation: 0.5,
		},
	}

	for _, p := range peers {
		r.Register(p)
	}

	// SelectBest takes (complexity, classification). "simple" maps to minContext 4096.
	best := r.SelectBest("simple", "UNCLASS")
	if best == nil {
		t.Fatal("Expected a best peer, got nil")
	}

	// Peer-2 should score highest: high throughput (150 TPS), low load (0.1),
	// high reputation (0.9).
	if best.NodeID != "peer-2" {
		t.Errorf("Expected peer-2 to be best, got %s", best.NodeID)
	}
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	peer := &Peer{
		NodeID:         "test-node-1",
		Address:        "10.0.0.1:8787",
		Model:          "Qwen3.5-122B",
		Quantization:   "GPTQ-Int4",
		ContextWindow:  65536,
		ThroughputTPS:  100.0,
		Classification: "CUI",
		Load:           0.25,
		Reputation:     0.8,
	}
	r.Register(peer)

	got := r.Get("test-node-1")
	if got == nil {
		t.Fatal("Expected peer, got nil")
	}
	if got.NodeID != "test-node-1" {
		t.Errorf("Expected NodeID test-node-1, got %s", got.NodeID)
	}
	if got.Model != "Qwen3.5-122B" {
		t.Errorf("Expected model Qwen3.5-122B, got %s", got.Model)
	}
	if r.Count() != 1 {
		t.Errorf("Expected count 1, got %d", r.Count())
	}
}

func TestRegistry_RemoveAndCount(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	r.Register(&Peer{NodeID: "a", Address: "127.0.0.1:1"})
	r.Register(&Peer{NodeID: "b", Address: "127.0.0.1:2"})
	r.Register(&Peer{NodeID: "c", Address: "127.0.0.1:3"})

	if r.Count() != 3 {
		t.Fatalf("Expected 3 peers, got %d", r.Count())
	}

	r.Remove("b")

	if r.Count() != 2 {
		t.Errorf("Expected 2 peers after remove, got %d", r.Count())
	}
	if r.Get("b") != nil {
		t.Error("Expected peer b to be removed")
	}
}

func TestRegistry_MissedChecks(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	r.Register(&Peer{NodeID: "node-x", Address: "127.0.0.1:1"})

	for i := 1; i <= MaxMissedChecks; i++ {
		count := r.IncrementMissed("node-x")
		if count != i {
			t.Errorf("Expected missed count %d, got %d", i, count)
		}
	}

	// After MaxMissedChecks, the peer should be considered offline
	peer := r.Get("node-x")
	if peer == nil {
		t.Fatal("Peer should still be in registry")
	}
	if peer.IsOnline(90 * time.Second) {
		t.Error("Peer should be offline after max missed checks")
	}

	// Reset should bring it back online
	r.ResetMissed("node-x")
	peer = r.Get("node-x")
	if peer.MissedChecks != 0 {
		t.Errorf("Expected 0 missed checks after reset, got %d", peer.MissedChecks)
	}
}

// --- 2. DHT Tests ---

func TestDHT_XORDistance(t *testing.T) {
	// Test DHTNodeID XOR distance computation.
	id1 := DHTNodeIDFromString("node-a")
	id2 := DHTNodeIDFromString("node-b")
	id3 := DHTNodeIDFromString("node-c")

	d12 := id1.XORDistance(id2)
	d13 := id1.XORDistance(id3)

	// Distance to self should be zero.
	dSelf := id1.XORDistance(id1)
	for _, b := range dSelf {
		if b != 0 {
			t.Fatal("XOR distance to self should be zero")
		}
	}

	// d12 and d13 should not be equal (different inputs produce different hashes).
	if d12 == d13 {
		t.Error("Distances to two different nodes should differ")
	}
}

func TestDHT_KBucket_Insertion(t *testing.T) {
	bucket := newKBucket()

	// Insert contacts up to capacity (dhtK = 20).
	for i := 0; i < dhtK+5; i++ {
		contact := &DHTContact{
			ID:      DHTNodeIDFromString(fmt.Sprintf("contact-%d", i)),
			NodeID:  fmt.Sprintf("contact-%d", i),
			Address: fmt.Sprintf("10.0.0.%d:8787", i),
		}
		// Update with a pingFn that always returns true (stale eviction allowed).
		bucket.Update(contact, func(*DHTContact) bool { return true })
	}

	// Bucket should be at most dhtK entries.
	if bucket.Len() > dhtK {
		t.Errorf("Expected bucket size <= %d, got %d", dhtK, bucket.Len())
	}
}

func TestDHT_RoutingTable_FindClosest(t *testing.T) {
	localID := DHTNodeIDFromString("local-node")
	rt := NewDHTRoutingTable(localID)

	// Add contacts to the routing table.
	for i := 0; i < 30; i++ {
		contact := &DHTContact{
			ID:      DHTNodeIDFromString(fmt.Sprintf("remote-%d", i)),
			NodeID:  fmt.Sprintf("remote-%d", i),
			Address: fmt.Sprintf("10.0.0.%d:8787", i),
		}
		rt.Update(contact, func(*DHTContact) bool { return true })
	}

	target := DHTNodeIDFromString("target-node")
	closest := rt.FindClosest(target, 5)

	if len(closest) > 5 {
		t.Errorf("Expected at most 5 closest contacts, got %d", len(closest))
	}
	if len(closest) == 0 {
		t.Fatal("Expected at least some closest contacts")
	}

	// Verify they are sorted by distance (ascending).
	for i := 0; i < len(closest)-1; i++ {
		d1 := target.XORDistance(closest[i].ID)
		d2 := target.XORDistance(closest[i+1].ID)
		if d2.Less(d1) {
			t.Errorf("Contacts not sorted by distance at index %d", i)
		}
	}
}

// --- 3. LoadBalancer Tests ---

func TestLoadBalancer_CircuitBreaker_Transitions(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	f := NewForwarder(slog.Default(), 30)
	lb := NewLoadBalancer(r, f, slog.Default())

	peerID := "peer-circuit-test"

	// Initial state: Closed
	if lb.CircuitState(peerID) != CircuitClosed {
		t.Errorf("Expected initial state Closed, got %v", lb.CircuitState(peerID))
	}

	// Simulate failures to trip breaker (threshold is 3).
	for i := 0; i < lbCircuitBreakerThreshold; i++ {
		lb.RecordFailure(peerID)
	}

	// State should be Open.
	if lb.CircuitState(peerID) != CircuitOpen {
		t.Errorf("Expected state Open after failures, got %v", lb.CircuitState(peerID))
	}

	// RecordSuccess resets the breaker.
	lb.RecordSuccess(peerID, 50)
	if lb.CircuitState(peerID) != CircuitClosed {
		t.Errorf("Expected state Closed after success, got %v", lb.CircuitState(peerID))
	}
}

func TestLoadBalancer_SelectPeer(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	f := NewForwarder(slog.Default(), 30)
	lb := NewLoadBalancer(r, f, slog.Default())

	// Register peers with different capabilities.
	r.Register(&Peer{
		NodeID: "peer-fast", Address: "127.0.0.1:9001",
		Classification: "SECRET", ContextWindow: 65536,
		ThroughputTPS: 180, Load: 0.1, Reputation: 0.95,
	})
	r.Register(&Peer{
		NodeID: "peer-slow", Address: "127.0.0.1:9002",
		Classification: "SECRET", ContextWindow: 65536,
		ThroughputTPS: 30, Load: 0.9, Reputation: 0.3,
	})

	reqs := &QueryRequirements{
		Complexity:     "complex",
		Classification: "SECRET",
	}

	best := lb.SelectPeer(reqs)
	if best == nil {
		t.Fatal("Expected a peer, got nil")
	}

	// peer-fast should be selected: higher TPS, lower load, higher reputation.
	if best.NodeID != "peer-fast" {
		t.Errorf("Expected peer-fast, got %s", best.NodeID)
	}
}

func TestLoadBalancer_PeerScoring(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	f := NewForwarder(slog.Default(), 30)
	lb := NewLoadBalancer(r, f, slog.Default())

	r.Register(&Peer{
		NodeID: "peer-a", Address: "127.0.0.1:9001",
		Classification: "CUI", ContextWindow: 32768,
		ThroughputTPS: 100, Load: 0.2, Reputation: 0.8,
	})
	r.Register(&Peer{
		NodeID: "peer-b", Address: "127.0.0.1:9002",
		Classification: "CUI", ContextWindow: 32768,
		ThroughputTPS: 20, Load: 0.9, Reputation: 0.2,
	})

	reqs := &QueryRequirements{
		Complexity:     "moderate",
		Classification: "CUI",
	}

	scoreA, err := lb.PeerScore("peer-a", reqs)
	if err != nil {
		t.Fatalf("PeerScore for peer-a: %v", err)
	}

	scoreB, err := lb.PeerScore("peer-b", reqs)
	if err != nil {
		t.Fatalf("PeerScore for peer-b: %v", err)
	}

	if scoreA <= scoreB {
		t.Errorf("Peer A score (%.4f) should be higher than Peer B (%.4f)", scoreA, scoreB)
	}
}

// --- 4. Degradation Tests ---

func TestDegradation_TierDetermination(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	cfg := DefaultConfig("test-node")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dm := NewDegradationManager(ctx, cfg, r, slog.Default())

	// Initial state should be Solo (no peers).
	if dm.CurrentTier() != QualitySolo {
		t.Errorf("Expected initial tier Solo, got %v", dm.CurrentTier())
	}

	// Register some peers — all will be online since they were just registered.
	for i := 0; i < 10; i++ {
		r.Register(&Peer{
			NodeID:         fmt.Sprintf("peer-%d", i),
			Address:        fmt.Sprintf("127.0.0.1:%d", 9000+i),
			Classification: "UNCLASS",
			ContextWindow:  4096,
			Reputation:     0.5,
		})
	}

	// Verify peer counts.
	peers := r.List()
	if len(peers) != 10 {
		t.Fatalf("Expected 10 peers, got %d", len(peers))
	}
}

func TestDegradation_StrategyValues(t *testing.T) {
	// Test the strategy returned for each tier.
	tests := []struct {
		tier        QualityTier
		preferLocal bool
	}{
		{QualityFull, false},
		{QualityDegraded, false},
		{QualityMinimal, true},
		{QualitySolo, true},
	}

	for _, tt := range tests {
		t.Run(tt.tier.String(), func(t *testing.T) {
			strategy := strategyForTier(tt.tier, 5, 10)
			if strategy.PreferLocal != tt.preferLocal {
				t.Errorf("Tier %v: expected PreferLocal=%v, got %v",
					tt.tier, tt.preferLocal, strategy.PreferLocal)
			}
			if strategy.Tier != tt.tier {
				t.Errorf("Expected strategy tier %v, got %v", tt.tier, strategy.Tier)
			}
		})
	}
}

func TestDegradation_ShouldRouteToMesh(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()

	cfg := DefaultConfig("test-node")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dm := NewDegradationManager(ctx, cfg, r, slog.Default())

	// In Solo mode, never route to mesh.
	if dm.ShouldRouteToMesh("complex", false, 0.9) {
		t.Error("Should not route to mesh in Solo mode")
	}

	// Force to Full tier and test routing decisions.
	dm.ForceTier(QualityFull)

	if !dm.ShouldRouteToMesh("complex", false, 0.5) {
		t.Error("Should route to mesh when local cannot handle and peer available")
	}
}

// --- 5. Forwarder Tests ---

func TestForwarder_ForwardToPeer(t *testing.T) {
	// Create a mock server that responds like a peer.
	mockPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mockPeer.Close()

	forwarder := NewForwarder(slog.Default(), 5)

	// Extract host:port from the test server URL (strip "http://").
	peerAddr := mockPeer.URL[len("http://"):]

	peer := &Peer{
		NodeID:  "mock-peer",
		Address: peerAddr,
	}

	req := &ChatCompletionRequest{
		Model:    "test-model",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
		Stream:   true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, result, err := forwarder.Forward(ctx, peer, req)
	if err != nil {
		t.Fatalf("Forward failed: %v", err)
	}
	defer resp.Body.Close()

	if result.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", result.StatusCode)
	}
	if result.PeerNodeID != "mock-peer" {
		t.Errorf("Expected peer mock-peer, got %s", result.PeerNodeID)
	}
}

func TestForwarder_TimeoutHandling(t *testing.T) {
	// Create a slow server that delays response.
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.Write([]byte("ok"))
	}))
	defer slowServer.Close()

	forwarder := NewForwarder(slog.Default(), 1) // 1-second connect timeout

	peerAddr := slowServer.URL[len("http://"):]
	peer := &Peer{
		NodeID:  "slow-peer",
		Address: peerAddr,
	}

	req := &ChatCompletionRequest{
		Model:    "test-model",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
		Stream:   true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, _, err := forwarder.Forward(ctx, peer, req)
	if err == nil {
		t.Error("Expected timeout error, got nil")
	}
}

func TestForwarder_SSERelay(t *testing.T) {
	// Create a mock SSE server.
	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("Streaming not supported")
		}

		for i := 0; i < 3; i++ {
			fmt.Fprintf(w, "data: message %d\n\n", i)
			flusher.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer sseServer.Close()

	forwarder := NewForwarder(slog.Default(), 5)

	// Get a raw HTTP response to test RelaySSE independently of Forward.
	// Forward's internal connect-timeout context cancels the response body
	// on return, so we test RelaySSE with a direct HTTP call instead.
	resp, err := http.Get(sseServer.URL)
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}

	// Relay the SSE to a recorder.
	ctx := context.Background()
	recorder := httptest.NewRecorder()
	err = forwarder.RelaySSE(ctx, recorder, resp)
	if err != nil {
		t.Fatalf("RelaySSE failed: %v", err)
	}

	body := recorder.Body.String()
	if len(body) == 0 {
		t.Error("Expected SSE data, got empty response")
	}
}

// --- 6. ForwardCurrentTurn Tests ---

func TestForwardCurrentTurn(t *testing.T) {
	messages := []ChatMessage{
		{Role: "system", Content: "You are a helpful assistant."},
		{Role: "user", Content: "First question"},
		{Role: "assistant", Content: "First answer"},
		{Role: "user", Content: "Second question"},
	}

	req := ForwardCurrentTurn(messages, "test-model")
	if req == nil {
		t.Fatal("Expected a forwarding request, got nil")
	}

	// Should include system message and the last user message.
	if len(req.Messages) != 2 {
		t.Fatalf("Expected 2 messages (system + last user), got %d", len(req.Messages))
	}
	if req.Messages[0].Role != "system" {
		t.Errorf("Expected first message to be system, got %s", req.Messages[0].Role)
	}
	if req.Messages[1].Content != "Second question" {
		t.Errorf("Expected last user message, got %s", req.Messages[1].Content)
	}
	if !req.Stream {
		t.Error("Expected stream to be true")
	}
}

func TestForwardCurrentTurn_Empty(t *testing.T) {
	req := ForwardCurrentTurn(nil, "test-model")
	if req != nil {
		t.Error("Expected nil for empty messages")
	}
}

// --- 7. Classification Hierarchy Tests ---

func TestClassificationSatisfies(t *testing.T) {
	tests := []struct {
		peerClass string
		reqClass  string
		expected  bool
	}{
		{"TS", "UNCLASS", true},
		{"TS", "CUI", true},
		{"TS", "SECRET", true},
		{"TS", "TS", true},
		{"SECRET", "UNCLASS", true},
		{"SECRET", "CUI", true},
		{"SECRET", "SECRET", true},
		{"SECRET", "TS", false},
		{"CUI", "UNCLASS", true},
		{"CUI", "CUI", true},
		{"CUI", "SECRET", false},
		{"UNCLASS", "UNCLASS", true},
		{"UNCLASS", "CUI", false},
		{"UNKNOWN", "UNKNOWN", true},  // Exact match for unknown
		{"UNKNOWN", "UNCLASS", false}, // Unknown doesn't satisfy known
	}

	for _, tt := range tests {
		name := fmt.Sprintf("%s_satisfies_%s", tt.peerClass, tt.reqClass)
		t.Run(name, func(t *testing.T) {
			result := classificationSatisfies(tt.peerClass, tt.reqClass)
			if result != tt.expected {
				t.Errorf("classificationSatisfies(%q, %q) = %v, want %v",
					tt.peerClass, tt.reqClass, result, tt.expected)
			}
		})
	}
}

// --- 8. Peer Tests ---

func TestPeer_IsOnline(t *testing.T) {
	p := &Peer{
		NodeID:       "test",
		LastSeen:     time.Now(),
		MissedChecks: 0,
	}

	if !p.IsOnline(90 * time.Second) {
		t.Error("Freshly seen peer should be online")
	}

	p.MissedChecks = MaxMissedChecks
	if p.IsOnline(90 * time.Second) {
		t.Error("Peer with max missed checks should be offline")
	}

	p.MissedChecks = 0
	p.LastSeen = time.Now().Add(-120 * time.Second)
	if p.IsOnline(90 * time.Second) {
		t.Error("Peer not seen within timeout should be offline")
	}
}

func TestPeer_String(t *testing.T) {
	p := &Peer{
		NodeID:        "abc-123",
		Address:       "10.0.0.1:8787",
		Model:         "Qwen3.5-122B",
		ContextWindow: 65536,
		ThroughputTPS: 100.0,
		Load:          0.25,
		MissedChecks:  0,
	}

	s := p.String()
	if s == "" {
		t.Error("Peer.String() should not be empty")
	}
}
