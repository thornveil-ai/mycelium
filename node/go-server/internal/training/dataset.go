// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/feedback"
)

// =============================================================================
// DATASET BUILDER
// =============================================================================

// DatasetBuilder converts feedback, conversations, and test results into
// training-ready datasets. It queries the feedback store for approved and
// corrected responses, then outputs them in instruction-tuning format.
type DatasetBuilder struct {
	feedbackStore *feedback.Store
	mu            sync.Mutex
	lastBuild     *BuildStatus
	entries       []DatasetEntry
}

// NewDatasetBuilder creates a new builder backed by the given feedback store.
func NewDatasetBuilder(fbStore *feedback.Store) *DatasetBuilder {
	return &DatasetBuilder{
		feedbackStore: fbStore,
	}
}

// Build constructs a dataset from all available sources.
// This is safe to call from a goroutine — it holds a mutex.
func (b *DatasetBuilder) Build(ctx context.Context) (*BuildStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	buildID := fmt.Sprintf("build-%d", time.Now().Unix())
	status := &BuildStatus{
		ID:         buildID,
		Status:     "building",
		ByCategory: make(map[string]int),
		StartedAt:  time.Now(),
	}
	b.lastBuild = status

	log.Printf("DATASET_BUILD | starting build %s", buildID)

	var allEntries []DatasetEntry

	// Source 1: Feedback store — positive feedback + corrected negatives
	feedbackEntries, err := b.buildFromFeedback(ctx)
	if err != nil {
		status.Status = "failed"
		status.Error = err.Error()
		return status, err
	}
	allEntries = append(allEntries, feedbackEntries...)

	// Deduplicate by instruction text (keep highest quality)
	allEntries = deduplicateEntries(allEntries)

	// Store results
	b.entries = allEntries
	status.TotalEntries = len(allEntries)
	for _, e := range allEntries {
		status.ByCategory[e.Category]++
	}
	status.Status = "complete"
	status.CompletedAt = time.Now()

	log.Printf("DATASET_BUILD | complete: %d entries (%v)", status.TotalEntries, status.ByCategory)
	return status, nil
}

// buildFromFeedback queries the feedback store for trainable entries.
func (b *DatasetBuilder) buildFromFeedback(ctx context.Context) ([]DatasetEntry, error) {
	if b.feedbackStore == nil {
		return nil, nil
	}

	// Pull trainable entries in pages
	var entries []DatasetEntry
	offset := 0
	pageSize := 500

	for {
		page, err := b.feedbackStore.ListTrainable(ctx, pageSize, offset)
		if err != nil {
			return nil, fmt.Errorf("list trainable feedback: %w", err)
		}
		if len(page) == 0 {
			break
		}

		for _, fb := range page {
			entry := DatasetEntry{
				Instruction: fb.Prompt,
				Model:       fb.Model,
				Source:      "feedback",
			}

			if fb.Rating == "positive" {
				// Positive: use the original response as the training target
				entry.Output = fb.Response
				entry.Category = "conversation"
				entry.Quality = 1.0
			} else if fb.Correction != "" {
				// Negative with correction: use the correction as the training target
				entry.Output = fb.Correction
				entry.Category = "correction"
				entry.Quality = 0.9 // slightly lower because correction might not be perfect
			} else {
				continue // skip uncorrected negatives
			}

			if entry.Instruction != "" && entry.Output != "" {
				entries = append(entries, entry)
			}
		}

		offset += len(page)
		if len(page) < pageSize {
			break
		}
	}

	return entries, nil
}

// LastBuild returns the status of the most recent build, or nil.
func (b *DatasetBuilder) LastBuild() *BuildStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastBuild
}

// Entries returns the current dataset entries (from the last build).
func (b *DatasetBuilder) Entries() []DatasetEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entries
}

// EntriesPage returns a paginated slice of dataset entries.
func (b *DatasetBuilder) EntriesPage(offset, limit int) []DatasetEntry {
	b.mu.Lock()
	defer b.mu.Unlock()

	if offset >= len(b.entries) {
		return nil
	}
	end := offset + limit
	if end > len(b.entries) {
		end = len(b.entries)
	}
	return b.entries[offset:end]
}

// deduplicateEntries removes duplicate instructions, keeping the highest quality version.
func deduplicateEntries(entries []DatasetEntry) []DatasetEntry {
	seen := make(map[string]int) // instruction -> index in result
	var result []DatasetEntry

	for _, e := range entries {
		if idx, exists := seen[e.Instruction]; exists {
			// Keep higher quality
			if e.Quality > result[idx].Quality {
				result[idx] = e
			}
		} else {
			seen[e.Instruction] = len(result)
			result = append(result, e)
		}
	}
	return result
}
