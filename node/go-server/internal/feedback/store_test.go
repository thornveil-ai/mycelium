// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package feedback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func tempDBPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	return filepath.Join(dir, "feedback_test.db")
}

func TestNewStore(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()
}

func TestSaveFeedback(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "positive", "qwen3:72b", "hello", "Hi there!")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	entry, err := store.GetFeedback(ctx, "msg-1")
	if err != nil {
		t.Fatalf("GetFeedback: %v", err)
	}
	if entry == nil {
		t.Fatal("expected feedback entry, got nil")
	}
	if entry.Rating != "positive" {
		t.Errorf("expected positive, got %s", entry.Rating)
	}
	if entry.Model != "qwen3:72b" {
		t.Errorf("expected qwen3:72b, got %s", entry.Model)
	}
	if entry.Prompt != "hello" {
		t.Errorf("expected hello, got %s", entry.Prompt)
	}
}

func TestUpsertFeedback(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "positive", "qwen3:72b", "hello", "Hi there!")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	// Update to negative (upsert)
	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "negative", "", "", "")
	if err != nil {
		t.Fatalf("SaveFeedback upsert: %v", err)
	}

	entry, err := store.GetFeedback(ctx, "msg-1")
	if err != nil {
		t.Fatalf("GetFeedback: %v", err)
	}
	if entry.Rating != "negative" {
		t.Errorf("expected negative after upsert, got %s", entry.Rating)
	}
	// Model should be preserved from original (COALESCE)
	if entry.Model != "qwen3:72b" {
		t.Errorf("expected model preserved, got %s", entry.Model)
	}
}

func TestDeleteFeedback(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "positive", "", "", "")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	err = store.DeleteFeedback(ctx, "msg-1")
	if err != nil {
		t.Fatalf("DeleteFeedback: %v", err)
	}

	entry, err := store.GetFeedback(ctx, "msg-1")
	if err != nil {
		t.Fatalf("GetFeedback: %v", err)
	}
	if entry != nil {
		t.Error("expected nil after delete")
	}
}

func TestCorrections(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "negative", "qwen3:4b", "explain quantum computing", "idk lol")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	err = store.SaveCorrection(ctx, "conv-1", "msg-1", "Quantum computing uses qubits that can exist in superposition...")
	if err != nil {
		t.Fatalf("SaveCorrection: %v", err)
	}

	entry, err := store.GetFeedback(ctx, "msg-1")
	if err != nil {
		t.Fatalf("GetFeedback: %v", err)
	}
	if entry.Correction == "" {
		t.Error("expected correction, got empty string")
	}
	if entry.Correction != "Quantum computing uses qubits that can exist in superposition..." {
		t.Errorf("correction mismatch: %s", entry.Correction)
	}
}

func TestListFeedback(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	for i := 0; i < 5; i++ {
		rating := "positive"
		if i%2 == 0 {
			rating = "negative"
		}
		msgID := fmt.Sprintf("msg-%d", i)
		err = store.SaveFeedback(ctx, "conv-1", msgID, rating, "", "", "")
		if err != nil {
			t.Fatalf("SaveFeedback: %v", err)
		}
	}

	entries, err := store.ListFeedback(ctx, "", 10, 0)
	if err != nil {
		t.Fatalf("ListFeedback: %v", err)
	}
	if len(entries) != 5 {
		t.Errorf("expected 5 entries, got %d", len(entries))
	}

	entries, err = store.ListFeedback(ctx, "positive", 10, 0)
	if err != nil {
		t.Fatalf("ListFeedback positive: %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("expected 2 positive entries, got %d", len(entries))
	}
}

func TestListTrainable(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Positive with prompt+response = trainable
	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "positive", "qwen3:72b", "hello", "Hi!")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	// Negative without correction = NOT trainable
	err = store.SaveFeedback(ctx, "conv-1", "msg-2", "negative", "qwen3:4b", "explain", "bad response")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	// Negative WITH correction = trainable
	err = store.SaveFeedback(ctx, "conv-1", "msg-3", "negative", "qwen3:4b", "why is sky blue", "wrong answer")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}
	err = store.SaveCorrection(ctx, "conv-1", "msg-3", "The sky is blue due to Rayleigh scattering...")
	if err != nil {
		t.Fatalf("SaveCorrection: %v", err)
	}

	// Positive but no prompt/response = NOT trainable
	err = store.SaveFeedback(ctx, "conv-1", "msg-4", "positive", "", "", "")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}

	entries, err := store.ListTrainable(ctx, 50, 0)
	if err != nil {
		t.Fatalf("ListTrainable: %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("expected 2 trainable entries, got %d", len(entries))
	}
}

func TestStats(t *testing.T) {
	store, err := NewStore(tempDBPath(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	err = store.SaveFeedback(ctx, "conv-1", "msg-1", "positive", "qwen3:72b", "hi", "hello")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}
	err = store.SaveFeedback(ctx, "conv-1", "msg-2", "negative", "qwen3:4b", "x", "y")
	if err != nil {
		t.Fatalf("SaveFeedback: %v", err)
	}
	err = store.SaveCorrection(ctx, "conv-1", "msg-2", "better response")
	if err != nil {
		t.Fatalf("SaveCorrection: %v", err)
	}

	stats, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.TotalFeedback != 2 {
		t.Errorf("expected 2 total, got %d", stats.TotalFeedback)
	}
	if stats.PositiveCount != 1 {
		t.Errorf("expected 1 positive, got %d", stats.PositiveCount)
	}
	if stats.NegativeCount != 1 {
		t.Errorf("expected 1 negative, got %d", stats.NegativeCount)
	}
	if stats.CorrectionCount != 1 {
		t.Errorf("expected 1 correction, got %d", stats.CorrectionCount)
	}
	if stats.UniqueModels != 2 {
		t.Errorf("expected 2 models, got %d", stats.UniqueModels)
	}
	if stats.TrainableEntries != 2 {
		t.Errorf("expected 2 trainable, got %d", stats.TrainableEntries)
	}
}

func TestDefaultDBPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot find home dir")
	}
	expected := filepath.Join(home, ".rigrun", "feedback.db")
	_ = expected
}
