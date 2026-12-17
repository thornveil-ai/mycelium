// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bufio"
	"context"
	"encoding/xml"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTAKServer accepts TCP connections + buffers received CoT XML
// frames for assertion. Closes cleanly via Stop().
type fakeTAKServer struct {
	listener net.Listener
	mu       sync.Mutex
	received []string
	wg       sync.WaitGroup
}

func newFakeTAKServer(t *testing.T) *fakeTAKServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeTAKServer{listener: l}
	s.wg.Add(1)
	go s.acceptLoop()
	return s
}

func (s *fakeTAKServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.handle(conn)
	}
}

func (s *fakeTAKServer) handle(c net.Conn) {
	defer s.wg.Done()
	defer c.Close()
	scanner := bufio.NewScanner(c)
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
	for scanner.Scan() {
		s.mu.Lock()
		s.received = append(s.received, scanner.Text())
		s.mu.Unlock()
	}
}

func (s *fakeTAKServer) Addr() string { return s.listener.Addr().String() }

func (s *fakeTAKServer) Received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.received))
	copy(out, s.received)
	return out
}

func (s *fakeTAKServer) WaitForReceive(want int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(s.Received()) >= want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func (s *fakeTAKServer) Stop() {
	_ = s.listener.Close()
	s.wg.Wait()
}

// =====================================================================

func TestTAK_BridgeNilWhenNoServer(t *testing.T) {
	if got := NewTAKBridge(TAKConfig{}); got != nil {
		t.Errorf("expected nil bridge for empty ServerAddr, got %v", got)
	}
}

func TestTAK_NilSafeMethods(t *testing.T) {
	var b *TAKBridge // nil
	if err := b.EmitAnswer(context.Background(), "id", "answer", 0, 0); err != nil {
		t.Errorf("nil EmitAnswer should be no-op, got %v", err)
	}
	if err := b.Close(); err != nil {
		t.Errorf("nil Close should be no-op, got %v", err)
	}
	if b.EmitDefault() {
		t.Errorf("nil EmitDefault should be false")
	}
}

func TestTAK_EmitsValidCoTXML(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()

	b := NewTAKBridge(TAKConfig{
		ServerAddr: srv.Addr(),
		Callsign:   "Test-AI",
		Stale:      time.Hour,
	})
	defer b.Close()

	if err := b.EmitAnswer(context.Background(), "req-001", "the AI answer", 35.6895, 139.6917); err != nil {
		t.Fatalf("EmitAnswer: %v", err)
	}

	if !srv.WaitForReceive(1, 2*time.Second) {
		t.Fatal("server did not receive any frames")
	}
	frames := srv.Received()
	if len(frames) != 1 {
		t.Errorf("frames=%d want 1", len(frames))
	}
	frame := frames[0]
	// Verify it parses as well-formed CoT XML.
	var ev cotEvent
	if err := xml.Unmarshal([]byte(frame), &ev); err != nil {
		t.Fatalf("frame is not valid XML: %v\nframe: %s", err, frame)
	}
	if ev.Version != "2.0" {
		t.Errorf("version=%q want 2.0", ev.Version)
	}
	if ev.Type != "b-m-p-s-m" {
		t.Errorf("type=%q", ev.Type)
	}
	if ev.UID != "mycelium-ai-req-001" {
		t.Errorf("uid=%q", ev.UID)
	}
	if ev.Detail.Contact.Callsign != "Test-AI" {
		t.Errorf("callsign=%q", ev.Detail.Contact.Callsign)
	}
	if !strings.Contains(ev.Detail.Remarks.Body, "the AI answer") {
		t.Errorf("remarks did not contain answer text: %q", ev.Detail.Remarks.Body)
	}
	if ev.Point.Lat == 0 || ev.Point.Lon == 0 {
		t.Errorf("position not populated: lat=%v lon=%v", ev.Point.Lat, ev.Point.Lon)
	}
}

func TestTAK_HighUncertaintyForUnknownPosition(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()
	b := NewTAKBridge(TAKConfig{ServerAddr: srv.Addr()})
	defer b.Close()

	// No position passed; defaults are 0,0 -> bridge should emit
	// huge CE/LE so ATAK does not render pinpoint.
	if err := b.EmitAnswer(context.Background(), "no-pos", "answer", 0, 0); err != nil {
		t.Fatal(err)
	}
	srv.WaitForReceive(1, 2*time.Second)
	var ev cotEvent
	_ = xml.Unmarshal([]byte(srv.Received()[0]), &ev)
	if ev.Point.CE < 1000 {
		t.Errorf("CE=%v should be huge for unknown position", ev.Point.CE)
	}
}

func TestTAK_StaleHorizonRespected(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()
	b := NewTAKBridge(TAKConfig{ServerAddr: srv.Addr(), Stale: 5 * time.Minute})
	defer b.Close()

	_ = b.EmitAnswer(context.Background(), "req", "x", 0, 0)
	srv.WaitForReceive(1, 2*time.Second)

	var ev cotEvent
	_ = xml.Unmarshal([]byte(srv.Received()[0]), &ev)

	startT, _ := time.Parse("2006-01-02T15:04:05Z", ev.Start)
	staleT, _ := time.Parse("2006-01-02T15:04:05Z", ev.Stale)
	delta := staleT.Sub(startT)
	if delta < 4*time.Minute || delta > 6*time.Minute {
		t.Errorf("stale horizon=%v want ~5m", delta)
	}
}

func TestTAK_ReconnectsOnDirtyConnection(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()
	b := NewTAKBridge(TAKConfig{ServerAddr: srv.Addr()})
	defer b.Close()

	// First emit: success, opens connection.
	if err := b.EmitAnswer(context.Background(), "first", "alpha", 0, 0); err != nil {
		t.Fatalf("first emit: %v", err)
	}
	srv.WaitForReceive(1, 2*time.Second)

	// Force the bridge to think the connection is dirty so the
	// next emit triggers a reconnect.
	b.mu.Lock()
	b.dirty = true
	b.mu.Unlock()

	if err := b.EmitAnswer(context.Background(), "second", "beta", 0, 0); err != nil {
		t.Fatalf("post-reconnect emit: %v", err)
	}
	if !srv.WaitForReceive(2, 2*time.Second) {
		t.Errorf("server did not receive second frame after reconnect")
	}
}

// =====================================================================
// Opt-in detection
// =====================================================================

func TestTAK_ShouldEmitNilBridge(t *testing.T) {
	if ShouldEmitTAK(&ChatCompletionRequest{Model: "x:tak"}, nil) {
		t.Error("nil bridge must always return false")
	}
}

func TestTAK_ShouldEmitOnSuffix(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()
	b := NewTAKBridge(TAKConfig{ServerAddr: srv.Addr()})
	defer b.Close()

	if !ShouldEmitTAK(&ChatCompletionRequest{Model: "gemma:tak"}, b) {
		t.Error("model with :tak suffix should opt in")
	}
	if ShouldEmitTAK(&ChatCompletionRequest{Model: "gemma"}, b) {
		t.Error("model without :tak suffix should NOT opt in (default off)")
	}
}

func TestTAK_ShouldEmitDefaultOn(t *testing.T) {
	srv := newFakeTAKServer(t)
	defer srv.Stop()
	b := NewTAKBridge(TAKConfig{ServerAddr: srv.Addr(), EmitDefault: true})
	defer b.Close()

	if !ShouldEmitTAK(&ChatCompletionRequest{Model: "gemma"}, b) {
		t.Error("EmitDefault=true should opt in regardless of model name")
	}
}

func TestTAK_StripSuffixIdempotent(t *testing.T) {
	cases := map[string]string{
		"gemma":       "gemma",
		"gemma:tak":   "gemma",
		"":            "",
		"x":           "x",
		"x:tak:tak":   "x:tak", // strips one suffix; chained handled per-call
	}
	for in, want := range cases {
		if got := StripTAKSuffix(in); got != want {
			t.Errorf("StripTAKSuffix(%q)=%q want %q", in, got, want)
		}
	}
}

// =====================================================================
// takCaptureWriter (chat-handler integration)
// =====================================================================

func TestTAKCapture_AssistantContentExtraction(t *testing.T) {
	rr := httptest.NewRecorder()
	w, cap := wrapTAKCapture(rr)
	// Simulate an SSE stream like our chat handler emits.
	frames := []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"from \"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"AI\"}}]}\n\n",
		"data: [DONE]\n\n",
	}
	for _, f := range frames {
		if _, err := w.Write([]byte(f)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	if got := cap.AssistantContent(); got != "hello from AI" {
		t.Errorf("AssistantContent=%q want 'hello from AI'", got)
	}
	if cap.RequestID() == "" {
		t.Error("RequestID should be populated")
	}
}

func TestTAKCapture_HandlesNonStreamingMessageFormat(t *testing.T) {
	rr := httptest.NewRecorder()
	w, cap := wrapTAKCapture(rr)
	// Non-streaming (some backends emit a single completion event).
	body := "data: {\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"single shot\"}}]}\n\n"
	w.Write([]byte(body))
	if got := cap.AssistantContent(); got != "single shot" {
		t.Errorf("got %q", got)
	}
}

func TestTAKCapture_TruncatesAtCap(t *testing.T) {
	rr := httptest.NewRecorder()
	w, cap := wrapTAKCapture(rr)
	// Write 2 MB; cap is 1 MB. Buffer should hold only 1 MB.
	huge := strings.Repeat("x", takCaptureCap*2)
	w.Write([]byte(huge))
	if cap.buf.Len() != takCaptureCap {
		t.Errorf("buf len=%d want %d (cap)", cap.buf.Len(), takCaptureCap)
	}
}

func TestTAKCapture_NilSafeAssistantContent(t *testing.T) {
	var c *takCaptureWriter
	if got := c.AssistantContent(); got != "" {
		t.Errorf("nil receiver should return empty, got %q", got)
	}
	if got := c.RequestID(); got != "" {
		t.Errorf("nil receiver RequestID should be empty, got %q", got)
	}
}

func TestTAKCapture_RewriteRequestModel(t *testing.T) {
	in := []byte(`{"model":"gemma:tak","messages":[{"role":"user","content":"hi"}]}`)
	out := rewriteRequestModel(in, "gemma")
	if !strings.Contains(string(out), `"model":"gemma"`) {
		t.Errorf("rewrite did not strip suffix: %s", out)
	}
	if strings.Contains(string(out), ":tak") {
		t.Errorf("rewrite left :tak in body: %s", out)
	}
}
