// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/storage"
	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// INDEX STATE
// =============================================================================

// IndexState tracks what has been indexed so far.
type IndexState struct {
	// IndexedConversations maps conversation ID to the last indexed message ID.
	IndexedConversations map[string]string `json:"indexed_conversations"`

	// LastRunAt is the timestamp of the last indexing pass.
	LastRunAt time.Time `json:"last_run_at"`

	// TotalIndexed is the total number of records indexed.
	TotalIndexed int `json:"total_indexed"`
}

// =============================================================================
// BACKGROUND INDEXER
// =============================================================================

// BackgroundIndexer periodically indexes new conversations into the vector store.
type BackgroundIndexer struct {
	convStore   *storage.ConversationStore
	embedSvc    *EmbeddingService
	vectorStore *VectorStore
	stateDir    string
	state       *IndexState
	mu          sync.Mutex
	stop        chan struct{}
	stopOnce    sync.Once
}

// NewBackgroundIndexer creates a new background indexer.
func NewBackgroundIndexer(
	convStore *storage.ConversationStore,
	embedSvc *EmbeddingService,
	vectorStore *VectorStore,
	stateDir string,
) *BackgroundIndexer {
	idx := &BackgroundIndexer{
		convStore:   convStore,
		embedSvc:    embedSvc,
		vectorStore: vectorStore,
		stateDir:    stateDir,
		state: &IndexState{
			IndexedConversations: make(map[string]string),
		},
		stop: make(chan struct{}),
	}

	// Load existing state
	idx.loadState()

	return idx
}

// Start begins the background indexing goroutine.
// It waits an initial 10 seconds before the first pass, then runs at the given interval.
func (idx *BackgroundIndexer) Start(interval time.Duration, batchSize int) {
	go func() {
		// Initial delay to let the system start up
		select {
		case <-time.After(10 * time.Second):
		case <-idx.stop:
			return
		}

		// Run the first pass immediately after initial delay
		idx.runIndexingPass(batchSize)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				idx.runIndexingPass(batchSize)
			case <-idx.stop:
				return
			}
		}
	}()
}

// Stop signals the background indexer to stop. Safe to call multiple times.
func (idx *BackgroundIndexer) Stop() {
	idx.stopOnce.Do(func() {
		close(idx.stop)
	})
}

// Stats returns a copy of the current index state.
func (idx *BackgroundIndexer) Stats() IndexState {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	// Deep copy the indexed conversations map
	convs := make(map[string]string, len(idx.state.IndexedConversations))
	for k, v := range idx.state.IndexedConversations {
		convs[k] = v
	}

	return IndexState{
		IndexedConversations: convs,
		LastRunAt:            idx.state.LastRunAt,
		TotalIndexed:         idx.state.TotalIndexed,
	}
}

// =============================================================================
// INDEXING LOGIC
// =============================================================================

// runIndexingPass iterates conversations, finds unindexed messages, embeds them,
// inserts into the vector store, and flushes to disk.
func (idx *BackgroundIndexer) runIndexingPass(batchSize int) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	metas, err := idx.convStore.List()
	if err != nil {
		log.Printf("INDEXER_ERROR | failed to list conversations: %v", err)
		return
	}

	// Snapshot indexed conversation IDs under lock to avoid races on the map.
	idx.mu.Lock()
	indexedSnapshot := make(map[string]string, len(idx.state.IndexedConversations))
	for k, v := range idx.state.IndexedConversations {
		indexedSnapshot[k] = v
	}
	idx.mu.Unlock()

	indexed := 0

	for _, meta := range metas {
		if indexed >= batchSize {
			break
		}

		// Check if conversation was already fully indexed
		lastMsgID, wasIndexed := indexedSnapshot[meta.ID]
		if wasIndexed {
			// Check if conversation has been updated since last indexing
			conv, err := idx.convStore.Load(meta.ID)
			if err != nil {
				continue
			}
			if len(conv.Messages) == 0 {
				continue
			}
			// If last message ID matches, skip
			lastMsg := conv.Messages[len(conv.Messages)-1]
			if lastMsg.ID == lastMsgID {
				continue
			}
		}

		// Load the full conversation
		conv, err := idx.convStore.Load(meta.ID)
		if err != nil {
			log.Printf("INDEXER_ERROR | failed to load conversation %s: %v", meta.ID, err)
			continue
		}

		// Build message pairs for indexing
		var pairs []MessagePair
		for i := 0; i < len(conv.Messages)-1; i++ {
			if conv.Messages[i].Role == "user" && i+1 < len(conv.Messages) && conv.Messages[i+1].Role == "assistant" {
				pairs = append(pairs, MessagePair{
					UserContent:      conv.Messages[i].Content,
					AssistantContent: conv.Messages[i+1].Content,
				})
			}
		}

		if len(pairs) == 0 {
			continue
		}

		// Prepare text for embedding
		chunkText := PrepareConversationChunk(pairs)

		// Generate embedding
		embedding, err := idx.embedSvc.Embed(ctx, chunkText)
		if err != nil {
			log.Printf("INDEXER_ERROR | failed to embed conversation %s: %v", meta.ID, err)
			continue
		}

		// Delete old records for this conversation
		if _, delErr := idx.vectorStore.DeleteBySource(SourceTypeConversation, meta.ID); delErr != nil {
			log.Printf("INDEXER_WARNING | failed to delete old vectors for conversation %s: %v", meta.ID, delErr)
		}

		// Insert new record
		record := &VectorRecord{
			SourceType:     SourceTypeConversation,
			SourceID:       meta.ID,
			ConversationID: meta.ID,
			Text:           chunkText,
			Embedding:      embedding,
			CreatedAt:      time.Now(),
		}

		if err := idx.vectorStore.Insert(record); err != nil {
			log.Printf("INDEXER_ERROR | failed to insert vector for conversation %s: %v", meta.ID, err)
			continue
		}

		// Update state
		idx.mu.Lock()
		lastMsgIDValue := ""
		if len(conv.Messages) > 0 {
			lastMsgIDValue = conv.Messages[len(conv.Messages)-1].ID
		}
		idx.state.IndexedConversations[meta.ID] = lastMsgIDValue
		idx.state.TotalIndexed++
		idx.mu.Unlock()

		indexed++
	}

	if indexed > 0 {
		// Flush vector store to disk
		if err := idx.vectorStore.Flush(); err != nil {
			log.Printf("INDEXER_ERROR | failed to flush vector store: %v", err)
		}

		// Update and save state
		idx.mu.Lock()
		idx.state.LastRunAt = time.Now()
		idx.mu.Unlock()

		idx.saveState()
		log.Printf("INDEXER_COMPLETE | indexed=%d total=%d", indexed, idx.state.TotalIndexed)
	}
}

// =============================================================================
// STATE PERSISTENCE
// =============================================================================

// loadState loads the index state from disk.
func (idx *BackgroundIndexer) loadState() {
	filePath := filepath.Join(idx.stateDir, "index_state.json")

	data, err := os.ReadFile(filePath)
	if err != nil {
		// File doesn't exist yet, start fresh
		return
	}

	var state IndexState
	if err := json.Unmarshal(data, &state); err != nil {
		log.Printf("INDEXER_WARNING | failed to unmarshal index state: %v", err)
		return
	}

	if state.IndexedConversations == nil {
		state.IndexedConversations = make(map[string]string)
	}

	idx.mu.Lock()
	idx.state = &state
	idx.mu.Unlock()
}

// saveState persists the index state to disk.
func (idx *BackgroundIndexer) saveState() {
	idx.mu.Lock()
	data, err := json.MarshalIndent(idx.state, "", "  ")
	idx.mu.Unlock()

	if err != nil {
		log.Printf("INDEXER_ERROR | failed to marshal index state: %v", err)
		return
	}

	filePath := filepath.Join(idx.stateDir, "index_state.json")
	if err := util.AtomicWriteFile(filePath, data, 0600); err != nil {
		log.Printf("INDEXER_ERROR | failed to save index state: %v", err)
	}
}

// Ensure BackgroundIndexer uses fmt for error formatting (satisfy import)
var _ = fmt.Sprintf
