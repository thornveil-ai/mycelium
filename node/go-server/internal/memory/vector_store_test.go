// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVectorStore_InsertAndLen(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	if vs.Len() != 0 {
		t.Errorf("expected 0 records, got %d", vs.Len())
	}

	record := &VectorRecord{
		SourceType: SourceTypeMessage,
		SourceID:   "msg_001",
		Text:       "hello world",
		Embedding:  []float64{0.1, 0.2, 0.3},
	}

	if err := vs.Insert(record); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	if vs.Len() != 1 {
		t.Errorf("expected 1 record, got %d", vs.Len())
	}

	// ID should be auto-generated
	if record.ID == "" {
		t.Error("expected auto-generated ID")
	}
}

func TestVectorStore_DuplicateInsert(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	record := &VectorRecord{
		ID:         "vec_test123",
		SourceType: SourceTypeMessage,
		Text:       "hello",
		Embedding:  []float64{0.1},
	}

	if err := vs.Insert(record); err != nil {
		t.Fatalf("first insert failed: %v", err)
	}

	dup := &VectorRecord{
		ID:         "vec_test123",
		SourceType: SourceTypeMessage,
		Text:       "world",
		Embedding:  []float64{0.2},
	}

	if err := vs.Insert(dup); err == nil {
		t.Error("expected duplicate ID error")
	}
}

func TestVectorStore_Search(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	// Insert records with known embeddings
	records := []*VectorRecord{
		{SourceType: SourceTypeMessage, SourceID: "1", Text: "alpha", Embedding: []float64{1.0, 0.0, 0.0}},
		{SourceType: SourceTypeMessage, SourceID: "2", Text: "beta", Embedding: []float64{0.0, 1.0, 0.0}},
		{SourceType: SourceTypeConversation, SourceID: "3", Text: "gamma", Embedding: []float64{0.9, 0.1, 0.0}},
	}

	for _, r := range records {
		if err := vs.Insert(r); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}

	// Search with query close to "alpha"
	query := []float64{0.95, 0.05, 0.0}
	opts := &SearchOptions{TopK: 2, MinSimilarity: 0.5}

	results, err := vs.Search(query, opts)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}

	if len(results) == 0 {
		t.Fatal("expected at least one result")
	}

	// First result should be closest to query
	if results[0].Record.SourceID != "1" && results[0].Record.SourceID != "3" {
		t.Errorf("unexpected top result: %s", results[0].Record.SourceID)
	}

	// Should respect TopK
	if len(results) > 2 {
		t.Errorf("expected at most 2 results, got %d", len(results))
	}

	// Ranks should be assigned
	for i, r := range results {
		if r.Rank != i+1 {
			t.Errorf("expected rank %d, got %d", i+1, r.Rank)
		}
	}
}

func TestVectorStore_SearchFilters(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	r1 := &VectorRecord{SourceType: SourceTypeMessage, ConversationID: "conv_A", Text: "x", Embedding: []float64{1.0, 0.0}}
	r2 := &VectorRecord{SourceType: SourceTypeConversation, ConversationID: "conv_B", Text: "y", Embedding: []float64{0.9, 0.1}}
	vs.Insert(r1)
	vs.Insert(r2)

	// Filter by source type
	opts := &SearchOptions{TopK: 10, MinSimilarity: 0.0, FilterSourceType: SourceTypeMessage}
	results, _ := vs.Search([]float64{1.0, 0.0}, opts)
	if len(results) != 1 {
		t.Errorf("expected 1 result with source type filter, got %d", len(results))
	}

	// Exclude conversation
	opts2 := &SearchOptions{TopK: 10, MinSimilarity: 0.0, ExcludeConversationID: "conv_A"}
	results2, _ := vs.Search([]float64{1.0, 0.0}, opts2)
	if len(results2) != 1 {
		t.Errorf("expected 1 result with exclude filter, got %d", len(results2))
	}
	if len(results2) > 0 && results2[0].Record.ConversationID != "conv_B" {
		t.Errorf("expected conv_B, got %s", results2[0].Record.ConversationID)
	}
}

func TestVectorStore_Delete(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	r := &VectorRecord{ID: "vec_del", SourceType: SourceTypeMessage, Text: "to delete", Embedding: []float64{0.1}}
	vs.Insert(r)

	if vs.Len() != 1 {
		t.Fatalf("expected 1 record")
	}

	if err := vs.Delete("vec_del"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}

	if vs.Len() != 0 {
		t.Errorf("expected 0 records after delete, got %d", vs.Len())
	}

	// Delete non-existent
	if err := vs.Delete("vec_nonexistent"); err == nil {
		t.Error("expected error deleting non-existent record")
	}
}

func TestVectorStore_DeleteBySource(t *testing.T) {
	dir := t.TempDir()
	vs, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	vs.Insert(&VectorRecord{SourceType: SourceTypeMessage, SourceID: "src1", Text: "a", Embedding: []float64{0.1}})
	vs.Insert(&VectorRecord{SourceType: SourceTypeMessage, SourceID: "src1", Text: "b", Embedding: []float64{0.2}})
	vs.Insert(&VectorRecord{SourceType: SourceTypeMessage, SourceID: "src2", Text: "c", Embedding: []float64{0.3}})

	count, err := vs.DeleteBySource(SourceTypeMessage, "src1")
	if err != nil {
		t.Fatalf("delete by source failed: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 deleted, got %d", count)
	}
	if vs.Len() != 1 {
		t.Errorf("expected 1 remaining, got %d", vs.Len())
	}
}

func TestVectorStore_Persistence(t *testing.T) {
	dir := t.TempDir()

	// Create and populate store
	vs1, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to create vector store: %v", err)
	}

	vs1.Insert(&VectorRecord{
		ID:         "vec_persist",
		SourceType: SourceTypeMessage,
		SourceID:   "msg1",
		Text:       "persistent",
		Embedding:  []float64{0.1, 0.2, 0.3},
		CreatedAt:  time.Now(),
	})

	if err := vs1.Flush(); err != nil {
		t.Fatalf("flush failed: %v", err)
	}

	// Verify file exists
	if _, err := os.Stat(filepath.Join(dir, "vectors.json")); os.IsNotExist(err) {
		t.Fatal("vectors.json not created")
	}

	// Reload from disk
	vs2, err := NewVectorStore(dir)
	if err != nil {
		t.Fatalf("failed to reload vector store: %v", err)
	}

	if vs2.Len() != 1 {
		t.Errorf("expected 1 record after reload, got %d", vs2.Len())
	}
}

func TestVectorStore_ClassificationFiltering(t *testing.T) {
	tests := []struct {
		recordClass string
		maxClass    string
		allowed     bool
	}{
		{"unclassified", "unclassified", true},
		{"unclassified", "secret", true},
		{"cui", "unclassified", false},
		{"secret", "cui", false},
		{"secret", "secret", true},
		{"top_secret", "secret", false},
		{"", "unclassified", true},
	}

	for _, tt := range tests {
		result := classificationAllowed(tt.recordClass, tt.maxClass)
		if result != tt.allowed {
			t.Errorf("classificationAllowed(%q, %q) = %v, want %v",
				tt.recordClass, tt.maxClass, result, tt.allowed)
		}
	}
}
