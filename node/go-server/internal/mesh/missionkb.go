// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: mission knowledge base (drop-folder RAG).
//
// Operator workflow:
//
//   1. Drop briefing slides, mission orders, intel docs into
//      ~/.mycelium/mission-kb/ (any .md or .txt file).
//   2. Mycelium auto-ingests on start + on file change: reads each
//      file, chunks into ~512-token windows, embeds each chunk via
//      the local backend's /v1/embeddings endpoint, holds the
//      vectors in memory.
//   3. Operator opts in per-query with model suffix ":rag":
//      "gemma:rag" -> Mycelium embeds the query, finds top-K
//      most-similar chunks via cosine similarity, injects them as
//      a system message before forwarding to the backend.
//
// No setup wizard. No "click index now." Drop a file, the AI knows
// about it within seconds.
//
// v1.0 limits:
//   - .md and .txt only. PDF/DOCX text extraction in v1.1 (deps).
//   - In-memory store; rebuilds on restart. Persistent FAISS in v1.1.
//   - Local backend must expose /v1/embeddings (LM Studio,
//     llama-server, vLLM all do). Hosted-only backends won't work.
package mesh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MissionChunk is one ~512-token slice of an ingested document.
type MissionChunk struct {
	Source    string    // file path the chunk came from
	Index     int       // chunk index within the file
	Text      string    // raw text content
	Embedding []float32 // L2-normalized vector from EmbedFunc
	IngestAt  time.Time // when this chunk was embedded
}

// EmbedFunc embeds a batch of texts and returns one vector per text.
// Caller supplies an implementation that calls the local backend's
// /v1/embeddings (or any other source). Vectors must be of equal
// dimension across calls.
type EmbedFunc func(ctx context.Context, texts []string) ([][]float32, error)

// MissionKB is the goroutine-safe in-memory knowledge base.
type MissionKB struct {
	mu     sync.RWMutex
	dir    string
	embed  EmbedFunc
	chunks []*MissionChunk
}

// NewMissionKB constructs the KB. Returns nil when dir is empty
// (cleanly disabled). Caller calls IngestDir on startup + on file
// change events.
func NewMissionKB(dir string, embed EmbedFunc) *MissionKB {
	if dir == "" {
		return nil
	}
	return &MissionKB{dir: dir, embed: embed}
}

// Dir returns the configured drop-folder path.
func (k *MissionKB) Dir() string {
	if k == nil {
		return ""
	}
	return k.dir
}

// Count returns the number of indexed chunks. Useful for ops + tests.
func (k *MissionKB) Count() int {
	if k == nil {
		return 0
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.chunks)
}

// IngestDir walks the drop folder + ingests every supported file.
// Replaces the in-memory index atomically (no half-state visible).
// Returns the number of chunks ingested + any aggregated error.
//
// Files supported in v1.0: .md, .markdown, .txt. Others skipped.
func (k *MissionKB) IngestDir(ctx context.Context) (int, error) {
	if k == nil {
		return 0, nil
	}
	if k.embed == nil {
		return 0, fmt.Errorf("missionkb: no EmbedFunc configured")
	}
	if _, err := os.Stat(k.dir); err != nil {
		if os.IsNotExist(err) {
			// Drop folder absent -> empty KB, not an error.
			k.replace(nil)
			return 0, nil
		}
		return 0, err
	}

	var fresh []*MissionChunk
	err := filepath.Walk(k.dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip unreadable, do not abort
		}
		if info.IsDir() {
			return nil
		}
		if !isSupportedKBFile(path) {
			return nil
		}
		fileChunks, err := k.ingestFile(ctx, path)
		if err != nil {
			return nil // skip unreadable file, do not abort
		}
		fresh = append(fresh, fileChunks...)
		return nil
	})
	if err != nil {
		return 0, err
	}
	k.replace(fresh)
	return len(fresh), nil
}

// ingestFile reads + chunks + embeds a single file.
func (k *MissionKB) ingestFile(ctx context.Context, path string) ([]*MissionChunk, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	chunks := ChunkText(string(data), 512, 50) // ~512 token windows, 50 overlap
	if len(chunks) == 0 {
		return nil, nil
	}
	embeddings, err := k.embed(ctx, chunks)
	if err != nil {
		return nil, fmt.Errorf("missionkb: embed %s: %w", path, err)
	}
	if len(embeddings) != len(chunks) {
		return nil, fmt.Errorf("missionkb: embedder returned %d vectors for %d chunks", len(embeddings), len(chunks))
	}
	now := time.Now()
	out := make([]*MissionChunk, 0, len(chunks))
	for i, c := range chunks {
		out = append(out, &MissionChunk{
			Source:    path,
			Index:     i,
			Text:      c,
			Embedding: l2Normalize(embeddings[i]),
			IngestAt:  now,
		})
	}
	return out, nil
}

// replace atomically swaps the chunks slice.
func (k *MissionKB) replace(fresh []*MissionChunk) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.chunks = fresh
}

// SearchResult is one hit from a Search call.
type SearchResult struct {
	Chunk *MissionChunk
	Score float64 // cosine similarity in [-1, 1]; higher = better
}

// Search embeds the query + returns the top-K chunks ranked by cosine
// similarity. Empty KB returns nil with no error.
func (k *MissionKB) Search(ctx context.Context, query string, topK int) ([]SearchResult, error) {
	if k == nil || query == "" || topK <= 0 {
		return nil, nil
	}
	k.mu.RLock()
	if len(k.chunks) == 0 {
		k.mu.RUnlock()
		return nil, nil
	}
	chunks := k.chunks
	k.mu.RUnlock()

	if k.embed == nil {
		return nil, fmt.Errorf("missionkb: no EmbedFunc configured")
	}
	emb, err := k.embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	if len(emb) == 0 {
		return nil, fmt.Errorf("missionkb: embedder returned no vectors for query")
	}
	q := l2Normalize(emb[0])
	if len(q) == 0 {
		return nil, nil
	}

	scored := make([]SearchResult, 0, len(chunks))
	for _, c := range chunks {
		if len(c.Embedding) != len(q) {
			continue // dimension mismatch (shouldn't happen if same embedder)
		}
		s := cosineNormalized(q, c.Embedding)
		scored = append(scored, SearchResult{Chunk: c, Score: s})
	}
	sort.Slice(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if topK > len(scored) {
		topK = len(scored)
	}
	return scored[:topK], nil
}

// BuildContext concatenates the top-K chunks into a system-message
// formatted block ready to inject before the operator's user message.
func BuildContext(results []SearchResult) string {
	if len(results) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Mission knowledge base context (top matches):\n\n")
	for i, r := range results {
		fmt.Fprintf(&sb, "--- excerpt %d (source: %s, chunk %d, score %.3f) ---\n",
			i+1, filepath.Base(r.Chunk.Source), r.Chunk.Index, r.Score)
		sb.WriteString(strings.TrimSpace(r.Chunk.Text))
		sb.WriteString("\n\n")
	}
	sb.WriteString("Use the above context when relevant to the operator's question. ")
	sb.WriteString("Cite the source filename when you draw from it.")
	return sb.String()
}

// =====================================================================
// Chunking
// =====================================================================

// ChunkText splits raw text into overlapping windows. window is the
// target token count (estimated as words for v1.0; a real tokenizer
// is v1.1). overlap is the carry-over between adjacent windows so a
// fact straddling a boundary still lands in at least one chunk.
func ChunkText(text string, window, overlap int) []string {
	if window <= 0 {
		window = 512
	}
	if overlap < 0 || overlap >= window {
		overlap = 0
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var out []string
	step := window - overlap
	if step <= 0 {
		step = window
	}
	for i := 0; i < len(words); i += step {
		end := i + window
		if end > len(words) {
			end = len(words)
		}
		out = append(out, strings.Join(words[i:end], " "))
		if end == len(words) {
			break
		}
	}
	return out
}

// =====================================================================
// Vector ops
// =====================================================================

// l2Normalize returns a copy of v scaled to unit length. If v is
// zero, returns the original (no division by zero).
func l2Normalize(v []float32) []float32 {
	if len(v) == 0 {
		return v
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	norm := float32(math.Sqrt(sum))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x / norm
	}
	return out
}

// cosineNormalized computes the dot product of two L2-normalized
// vectors. Equivalent to cosine similarity when both inputs are
// unit-length; faster than the general cosine because it skips the
// sqrt-of-norms step.
func cosineNormalized(a, b []float32) float64 {
	var sum float32
	for i := range a {
		sum += a[i] * b[i]
	}
	return float64(sum)
}

// =====================================================================
// Backend embedder (calls /v1/embeddings on the local LLM backend)
// =====================================================================

// NewBackendEmbedder returns an EmbedFunc that calls
// `<backendURL>/v1/embeddings` with the OpenAI-compatible request
// shape. Works against LM Studio, llama-server, vLLM, etc.
//
//	model: the embedding model the backend serves (e.g. "BAAI/bge-small-en"
//	       on llama-server, or whatever the operator loaded in LM Studio).
func NewBackendEmbedder(backendURL, model, apiKey string) EmbedFunc {
	url := strings.TrimRight(backendURL, "/") + "/v1/embeddings"
	client := &http.Client{Timeout: 60 * time.Second}
	return func(ctx context.Context, texts []string) ([][]float32, error) {
		body, _ := json.Marshal(map[string]any{
			"input": texts,
			"model": model,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("backend /v1/embeddings: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("backend /v1/embeddings: status %d: %s", resp.StatusCode, b)
		}
		var parsed struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			return nil, fmt.Errorf("backend /v1/embeddings: decode: %w", err)
		}
		out := make([][]float32, len(parsed.Data))
		for i, d := range parsed.Data {
			out[i] = d.Embedding
		}
		return out, nil
	}
}

// =====================================================================
// Helpers
// =====================================================================

// isSupportedKBFile reports whether path's extension is one of the
// formats v1.0 ingests. v1.1 will add .pdf and .docx via dedicated
// extractors.
func isSupportedKBFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md", ".markdown", ".txt":
		return true
	}
	return false
}

// HasRAGSuffix reports whether the model name carries the ":rag"
// per-request opt-in hint. Mirrors LanguageHint / hasTAKSuffix from
// previous days.
func HasRAGSuffix(model string) bool {
	return strings.HasSuffix(model, ":rag") || strings.Contains(model, ":rag:") || strings.Contains(model, ":rag,")
}

// StripRAGSuffix removes the ":rag" segment from a model name so the
// upstream backend never sees the routing hint.
func StripRAGSuffix(model string) string {
	model = strings.TrimSuffix(model, ":rag")
	model = strings.ReplaceAll(model, ":rag:", ":")
	model = strings.ReplaceAll(model, ":rag,", ",")
	return model
}

// ChunkBufferReader is a small helper used by tests + future ingest
// paths to read large files without loading the whole thing in memory.
// Returns one string per "paragraph" (blank-line-delimited).
func ChunkBufferReader(r io.Reader) ([]string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var paragraphs []string
	var cur bytes.Buffer
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			if cur.Len() > 0 {
				paragraphs = append(paragraphs, cur.String())
				cur.Reset()
			}
			continue
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(line)
	}
	if cur.Len() > 0 {
		paragraphs = append(paragraphs, cur.String())
	}
	return paragraphs, scanner.Err()
}
