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

// ChatHandlerOptions configures a chat-completion handler with layered
// local backend then mesh fallback. All fields except Mesh are optional;
// if Mesh is nil and BackendURL is empty, the handler always returns 503.
type ChatHandlerOptions struct {
	// BackendURL is the upstream OpenAI-compatible inference server URL.
	// When empty, local backend is skipped and mesh fallback runs first.
	BackendURL string

	// BackendAPIKey is the optional Bearer token sent to the local backend.
	BackendAPIKey string

	// Classification is the data classification floor used when selecting
	// peers. Defaults to "UNCLASS" when empty.
	Classification string

	// Mesh is the live mesh coordinator used for peer selection and
	// forwarding. May be nil to disable mesh fallback (local-only).
	Mesh *Mesh

	// Logger is the structured logger; nil falls back to slog.Default().
	Logger *slog.Logger
}

// NewChatHandler returns a POST /v1/chat/completions handler with the
// layered fallback contract:
//
//  1. Try the local backend at opts.BackendURL. If it answers, proxy
//     bytes directly (preserves SSE streaming).
//  2. If local is unreachable or returns 5xx, hand off to the mesh router
//     to pick the best peer and forward via the package Forwarder.
//  3. If no peer can serve, return 503 with a diagnostic JSON body.
//
// This is the load-bearing endpoint that turns "the mesh registry has
// peers" into "the mesh actually pools inference."
func NewChatHandler(opts ChatHandlerOptions) http.HandlerFunc {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	classification := opts.Classification
	if classification == "" {
		classification = "UNCLASS"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// Bandwidth-aware: wrap the response writer in gzip when the
		// caller advertises support. For SSE streaming, gzip flush per
		// event preserves real-time feel while compressing 70-85% of
		// the JSON delta wire bytes.
		w, closeGzip := MaybeWrapGzip(w, r)
		defer closeGzip()

		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024))
		if err != nil {
			http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		var parsed ChatCompletionRequest
		if err := json.Unmarshal(body, &parsed); err != nil {
			// We can still try to forward an unparseable body to the local
			// backend; mesh forwarding requires a parsed request though.
			parsed = ChatCompletionRequest{Stream: true}
		}

		// Operator activity signal for the dead-man switch.
		if opts.Mesh != nil {
			opts.Mesh.DeadMan().Touch()
		}

		// Mission KB RAG (Day 21): when the request opts in via the
		// ":rag" model suffix, embed the operator's last user message,
		// retrieve the top-K matching chunks, inject them as a system
		// message before the user turn. Strip the suffix before
		// backend dispatch so the upstream model never sees it.
		if opts.Mesh != nil && opts.Mesh.MissionKB() != nil && HasRAGSuffix(parsed.Model) {
			parsed.Model = StripRAGSuffix(parsed.Model)
			body = rewriteRequestModel(body, parsed.Model)
			if augmented := augmentWithMissionKB(r.Context(), &parsed, opts.Mesh.MissionKB(), logger); augmented != nil {
				body = augmented
			}
		}

		// Distributed MoE (Day 22-23, the core mechanism): when the
		// request opts in via the ":moe" model suffix, route the
		// generation through the coordinator instead of the local
		// backend. Coordinator dispatches per-token expert calls
		// across the team's expert-hosting peers and streams tokens
		// back as SSE deltas. Operator workflow is unchanged --
		// they get a normal SSE stream; the wire underneath is the
		// resilience demo.
		if opts.Mesh != nil && opts.Mesh.MoE() != nil && HasMoESuffix(parsed.Model) {
			parsed.Model = StripMoESuffix(parsed.Model)
			handleMoEGenerate(r.Context(), w, &parsed, opts.Mesh.MoE(), logger)
			return
		}

		// TAK / ATAK CoT emission: when this request opts in (model
		// suffix ":tak" or node-default), wrap w in a capture
		// writer that tees the SSE stream into a buffer. After the
		// handler returns, parse the buffer + emit a CoT marker to
		// the team's TAK server. The tee is OUTSIDE the gzip
		// wrapper so we capture plaintext SSE.
		var takFlush func()
		if opts.Mesh != nil && opts.Mesh.TAK() != nil {
			bridge := opts.Mesh.TAK()
			if ShouldEmitTAK(&parsed, bridge) {
				// Strip the ":tak" hint before backend dispatch so the
				// backend doesn't reject an unknown model variant.
				if hasTAKSuffix(parsed.Model) {
					parsed.Model = StripTAKSuffix(parsed.Model)
					body = rewriteRequestModel(body, parsed.Model)
				}
				var capture *takCaptureWriter
				w, capture = wrapTAKCapture(w)
				takFlush = func() {
					answer := capture.AssistantContent()
					if answer == "" {
						return
					}
					emitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if err := bridge.EmitAnswer(emitCtx, capture.RequestID(), answer, 0, 0); err != nil {
						logger.Warn("tak: emit failed", "err", err)
					} else {
						logger.Info("tak: CoT emitted", "bytes", len(answer))
					}
				}
				defer takFlush()
			}
		}

		// Phase 1: try local backend.
		if proxied := tryLocalBackend(r.Context(), w, body, opts.BackendURL, opts.BackendAPIKey, logger); proxied {
			return
		}

		// Phase 2: try mesh forwarding.
		if forwarded := tryMeshForward(r.Context(), w, &parsed, classification, opts.Mesh, logger); forwarded {
			return
		}

		// Phase 3: no path worked.
		peerCount := 0
		if opts.Mesh != nil {
			peerCount = opts.Mesh.Registry().Count()
		}
		http.Error(w,
			fmt.Sprintf(`{"error":"no inference path available","local_backend":"%s","mesh_peers":%d,"hint":"start a backend at the configured URL or peer with a node that has one"}`,
				opts.BackendURL, peerCount),
			http.StatusServiceUnavailable)
	}
}

// tryLocalBackend attempts to proxy the request directly to the
// configured backend. Returns true if the proxy completed (success or
// caller-visible error response). Returns false if the backend was
// unreachable AND no response has been written yet, signaling that mesh
// fallback should be tried.
func tryLocalBackend(ctx context.Context, w http.ResponseWriter, body []byte, backendURL, apiKey string, logger *slog.Logger) bool {
	if backendURL == "" {
		return false
	}
	target := strings.TrimRight(backendURL, "/") + "/v1/chat/completions"
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	// Short connect timeout so we can fail-fast to mesh if backend is down.
	transport := &http.Transport{
		ResponseHeaderTimeout: 5 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}
	client := &http.Client{Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		logger.Debug("local backend unreachable, will try mesh", "err", err, "url", target)
		return false
	}
	defer resp.Body.Close()

	// 5xx from local: don't proxy garbage; let mesh try.
	if resp.StatusCode >= 500 {
		logger.Debug("local backend 5xx, will try mesh", "status", resp.StatusCode)
		return false
	}

	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	flushable, _ := w.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return true
			}
			if flushable != nil {
				flushable.Flush()
			}
		}
		if rerr == io.EOF {
			return true
		}
		if rerr != nil {
			return true
		}
	}
}

// tryMeshForward picks the best peer from the registry and streams the
// response back via the package Forwarder. Returns true if a peer
// answered (success or error), false if no usable peer exists.
//
// Peer selection: when the request carries a language hint
// ("model: gemma:lang/zh"), prefer peers that advertise that language
// code. Falls back to the standard SelectBest if no language-capable
// peer is online.
func tryMeshForward(ctx context.Context, w http.ResponseWriter, req *ChatCompletionRequest, classification string, m *Mesh, logger *slog.Logger) bool {
	if m == nil {
		return false
	}

	// Language-aware routing: if the operator opted into a specific
	// language via the model name suffix, prefer a peer that hosts
	// that language. Strip the hint before forwarding so the peer's
	// backend never sees it.
	var peer *Peer
	if hint := LanguageHint(req.Model); hint != "" {
		peer = SelectPeerForLanguage(m.Registry(), hint, "moderate", classification)
		if peer != nil {
			logger.Info("mesh forward: language match",
				"language", hint, "peer_node_id", peer.NodeID)
		}
		// Strip the routing hint from the model name so the upstream
		// backend gets the base model name only.
		req.Model = StripLanguageHint(req.Model)
	}
	if peer == nil {
		peer = m.Registry().SelectBest("moderate", classification)
	}
	if peer == nil {
		return false
	}
	logger.Info("forwarding chat to mesh peer",
		"peer_node_id", peer.NodeID, "peer_addr", peer.Address, "peer_model", peer.Model)

	// Ensure the request advertises a model so peers without auto-detection
	// still route correctly.
	if req.Model == "" {
		req.Model = peer.Model
	}

	resp, _, err := m.Forwarder().Forward(ctx, peer, req)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"mesh forward failed","peer":"%s","detail":%q}`, peer.NodeID, err.Error()),
			http.StatusBadGateway)
		return true
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		http.Error(w,
			fmt.Sprintf(`{"error":"peer returned non-200","peer":"%s","status":%d,"body":%q}`,
				peer.NodeID, resp.StatusCode, string(body)),
			resp.StatusCode)
		return true
	}

	// Don't pre-write headers; RelaySSE sets Content-Type / Cache-Control /
	// Connection / X-Accel-Buffering and calls WriteHeader itself.
	if err := m.Forwarder().RelaySSE(ctx, w, resp); err != nil {
		logger.Warn("SSE relay ended with error", "peer_node_id", peer.NodeID, "err", err)
	}
	return true
}

// =====================================================================
// TAK capture writer (Day 19): tees the SSE stream into a buffer so
// we can extract the assistant content + emit a CoT marker.
// =====================================================================

// takCaptureWriter wraps an http.ResponseWriter, forwards every byte
// to the underlying writer, AND captures up to a cap into a private
// buffer for post-completion CoT emission.
type takCaptureWriter struct {
	http.ResponseWriter
	flusher  http.Flusher
	buf      bytes.Buffer
	capBytes int
	requestID string
}

const takCaptureCap = 1 << 20 // 1 MB cap; more than enough for a chat response

// wrapTAKCapture installs the capture wrapper. Returns the new writer
// AND the capture instance so the caller can extract content after
// the handler returns.
func wrapTAKCapture(w http.ResponseWriter) (http.ResponseWriter, *takCaptureWriter) {
	c := &takCaptureWriter{
		ResponseWriter: w,
		capBytes:       takCaptureCap,
	}
	if f, ok := w.(http.Flusher); ok {
		c.flusher = f
	}
	// Generate a stable request ID for the CoT marker UID. Using the
	// nanosecond timestamp keeps it monotonic + collision-resistant
	// for our scale (one CoT per chat request).
	c.requestID = fmt.Sprintf("%d", time.Now().UnixNano())
	return c, c
}

// Write tees the bytes into the buffer (up to the cap) and forwards
// to the underlying writer.
func (c *takCaptureWriter) Write(p []byte) (int, error) {
	if c.buf.Len() < c.capBytes {
		remaining := c.capBytes - c.buf.Len()
		if remaining > len(p) {
			remaining = len(p)
		}
		c.buf.Write(p[:remaining])
	}
	return c.ResponseWriter.Write(p)
}

// Flush forwards through to the underlying flusher so SSE streaming
// keeps working.
func (c *takCaptureWriter) Flush() {
	if c.flusher != nil {
		c.flusher.Flush()
	}
}

// RequestID returns the stable request ID used as the CoT marker UID.
func (c *takCaptureWriter) RequestID() string {
	if c == nil {
		return ""
	}
	return c.requestID
}

// AssistantContent parses the captured SSE stream and returns the
// concatenated assistant content. Returns "" when the buffer is empty
// or no parseable deltas were found.
//
// Format per OpenAI streaming spec:
//
//	data: {"choices":[{"delta":{"content":"hello"}}]}
//	data: {"choices":[{"delta":{"content":" world"}}]}
//	data: [DONE]
func (c *takCaptureWriter) AssistantContent() string {
	if c == nil || c.buf.Len() == 0 {
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(c.buf.Bytes()))
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
	var sb strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if payload == "[DONE]" || payload == "" {
			continue
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				// Some backends use `message` for non-streaming.
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		for _, ch := range ev.Choices {
			if ch.Delta.Content != "" {
				sb.WriteString(ch.Delta.Content)
			} else if ch.Message.Content != "" {
				sb.WriteString(ch.Message.Content)
			}
		}
	}
	return sb.String()
}

// rewriteRequestModel returns the JSON request body with its "model"
// field replaced. Used to strip the ":tak" hint before backend
// dispatch so the backend never sees the operator's opt-in marker.
func rewriteRequestModel(body []byte, newModel string) []byte {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return body
	}
	raw["model"] = newModel
	out, err := json.Marshal(raw)
	if err != nil {
		return body
	}
	return out
}

// augmentWithMissionKB embeds the operator's last user message,
// retrieves the top-K matching mission KB chunks, and prepends a
// system message containing the context to the request. Returns the
// new JSON body when augmentation succeeded; nil when nothing was
// retrieved (caller keeps the original body).
//
// The injection is done at the JSON layer so streaming behavior is
// unchanged; the upstream backend sees a normal chat request with
// one extra system message at the front.
func augmentWithMissionKB(ctx context.Context, parsed *ChatCompletionRequest, kb *MissionKB, logger *slog.Logger) []byte {
	if kb == nil || parsed == nil || len(parsed.Messages) == 0 {
		return nil
	}
	query := lastUserContent(parsed.Messages)
	if query == "" {
		return nil
	}
	// Cap retrieval latency: RAG should never delay the operator
	// more than a couple of seconds.
	searchCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	results, err := kb.Search(searchCtx, query, 4)
	if err != nil {
		logger.Warn("mission KB search failed; continuing without RAG", "err", err)
		return nil
	}
	if len(results) == 0 {
		return nil
	}
	contextBlock := BuildContext(results)
	systemMsg := ChatMessage{Role: "system", Content: contextBlock}

	// Prepend the system message; preserve existing messages.
	parsed.Messages = append([]ChatMessage{systemMsg}, parsed.Messages...)
	out, err := json.Marshal(parsed)
	if err != nil {
		return nil
	}
	logger.Info("mission KB context injected",
		"chunks", len(results), "top_score", results[0].Score)
	return out
}

// lastUserContent returns the content of the most recent message
// with role "user". Empty string when no user message exists.
func lastUserContent(msgs []ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

// =====================================================================
// Distributed MoE adapter (Day 22-23): operator opts in with ":moe",
// chat handler routes through coordinator.Generate, tokens stream
// back as SSE deltas in OpenAI chat-completion format.
// =====================================================================

// HasMoESuffix reports whether the model name carries the ":moe"
// per-request opt-in hint. Mirrors HasTAKSuffix / HasRAGSuffix.
func HasMoESuffix(model string) bool {
	return strings.HasSuffix(model, ":moe") ||
		strings.Contains(model, ":moe:") ||
		strings.Contains(model, ":moe,")
}

// StripMoESuffix removes the ":moe" segment from a model name.
func StripMoESuffix(model string) string {
	model = strings.TrimSuffix(model, ":moe")
	model = strings.ReplaceAll(model, ":moe:", ":")
	model = strings.ReplaceAll(model, ":moe,", ",")
	return model
}

// handleMoEGenerate runs the coordinator + streams its tokens back
// to the operator as SSE deltas in OpenAI chat-completion format.
// Sets standard SSE headers, dispatches the coordinator with an
// OnToken callback that writes each token as a delta event, emits
// [DONE] on completion, and writes a friendly error event on
// coordinator failure.
func handleMoEGenerate(ctx context.Context, w http.ResponseWriter, req *ChatCompletionRequest, coord *Coordinator, logger *slog.Logger) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "moe: streaming not supported by ResponseWriter", http.StatusInternalServerError)
		return
	}

	// Gather the operator's prompt (last user message).
	prompt := lastUserContent(req.Messages)
	if prompt == "" {
		http.Error(w, `{"error":"moe: no user message in request"}`, http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Mycelium-Source", "moe-coordinator")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 64 // operator-friendly default for the demo
	}

	streamWriteErr := error(nil)
	res, err := coord.Generate(ctx, GenerateOptions{
		Prompt:    prompt,
		MaxTokens: maxTokens,
		OnToken: func(tok string) error {
			delta := map[string]any{
				"choices": []any{
					map[string]any{
						"delta": map[string]any{"content": tok},
					},
				},
			}
			payload, mErr := json.Marshal(delta)
			if mErr != nil {
				return mErr
			}
			if _, wErr := fmt.Fprintf(w, "data: %s\n\n", payload); wErr != nil {
				streamWriteErr = wErr
				return wErr
			}
			flusher.Flush()
			return nil
		},
	})

	if err != nil && streamWriteErr == nil {
		// Surface coordinator error as a final SSE event so the
		// operator knows generation halted.
		errEvent := map[string]any{
			"choices": []any{
				map[string]any{
					"delta": map[string]any{"content": "\n[mesh: " + err.Error() + "]"},
				},
			},
		}
		if payload, _ := json.Marshal(errEvent); payload != nil {
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
		logger.Warn("moe generate failed", "err", err)
	}

	// Standard OpenAI termination marker.
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()

	if res != nil {
		logger.Info("moe generate complete",
			"tokens", res.TokensGenerated,
			"layer_calls", res.TotalLayerCalls,
			"substitutions", res.Substitutions,
			"degraded", res.Degraded,
			"wall_ms", res.WallTime.Milliseconds())
	}
}
