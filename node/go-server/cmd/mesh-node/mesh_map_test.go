// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/architect"
	"github.com/jeranaias/mycelium/internal/hardware"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

func TestMeshMap_HTMLServed(t *testing.T) {
	rr := httptest.NewRecorder()
	buildMeshMapHandler()(rr, httptest.NewRequest("GET", "/mesh-map", nil))
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("Mycelium Mesh Map")) {
		t.Error("mesh map HTML missing expected title")
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("body.nvg")) {
		t.Error("NVG mode CSS not present")
	}
}

func TestMeshMap_SnapshotIncludesSelf(t *testing.T) {
	cfg := nodeconfig.NodeConfig{
		NodeID:      "node-x",
		DisplayName: "tom-toughbook",
		Tier:        architect.TierStandard,
		Model:       hardware.ModelRecommendation{Model: "gemma-4-26b"},
		Safety:      nodeconfig.SafetyConfig{Classification: "UNCLASS"},
	}
	rr := httptest.NewRecorder()
	buildMeshMapSnapshotHandler(cfg, nil)(rr, httptest.NewRequest("GET", "/mesh-map/api/snapshot", nil))
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	var snap meshMapSnapshot
	if err := json.Unmarshal(rr.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.NodeID != "node-x" {
		t.Errorf("node_id=%q", snap.NodeID)
	}
	if len(snap.Nodes) != 1 || !snap.Nodes[0].Self {
		t.Fatalf("expected exactly 1 node (self), got %d", len(snap.Nodes))
	}
	if snap.Nodes[0].Name != "tom-toughbook" {
		t.Errorf("expected display name in snapshot, got %q", snap.Nodes[0].Name)
	}
	if snap.Status != "isolated" {
		t.Errorf("status=%q want isolated when no peers", snap.Status)
	}
}

func TestMeshMap_DisplayNameFallsBackToNodeID(t *testing.T) {
	cfg := nodeconfig.NodeConfig{NodeID: "n", DisplayName: ""}
	if got := displayNameOrID(cfg); got != "n" {
		t.Errorf("got %q, want n", got)
	}
}

// --- FriendlyBus tests ---

func TestFriendlyBus_PublishToOneSubscriber(t *testing.T) {
	b := NewFriendlyBus()
	ch, cancel := b.Subscribe()
	defer cancel()

	go b.Publish(FriendlyEvent{Severity: "info", Title: "hi", Body: "there"})
	select {
	case e := <-ch:
		if e.Title != "hi" || e.Body != "there" {
			t.Errorf("got %+v", e)
		}
		if e.Time.IsZero() {
			t.Error("Publish should populate Time when zero")
		}
	case <-time.After(time.Second):
		t.Fatal("did not receive event")
	}
}

func TestFriendlyBus_PublishToMultipleSubscribers(t *testing.T) {
	b := NewFriendlyBus()
	const n = 5
	chans := make([]<-chan FriendlyEvent, n)
	cancels := make([]func(), n)
	for i := 0; i < n; i++ {
		chans[i], cancels[i] = b.Subscribe()
	}
	defer func() {
		for _, c := range cancels {
			c()
		}
	}()

	if got := b.SubscriberCount(); got != n {
		t.Errorf("subscriber count=%d want %d", got, n)
	}

	go b.Publish(FriendlyEvent{Severity: "warn", Title: "broadcast"})

	var wg sync.WaitGroup
	for i, ch := range chans {
		wg.Add(1)
		go func(idx int, c <-chan FriendlyEvent) {
			defer wg.Done()
			select {
			case e := <-c:
				if e.Title != "broadcast" {
					t.Errorf("sub %d: %+v", idx, e)
				}
			case <-time.After(time.Second):
				t.Errorf("sub %d did not receive", idx)
			}
		}(i, ch)
	}
	wg.Wait()
}

func TestFriendlyBus_SlowSubscriberDoesNotBlock(t *testing.T) {
	b := NewFriendlyBus()
	// Slow subscriber: subscribe but never read.
	_, cancelSlow := b.Subscribe()
	defer cancelSlow()
	// Fast subscriber: should still get every event.
	fast, cancelFast := b.Subscribe()
	defer cancelFast()

	// Publish more events than the channel buffer (16 in NewFriendlyBus).
	for i := 0; i < 30; i++ {
		b.Publish(FriendlyEvent{Severity: "info", Title: "evt"})
	}

	count := 0
	timeout := time.After(500 * time.Millisecond)
loop:
	for {
		select {
		case <-fast:
			count++
		case <-timeout:
			break loop
		}
	}
	if count == 0 {
		t.Error("fast subscriber received zero events; slow subscriber blocked the bus")
	}
	// Slow subscriber dropped events but the publisher did not block.
	// Anything > 0 here is a pass.
}

func TestFriendlyBus_CancelDetaches(t *testing.T) {
	b := NewFriendlyBus()
	_, cancel := b.Subscribe()
	if b.SubscriberCount() != 1 {
		t.Fatalf("count=%d", b.SubscriberCount())
	}
	cancel()
	if b.SubscriberCount() != 0 {
		t.Errorf("after cancel, count=%d want 0", b.SubscriberCount())
	}
}

// --- SSE handler test ---

func TestEventsStream_DeliversFriendlyEvent(t *testing.T) {
	bus := NewFriendlyBus()
	srv := httptest.NewServer(buildEventsStreamHandler(bus))
	defer srv.Close()

	req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
	req.Header.Set("Accept", "text/event-stream")

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	var resp *http.Response
	select {
	case resp = <-respCh:
	case err := <-errCh:
		t.Fatalf("client: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("client did not connect")
	}
	defer resp.Body.Close()

	// Give the SSE handler a moment to subscribe before publishing,
	// otherwise the first event drops.
	time.Sleep(50 * time.Millisecond)
	bus.Publish(FriendlyEvent{
		Severity: "warn",
		Title:    "Lost contact with teammate",
		Body:     "tom-toughbook missed 3 health checks",
	})

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 8192), 8192)
	deadline := time.Now().Add(3 * time.Second)
	gotEvent := false
	gotData := false
	for scanner.Scan() && time.Now().Before(deadline) {
		line := scanner.Text()
		if line == "event: friendly" {
			gotEvent = true
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "Lost contact") {
			gotData = true
			break
		}
	}
	if !gotEvent {
		t.Error("did not see 'event: friendly' line in stream")
	}
	if !gotData {
		t.Error("did not see expected data payload in stream")
	}
}

func TestMeshStatusOrUnknown_NilMesh(t *testing.T) {
	if got := meshStatusOrUnknown(nil); got != "unknown" {
		t.Errorf("got %q want unknown", got)
	}
}
