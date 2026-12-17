// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// ============================================================================
// FORWARDING TYPES
// ============================================================================

// ChatMessage is an OpenAI-compatible chat message for forwarding.
// Compatible with the existing internal/server ChatRequest message format.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatCompletionRequest is the OpenAI-compatible request forwarded to a peer.
// Only the current turn is forwarded — full context stays local.
type ChatCompletionRequest struct {
	Model       string        `json:"model"`
	Messages    []ChatMessage `json:"messages"`
	Stream      bool          `json:"stream"`
	Temperature float64       `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

// ForwardResult contains metadata about a completed forwarding operation.
type ForwardResult struct {
	// PeerNodeID is the node that handled the request.
	PeerNodeID string

	// LatencyMs is the round-trip time in milliseconds (time to first byte for streaming).
	LatencyMs int64

	// StatusCode is the HTTP status code from the peer.
	StatusCode int

	// Error, if non-nil, describes why forwarding failed.
	Error error
}

// ============================================================================
// FORWARDER
// ============================================================================

// Forwarder handles forwarding chat completion requests to peer nodes
// in the mesh and streaming the SSE response back to the original caller.
type Forwarder struct {
	client         *http.Client
	logger         *slog.Logger
	connectTimeout time.Duration
	pins           *PinStore // nil = TOFU mode (no fingerprint enforcement)
}

// NewForwarder creates a new Forwarder with sensible HTTP client defaults.
// connectTimeoutSec sets the maximum time to wait for the peer to start
// responding. If <= 0, defaults to 30 seconds. Plaintext-only; for
// TLS-aware forwarding use NewForwarderWithPins.
func NewForwarder(logger *slog.Logger, connectTimeoutSec int) *Forwarder {
	return NewForwarderWithPins(logger, connectTimeoutSec, nil)
}

// NewForwarderWithPins creates a Forwarder that speaks TLS to peers
// whose Address starts with "https://" and validates the peer's cert
// fingerprint against the supplied PinStore. When pins is nil, TLS
// connections fall through to TOFU mode (cert presence enforced, no
// fingerprint check). Plaintext peer addresses (raw "host:port") still
// work; the http.Transport selects scheme per request.
func NewForwarderWithPins(logger *slog.Logger, connectTimeoutSec int, pins *PinStore) *Forwarder {
	if connectTimeoutSec <= 0 {
		connectTimeoutSec = 30
	}
	pinResolver := func(serverName string) string {
		if pins == nil {
			return ""
		}
		return pins.Get(serverName)
	}
	return &Forwarder{
		client: &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				MaxIdleConnsPerHost:   4,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: time.Duration(connectTimeoutSec) * time.Second,
				TLSClientConfig:       MeshClientTLSConfig(pinResolver),
			},
		},
		logger:         logger.With("subsystem", "forwarder"),
		connectTimeout: time.Duration(connectTimeoutSec) * time.Second,
		pins:           pins,
	}
}

// Forward sends a chat completion request to a peer node and returns the
// raw HTTP response for SSE streaming. The caller is responsible for reading
// and closing the response body.
//
// Only the current turn (last user message) is forwarded to the peer. This
// keeps context local and minimizes data sent over the mesh.
//
// On success, the returned *http.Response has status 200 and a streaming
// body in SSE format. The caller should relay the body directly to the
// original client.
//
// On failure (network error, non-200 response), an error is returned and
// the caller should fall back to local inference. The ForwardResult is always
// populated (even on error) to allow logging and reputation updates.
func (f *Forwarder) Forward(ctx context.Context, peer *Peer, req *ChatCompletionRequest) (*http.Response, *ForwardResult, error) {
	if peer == nil {
		return nil, nil, fmt.Errorf("mesh/forwarder: peer is nil")
	}
	if req == nil {
		return nil, nil, fmt.Errorf("mesh/forwarder: request is nil")
	}

	// Use the parent context for the request so the body stays readable
	// for the lifetime of the stream. The previous design wrapped ctx in
	// a 30s connect-timeout context and deferred its cancel, which
	// silently killed the response body the moment Forward returned.
	// The transport's ResponseHeaderTimeout (set in NewForwarder) caps
	// connect-to-first-byte; the parent ctx governs the rest.

	start := time.Now()
	peerURL := peerScheme(peer.Address) + peer.Address + "/v1/chat/completions"
	// peerScheme tolerates addresses that already carry a scheme.
	if strings.HasPrefix(peer.Address, "http://") || strings.HasPrefix(peer.Address, "https://") {
		peerURL = strings.TrimRight(peer.Address, "/") + "/v1/chat/completions"
	}

	// Ensure streaming is enabled for relay.
	req.Stream = true

	body, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("mesh/forwarder: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, peerURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("mesh/forwarder: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Accept-Encoding", "gzip")
	httpReq.Header.Set("X-Mycelium-Forwarded-By", peer.NodeID)

	f.logger.Info("forward start",
		"peer_node_id", peer.NodeID,
		"url", peerURL,
		"messages", len(req.Messages),
	)

	resp, err := f.client.Do(httpReq)
	latencyMs := time.Since(start).Milliseconds()

	result := &ForwardResult{
		PeerNodeID: peer.NodeID,
		LatencyMs:  latencyMs,
	}

	if err != nil {
		result.Error = err
		f.logger.Error("forward failed",
			"peer_node_id", peer.NodeID,
			"latency_ms", latencyMs,
			"error", err,
		)
		return nil, result, fmt.Errorf("mesh/forwarder: peer %s unreachable: %w", peer.NodeID, err)
	}

	result.StatusCode = resp.StatusCode

	if resp.StatusCode != http.StatusOK {
		// Read the error body for logging, then close.
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		result.Error = fmt.Errorf("peer returned status %d", resp.StatusCode)
		f.logger.Error("forward peer error",
			"peer_node_id", peer.NodeID,
			"status", resp.StatusCode,
			"latency_ms", latencyMs,
			"body", string(errBody),
		)
		return nil, result, fmt.Errorf("mesh/forwarder: peer %s returned status %d", peer.NodeID, resp.StatusCode)
	}

	f.logger.Info("forward connected",
		"peer_node_id", peer.NodeID,
		"status", resp.StatusCode,
		"latency_ms", latencyMs,
	)

	return resp, result, nil
}

// RelaySSE reads an SSE stream from a peer response and writes each event
// to the provided http.ResponseWriter. It returns when the stream ends
// (receives [DONE]) or the context is cancelled.
//
// This function handles the SSE relay transparently -- the original client
// cannot distinguish between a local and a forwarded response. When the
// peer compressed the response (Content-Encoding: gzip), RelaySSE decodes
// it on the fly so the relayed bytes match what an uncompressed peer
// would have produced. Callers who want the relayed traffic itself
// compressed should wrap w via MaybeWrapGzip before calling.
func (f *Forwarder) RelaySSE(ctx context.Context, w http.ResponseWriter, peerResp *http.Response) error {
	if peerResp == nil || peerResp.Body == nil {
		return fmt.Errorf("mesh/forwarder: no response body to relay")
	}

	body, err := MaybeUnwrapGzip(peerResp)
	if err != nil {
		peerResp.Body.Close()
		return fmt.Errorf("mesh/forwarder: gzip wrap: %w", err)
	}
	defer body.Close()

	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("mesh/forwarder: ResponseWriter does not implement http.Flusher")
	}

	// Set SSE headers. Content-Encoding is intentionally NOT mirrored:
	// MaybeUnwrapGzip already decoded the peer body, so the relayed
	// stream is plaintext SSE. If the original caller advertised gzip
	// support, the surrounding handler should have wrapped w in
	// MaybeWrapGzip before calling RelaySSE.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Mycelium-Source", peerResp.Header.Get("X-Mycelium-Node-ID"))
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	scanner := bufio.NewScanner(body)
	// Increase buffer size for large SSE events.
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			f.logger.Info("relay cancelled", "reason", ctx.Err())
			return ctx.Err()
		default:
		}

		line := scanner.Text()

		// Write each SSE line to the client.
		if _, err := fmt.Fprintf(w, "%s\n", line); err != nil {
			return fmt.Errorf("mesh/forwarder: write to client: %w", err)
		}

		// Flush after empty lines (SSE event boundary) or data lines.
		if line == "" || strings.HasPrefix(line, "data:") {
			flusher.Flush()
		}

		// Check for the SSE stream terminator.
		if strings.TrimSpace(line) == "data: [DONE]" {
			flusher.Flush()
			return nil
		}
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("mesh/forwarder: read peer stream: %w", err)
	}

	return nil
}

// peerScheme returns "https://" for addresses that should use TLS, else
// "http://". An address is considered TLS when:
//   - it explicitly starts with "https://"
//   - the host portion is followed by a port that matches the tactical mesh
//     default of 8443 (reserved for TLS in v1.0)
//
// This lets nodes self-advertise their TLS readiness via the port number
// without a separate registry field. Plaintext (8787, 8092) stays HTTP.
func peerScheme(address string) string {
	if strings.HasPrefix(address, "https://") {
		return ""
	}
	if strings.HasSuffix(address, ":8443") {
		return "https://"
	}
	return "http://"
}

// ForwardCurrentTurn extracts the current turn (last user message) from a
// full message history and creates a minimal forwarding request.
// This keeps the full conversation context local while only sending the
// current query to the peer.
func ForwardCurrentTurn(messages []ChatMessage, model string) *ChatCompletionRequest {
	if len(messages) == 0 {
		return nil
	}

	// Find the last user message to forward.
	var forwardMsgs []ChatMessage

	// Include system message if present (peer needs it for behavior).
	if messages[0].Role == "system" {
		forwardMsgs = append(forwardMsgs, messages[0])
	}

	// Find the last user message.
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			forwardMsgs = append(forwardMsgs, messages[i])
			break
		}
	}

	if len(forwardMsgs) == 0 {
		return nil
	}

	return &ChatCompletionRequest{
		Model:    model,
		Messages: forwardMsgs,
		Stream:   true,
	}
}
