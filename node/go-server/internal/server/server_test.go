// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package server provides an HTTP API server with OpenAI-compatible endpoints.
package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// SERVER STATS TESTS
// =============================================================================

func TestNewServerStats(t *testing.T) {	t.Parallel()

	stats := NewServerStats()

	if stats == nil {
		t.Fatal("NewServerStats() returned nil")
	}

	if stats.TotalRequests != 0 {
		t.Errorf("TotalRequests = %d, want 0", stats.TotalRequests)
	}

	if stats.StartTime.IsZero() {
		t.Error("StartTime should be set")
	}
}

func TestServerStats_RecordRequest(t *testing.T) {	t.Parallel()

	stats := NewServerStats()

	// Record cache hit
	stats.RecordRequest(router.TierCache, 0, 0)
	if stats.CacheHits != 1 {
		t.Errorf("CacheHits = %d, want 1", stats.CacheHits)
	}

	// Record local request
	stats.RecordRequest(router.TierLocal, 100, 0)
	if stats.LocalRequests != 1 {
		t.Errorf("LocalRequests = %d, want 1", stats.LocalRequests)
	}

	// Record cloud request
	stats.RecordRequest(router.TierCloud, 200, 0.5)
	if stats.CloudRequests != 1 {
		t.Errorf("CloudRequests = %d, want 1", stats.CloudRequests)
	}

	// Check totals
	if stats.TotalRequests != 3 {
		t.Errorf("TotalRequests = %d, want 3", stats.TotalRequests)
	}

	if stats.TotalTokens != 300 {
		t.Errorf("TotalTokens = %d, want 300", stats.TotalTokens)
	}
}

func TestServerStats_GetStats(t *testing.T) {	t.Parallel()

	stats := NewServerStats()
	stats.RecordRequest(router.TierLocal, 100, 0)
	stats.RecordRequest(router.TierCloud, 200, 1.5)

	copy := stats.GetStats()

	if copy.TotalRequests != 2 {
		t.Errorf("GetStats().TotalRequests = %d, want 2", copy.TotalRequests)
	}

	if copy.TotalTokens != 300 {
		t.Errorf("GetStats().TotalTokens = %d, want 300", copy.TotalTokens)
	}

	if copy.TotalCostCents != 1.5 {
		t.Errorf("GetStats().TotalCostCents = %f, want 1.5", copy.TotalCostCents)
	}
}

func TestServerStats_Uptime(t *testing.T) {	t.Parallel()

	stats := NewServerStats()

	// Poll until uptime is measurable (non-zero).
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for non-zero uptime")
		default:
			if uptime := stats.Uptime(); uptime > 0 {
				return // pass
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
}

// =============================================================================
// SERVER TESTS
// =============================================================================

func TestNewServer(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	if s == nil {
		t.Fatal("NewServer(0) returned nil")
	}

	if s.Port() != DefaultPort {
		t.Errorf("Port() = %d, want %d", s.Port(), DefaultPort)
	}
}

func TestNewServer_CustomPort(t *testing.T) {	t.Parallel()

	s := NewServer(9999)

	if s.Port() != 9999 {
		t.Errorf("Port() = %d, want 9999", s.Port())
	}
}

func TestServer_WithMethods(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	// Test chaining — WithAuth is the only remaining With* method.
	s2 := s.WithAuth(nil)
	if s2 != s {
		t.Error("WithAuth should return same server")
	}
}

// =============================================================================
// VALIDATE MESSAGES TESTS
// =============================================================================

func TestValidateMessages(t *testing.T) {	t.Parallel()

	tests := []struct {
		name     string
		messages []ChatMessage
		wantErr  bool
	}{
		{
			name:     "empty",
			messages: []ChatMessage{},
			wantErr:  false,
		},
		{
			name: "valid user",
			messages: []ChatMessage{
				{Role: "user", Content: "Hello"},
			},
			wantErr: false,
		},
		{
			name: "valid assistant",
			messages: []ChatMessage{
				{Role: "assistant", Content: "Hi there!"},
			},
			wantErr: false,
		},
		{
			name: "valid system",
			messages: []ChatMessage{
				{Role: "system", Content: "Be helpful"},
			},
			wantErr: false,
		},
		{
			name: "valid tool",
			messages: []ChatMessage{
				{Role: "tool", Content: "Result"},
			},
			wantErr: false,
		},
		{
			name: "valid conversation",
			messages: []ChatMessage{
				{Role: "system", Content: "Be helpful"},
				{Role: "user", Content: "Hello"},
				{Role: "assistant", Content: "Hi!"},
			},
			wantErr: false,
		},
		{
			name: "invalid role",
			messages: []ChatMessage{
				{Role: "invalid", Content: "Hello"},
			},
			wantErr: true,
		},
		{
			name: "empty role",
			messages: []ChatMessage{
				{Role: "", Content: "Hello"},
			},
			wantErr: true,
		},
		{
			name: "mixed valid and invalid",
			messages: []ChatMessage{
				{Role: "user", Content: "Hello"},
				{Role: "hacker", Content: "Evil"},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {			t.Parallel()

			err := validateMessages(tc.messages)
			if (err != nil) != tc.wantErr {
				t.Errorf("validateMessages() error = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

// =============================================================================
// HANDLER TESTS
// =============================================================================

func TestHandleHealth(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	s.handleHealth(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp HealthResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if resp.Version != Version {
		t.Errorf("Version = %q, want %q", resp.Version, Version)
	}
}

func TestHandleStats(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	// Record some stats
	s.stats.RecordRequest(router.TierLocal, 100, 0)
	s.stats.RecordRequest(router.TierCache, 0, 0)

	req := httptest.NewRequest("GET", "/stats", nil)
	w := httptest.NewRecorder()

	s.handleStats(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp StatsResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if resp.TotalRequests != 2 {
		t.Errorf("TotalRequests = %d, want 2", resp.TotalRequests)
	}

	if resp.CacheHits != 1 {
		t.Errorf("CacheHits = %d, want 1", resp.CacheHits)
	}

	if resp.LocalRequests != 1 {
		t.Errorf("LocalRequests = %d, want 1", resp.LocalRequests)
	}
}

func TestHandleModels(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	req := httptest.NewRequest("GET", "/v1/models", nil)
	w := httptest.NewRecorder()

	s.handleModels(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp ModelsResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if resp.Object != "list" {
		t.Errorf("Object = %q, want 'list'", resp.Object)
	}

	if len(resp.Data) == 0 {
		t.Error("Data should contain models")
	}

	// Check for expected models
	hasAuto := false
	hasLocal := false
	for _, m := range resp.Data {
		if m.ID == "auto" {
			hasAuto = true
		}
		if m.ID == "local" {
			hasLocal = true
		}
	}

	if !hasAuto {
		t.Error("Should have 'auto' model")
	}

	if !hasLocal {
		t.Error("Should have 'local' model")
	}
}

func TestHandleCacheStats(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	req := httptest.NewRequest("GET", "/cache/stats", nil)
	w := httptest.NewRecorder()

	s.handleCacheStats(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp CacheStatsResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}
}

func TestHandleCacheClear(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	req := httptest.NewRequest("POST", "/cache/clear", nil)
	w := httptest.NewRecorder()

	s.handleCacheClear(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp map[string]string
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if resp["status"] != "ok" {
		t.Errorf("status = %q, want 'ok'", resp["status"])
	}
}

// =============================================================================
// CHAT COMPLETIONS TESTS
// =============================================================================

func TestHandleChatCompletions_EmptyMessages(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	body := `{"model": "auto", "messages": []}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_InvalidJSON(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	body := `{invalid json}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_InvalidRole(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	body := `{"model": "auto", "messages": [{"role": "hacker", "content": "test"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_TooManyMessages(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	messages := make([]ChatMessage, MaxMessageCount+1)
	for i := range messages {
		messages[i] = ChatMessage{Role: "user", Content: "test"}
	}

	reqBody := ChatCompletionRequest{
		Model:    "auto",
		Messages: messages,
	}
	body, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_MessageTooLong(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	longContent := strings.Repeat("a", MaxQueryLength+1)
	body := `{"model": "auto", "messages": [{"role": "user", "content": "` + longContent + `"}]}`

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_InvalidMaxTokens(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	body := `{"model": "auto", "messages": [{"role": "user", "content": "test"}], "max_tokens": -1}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChatCompletions_InvalidTemperature(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	body := `{"model": "auto", "messages": [{"role": "user", "content": "test"}], "temperature": 3.0}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

// =============================================================================
// ROUTING TESTS
// =============================================================================

func TestRouteRequest(t *testing.T) {	t.Parallel()

	s := NewServer(0)

	tests := []struct {
		model string
		query string
		want  router.Tier
	}{
		{"local", "test", router.TierLocal},
		{"cache", "test", router.TierLocal},
		{"cloud", "test", router.TierCloud},
		{"haiku", "test", router.TierCloud},
		{"sonnet", "test", router.TierCloud},
		{"opus", "test", router.TierCloud},
		{"gpt4", "test", router.TierCloud},
		{"gpt4o", "test", router.TierCloud},
		{"unknown-model", "test", router.TierLocal},
	}

	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {			t.Parallel()

			tier := s.routeRequest(tc.model, tc.query, security.ClassificationUnclassified)
			if tier != tc.want {
				t.Errorf("routeRequest(%q, %q) = %v, want %v", tc.model, tc.query, tier, tc.want)
			}
		})
	}
}

// =============================================================================
// TYPE TESTS
// =============================================================================

func TestChatCompletionRequest_Fields(t *testing.T) {	t.Parallel()

	req := ChatCompletionRequest{
		Model: "gpt-4",
		Messages: []ChatMessage{
			{Role: "user", Content: "Hello"},
		},
		Stream:      true,
		Temperature: 0.7,
		MaxTokens:   100,
	}

	if req.Model != "gpt-4" {
		t.Errorf("Model = %q", req.Model)
	}

	if len(req.Messages) != 1 {
		t.Errorf("Messages length = %d", len(req.Messages))
	}

	if !req.Stream {
		t.Error("Stream should be true")
	}

	if req.Temperature != 0.7 {
		t.Errorf("Temperature = %f", req.Temperature)
	}

	if req.MaxTokens != 100 {
		t.Errorf("MaxTokens = %d", req.MaxTokens)
	}
}

func TestChatCompletionResponse_Fields(t *testing.T) {	t.Parallel()

	resp := ChatCompletionResponse{
		ID:      "test-id",
		Object:  "chat.completion",
		Created: 1234567890,
		Model:   "gpt-4",
		Choices: []ChatChoice{
			{
				Index:        0,
				Message:      ChatMessage{Role: "assistant", Content: "Hello!"},
				FinishReason: "stop",
			},
		},
		Usage: Usage{
			PromptTokens:     10,
			CompletionTokens: 5,
			TotalTokens:      15,
		},
	}

	if resp.ID != "test-id" {
		t.Errorf("ID = %q", resp.ID)
	}

	if resp.Object != "chat.completion" {
		t.Errorf("Object = %q", resp.Object)
	}

	if len(resp.Choices) != 1 {
		t.Errorf("Choices length = %d", len(resp.Choices))
	}

	if resp.Usage.TotalTokens != 15 {
		t.Errorf("Usage.TotalTokens = %d", resp.Usage.TotalTokens)
	}
}

func TestUsage_Fields(t *testing.T) {	t.Parallel()

	usage := Usage{
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
	}

	if usage.PromptTokens != 100 {
		t.Errorf("PromptTokens = %d", usage.PromptTokens)
	}

	if usage.CompletionTokens != 50 {
		t.Errorf("CompletionTokens = %d", usage.CompletionTokens)
	}

	if usage.TotalTokens != 150 {
		t.Errorf("TotalTokens = %d", usage.TotalTokens)
	}
}

// =============================================================================
// HELPER FUNCTION TESTS
// =============================================================================

func TestGenerateResponseID(t *testing.T) {	t.Parallel()

	id1 := generateResponseID()
	id2 := generateResponseID()

	if id1 == id2 {
		t.Error("generateResponseID should return unique IDs")
	}

	if !strings.HasPrefix(id1, "chatcmpl-") {
		t.Errorf("ID should start with 'chatcmpl-', got: %s", id1)
	}

	// Should be 32 hex chars (16 bytes) plus prefix
	if len(id1) != 9+32 {
		t.Errorf("ID length = %d, expected %d", len(id1), 9+32)
	}
}

func TestTruncateString(t *testing.T) {	t.Parallel()

	tests := []struct {
		input  string
		maxLen int
		want   string
	}{
		{"hello", 10, "hello"},
		{"hello", 5, "hello"},
		{"hello world", 5, "hello..."},
		{"", 5, ""},
		{"abc", 0, "..."},
	}

	for _, tc := range tests {
		got := truncateString(tc.input, tc.maxLen)
		if got != tc.want {
			t.Errorf("truncateString(%q, %d) = %q, want %q", tc.input, tc.maxLen, got, tc.want)
		}
	}
}

func TestTruncateString_Unicode(t *testing.T) {	t.Parallel()

	// Unicode handling
	input := "Hello 世界!"
	result := truncateString(input, 7)

	// Should truncate by runes, not bytes
	if result != "Hello 世..." {
		t.Errorf("truncateString with unicode = %q, expected 'Hello 世...'", result)
	}
}

// =============================================================================
// CONSTANT TESTS
// =============================================================================

func TestConstants(t *testing.T) {	t.Parallel()

	if DefaultPort != 8787 {
		t.Errorf("DefaultPort = %d, want 8787", DefaultPort)
	}

	if MaxQueryLength != 100000 {
		t.Errorf("MaxQueryLength = %d, want 100000", MaxQueryLength)
	}

	if MaxMessageCount != 100 {
		t.Errorf("MaxMessageCount = %d, want 100", MaxMessageCount)
	}

	if MaxRequestBodySize != 1*1024*1024 {
		t.Errorf("MaxRequestBodySize = %d, want 1MB", MaxRequestBodySize)
	}

	if MaxTokensLimit != 128000 {
		t.Errorf("MaxTokensLimit = %d, want 128000", MaxTokensLimit)
	}

	if MinTemperature != 0.0 {
		t.Errorf("MinTemperature = %f, want 0.0", MinTemperature)
	}

	if MaxTemperature != 2.0 {
		t.Errorf("MaxTemperature = %f, want 2.0", MaxTemperature)
	}
}

func TestValidRoles(t *testing.T) {	t.Parallel()

	expected := []string{"user", "assistant", "system", "tool"}

	for _, role := range expected {
		if !validRoles[role] {
			t.Errorf("validRoles should include %q", role)
		}
	}

	// Invalid roles
	invalid := []string{"hacker", "admin", "root", ""}
	for _, role := range invalid {
		if validRoles[role] {
			t.Errorf("validRoles should not include %q", role)
		}
	}
}

// =============================================================================
// SANITIZE NATIVE THINKING TESTS
// =============================================================================

func TestSanitizeNativeThinking_Empty(t *testing.T) {	t.Parallel()

	if got := sanitizeNativeThinking(""); got != "" {
		t.Errorf("sanitizeNativeThinking(\"\") = %q, want empty", got)
	}
}

func TestSanitizeNativeThinking_NoSystemRefs(t *testing.T) {	t.Parallel()

	input := "The farmer has 17 sheep. All but 9 die.\n\nSo 9 sheep remain alive."
	got := sanitizeNativeThinking(input)
	if got != input {
		t.Errorf("sanitizeNativeThinking() stripped clean content:\ngot:  %q\nwant: %q", got, input)
	}
}

func TestSanitizeNativeThinking_StripSystemPromptRef(t *testing.T) {	t.Parallel()

	input := "The system mentioned that it has access to a CodeInterpreter for generating documents.\n\nLet me think about the math problem.\n\nThe answer is 42."
	got := sanitizeNativeThinking(input)
	want := "Let me think about the math problem.\n\nThe answer is 42."
	if got != want {
		t.Errorf("sanitizeNativeThinking() =\ngot:  %q\nwant: %q", got, want)
	}
}

func TestSanitizeNativeThinking_StripMultipleSystemRefs(t *testing.T) {	t.Parallel()

	input := "The system says I should be helpful.\n\nAccording to my system prompt, I can do many things.\n\nThe user wants to know about sheep."
	got := sanitizeNativeThinking(input)
	want := "The user wants to know about sheep."
	if got != want {
		t.Errorf("sanitizeNativeThinking() =\ngot:  %q\nwant: %q", got, want)
	}
}

func TestSanitizeNativeThinking_AllSystemRefs(t *testing.T) {	t.Parallel()

	// When ALL paragraphs reference system internals, return generic placeholder
	input := "The system prompt tells me to classify content.\n\nI have access to a CodeInterpreter for Python."
	got := sanitizeNativeThinking(input)
	want := "Analyzed the request and formulated a response."
	if got != want {
		t.Errorf("sanitizeNativeThinking() =\ngot:  %q\nwant: %q", got, want)
	}
}

func TestSanitizeNativeThinking_CaseInsensitive(t *testing.T) {	t.Parallel()

	input := "THE SYSTEM PROMPT says I should help.\n\nLet me solve this equation."
	got := sanitizeNativeThinking(input)
	want := "Let me solve this equation."
	if got != want {
		t.Errorf("sanitizeNativeThinking() =\ngot:  %q\nwant: %q", got, want)
	}
}

func TestSanitizeNativeThinking_SingleLineThinking(t *testing.T) {	t.Parallel()

	// Single newline paragraphs (some models don't double-space)
	input := "I was instructed to help with math\nThe answer is 7\nSo the result is 7"
	got := sanitizeNativeThinking(input)
	// First line stripped (system ref), remaining lines kept
	if !strings.Contains(got, "The answer is 7") {
		t.Errorf("sanitizeNativeThinking() should keep clean lines, got: %q", got)
	}
	if strings.Contains(strings.ToLower(got), "instructed") {
		t.Errorf("sanitizeNativeThinking() should strip system ref, got: %q", got)
	}
}

func TestSanitizeNativeThinking_PreservesUserTopicContent(t *testing.T) {	t.Parallel()

	// Ensure keywords don't catch legitimate user-topic reasoning
	legitimateThinking := []string{
		"The circuit board needs 5 resistors in series.",
		"Cuisines from around the world vary widely.",
		"The fortress was built in medieval times.",  // "fortress" alone, not "fortress rigrun"
		"Impact level of the earthquake was severe.",  // "impact level" alone, not "impact level 5"
	}

	for _, input := range legitimateThinking {
		got := sanitizeNativeThinking(input)
		if got != input {
			t.Errorf("sanitizeNativeThinking(%q) = %q, should be preserved", input, got)
		}
	}
}

func TestSanitizeNativeThinking_CatchesRealLeakage(t *testing.T) {	t.Parallel()

	// Real-world leakage patterns from qwen3 native thinking
	leakyInputs := []struct {
		input string
		desc  string
	}{
		{
			"The system mentioned that it has access to a CodeInterpreter for generating documents. Since the user hasn't asked for anything specific yet, I should clarify.",
			"CodeInterpreter leakage",
		},
		{
			"According to my system prompt, I need to classify this as UNCLASSIFIED before routing.",
			"Classification system leakage",
		},
		{
			"My instructions say to use the classification system for content routing.",
			"Instructions leakage",
		},
		{
			"I have access to a code interpreter that can generate downloadable files in Python.",
			"Code access leakage",
		},
	}

	for _, tt := range leakyInputs {
		got := sanitizeNativeThinking(tt.input)
		if got == tt.input {
			t.Errorf("sanitizeNativeThinking() should strip %s:\ninput: %q\ngot:   %q", tt.desc, tt.input, got)
		}
	}
}

func TestSanitizeNativeThinking_RealWorldQwen3Leakage(t *testing.T) {	t.Parallel()

	// Actual thinking output from qwen3:8b that leaked system internals
	input := `Okay, the user is asking "What is 2+2? Brief answer." Let me make sure I understand the query correctly. They want a simple, straightforward answer without any extra information.

First, I need to confirm that the question is a basic arithmetic problem. Adding 2 and 2 together is a fundamental math operation. The result is 4. Since the user specified a brief answer, I should just state the result clearly.

I should check if there's any context or deeper meaning behind the question, but it seems straightforward. No need to overcomplicate.

Also, considering the rules provided, I need to ensure that I'm not using any code blocks here since the request isn't about generating a file or document. The answer is purely informational and doesn't require any code execution. So, a simple text response with the sum is appropriate here.`

	got := sanitizeNativeThinking(input)

	// The last paragraph references "rules provided", "generating a file or document", "code execution" — all system leakage
	if strings.Contains(strings.ToLower(got), "rules provided") {
		t.Errorf("should strip 'rules provided' paragraph, got: %q", got)
	}
	if strings.Contains(strings.ToLower(got), "generating a file") {
		t.Errorf("should strip 'generating a file' reference, got: %q", got)
	}
	if strings.Contains(strings.ToLower(got), "code execution") {
		t.Errorf("should strip 'code execution' reference, got: %q", got)
	}

	// Clean paragraphs should be preserved
	if !strings.Contains(got, "basic arithmetic problem") {
		t.Errorf("should preserve clean arithmetic discussion, got: %q", got)
	}
	if !strings.Contains(got, "The result is 4") {
		t.Errorf("should preserve the answer, got: %q", got)
	}
}

// ---------------------------------------------------------------------------
// thinkingLimits depth tests
// ---------------------------------------------------------------------------

func TestThinkingLimitsStandard_MatchesBase(t *testing.T) {	t.Parallel()

	// Standard depth should return the same as base
	models := []string{"llama3.2:1b", "qwen2.5:3b", "mistral:7b", "qwen2.5-coder:14b"}
	for _, m := range models {
		bR1, bR2, bT1, bT2 := baseThinkingLimits(m)
		sR1, sR2, sT1, sT2 := thinkingLimits(m, "standard")
		if bR1 != sR1 || bR2 != sR2 || bT1 != sT1 || bT2 != sT2 {
			t.Errorf("standard depth should match base for %s: base=(%d,%d,%v,%v) standard=(%d,%d,%v,%v)",
				m, bR1, bR2, bT1, bT2, sR1, sR2, sT1, sT2)
		}
	}
}

func TestThinkingLimitsQuick_ReducedTokens(t *testing.T) {	t.Parallel()

	r1, r2, t1, _ := thinkingLimits("mistral:7b", "quick")
	baseR1, _, baseT1, _ := baseThinkingLimits("mistral:7b")

	if r1 != baseR1/3 {
		t.Errorf("quick R1 should be base/3: got %d, want %d", r1, baseR1/3)
	}
	if r2 != 0 {
		t.Errorf("quick R2 should be 0: got %d", r2)
	}
	if t1 != baseT1/2 {
		t.Errorf("quick T1 should be base/2: got %v, want %v", t1, baseT1/2)
	}
}

func TestThinkingLimitsDeep_IncreasedTokens(t *testing.T) {	t.Parallel()

	r1, r2, t1, t2 := thinkingLimits("mistral:7b", "deep")
	baseR1, baseR2, baseT1, baseT2 := baseThinkingLimits("mistral:7b")

	if r1 != baseR1*3 {
		t.Errorf("deep R1 should be base*3: got %d, want %d", r1, baseR1*3)
	}
	if r2 != baseR2*2 {
		t.Errorf("deep R2 should be base*2: got %d, want %d", r2, baseR2*2)
	}
	if t1 != baseT1*2 {
		t.Errorf("deep T1 should be base*2: got %v, want %v", t1, baseT1*2)
	}
	if t2 != baseT2*2 {
		t.Errorf("deep T2 should be base*2: got %v, want %v", t2, baseT2*2)
	}
}

func TestThinkingLimitsEmpty_DefaultsToStandard(t *testing.T) {	t.Parallel()

	r1, r2, t1, t2 := thinkingLimits("mistral:7b", "")
	bR1, bR2, bT1, bT2 := baseThinkingLimits("mistral:7b")
	if r1 != bR1 || r2 != bR2 || t1 != bT1 || t2 != bT2 {
		t.Errorf("empty depth should match base: got (%d,%d,%v,%v), want (%d,%d,%v,%v)",
			r1, r2, t1, t2, bR1, bR2, bT1, bT2)
	}
}

func TestBaseThinkingLimits_ModelSizes(t *testing.T) {	t.Parallel()

	tests := []struct {
		model string
		r1    int
		r2    int
	}{
		{"llama3.2:1b", 200, 0},
		{"phi3:1.5b", 200, 0},
		{"qwen2.5:3b", 300, 0},
		{"gemma2:2b", 300, 0},
		{"mistral:7b", 600, 300},
		{"llama3.1:8b", 600, 300},
		{"qwen2.5-coder:14b", 800, 400},
		{"llama3.1:70b", 800, 400},
		{"unknown-model", 800, 400},
	}
	for _, tt := range tests {
		r1, r2, _, _ := baseThinkingLimits(tt.model)
		if r1 != tt.r1 || r2 != tt.r2 {
			t.Errorf("baseThinkingLimits(%q) = (%d, %d), want (%d, %d)", tt.model, r1, r2, tt.r1, tt.r2)
		}
	}
}

func TestThinkingLimitsQuick_SkipsRound2ForAllModels(t *testing.T) {	t.Parallel()

	models := []string{"llama3.2:1b", "qwen2.5:3b", "mistral:7b", "qwen2.5-coder:14b"}
	for _, m := range models {
		_, r2, _, t2 := thinkingLimits(m, "quick")
		if r2 != 0 {
			t.Errorf("quick depth should always skip R2 for %s: got r2=%d", m, r2)
		}
		if t2 != 0 {
			t.Errorf("quick depth should have zero R2 time for %s: got t2=%v", m, t2)
		}
	}
}
