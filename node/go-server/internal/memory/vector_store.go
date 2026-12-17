// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/cache"
	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// SOURCE TYPES
// =============================================================================

// SourceType identifies the origin of a vector record.
type SourceType string

const (
	// SourceTypeMessage is a single chat message.
	SourceTypeMessage SourceType = "message"
	// SourceTypeConversation is a full conversation summary.
	SourceTypeConversation SourceType = "conversation"
	// SourceTypeMemoryFact is an extracted factual memory.
	SourceTypeMemoryFact SourceType = "memory_fact"
	// SourceTypeChunk is a conversation chunk (multiple messages).
	SourceTypeChunk SourceType = "chunk"
	// SourceTypeResearch is an indexed research report.
	SourceTypeResearch SourceType = "research"
)

// =============================================================================
// VECTOR RECORD
// =============================================================================

// VectorRecord represents a single vector entry in the store.
type VectorRecord struct {
	ID               string            `json:"id"`
	SourceType       SourceType        `json:"source_type"`
	SourceID         string            `json:"source_id"`
	ConversationID   string            `json:"conversation_id,omitempty"`
	Text             string            `json:"text"`
	Embedding        []float64         `json:"embedding"`
	Classification   string            `json:"classification,omitempty"`
	UserID           string            `json:"user_id,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// =============================================================================
// SEARCH TYPES
// =============================================================================

// SearchResult represents a vector search result with similarity score.
type SearchResult struct {
	Record     VectorRecord `json:"record"`
	Similarity float64      `json:"similarity"`
	Rank       int          `json:"rank"`
}

// SearchOptions controls the vector search behavior.
type SearchOptions struct {
	TopK                    int        `json:"top_k"`
	MinSimilarity           float64    `json:"min_similarity"`
	FilterSourceType        SourceType `json:"filter_source_type,omitempty"`
	FilterConversationID    string     `json:"filter_conversation_id,omitempty"`
	FilterClassification    string     `json:"filter_classification,omitempty"`
	ExcludeConversationID   string     `json:"exclude_conversation_id,omitempty"`

	// A-RAG hierarchical retrieval support (ArXiv 2602.03442)
	KeywordMode bool     `json:"keyword_mode,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
}

// DefaultSearchOptions returns the default search options.
func DefaultSearchOptions() *SearchOptions {
	return &SearchOptions{
		TopK:          10,
		MinSimilarity: 0.75,
	}
}

// =============================================================================
// VECTOR STORE
// =============================================================================

// VectorStore provides in-memory vector storage with JSON persistence.
type VectorStore struct {
	baseDir string
	mu      sync.RWMutex
	records []*VectorRecord
	idIndex map[string]int
	dirty   bool
}

// NewVectorStore creates a new VectorStore backed by the given directory.
func NewVectorStore(baseDir string) (*VectorStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create vector store directory: %w", err)
	}

	vs := &VectorStore{
		baseDir: baseDir,
		records: make([]*VectorRecord, 0),
		idIndex: make(map[string]int),
	}

	if err := vs.load(); err != nil {
		// If the file doesn't exist, that's fine - start fresh
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to load vector store: %w", err)
		}
	}

	return vs, nil
}

// Insert adds a new vector record to the store.
func (vs *VectorStore) Insert(record *VectorRecord) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	if record.ID == "" {
		record.ID = generateVectorID()
	}

	// Check for duplicate ID
	if _, exists := vs.idIndex[record.ID]; exists {
		return fmt.Errorf("duplicate vector ID: %s", record.ID)
	}

	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now()
	}

	vs.idIndex[record.ID] = len(vs.records)
	vs.records = append(vs.records, record)
	vs.dirty = true
	return nil
}

// Search performs a brute-force cosine similarity search.
//
// TODO(perf): For collections exceeding ~1000 records the O(n) linear scan
// becomes a bottleneck. Integrate an Approximate Nearest Neighbor (ANN) index
// (e.g., HNSW via github.com/viterin/vek or an external vector DB) to bring
// search down to O(log n). The current implementation is acceptable for the
// typical in-process memory store size but should not be used for large-scale
// deployments without ANN indexing.
func (vs *VectorStore) Search(queryEmbedding []float64, opts *SearchOptions) ([]SearchResult, error) {
	if opts == nil {
		opts = DefaultSearchOptions()
	}

	vs.mu.RLock()
	defer vs.mu.RUnlock()

	// Early-exit optimization: for large collections, maintain a bounded
	// min-heap of TopK results and skip records that cannot beat the current
	// worst result. This avoids accumulating and sorting all matching records.
	topK := opts.TopK
	if topK <= 0 {
		topK = 10 // sensible default to avoid unbounded accumulation
	}

	var results []SearchResult
	worstInResults := opts.MinSimilarity // threshold starts at MinSimilarity

	for _, record := range vs.records {
		// Apply filters
		if opts.FilterSourceType != "" && record.SourceType != opts.FilterSourceType {
			continue
		}
		if opts.FilterConversationID != "" && record.ConversationID != opts.FilterConversationID {
			continue
		}
		if opts.ExcludeConversationID != "" && record.ConversationID == opts.ExcludeConversationID {
			continue
		}
		if opts.FilterClassification != "" {
			if !classificationAllowed(record.Classification, opts.FilterClassification) {
				continue
			}
		}

		// A-RAG keyword mode: match by text content instead of embedding similarity
		if opts.KeywordMode && len(opts.Keywords) > 0 {
			textLower := strings.ToLower(record.Text)
			matched := 0
			for _, kw := range opts.Keywords {
				if strings.Contains(textLower, strings.ToLower(kw)) {
					matched++
				}
			}
			if matched == 0 {
				continue
			}
			similarity := float64(matched) / float64(len(opts.Keywords))
			results = append(results, SearchResult{
				Record:     *record,
				Similarity: similarity,
			})
			continue
		}

		// Skip records with mismatched dimensions (can happen after embedding model fallback)
		if len(queryEmbedding) != len(record.Embedding) {
			continue
		}
		similarity := cache.CosineSimilarity(queryEmbedding, record.Embedding)
		if similarity < worstInResults {
			continue
		}

		results = append(results, SearchResult{
			Record:     *record,
			Similarity: similarity,
		})

		// When we have collected more than TopK results, trim to TopK and
		// raise the floor so subsequent records are skipped faster.
		if len(results) > topK*2 {
			sort.Slice(results, func(i, j int) bool {
				return results[i].Similarity > results[j].Similarity
			})
			results = results[:topK]
			worstInResults = results[topK-1].Similarity
		}
	}

	// Final sort by similarity descending
	sort.Slice(results, func(i, j int) bool {
		return results[i].Similarity > results[j].Similarity
	})

	// Limit to TopK
	if opts.TopK > 0 && len(results) > opts.TopK {
		results = results[:opts.TopK]
	}

	// Assign ranks
	for i := range results {
		results[i].Rank = i + 1
	}

	return results, nil
}

// GetBySourceID retrieves a record by its SourceID with classification filtering.
// Used by A-RAG chunk_read for direct record access (ArXiv 2602.03442).
func (vs *VectorStore) GetBySourceID(sourceID string, classification string) (*VectorRecord, error) {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	for _, record := range vs.records {
		if record.SourceID == sourceID {
			if classification != "" && !classificationAllowed(record.Classification, classification) {
				return nil, fmt.Errorf("classification mismatch: record is %s, request is %s",
					record.Classification, classification)
			}
			return record, nil
		}
	}
	return nil, nil
}

// Delete removes a vector record by ID using O(1) swap-with-last removal.
func (vs *VectorStore) Delete(id string) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	idx, exists := vs.idIndex[id]
	if !exists {
		return fmt.Errorf("vector record not found: %s", id)
	}

	lastIdx := len(vs.records) - 1

	if idx != lastIdx {
		// Swap with last element
		vs.records[idx] = vs.records[lastIdx]
		vs.idIndex[vs.records[idx].ID] = idx
	}

	// Remove last element
	vs.records = vs.records[:lastIdx]
	delete(vs.idIndex, id)
	vs.dirty = true
	return nil
}

// DeleteBySource removes all records matching the given source type and source ID.
// Returns the number of records deleted.
func (vs *VectorStore) DeleteBySource(sourceType SourceType, sourceID string) (int, error) {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	// Collect IDs to delete
	var toDelete []string
	for _, record := range vs.records {
		if record.SourceType == sourceType && record.SourceID == sourceID {
			toDelete = append(toDelete, record.ID)
		}
	}

	// Delete in reverse index order to avoid index shifting issues
	for _, id := range toDelete {
		idx := vs.idIndex[id]
		lastIdx := len(vs.records) - 1

		if idx != lastIdx {
			vs.records[idx] = vs.records[lastIdx]
			vs.idIndex[vs.records[idx].ID] = idx
		}

		vs.records = vs.records[:lastIdx]
		delete(vs.idIndex, id)
	}

	if len(toDelete) > 0 {
		vs.dirty = true
	}

	return len(toDelete), nil
}

// Flush writes the current state to disk if dirty.
func (vs *VectorStore) Flush() error {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	if !vs.dirty {
		return nil
	}

	data, err := json.Marshal(vs.records)
	if err != nil {
		return fmt.Errorf("failed to marshal vector records: %w", err)
	}

	filePath := filepath.Join(vs.baseDir, "vectors.json")
	if err := util.AtomicWriteFile(filePath, data, 0600); err != nil {
		return fmt.Errorf("failed to write vector store: %w", err)
	}

	vs.dirty = false
	return nil
}

// Len returns the number of records in the store.
func (vs *VectorStore) Len() int {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	return len(vs.records)
}

// List returns a paginated slice of records sorted by creation time (newest first).
// offset is the number of records to skip, limit is the max to return.
// Also returns the total record count for pagination headers.
func (vs *VectorStore) List(offset, limit int, classificationFilter string) ([]VectorRecord, int) {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	// Filter by classification if specified.
	var filtered []*VectorRecord
	for _, r := range vs.records {
		if classificationFilter != "" {
			if !classificationAllowed(r.Classification, classificationFilter) {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	// Sort by CreatedAt descending (newest first).
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].CreatedAt.After(filtered[j].CreatedAt)
	})

	total := len(filtered)
	if offset >= total {
		return nil, total
	}
	end := offset + limit
	if end > total {
		end = total
	}

	out := make([]VectorRecord, end-offset)
	for i, r := range filtered[offset:end] {
		out[i] = *r
	}
	return out, total
}

// =============================================================================
// PRIVATE HELPERS
// =============================================================================

// load reads the vector store from disk and rebuilds the ID index.
func (vs *VectorStore) load() error {
	filePath := filepath.Join(vs.baseDir, "vectors.json")

	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}

	var records []*VectorRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return fmt.Errorf("failed to unmarshal vector records: %w", err)
	}

	vs.records = records
	vs.idIndex = make(map[string]int, len(records))
	for i, record := range records {
		vs.idIndex[record.ID] = i
	}

	return nil
}

// generateVectorID creates a unique vector record ID.
func generateVectorID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("vec_%x", time.Now().UnixNano())
	}
	return "vec_" + hex.EncodeToString(b)
}

// classificationAllowed checks whether a record's classification level is at or
// below the maximum allowed level.
func classificationAllowed(recordClass, maxClass string) bool {
	levels := map[string]int{
		"":             0,
		"unclassified": 0,
		"cui":          1,
		"confidential": 2,
		"secret":       3,
		"top_secret":   4,
	}

	recordLevel, ok1 := levels[recordClass]
	maxLevel, ok2 := levels[maxClass]
	if !ok1 || !ok2 {
		return false
	}

	return recordLevel <= maxLevel
}
