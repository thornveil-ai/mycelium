// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jeranaias/mycelium/internal/feedback"
)

func tempFeedbackStore(t *testing.T) *feedback.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "feedback_test.db")
	store, err := feedback.NewStore(dbPath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestDatasetBuilderEmpty(t *testing.T) {
	fbStore := tempFeedbackStore(t)
	builder := NewDatasetBuilder(fbStore)

	status, err := builder.Build(context.Background())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if status.Status != "complete" {
		t.Errorf("expected complete, got %s", status.Status)
	}
	if status.TotalEntries != 0 {
		t.Errorf("expected 0 entries, got %d", status.TotalEntries)
	}
}

func TestDatasetBuilderFromFeedback(t *testing.T) {
	fbStore := tempFeedbackStore(t)
	ctx := context.Background()

	// Add trainable entries
	_ = fbStore.SaveFeedback(ctx, "c1", "m1", "positive", "qwen3:72b", "hello", "Hi there!")
	_ = fbStore.SaveFeedback(ctx, "c1", "m2", "negative", "qwen3:4b", "explain AI", "bad answer")
	_ = fbStore.SaveCorrection(ctx, "c1", "m2", "AI is a field of computer science...")
	// Non-trainable: negative without correction
	_ = fbStore.SaveFeedback(ctx, "c1", "m3", "negative", "qwen3:4b", "what is X", "wrong")

	builder := NewDatasetBuilder(fbStore)
	status, err := builder.Build(ctx)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if status.TotalEntries != 2 {
		t.Errorf("expected 2 trainable entries, got %d", status.TotalEntries)
	}
	if status.ByCategory["conversation"] != 1 {
		t.Errorf("expected 1 conversation, got %d", status.ByCategory["conversation"])
	}
	if status.ByCategory["correction"] != 1 {
		t.Errorf("expected 1 correction, got %d", status.ByCategory["correction"])
	}

	entries := builder.Entries()
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	// Verify positive entry
	for _, e := range entries {
		if e.Category == "conversation" {
			if e.Quality != 1.0 {
				t.Errorf("positive quality should be 1.0, got %f", e.Quality)
			}
			if e.Output != "Hi there!" {
				t.Errorf("expected 'Hi there!', got %s", e.Output)
			}
		}
		if e.Category == "correction" {
			if e.Quality != 0.9 {
				t.Errorf("correction quality should be 0.9, got %f", e.Quality)
			}
			if e.Output != "AI is a field of computer science..." {
				t.Errorf("correction output wrong: %s", e.Output)
			}
		}
	}
}

func TestDeduplication(t *testing.T) {
	entries := []DatasetEntry{
		{Instruction: "hello", Output: "bad", Quality: 0.5, Category: "conversation"},
		{Instruction: "hello", Output: "good", Quality: 1.0, Category: "conversation"},
		{Instruction: "bye", Output: "see ya", Quality: 0.8, Category: "conversation"},
	}

	deduped := deduplicateEntries(entries)
	if len(deduped) != 2 {
		t.Errorf("expected 2 after dedup, got %d", len(deduped))
	}

	// The "hello" entry should be the higher-quality one
	for _, e := range deduped {
		if e.Instruction == "hello" && e.Quality != 1.0 {
			t.Errorf("expected highest quality kept, got %f", e.Quality)
		}
	}
}

func TestEntriesPage(t *testing.T) {
	fbStore := tempFeedbackStore(t)
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		_ = fbStore.SaveFeedback(ctx, "c1", msgID(i), "positive", "", prompt(i), response(i))
	}

	builder := NewDatasetBuilder(fbStore)
	_, _ = builder.Build(ctx)

	page := builder.EntriesPage(0, 3)
	if len(page) != 3 {
		t.Errorf("expected 3, got %d", len(page))
	}

	page = builder.EntriesPage(8, 5)
	if len(page) != 2 {
		t.Errorf("expected 2 (clamped), got %d", len(page))
	}

	page = builder.EntriesPage(20, 5)
	if len(page) != 0 {
		t.Errorf("expected 0 (out of range), got %d", len(page))
	}
}

func TestExportAlpaca(t *testing.T) {
	entries := []DatasetEntry{
		{Instruction: "hello", Output: "Hi!", System: "You are helpful."},
	}

	var buf bytes.Buffer
	err := Export(entries, FormatAlpaca, &buf)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	var result alpacaEntry
	if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if result.Instruction != "hello" || result.Output != "Hi!" || result.System != "You are helpful." {
		t.Errorf("unexpected result: %+v", result)
	}
}

func TestExportShareGPT(t *testing.T) {
	entries := []DatasetEntry{
		{Instruction: "hello", Output: "Hi!", System: "Be kind."},
	}

	var buf bytes.Buffer
	err := Export(entries, FormatShareGPT, &buf)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	var result shareGPTEntry
	if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(result.Conversations) != 3 { // system + human + gpt
		t.Errorf("expected 3 turns, got %d", len(result.Conversations))
	}
	if result.Conversations[0].From != "system" {
		t.Errorf("expected system first, got %s", result.Conversations[0].From)
	}
}

func TestExportOpenAI(t *testing.T) {
	entries := []DatasetEntry{
		{Instruction: "hello", Output: "Hi!"},
	}

	var buf bytes.Buffer
	err := Export(entries, FormatOpenAI, &buf)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	var result openAIEntry
	if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(result.Messages) != 2 { // user + assistant (no system)
		t.Errorf("expected 2 messages, got %d", len(result.Messages))
	}
}

// helpers for generating test data
func msgID(i int) string    { return "msg-" + itoa(i) }
func prompt(i int) string   { return "prompt " + itoa(i) }
func response(i int) string { return "response " + itoa(i) }
func itoa(i int) string {
	return []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}[i]
}
