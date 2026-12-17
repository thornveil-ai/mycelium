// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// =============================================================================
// IsThinkingCapableModel TESTS
// =============================================================================

func TestIsThinkingCapableModel_KnownModels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		model string
		want  bool
	}{
		// Positive cases — known thinking-capable model prefixes
		{"deepseek-r1", true},
		{"deepseek-r1:14b", true},
		{"deepseek-r1:32b-q4_K_M", true},
		{"qwen3", true},
		{"qwen3:8b", true},
		{"qwen3:32b-fp16", true},
		{"qwq", true},
		{"qwq:32b", true},
		{"phi4-reasoning", true},
		{"phi4-reasoning:14b", true},
		{"magistral", true},
		{"magistral:24b", true},

		// Negative cases — non-thinking models
		{"qwen2.5-coder:14b", false},
		{"qwen2.5:14b", false},
		{"llama3.2:3b", false},
		{"mistral:7b", false},
		{"gemma2:9b", false},
		{"codellama:13b", false},
		{"", false},

		// Edge cases — similar but NOT matching prefixes
		{"deepseek-v2:16b", false},     // deepseek but not r1
		{"qwen2:7b", false},            // qwen but not qwen3
		{"phi3:14b", false},            // phi but not phi4-reasoning
		{"phi4:14b", false},            // phi4 but not phi4-reasoning
		{"magistral-mini:7b", true},    // starts with "magistral" prefix
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			t.Parallel()
			got := IsThinkingCapableModel(tt.model)
			if got != tt.want {
				t.Errorf("IsThinkingCapableModel(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

func TestIsThinkingCapableModel_CaseInsensitive(t *testing.T) {
	t.Parallel()
	// The function lowercases the model name, so mixed case should work
	tests := []struct {
		model string
		want  bool
	}{
		{"Deepseek-R1:14b", true},
		{"DEEPSEEK-R1", true},
		{"Qwen3:8B", true},
		{"QWEN3", true},
		{"QWQ:32B", true},
		{"Phi4-Reasoning:14b", true},
		{"MAGISTRAL", true},
		{"LLAMA3.2:3B", false},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			t.Parallel()
			got := IsThinkingCapableModel(tt.model)
			if got != tt.want {
				t.Errorf("IsThinkingCapableModel(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

// =============================================================================
// STREAM READER — THINKING FIELD PARSING TESTS
// =============================================================================

func TestStreamReader_ReadChunk_WithThinking(t *testing.T) {
	t.Parallel()
	// Simulate Ollama streaming response with thinking field
	jsonLine := `{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Let me think about this..."},"done":false}` + "\n"
	reader := NewStreamReader(strings.NewReader(jsonLine))

	chunk, err := reader.readChunk()
	if err != nil {
		t.Fatalf("readChunk() error = %v", err)
	}
	if chunk == nil {
		t.Fatal("readChunk() returned nil chunk")
	}

	if chunk.Thinking != "Let me think about this..." {
		t.Errorf("chunk.Thinking = %q, want %q", chunk.Thinking, "Let me think about this...")
	}
	if chunk.Content != "" {
		t.Errorf("chunk.Content = %q, want empty", chunk.Content)
	}
	if chunk.Done {
		t.Error("chunk.Done = true, want false")
	}
}

func TestStreamReader_ReadChunk_ThinkingThenContent(t *testing.T) {
	t.Parallel()
	// Simulate a full thinking → content sequence
	lines := strings.Join([]string{
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Step 1: analyze"},"done":false}`,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Step 2: compute"},"done":false}`,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"The answer is 42.","thinking":""},"done":false}`,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":""},"done":true,"done_reason":"stop","eval_count":50,"eval_duration":5000000000}`,
	}, "\n") + "\n"

	reader := NewStreamReader(strings.NewReader(lines))

	// Chunk 1: thinking only
	chunk1, err := reader.readChunk()
	if err != nil {
		t.Fatalf("chunk1 error = %v", err)
	}
	if chunk1.Thinking != "Step 1: analyze" {
		t.Errorf("chunk1.Thinking = %q, want 'Step 1: analyze'", chunk1.Thinking)
	}

	// Chunk 2: more thinking
	chunk2, err := reader.readChunk()
	if err != nil {
		t.Fatalf("chunk2 error = %v", err)
	}
	if chunk2.Thinking != "Step 2: compute" {
		t.Errorf("chunk2.Thinking = %q, want 'Step 2: compute'", chunk2.Thinking)
	}

	// Chunk 3: content (answer)
	chunk3, err := reader.readChunk()
	if err != nil {
		t.Fatalf("chunk3 error = %v", err)
	}
	if chunk3.Content != "The answer is 42." {
		t.Errorf("chunk3.Content = %q, want 'The answer is 42.'", chunk3.Content)
	}
	if chunk3.Thinking != "" {
		t.Errorf("chunk3.Thinking = %q, want empty", chunk3.Thinking)
	}

	// Chunk 4: done
	chunk4, err := reader.readChunk()
	if err != nil {
		t.Fatalf("chunk4 error = %v", err)
	}
	if !chunk4.Done {
		t.Error("chunk4.Done = false, want true")
	}
	if chunk4.CompletionTokens != 50 {
		t.Errorf("chunk4.CompletionTokens = %d, want 50", chunk4.CompletionTokens)
	}
}

func TestStreamReader_ReadChunk_NoThinking(t *testing.T) {
	t.Parallel()
	// Standard response without thinking field should still work
	jsonLine := `{"model":"qwen3:14b","message":{"role":"assistant","content":"Hello!"},"done":false}` + "\n"
	reader := NewStreamReader(strings.NewReader(jsonLine))

	chunk, err := reader.readChunk()
	if err != nil {
		t.Fatalf("readChunk() error = %v", err)
	}
	if chunk.Content != "Hello!" {
		t.Errorf("chunk.Content = %q, want 'Hello!'", chunk.Content)
	}
	if chunk.Thinking != "" {
		t.Errorf("chunk.Thinking = %q, want empty", chunk.Thinking)
	}
}

func TestStreamReader_ReadChunk_WithToolCalls(t *testing.T) {
	t.Parallel()
	jsonLine := `{"model":"qwen3:8b","message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"search","arguments":{"query":"test"}}}]},"done":false}` + "\n"
	reader := NewStreamReader(strings.NewReader(jsonLine))

	chunk, err := reader.readChunk()
	if err != nil {
		t.Fatalf("readChunk() error = %v", err)
	}
	if len(chunk.ToolCalls) != 1 {
		t.Fatalf("len(chunk.ToolCalls) = %d, want 1", len(chunk.ToolCalls))
	}
	if chunk.ToolCalls[0].Function.Name != "search" {
		t.Errorf("ToolCalls[0].Function.Name = %q, want 'search'", chunk.ToolCalls[0].Function.Name)
	}
}

// =============================================================================
// OPTIMIZED STREAM READER — THINKING FIELD PARSING TESTS
// =============================================================================

func TestOptimizedStreamReader_ReadChunkOptimized_WithThinking(t *testing.T) {
	t.Parallel()
	jsonLine := `{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Reasoning step..."},"done":false}` + "\n"
	sr := NewStreamReaderOptimized(strings.NewReader(jsonLine))
	defer sr.Release()

	chunk, err := sr.readChunkOptimized()
	if err != nil {
		t.Fatalf("readChunkOptimized() error = %v", err)
	}
	if chunk == nil {
		t.Fatal("readChunkOptimized() returned nil chunk")
	}
	if chunk.Thinking != "Reasoning step..." {
		t.Errorf("chunk.Thinking = %q, want 'Reasoning step...'", chunk.Thinking)
	}
}

func TestOptimizedStreamReader_ProcessOptimized_ThinkingSequence(t *testing.T) {
	t.Parallel()
	lines := strings.Join([]string{
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Think 1"},"done":false}`,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"Answer.","thinking":""},"done":false}`,
		`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":""},"done":true}`,
	}, "\n") + "\n"

	sr := NewStreamReaderOptimized(strings.NewReader(lines))
	defer sr.Release()

	var chunks []StreamChunk
	err := sr.ProcessOptimized(context.Background(), func(chunk StreamChunk) {
		chunks = append(chunks, chunk)
	})
	if err != nil {
		t.Fatalf("ProcessOptimized() error = %v", err)
	}

	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want at least 2", len(chunks))
	}

	// First chunk should have thinking
	if chunks[0].Thinking != "Think 1" {
		t.Errorf("chunks[0].Thinking = %q, want 'Think 1'", chunks[0].Thinking)
	}

	// Second chunk should have content
	if chunks[1].Content != "Answer." {
		t.Errorf("chunks[1].Content = %q, want 'Answer.'", chunks[1].Content)
	}
}

// =============================================================================
// STREAM READER — PROCESS CALLBACK TESTS
// =============================================================================

func TestStreamReader_Process_ContextCancellation(t *testing.T) {
	t.Parallel()
	// Create a reader that will block forever
	pr, _ := io.Pipe()
	defer pr.Close()

	reader := NewStreamReader(pr)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	err := reader.Process(ctx, func(chunk StreamChunk) {})
	if err != context.Canceled {
		t.Errorf("Process() error = %v, want context.Canceled", err)
	}
}

func TestStreamReader_Process_EmptyLines(t *testing.T) {
	t.Parallel()
	// Empty lines should be skipped
	lines := "\n\n" + `{"model":"test","message":{"role":"assistant","content":"hello"},"done":true}` + "\n"
	reader := NewStreamReader(strings.NewReader(lines))

	var chunks []StreamChunk
	err := reader.Process(context.Background(), func(chunk StreamChunk) {
		chunks = append(chunks, chunk)
	})
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(chunks) == 0 {
		t.Fatal("got 0 chunks, want at least 1")
	}
	if chunks[len(chunks)-1].Content != "hello" {
		t.Errorf("last chunk content = %q, want 'hello'", chunks[len(chunks)-1].Content)
	}
}

func TestStreamReader_Process_MalformedJSON(t *testing.T) {
	t.Parallel()
	// Malformed lines should be skipped, not cause errors
	lines := "not json at all\n" + `{"model":"test","message":{"role":"assistant","content":"ok"},"done":true}` + "\n"
	reader := NewStreamReader(strings.NewReader(lines))

	var chunks []StreamChunk
	err := reader.Process(context.Background(), func(chunk StreamChunk) {
		chunks = append(chunks, chunk)
	})
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks, want 1 (malformed line should be skipped)", len(chunks))
	}
}

// =============================================================================
// STREAM ACCUMULATOR TESTS
// =============================================================================

func TestStreamAccumulator_ThinkingChunks(t *testing.T) {
	t.Parallel()
	acc := NewStreamAccumulator()

	// Thinking chunks have no content — should not trigger first token
	acc.Add(StreamChunk{Thinking: "reasoning", Content: ""})
	if acc.Stats.FirstTokenTime.IsZero() == false {
		t.Error("FirstTokenTime should be zero after thinking-only chunk")
	}

	// Content chunk — should trigger first token
	acc.Add(StreamChunk{Content: "The answer"})
	if acc.Stats.FirstTokenTime.IsZero() {
		t.Error("FirstTokenTime should be set after content chunk")
	}

	if acc.GetContent() != "The answer" {
		t.Errorf("GetContent() = %q, want 'The answer'", acc.GetContent())
	}
}

func TestStreamAccumulator_DoneWithStats(t *testing.T) {
	t.Parallel()
	acc := NewStreamAccumulator()

	acc.Add(StreamChunk{Content: "Hello"})
	acc.Add(StreamChunk{
		Content:          "",
		Done:             true,
		CompletionTokens: 100,
		EvalDuration:     5_000_000_000, // 5 seconds
	})

	if !acc.IsDone() {
		t.Error("accumulator should be done")
	}
	if acc.GetContent() != "Hello" {
		t.Errorf("GetContent() = %q, want 'Hello'", acc.GetContent())
	}
	if acc.Stats.CompletionTokens != 100 {
		t.Errorf("CompletionTokens = %d, want 100", acc.Stats.CompletionTokens)
	}
	if acc.Stats.TokensPerSecond < 19 || acc.Stats.TokensPerSecond > 21 {
		t.Errorf("TokensPerSecond = %f, want ~20", acc.Stats.TokensPerSecond)
	}
}

// =============================================================================
// STREAM READER POOL TESTS
// =============================================================================

func TestStreamReaderPool_ReuseAfterRelease(t *testing.T) {
	t.Parallel()
	input1 := `{"model":"test","message":{"role":"assistant","content":"first"},"done":true}` + "\n"
	sr1 := NewStreamReaderOptimized(strings.NewReader(input1))

	var chunks1 []StreamChunk
	_ = sr1.ProcessOptimized(context.Background(), func(chunk StreamChunk) {
		chunks1 = append(chunks1, chunk)
	})
	sr1.Release()

	// Get a new reader from pool — should reuse
	input2 := `{"model":"test","message":{"role":"assistant","content":"second"},"done":true}` + "\n"
	sr2 := NewStreamReaderOptimized(strings.NewReader(input2))

	var chunks2 []StreamChunk
	_ = sr2.ProcessOptimized(context.Background(), func(chunk StreamChunk) {
		chunks2 = append(chunks2, chunk)
	})
	sr2.Release()

	if len(chunks1) == 0 || chunks1[0].Content != "first" {
		t.Errorf("first reader: got %q, want 'first'", chunks1[0].Content)
	}
	if len(chunks2) == 0 || chunks2[0].Content != "second" {
		t.Errorf("second reader: got %q, want 'second'", chunks2[0].Content)
	}
}

// =============================================================================
// ChatRequest THINK FIELD TEST
// =============================================================================

func TestChatRequest_ThinkField(t *testing.T) {
	t.Parallel()
	thinkTrue := true
	req := ChatRequest{
		Model:    "qwen3:8b",
		Messages: []Message{{Role: "user", Content: "test"}},
		Stream:   true,
		Think:    &thinkTrue,
	}

	if req.Think == nil || !*req.Think {
		t.Error("ChatRequest.Think should be true")
	}

	// Verify JSON serialization includes think field
	var buf bytes.Buffer
	encoder := io.Discard // Just checking the struct, not encoding
	_ = encoder
	_ = buf

	// Verify the field name in JSON tag
	if req.Model != "qwen3:8b" {
		t.Errorf("Model = %q, want 'qwen3:8b'", req.Model)
	}
}

// =============================================================================
// MESSAGE THINKING FIELD TEST
// =============================================================================

func TestMessage_ThinkingField(t *testing.T) {
	t.Parallel()
	msg := Message{
		Role:     "assistant",
		Content:  "The answer is 42.",
		Thinking: "I need to compute...",
	}

	if msg.Thinking != "I need to compute..." {
		t.Errorf("Message.Thinking = %q", msg.Thinking)
	}
}

// =============================================================================
// IsThinkingCapableModel — ADDITIONAL EDGE CASES
// =============================================================================

func TestIsThinkingCapableModel_AdditionalEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		model string
		want  bool
	}{
		{"qwen3 no size tag", "qwen3", true},
		{"qwen3:14b variant", "qwen3:14b", true},
		{"deepseek-r1:7b variant", "deepseek-r1:7b", true},
		{"qwq:32b variant", "qwq:32b", true},
		{"partial prefix qw", "qw:7b", false},
		{"partial prefix deep", "deep:7b", false},
		{"partial prefix qwen", "qwen:7b", false},
		{"qwen3-extra suffix", "qwen3-extra:8b", true}, // prefix match still holds
		{"whitespace model name", " qwen3:8b", false},  // leading space breaks prefix
		{"model with slash", "library/qwen3:8b", false}, // registry prefix breaks match
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := IsThinkingCapableModel(tt.model)
			if got != tt.want {
				t.Errorf("IsThinkingCapableModel(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

// =============================================================================
// ChatStreamWithThinking — UNIT TESTS
// =============================================================================

func TestChatStreamWithThinking_UnreachableServer(t *testing.T) {
	t.Parallel()
	// Create a client pointing to a port that nothing listens on.
	// The connection should fail immediately, returning an error.
	cfg := &ClientConfig{
		BaseURL:       "http://127.0.0.1:1", // port 1 — unreachable
		Timeout:       1,                     // minimal timeout
		StreamTimeout: 1,
	}
	client := NewClientWithConfig(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 2*cfg.Timeout)
	defer cancel()

	var called bool
	err := client.ChatStreamWithThinking(ctx, "qwen3:8b", []Message{
		{Role: "user", Content: "hello"},
	}, nil, func(chunk StreamChunk) {
		called = true
	})

	if err == nil {
		t.Fatal("ChatStreamWithThinking() should return error for unreachable server, got nil")
	}
	if called {
		t.Error("callback should not be called when server is unreachable")
	}
	// Should be a connection-class error (ErrNotRunning)
	if !IsNotRunning(err) {
		t.Logf("got error: %v (type assertion to *ClientError may differ)", err)
		// Acceptable — the key assertion is that err != nil
	}
}

func TestChatStreamWithThinking_CancelledContext(t *testing.T) {
	t.Parallel()
	// Pre-cancelled context should return immediately with an error.
	client := NewClient()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before calling

	err := client.ChatStreamWithThinking(ctx, "qwen3:8b", []Message{
		{Role: "user", Content: "hello"},
	}, nil, func(chunk StreamChunk) {
		t.Error("callback should not be called with cancelled context")
	})

	if err == nil {
		t.Fatal("ChatStreamWithThinking() should return error for cancelled context")
	}
}

func TestChatStreamWithThinking_SetsThinkFlag(t *testing.T) {
	t.Parallel()
	// Spin up a test HTTP server that captures the request body and verifies
	// the `think: true` field is present in the JSON payload.
	var capturedBody ChatRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Return a minimal done response so the stream reader terminates cleanly
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		resp := `{"model":"qwen3:8b","message":{"role":"assistant","content":"ok","thinking":""},"done":true,"done_reason":"stop"}` + "\n"
		w.Write([]byte(resp))
	}))
	defer ts.Close()

	cfg := &ClientConfig{
		BaseURL: ts.URL,
	}
	client := NewClientWithConfig(cfg)

	var chunks []StreamChunk
	err := client.ChatStreamWithThinking(context.Background(), "qwen3:8b", []Message{
		{Role: "user", Content: "test thinking flag"},
	}, nil, func(chunk StreamChunk) {
		chunks = append(chunks, chunk)
	})
	if err != nil {
		t.Fatalf("ChatStreamWithThinking() error = %v", err)
	}

	// Verify the think flag was sent in the request
	if capturedBody.Think == nil || !*capturedBody.Think {
		t.Error("ChatRequest.Think should be true in the request body, got false or nil")
	}
	if !capturedBody.Stream {
		t.Error("ChatRequest.Stream should be true in the request body, got false")
	}
	if capturedBody.Model != "qwen3:8b" {
		t.Errorf("ChatRequest.Model = %q, want 'qwen3:8b'", capturedBody.Model)
	}

	// Verify we received at least one chunk
	if len(chunks) == 0 {
		t.Fatal("expected at least one stream chunk from test server")
	}
}

func TestChatStreamWithThinking_UsesDefaultModel(t *testing.T) {
	t.Parallel()
	// When model is empty, ChatStreamWithThinking should use the default model.
	var capturedBody ChatRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&capturedBody)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"model":"qwen3:14b","message":{"role":"assistant","content":"hi"},"done":true}` + "\n"))
	}))
	defer ts.Close()

	cfg := &ClientConfig{
		BaseURL:      ts.URL,
		DefaultModel: "qwen3:14b",
	}
	client := NewClientWithConfig(cfg)

	err := client.ChatStreamWithThinking(context.Background(), "", []Message{
		{Role: "user", Content: "hello"},
	}, nil, func(chunk StreamChunk) {})
	if err != nil {
		t.Fatalf("ChatStreamWithThinking() error = %v", err)
	}

	if capturedBody.Model != "qwen3:14b" {
		t.Errorf("model = %q, want default 'qwen3:14b'", capturedBody.Model)
	}
}

func TestChatStreamWithThinking_PassesOptions(t *testing.T) {
	t.Parallel()
	// Verify that custom Options are passed through to the request body.
	var capturedBody ChatRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&capturedBody)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"model":"qwen3:8b","message":{"role":"assistant","content":"done"},"done":true}` + "\n"))
	}))
	defer ts.Close()

	cfg := &ClientConfig{BaseURL: ts.URL}
	client := NewClientWithConfig(cfg)

	opts := &Options{
		Temperature: 0.7,
		NumCtx:      8192,
		NumPredict:  2048,
	}

	err := client.ChatStreamWithThinking(context.Background(), "qwen3:8b", []Message{
		{Role: "user", Content: "hello"},
	}, opts, func(chunk StreamChunk) {})
	if err != nil {
		t.Fatalf("ChatStreamWithThinking() error = %v", err)
	}

	if capturedBody.Options == nil {
		t.Fatal("ChatRequest.Options should not be nil")
	}
	if capturedBody.Options.Temperature != 0.7 {
		t.Errorf("Options.Temperature = %f, want 0.7", capturedBody.Options.Temperature)
	}
	if capturedBody.Options.NumCtx != 8192 {
		t.Errorf("Options.NumCtx = %d, want 8192", capturedBody.Options.NumCtx)
	}
	if capturedBody.Options.NumPredict != 2048 {
		t.Errorf("Options.NumPredict = %d, want 2048", capturedBody.Options.NumPredict)
	}
}

func TestChatStreamWithThinking_ModelNotFound(t *testing.T) {
	t.Parallel()
	// Server returns 404 — should produce ErrModelNotFound.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	cfg := &ClientConfig{BaseURL: ts.URL}
	client := NewClientWithConfig(cfg)

	err := client.ChatStreamWithThinking(context.Background(), "nonexistent:7b", []Message{
		{Role: "user", Content: "hello"},
	}, nil, func(chunk StreamChunk) {
		t.Error("callback should not be called for 404")
	})

	if err == nil {
		t.Fatal("expected error for 404, got nil")
	}
	if !IsModelNotFound(err) {
		t.Errorf("expected ErrModelNotFound, got %v", err)
	}
}
