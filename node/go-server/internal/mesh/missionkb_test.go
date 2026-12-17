// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEmbedder maps each input text to a deterministic d-dimensional
// vector via FNV hashing. Identical inputs give identical vectors;
// substrings give correlated vectors (longer overlap = higher cosine
// similarity). Sufficient for testing retrieval ranking without
// pulling in a real embedding model.
func fakeEmbedder(d int) EmbedFunc {
	return func(ctx context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i, t := range texts {
			out[i] = fakeVector(t, d)
		}
		return out, nil
	}
}

// fakeVector projects text to d floats. Uses FNV per-trigram so two
// texts sharing trigrams produce correlated vectors.
func fakeVector(text string, d int) []float32 {
	v := make([]float32, d)
	if text == "" {
		return v
	}
	lower := strings.ToLower(text)
	for i := 0; i+2 < len(lower); i++ {
		h := fnv.New64a()
		h.Write([]byte(lower[i : i+3]))
		idx := int(h.Sum64() % uint64(d))
		v[idx] += 1
	}
	// Add a small whole-text fingerprint so very different texts
	// remain distinguishable even if they share trigrams.
	sum := sha256.Sum256([]byte(lower))
	for i := 0; i < 4 && i < d; i++ {
		v[i] += float32(binary.LittleEndian.Uint16(sum[i*2:]) % 7)
	}
	return v
}

func TestMissionKB_NilWhenDirEmpty(t *testing.T) {
	if got := NewMissionKB("", fakeEmbedder(64)); got != nil {
		t.Errorf("expected nil when dir empty, got %v", got)
	}
}

func TestMissionKB_NilSafeMethods(t *testing.T) {
	var k *MissionKB
	if k.Count() != 0 {
		t.Error("nil Count must be 0")
	}
	if k.Dir() != "" {
		t.Error("nil Dir must be empty")
	}
	if n, err := k.IngestDir(context.Background()); n != 0 || err != nil {
		t.Errorf("nil IngestDir: n=%d err=%v", n, err)
	}
	if r, err := k.Search(context.Background(), "q", 5); r != nil || err != nil {
		t.Errorf("nil Search: r=%v err=%v", r, err)
	}
}

func TestMissionKB_IngestEmptyDirIsNotError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb-not-yet-created")
	k := NewMissionKB(dir, fakeEmbedder(32))
	n, err := k.IngestDir(context.Background())
	if err != nil {
		t.Errorf("missing dir should not error, got %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 chunks for missing dir, got %d", n)
	}
}

func TestMissionKB_IngestAndSearchRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tagalog.md"),
		[]byte("Tagalog phrase: 'kumusta ka' means how are you. Common greeting in the Philippines."),
		0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "weather.md"),
		[]byte("Forecast for the next 24 hours: typhoon system approaching from the southeast."),
		0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.bin"),
		[]byte("binary blob"), 0o600); err != nil {
		t.Fatal(err)
	}

	k := NewMissionKB(dir, fakeEmbedder(64))
	n, err := k.IngestDir(context.Background())
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if n < 2 {
		t.Errorf("expected at least 2 chunks, got %d", n)
	}
	// Verify the .bin file was skipped.
	for _, c := range k.chunks {
		if strings.HasSuffix(c.Source, ".bin") {
			t.Errorf("chunk from .bin should have been skipped: %s", c.Source)
		}
	}

	results, err := k.Search(context.Background(), "kumusta ka greeting", 1)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("expected at least one result")
	}
	if !strings.Contains(results[0].Chunk.Source, "tagalog.md") {
		t.Errorf("top result source=%q want tagalog.md", results[0].Chunk.Source)
	}
}

func TestMissionKB_IngestReplacesPreviousState(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "first.md"),
		[]byte("alpha bravo charlie"), 0o600); err != nil {
		t.Fatal(err)
	}
	k := NewMissionKB(dir, fakeEmbedder(32))
	_, _ = k.IngestDir(context.Background())
	if k.Count() == 0 {
		t.Fatal("first ingest produced zero chunks")
	}
	first := k.Count()

	// Replace the file with different content + re-ingest.
	if err := os.Remove(filepath.Join(dir, "first.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "second.md"),
		[]byte("delta echo foxtrot golf hotel"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = k.IngestDir(context.Background())
	for _, c := range k.chunks {
		if strings.Contains(c.Source, "first.md") {
			t.Error("re-ingest left stale chunks from removed file")
		}
	}
	_ = first
}

func TestMissionKB_SearchEmptyKB(t *testing.T) {
	k := NewMissionKB(t.TempDir(), fakeEmbedder(16))
	results, err := k.Search(context.Background(), "anything", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results from empty KB, got %d", len(results))
	}
}

func TestMissionKB_BuildContextHasSourceCitations(t *testing.T) {
	results := []SearchResult{
		{Chunk: &MissionChunk{Source: "/etc/foo/intel.md", Index: 0, Text: "key fact A"}, Score: 0.95},
		{Chunk: &MissionChunk{Source: "/etc/foo/orders.md", Index: 1, Text: "key fact B"}, Score: 0.80},
	}
	out := BuildContext(results)
	for _, want := range []string{"intel.md", "orders.md", "key fact A", "key fact B", "Cite the source"} {
		if !strings.Contains(out, want) {
			t.Errorf("BuildContext missing %q", want)
		}
	}
}

func TestMissionKB_BuildContextEmpty(t *testing.T) {
	if BuildContext(nil) != "" {
		t.Error("BuildContext(nil) should be empty")
	}
}

func TestMissionKB_ChunkText(t *testing.T) {
	long := strings.Repeat("word ", 1300) // ~1300 words
	chunks := ChunkText(long, 512, 50)
	if len(chunks) < 2 {
		t.Errorf("expected at least 2 chunks for 1300-word input, got %d", len(chunks))
	}
	for _, c := range chunks {
		w := len(strings.Fields(c))
		if w > 512 {
			t.Errorf("chunk has %d words, exceeds window 512", w)
		}
	}
}

func TestMissionKB_ChunkText_ShortInput(t *testing.T) {
	chunks := ChunkText("hello world", 512, 50)
	if len(chunks) != 1 {
		t.Errorf("short input should produce 1 chunk, got %d", len(chunks))
	}
}

func TestMissionKB_ChunkText_EmptyInput(t *testing.T) {
	if got := ChunkText("", 512, 50); len(got) != 0 {
		t.Errorf("empty input should produce 0 chunks, got %d", len(got))
	}
}

func TestMissionKB_L2Normalize(t *testing.T) {
	v := []float32{3, 4} // norm = 5
	n := l2Normalize(v)
	if n[0] < 0.59 || n[0] > 0.61 || n[1] < 0.79 || n[1] > 0.81 {
		t.Errorf("normalize wrong: %v", n)
	}
	// Zero vector stays zero (no NaN).
	z := l2Normalize([]float32{0, 0})
	if z[0] != 0 || z[1] != 0 {
		t.Errorf("zero vector should stay zero, got %v", z)
	}
}

func TestMissionKB_RAGSuffixDetection(t *testing.T) {
	cases := map[string]bool{
		"":              false,
		"gemma":         false,
		"gemma:rag":     true,
		"gemma:rag:tak": true,
		"x:rag,y":       true,
		"abc-rag":       false, // no colon prefix
	}
	for in, want := range cases {
		if got := HasRAGSuffix(in); got != want {
			t.Errorf("HasRAGSuffix(%q)=%v want %v", in, got, want)
		}
	}
}

func TestMissionKB_StripRAGSuffix(t *testing.T) {
	cases := map[string]string{
		"gemma":         "gemma",
		"gemma:rag":     "gemma",
		"gemma:rag:tak": "gemma:tak",
	}
	for in, want := range cases {
		if got := StripRAGSuffix(in); got != want {
			t.Errorf("StripRAGSuffix(%q)=%q want %q", in, got, want)
		}
	}
}

func TestMissionKB_LastUserContent(t *testing.T) {
	msgs := []ChatMessage{
		{Role: "system", Content: "you are an AI"},
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "first answer"},
		{Role: "user", Content: "follow up"},
	}
	if got := lastUserContent(msgs); got != "follow up" {
		t.Errorf("got %q want 'follow up'", got)
	}
	if got := lastUserContent(nil); got != "" {
		t.Errorf("nil msgs should return empty, got %q", got)
	}
}

func TestMissionKB_AugmentInjectsSystemMessage(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "intel.md"),
		[]byte("operator should know that grid 33S WB 12345 67890 hosts a friendly RV"), 0o600)
	k := NewMissionKB(dir, fakeEmbedder(32))
	_, _ = k.IngestDir(context.Background())

	parsed := &ChatCompletionRequest{
		Model: "gemma",
		Messages: []ChatMessage{
			{Role: "user", Content: "what is at grid 33S WB 12345"},
		},
	}
	logger := silentLogger()
	body := augmentWithMissionKB(context.Background(), parsed, k, logger)
	if body == nil {
		t.Fatal("augment returned nil; expected augmented body")
	}
	bodyStr := string(body)
	if !strings.Contains(bodyStr, "Mission knowledge base context") {
		t.Errorf("augmented body missing system context: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, "intel.md") {
		t.Errorf("augmented body missing source citation: %s", bodyStr)
	}
	// Verify role=system message landed in front.
	if parsed.Messages[0].Role != "system" {
		t.Errorf("first message role=%q want system", parsed.Messages[0].Role)
	}
}
