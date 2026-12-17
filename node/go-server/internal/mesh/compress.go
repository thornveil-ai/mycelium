// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: bandwidth-aware mesh transport.
//
// tactical SOF operators run over LTE / 5G NSA / BGAN SATCOM / radio bridge.
// Every byte counts. Inference SSE streams are highly compressible
// (JSON deltas with repeated framing); gzip cuts wire bytes by 70-85%
// at modest CPU cost.
//
// Design:
//
//   - Forwarder client always advertises Accept-Encoding: gzip on
//     requests to peers. The client transparently decompresses
//     responses before handing the body to RelaySSE.
//   - Server side (NewChatHandler) gzips its SSE response body when
//     the caller advertises Accept-Encoding: gzip. Streamed responses
//     stay flushed event-by-event.
//   - Plaintext request bodies are kept as-is; chat completion
//     requests are typically ~1-3 KB and the JSON parse cost on a
//     fresh decompress is comparable to the wire saving.
//
// Stdlib compress/gzip rather than zstd. Reasons: no new dep surface,
// works on every Go version we support, ~10% less compression than
// zstd is acceptable for Mycelium v1.0. Switch to zstd in v1.1 if
// throughput on contested links justifies the dep.
package mesh

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// AcceptsGzip reports whether the client advertised gzip support via
// the Accept-Encoding header.
func AcceptsGzip(r *http.Request) bool {
	enc := r.Header.Get("Accept-Encoding")
	if enc == "" {
		return false
	}
	for _, part := range strings.Split(enc, ",") {
		token := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(token, "gzip") {
			return true
		}
	}
	return false
}

// IsGzipResponse reports whether the response body is gzip-encoded
// based on the Content-Encoding header.
func IsGzipResponse(resp *http.Response) bool {
	return resp != nil && strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip")
}

// ============================================================================
// SERVER-SIDE GZIP WRITER
// ============================================================================

// gzipResponseWriter wraps http.ResponseWriter to gzip the response
// body. Implements http.Flusher so the underlying SSE flush path
// keeps working: each flush emits a gzip frame which the receiving
// gzip.Reader can decode incrementally.
type gzipResponseWriter struct {
	http.ResponseWriter
	gz      *gzip.Writer
	flusher http.Flusher
}

// newGzipResponseWriter wraps w with gzip encoding. The caller MUST
// call Close (typically deferred) to flush the gzip footer; otherwise
// the receiver will see a truncated stream. ALWAYS use this via
// MaybeWrapGzip to avoid wrapping when the caller did not advertise
// gzip support.
func newGzipResponseWriter(w http.ResponseWriter) *gzipResponseWriter {
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(w)
	return &gzipResponseWriter{
		ResponseWriter: w,
		gz:             gz,
		flusher:        asFlusher(w),
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) { return g.gz.Write(p) }

// Flush forwards through the gzip writer so each SSE event is emitted
// as its own deflate frame.
func (g *gzipResponseWriter) Flush() {
	_ = g.gz.Flush()
	if g.flusher != nil {
		g.flusher.Flush()
	}
}

// Close flushes the gzip footer + returns the writer to the pool. Safe
// to call multiple times.
func (g *gzipResponseWriter) Close() error {
	if g.gz == nil {
		return nil
	}
	err := g.gz.Close()
	gzipWriterPool.Put(g.gz)
	g.gz = nil
	return err
}

func asFlusher(w http.ResponseWriter) http.Flusher {
	if f, ok := w.(http.Flusher); ok {
		return f
	}
	return nil
}

// gzipWriterPool reuses gzip.Writer allocations across requests; gzip
// allocates ~256 KiB of compression state per instance and the
// forwarder hot path can run hundreds of these per minute on a busy
// node.
var gzipWriterPool = sync.Pool{
	New: func() interface{} {
		// io.Discard is the placeholder; Reset will swap in the real writer.
		return gzip.NewWriter(io.Discard)
	},
}

// MaybeWrapGzip wraps w in a gzipResponseWriter when the request
// advertises gzip support, sets Content-Encoding + Vary headers, and
// returns the wrapped writer plus a cleanup function the caller must
// defer. When the request does not advertise gzip, the original w is
// returned unchanged with a no-op cleanup.
//
// This is the single integration point: callers wrap once at entry
// and write through the returned ResponseWriter as if it were the
// original.
func MaybeWrapGzip(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, func()) {
	if !AcceptsGzip(r) {
		return w, func() {}
	}
	w.Header().Set("Content-Encoding", "gzip")
	addVaryAcceptEncoding(w.Header())
	gzw := newGzipResponseWriter(w)
	return gzw, func() { _ = gzw.Close() }
}

// addVaryAcceptEncoding appends Accept-Encoding to the Vary header,
// preserving any existing values.
func addVaryAcceptEncoding(h http.Header) {
	existing := h.Get("Vary")
	if existing == "" {
		h.Set("Vary", "Accept-Encoding")
		return
	}
	for _, v := range strings.Split(existing, ",") {
		if strings.EqualFold(strings.TrimSpace(v), "Accept-Encoding") {
			return
		}
	}
	h.Set("Vary", existing+", Accept-Encoding")
}

// ============================================================================
// CLIENT-SIDE GZIP READER
// ============================================================================

// MaybeUnwrapGzip returns an io.Reader that transparently decompresses
// the response body when Content-Encoding: gzip is set. The caller must
// close the returned reader; it owns the underlying body close.
func MaybeUnwrapGzip(resp *http.Response) (io.ReadCloser, error) {
	if !IsGzipResponse(resp) {
		return resp.Body, nil
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return resp.Body, err
	}
	return &gzipBodyCloser{gz: gz, body: resp.Body}, nil
}

// gzipBodyCloser pairs the gzip.Reader with the underlying http.Response.Body
// so callers only need to call Close once.
type gzipBodyCloser struct {
	gz   *gzip.Reader
	body io.ReadCloser
}

func (g *gzipBodyCloser) Read(p []byte) (int, error) { return g.gz.Read(p) }

func (g *gzipBodyCloser) Close() error {
	gzErr := g.gz.Close()
	bodyErr := g.body.Close()
	if gzErr != nil {
		return gzErr
	}
	return bodyErr
}
