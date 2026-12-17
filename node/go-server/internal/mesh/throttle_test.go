// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"compress/gzip"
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

// ============================================================================
// THROTTLED LISTENER (SATCOM-class simulation)
// ============================================================================

// throttledListener wraps a net.Listener and shapes every accepted
// connection: each Read/Write blocks long enough to model a target
// bandwidth, plus an upfront latency penalty per connection. Crude but
// sufficient to demonstrate that the mesh keeps working under
// SATCOM-class throttle (256 kbps + 600 ms RTT).
type throttledListener struct {
	net.Listener
	bytesPerSec int
	latency     time.Duration
}

func (t *throttledListener) Accept() (net.Conn, error) {
	c, err := t.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &throttledConn{Conn: c, bytesPerSec: t.bytesPerSec, latency: t.latency, opened: time.Now()}, nil
}

type throttledConn struct {
	net.Conn
	bytesPerSec int
	latency     time.Duration
	opened      time.Time
	latencyPaid bool
}

func (t *throttledConn) Read(p []byte) (int, error) {
	if !t.latencyPaid {
		time.Sleep(t.latency)
		t.latencyPaid = true
	}
	return t.shape(t.Conn.Read(p))
}

func (t *throttledConn) Write(p []byte) (int, error) {
	if !t.latencyPaid {
		time.Sleep(t.latency)
		t.latencyPaid = true
	}
	return t.shape(t.Conn.Write(p))
}

// shape introduces a sleep proportional to the byte count + bytesPerSec
// budget. Result rounds up to 1 ms minimum so we don't burn CPU on
// sub-millisecond shaping.
func (t *throttledConn) shape(n int, err error) (int, error) {
	if n <= 0 || t.bytesPerSec <= 0 {
		return n, err
	}
	delay := time.Duration(float64(n) / float64(t.bytesPerSec) * float64(time.Second))
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	time.Sleep(delay)
	return n, err
}

// throttledServer runs handler over a throttled listener and returns
// the URL + cleanup. bytesPerSec ~ 32000 gives 256 kbps (BGAN low-end
// SATCOM), 12500 gives 100 kbps (degraded radio bridge). latency
// approximates one-way RTT half: 300 ms for SATCOM.
func throttledServer(t *testing.T, h http.Handler, bytesPerSec int, latency time.Duration) (string, func()) {
	t.Helper()
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	listener := &throttledListener{Listener: raw, bytesPerSec: bytesPerSec, latency: latency}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(listener) }()
	url := "http://" + raw.Addr().String()
	close := func() {
		shutdownCtx, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = srv.Shutdown(shutdownCtx)
		_ = raw.Close()
	}
	return url, close
}

// ============================================================================
// TESTS
// ============================================================================

func TestThrottle_SATCOMClassRoundTrip(t *testing.T) {
	// Simulate 256 kbps + 300 ms latency: a realistic BGAN low-end
	// SATCOM link. Verify a typical chat-completion SSE relay still
	// returns within budget.
	const (
		bytesPerSec = 32000          // 256 kbps
		latency     = 300 * time.Millisecond
		budget      = 12 * time.Second // generous: covers handshake + ~50 KB stream
	)

	// Stub backend serves a small SSE stream.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		for i := 0; i < 5; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"chunk-%d \"}}]}\n\n", i)
			flusher.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer backend.Close()

	// Mesh node serving the chat handler over a throttled listener.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("throttle-node")
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", NewChatHandler(ChatHandlerOptions{
		BackendURL: backend.URL,
		Logger:     logger,
	}))
	url, closeSrv := throttledServer(t, mux, bytesPerSec, latency)
	defer closeSrv()

	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)

	start := time.Now()
	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	rdr, err := MaybeUnwrapGzip(resp)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	defer rdr.Close()
	out, err := io.ReadAll(rdr)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	elapsed := time.Since(start)

	if !strings.Contains(string(out), "[DONE]") {
		t.Errorf("missing [DONE]: %q", out)
	}
	if elapsed > budget {
		t.Errorf("SATCOM round-trip took %v; expected <%v", elapsed, budget)
	}
	t.Logf("SATCOM-class round-trip: %v under %d bps + %v latency, gzip=%v",
		elapsed, bytesPerSec*8, latency, IsGzipResponse(resp))
}

// ============================================================================
// COMPRESSION CORRECTNESS TESTS
// ============================================================================

func TestCompress_AcceptsGzip(t *testing.T) {
	cases := map[string]bool{
		"":                false,
		"gzip":            true,
		"GZIP":            true,
		"deflate":         false,
		"deflate, gzip":   true,
		"gzip;q=0.8":      true,
		"identity":        false,
	}
	for hdr, want := range cases {
		req, _ := http.NewRequest("GET", "/", nil)
		if hdr != "" {
			req.Header.Set("Accept-Encoding", hdr)
		}
		got := AcceptsGzip(req)
		if got != want {
			t.Errorf("AcceptsGzip(%q)=%v want %v", hdr, got, want)
		}
	}
}

func TestCompress_ServerWrapsWhenAccepted(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w, closeGzip := MaybeWrapGzip(w, r)
		defer closeGzip()
		// Simulate an SSE stream.
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "data: hello\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		fmt.Fprint(w, "data: world\n\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// With Accept-Encoding: gzip the response is gzip-encoded.
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Errorf("Content-Encoding=%q want gzip", resp.Header.Get("Content-Encoding"))
	}
	if !strings.Contains(resp.Header.Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary header missing Accept-Encoding: %q", resp.Header.Get("Vary"))
	}

	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gz.Close()
	body, _ := io.ReadAll(gz)
	if !strings.Contains(string(body), "data: hello") || !strings.Contains(string(body), "data: world") {
		t.Errorf("decoded body missing expected events: %q", body)
	}
}

func TestCompress_ServerSkipsWhenNotAccepted(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w, closeGzip := MaybeWrapGzip(w, r)
		defer closeGzip()
		fmt.Fprint(w, "plaintext")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") == "gzip" {
		t.Error("server gzipped despite no Accept-Encoding")
	}
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(body, []byte("plaintext")) {
		t.Errorf("body=%q want plaintext", body)
	}
}

func TestCompress_ClientUnwrapsGzip(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		fmt.Fprint(gz, "compressed-payload")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	rdr, err := MaybeUnwrapGzip(resp)
	if err != nil {
		t.Fatalf("MaybeUnwrapGzip: %v", err)
	}
	defer rdr.Close()
	out, _ := io.ReadAll(rdr)
	if !bytes.Equal(out, []byte("compressed-payload")) {
		t.Errorf("decoded=%q", out)
	}
}

func TestCompress_ClientPassesThroughPlaintext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "plain")
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	rdr, err := MaybeUnwrapGzip(resp)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	out, _ := io.ReadAll(rdr)
	if !bytes.Equal(out, []byte("plain")) {
		t.Errorf("got=%q", out)
	}
}

func TestCompress_VaryHeaderAppendsCorrectly(t *testing.T) {
	h := http.Header{}
	h.Set("Vary", "Origin")
	addVaryAcceptEncoding(h)
	got := h.Get("Vary")
	if got != "Origin, Accept-Encoding" {
		t.Errorf("Vary=%q want 'Origin, Accept-Encoding'", got)
	}

	// Idempotent: calling twice does not duplicate.
	addVaryAcceptEncoding(h)
	if h.Get("Vary") != "Origin, Accept-Encoding" {
		t.Errorf("Vary duplicated on second call: %q", h.Get("Vary"))
	}
}
