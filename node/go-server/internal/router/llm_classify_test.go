// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"testing"
	"time"
)

// =============================================================================
// PRE-FILTER TESTS
// =============================================================================

func TestIsTrivialPreFilter_Greetings(t *testing.T) {
	t.Parallel()
	trivialCases := []string{"hi", "hello", "hey", "thanks", "thank you", "ok", "bye"}
	for _, q := range trivialCases {
		result := isTrivialPreFilter(q)
		if result == nil {
			t.Errorf("isTrivialPreFilter(%q) = nil, want non-nil (trivial)", q)
			continue
		}
		if result.C != 0 {
			t.Errorf("isTrivialPreFilter(%q).C = %d, want 0", q, result.C)
		}
		if result.M != 1 {
			t.Errorf("isTrivialPreFilter(%q).M = %d, want 1", q, result.M)
		}
	}
}

func TestIsTrivialPreFilter_ShortNoKeywords(t *testing.T) {
	t.Parallel()
	// 1-2 words without command keywords should be trivial
	shortCases := []string{"2+2", "test", "sup", "yo dude"}
	for _, q := range shortCases {
		result := isTrivialPreFilter(q)
		if result == nil {
			t.Errorf("isTrivialPreFilter(%q) = nil, want non-nil (short, no keywords)", q)
		}
	}
}

func TestIsTrivialPreFilter_CommandWords(t *testing.T) {
	t.Parallel()
	// Short queries WITH command keywords should NOT be trivial
	commandCases := []string{"excel spreadsheet", "make code", "create file", "draw chart"}
	for _, q := range commandCases {
		result := isTrivialPreFilter(q)
		if result != nil {
			t.Errorf("isTrivialPreFilter(%q) = %+v, want nil (has command keyword)", q, result)
		}
	}
}

func TestIsTrivialPreFilter_LongerQueries(t *testing.T) {
	t.Parallel()
	// Longer queries should always go to LLM (return nil)
	longerCases := []string{
		"how does quicksort work",
		"make me a word doc about dogs",
		"explain the difference between TCP and UDP",
	}
	for _, q := range longerCases {
		result := isTrivialPreFilter(q)
		if result != nil {
			t.Errorf("isTrivialPreFilter(%q) = %+v, want nil (3+ words, needs LLM)", q, result)
		}
	}
}

// =============================================================================
// LLM CLASSIFICATION TYPE TESTS
// =============================================================================

func TestLLMClassificationToComplexity(t *testing.T) {
	t.Parallel()
	tests := []struct {
		c    int
		want QueryComplexity
	}{
		{-1, ComplexityTrivial},
		{0, ComplexityTrivial},
		{1, ComplexitySimple},
		{2, ComplexityModerate},
		{3, ComplexityComplex},
		{4, ComplexityExpert},
		{5, ComplexityExpert},
	}
	for _, tt := range tests {
		lc := &LLMClassification{C: tt.c}
		got := lc.ToComplexity()
		if got != tt.want {
			t.Errorf("LLMClassification{C: %d}.ToComplexity() = %v, want %v", tt.c, got, tt.want)
		}
	}
}

func TestLLMClassificationToComplexity_Nil(t *testing.T) {
	t.Parallel()
	var lc *LLMClassification
	got := lc.ToComplexity()
	if got != ComplexityTrivial {
		t.Errorf("nil.ToComplexity() = %v, want Trivial", got)
	}
}

func TestLLMClassificationNeedsCapability(t *testing.T) {
	t.Parallel()
	lc := &LLMClassification{T: []string{"chat", "code", "file"}}

	if !lc.NeedsCapability("code") {
		t.Error("NeedsCapability('code') = false, want true")
	}
	if !lc.NeedsCapability("file") {
		t.Error("NeedsCapability('file') = false, want true")
	}
	if lc.NeedsCapability("web") {
		t.Error("NeedsCapability('web') = true, want false")
	}
}

func TestLLMClassificationNeedsCapability_Nil(t *testing.T) {
	t.Parallel()
	var lc *LLMClassification
	if lc.NeedsCapability("chat") {
		t.Error("nil.NeedsCapability('chat') = true, want false")
	}
}

func TestLLMClassificationMinModelSize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		m    int
		want int
	}{
		{0, 1},
		{-5, 1},
		{1, 1},
		{7, 7},
		{14, 14},
		{100, 72},
	}
	for _, tt := range tests {
		lc := &LLMClassification{M: tt.m}
		got := lc.MinModelSize()
		if got != tt.want {
			t.Errorf("LLMClassification{M: %d}.MinModelSize() = %d, want %d", tt.m, got, tt.want)
		}
	}
}

// =============================================================================
// KEYWORD FALLBACK TESTS
// =============================================================================

func TestKeywordFallback_SimpleGreeting(t *testing.T) {
	t.Parallel()
	result := KeywordFallback("hi")
	if result.C > 1 {
		t.Errorf("KeywordFallback('hi').C = %d, want <= 1", result.C)
	}
}

func TestKeywordFallback_FileGeneration(t *testing.T) {
	t.Parallel()
	tests := []string{
		"make me a word doc about cats",
		"create an excel spreadsheet",
		"generate a pdf report",
		"I need a powerpoint presentation",
	}
	for _, q := range tests {
		result := KeywordFallback(q)
		if !result.G {
			t.Errorf("KeywordFallback(%q).G = false, want true", q)
		}
		if !result.NeedsCapability("file") {
			t.Errorf("KeywordFallback(%q) missing 'file' capability", q)
		}
		if result.M < 7 {
			t.Errorf("KeywordFallback(%q).M = %d, want >= 7", q, result.M)
		}
	}
}

func TestKeywordFallback_ComplexQuery(t *testing.T) {
	t.Parallel()
	result := KeywordFallback("explain the architectural differences between microservices and monolithic applications")
	if result.C < 3 {
		t.Errorf("KeywordFallback(complex).C = %d, want >= 3", result.C)
	}
}

// =============================================================================
// RESPONSE PARSING TESTS
// =============================================================================

func TestParseClassifierResponse_Valid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input string
		wantC int
		wantM int
		wantG bool
	}{
		{`{"c":0,"t":["chat"],"m":1,"g":false}`, 0, 1, false},
		{`{"c":2,"t":["code","file"],"m":7,"g":true}`, 2, 7, true},
		{`{"c":4,"t":["chat","code"],"m":14,"g":false}`, 4, 14, false},
	}
	for _, tt := range tests {
		result, ok := parseClassifierResponse(tt.input)
		if !ok {
			t.Errorf("parseClassifierResponse(%q) ok=false, want true", tt.input)
			continue
		}
		if result.C != tt.wantC {
			t.Errorf("parseClassifierResponse(%q).C = %d, want %d", tt.input, result.C, tt.wantC)
		}
		if result.M != tt.wantM {
			t.Errorf("parseClassifierResponse(%q).M = %d, want %d", tt.input, result.M, tt.wantM)
		}
		if result.G != tt.wantG {
			t.Errorf("parseClassifierResponse(%q).G = %v, want %v", tt.input, result.G, tt.wantG)
		}
	}
}

func TestParseClassifierResponse_Empty(t *testing.T) {
	t.Parallel()
	_, ok := parseClassifierResponse("")
	if ok {
		t.Error("parseClassifierResponse('') ok=true, want false")
	}
}

func TestParseClassifierResponse_InvalidJSON(t *testing.T) {
	t.Parallel()
	_, ok := parseClassifierResponse("not json at all")
	if ok {
		t.Error("parseClassifierResponse('not json') ok=true, want false")
	}
}

func TestParseClassifierResponse_MissingFields(t *testing.T) {
	t.Parallel()
	// Missing fields should get zero values (valid JSON, just incomplete)
	result, ok := parseClassifierResponse(`{"c":2}`)
	if !ok {
		t.Fatal("parseClassifierResponse({'c':2}) ok=false, want true")
	}
	if result.C != 2 {
		t.Errorf("C = %d, want 2", result.C)
	}
	if result.M != 1 { // Clamped from 0 to 1
		t.Errorf("M = %d, want 1 (clamped)", result.M)
	}
	if result.G != false {
		t.Errorf("G = %v, want false", result.G)
	}
}

func TestParseClassifierResponse_OutOfRange(t *testing.T) {
	t.Parallel()
	result, ok := parseClassifierResponse(`{"c":10,"m":999,"t":null,"g":false}`)
	if !ok {
		t.Fatal("parseClassifierResponse(out-of-range) ok=false, want true")
	}
	if result.C != 4 { // Clamped to max
		t.Errorf("C = %d, want 4 (clamped)", result.C)
	}
	if result.M != 14 { // Clamped to max
		t.Errorf("M = %d, want 14 (clamped)", result.M)
	}
	if len(result.T) != 1 || result.T[0] != "chat" { // nil -> default
		t.Errorf("T = %v, want [chat] (default for nil)", result.T)
	}
}

// =============================================================================
// CLASSIFICATION CACHE TESTS
// =============================================================================

func TestClassificationCache_GetPut(t *testing.T) {
	t.Parallel()
	cache := NewClassificationCache(100, 10*time.Minute)

	// Miss on empty cache
	if got := cache.Get("hello"); got != nil {
		t.Errorf("Get('hello') on empty cache = %+v, want nil", got)
	}

	// Put and get
	cls := &LLMClassification{C: 2, T: []string{"code"}, M: 7, G: true}
	cache.Put("hello", cls)

	got := cache.Get("hello")
	if got == nil {
		t.Fatal("Get('hello') after Put = nil, want non-nil")
	}
	if got.C != 2 || got.M != 7 || !got.G {
		t.Errorf("Get('hello') = %+v, want C=2 M=7 G=true", got)
	}
}

func TestClassificationCache_CaseInsensitive(t *testing.T) {
	t.Parallel()
	cache := NewClassificationCache(100, 10*time.Minute)
	cls := &LLMClassification{C: 1, T: []string{"chat"}, M: 1, G: false}
	cache.Put("Hello World", cls)

	// Should match regardless of case
	if got := cache.Get("hello world"); got == nil {
		t.Error("Get('hello world') = nil, want match (case-insensitive)")
	}
	if got := cache.Get("HELLO WORLD"); got == nil {
		t.Error("Get('HELLO WORLD') = nil, want match (case-insensitive)")
	}
}

func TestClassificationCache_TTL(t *testing.T) {
	t.Parallel()
	cache := NewClassificationCache(100, 50*time.Millisecond)
	cls := &LLMClassification{C: 0, T: []string{"chat"}, M: 1, G: false}
	cache.Put("test", cls)

	// Should be found immediately
	if got := cache.Get("test"); got == nil {
		t.Fatal("Get('test') immediately = nil, want non-nil")
	}

	// Poll until TTL has expired.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for classification cache TTL expiry")
		default:
			if got := cache.Get("test"); got == nil {
				return // pass - entry expired
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestClassificationCache_Eviction(t *testing.T) {
	t.Parallel()
	cache := NewClassificationCache(3, 10*time.Minute)
	cls := &LLMClassification{C: 0, T: []string{"chat"}, M: 1, G: false}

	cache.Put("a", cls)
	time.Sleep(1 * time.Millisecond) // Ensure distinct timestamps
	cache.Put("b", cls)
	time.Sleep(1 * time.Millisecond)
	cache.Put("c", cls)

	// Cache is full (3/3). Access "a" to make it recent.
	cache.Get("a")
	time.Sleep(1 * time.Millisecond)

	// Adding "d" should evict "b" (least recently accessed)
	cache.Put("d", cls)

	if cache.Len() != 3 {
		t.Errorf("Len() = %d, want 3 (max size)", cache.Len())
	}
	if got := cache.Get("a"); got == nil {
		t.Error("Get('a') = nil, want non-nil (recently accessed)")
	}
	if got := cache.Get("b"); got != nil {
		t.Errorf("Get('b') = %+v, want nil (evicted)", got)
	}
	if got := cache.Get("c"); got == nil {
		t.Error("Get('c') = nil, want non-nil")
	}
	if got := cache.Get("d"); got == nil {
		t.Error("Get('d') = nil, want non-nil (just added)")
	}
}

func TestClassificationCache_NilClassification(t *testing.T) {
	t.Parallel()
	cache := NewClassificationCache(100, 10*time.Minute)
	cache.Put("test", nil) // Should be a no-op

	if cache.Len() != 0 {
		t.Errorf("Len() = %d after Put(nil), want 0", cache.Len())
	}
}

// =============================================================================
// HELPER TESTS
// =============================================================================

func TestTruncate(t *testing.T) {
	t.Parallel()
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate('short', 10) = %q, want 'short'", got)
	}
	if got := truncate("a long string that should be cut", 10); got != "a long str..." {
		t.Errorf("truncate(long, 10) = %q, want 'a long str...'", got)
	}
}

func TestAppendUnique(t *testing.T) {
	t.Parallel()
	s := []string{"a", "b"}
	s = appendUnique(s, "c")
	if len(s) != 3 {
		t.Errorf("appendUnique added 'c', len = %d, want 3", len(s))
	}
	s = appendUnique(s, "b") // duplicate
	if len(s) != 3 {
		t.Errorf("appendUnique duplicate 'b', len = %d, want 3", len(s))
	}
}
