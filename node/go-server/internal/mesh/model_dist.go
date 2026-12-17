// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// ============================================================================
// MODEL DISTRIBUTION PROTOCOL (MDP)
// ============================================================================
//
// Implements BitTorrent-style chunked model distribution from VISION.md
// Layer 2 (P2P Transport). Models are split into fixed-size chunks, each
// with its own SHA-256 hash. Multiple peers can serve different chunks
// simultaneously, enabling fast parallel downloads of multi-gigabyte models.
//
// Protocol flow:
//   1. A node registers a model in the distribution manifest (metadata + chunk hashes).
//   2. Other nodes discover the manifest via DHT or gossip.
//   3. Requesting nodes download chunks from multiple peers concurrently.
//   4. Each chunk is verified against its SHA-256 hash on receipt.
//   5. Once all chunks are assembled, the full model hash is verified.
//   6. The completed model is registered in the local model store.
//
// Interrupted downloads can be resumed — only missing chunks are requested.

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// mdpChunkSize is the size of each model chunk in bytes (64 MB).
	mdpChunkSize = 64 * 1024 * 1024

	// mdpMaxConcurrentChunks is the maximum number of chunks being
	// downloaded simultaneously from different peers.
	mdpMaxConcurrentChunks = 4

	// mdpChunkTransferTimeout is the maximum time to download a single chunk.
	mdpChunkTransferTimeout = 5 * time.Minute

	// mdpManifestTTL is how long a model manifest is considered valid
	// in the DHT / local cache.
	mdpManifestTTL = 7 * 24 * time.Hour

	// mdpMaxModelSize is the maximum supported model size (500 GB).
	mdpMaxModelSize = 500 * 1024 * 1024 * 1024

	// mdpProgressReportInterval is how often to log download progress.
	mdpProgressReportInterval = 10 * time.Second
)

// ============================================================================
// MODEL MANIFEST
// ============================================================================

// ModelManifest describes a model available for distribution, including
// its chunk layout and hashes for verification.
type ModelManifest struct {
	// ModelID is a unique identifier for this model (e.g. "qwen3.5-122b-gptq").
	ModelID string `json:"model_id"`

	// ModelName is the human-readable model name.
	ModelName string `json:"model_name"`

	// Quantization is the quantization scheme (e.g. "GPTQ-Int4", "FP8").
	Quantization string `json:"quantization"`

	// TotalSize is the total model file size in bytes.
	TotalSize int64 `json:"total_size"`

	// FullHash is the SHA-256 hash of the complete assembled model file.
	FullHash string `json:"full_hash"`

	// ChunkSize is the size of each chunk in bytes (except possibly the last).
	ChunkSize int64 `json:"chunk_size"`

	// Chunks contains the SHA-256 hash and metadata for each chunk.
	Chunks []ChunkInfo `json:"chunks"`

	// OriginNodeID is the node that first registered this model.
	OriginNodeID string `json:"origin_node_id"`

	// RegisteredAt is when the manifest was created.
	RegisteredAt time.Time `json:"registered_at"`

	// Format is the model file format (e.g. "gguf", "safetensors", "gptq").
	Format string `json:"format"`
}

// ChunkCount returns the number of chunks in this model.
func (m *ModelManifest) ChunkCount() int {
	return len(m.Chunks)
}

// ChunkInfo describes a single chunk of a distributed model.
type ChunkInfo struct {
	// Index is the zero-based chunk index.
	Index int `json:"index"`

	// Hash is the SHA-256 hash of this chunk's data.
	Hash string `json:"hash"`

	// Size is the actual size of this chunk in bytes.
	Size int64 `json:"size"`

	// Offset is the byte offset in the assembled model file.
	Offset int64 `json:"offset"`
}

// ============================================================================
// DOWNLOAD STATE
// ============================================================================

// DownloadState tracks the progress of an ongoing model download.
type DownloadState struct {
	mu sync.RWMutex

	// ModelID is the model being downloaded.
	ModelID string `json:"model_id"`

	// Manifest is the full model manifest.
	Manifest *ModelManifest `json:"manifest"`

	// ChunksCompleted tracks which chunks have been downloaded and verified.
	ChunksCompleted []bool `json:"chunks_completed"`

	// ChunksInProgress tracks which chunks are currently being downloaded.
	ChunksInProgress []bool `json:"-"`

	// OutputDir is the directory where chunks and the final model are stored.
	OutputDir string `json:"output_dir"`

	// StartedAt is when the download began.
	StartedAt time.Time `json:"started_at"`

	// CompletedAt is when the download finished (zero if in progress).
	CompletedAt time.Time `json:"completed_at,omitempty"`

	// BytesDownloaded is the total bytes downloaded so far.
	BytesDownloaded int64 `json:"bytes_downloaded"`

	// Error records the reason if the download failed.
	Error string `json:"error,omitempty"`
}

// Progress returns the download progress as a fraction from 0.0 to 1.0.
func (ds *DownloadState) Progress() float64 {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	if ds.Manifest == nil || len(ds.ChunksCompleted) == 0 {
		return 0
	}
	completed := 0
	for _, done := range ds.ChunksCompleted {
		if done {
			completed++
		}
	}
	return float64(completed) / float64(len(ds.ChunksCompleted))
}

// IsComplete returns true if all chunks have been downloaded.
func (ds *DownloadState) IsComplete() bool {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	for _, done := range ds.ChunksCompleted {
		if !done {
			return false
		}
	}
	return len(ds.ChunksCompleted) > 0
}

// MissingChunks returns the indices of chunks that still need to be downloaded.
func (ds *DownloadState) MissingChunks() []int {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	var missing []int
	for i, done := range ds.ChunksCompleted {
		if !done && !ds.ChunksInProgress[i] {
			missing = append(missing, i)
		}
	}
	return missing
}

// markComplete marks a chunk as downloaded.
func (ds *DownloadState) markComplete(idx int, size int64) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	if idx >= 0 && idx < len(ds.ChunksCompleted) {
		ds.ChunksCompleted[idx] = true
		ds.ChunksInProgress[idx] = false
		ds.BytesDownloaded += size
	}
}

// markInProgress marks a chunk as currently being downloaded.
func (ds *DownloadState) markInProgress(idx int) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	if idx >= 0 && idx < len(ds.ChunksInProgress) {
		ds.ChunksInProgress[idx] = true
	}
}

// markFailed marks a chunk download as failed (available for retry).
func (ds *DownloadState) markFailed(idx int) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	if idx >= 0 && idx < len(ds.ChunksInProgress) {
		ds.ChunksInProgress[idx] = false
	}
}

// ============================================================================
// CHUNK SOURCE
// ============================================================================

// ChunkSource identifies which peers have which chunks of a model.
type ChunkSource struct {
	mu     sync.RWMutex
	// chunkPeers maps chunk index to a list of peer node IDs that have it.
	chunkPeers map[int][]string
}

// newChunkSource creates a new empty chunk source tracker.
func newChunkSource() *ChunkSource {
	return &ChunkSource{
		chunkPeers: make(map[int][]string),
	}
}

// addSource records that a peer has a specific chunk.
func (cs *ChunkSource) addSource(chunkIdx int, nodeID string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	peers := cs.chunkPeers[chunkIdx]
	for _, p := range peers {
		if p == nodeID {
			return
		}
	}
	cs.chunkPeers[chunkIdx] = append(peers, nodeID)
}

// getSources returns the peer node IDs that have a specific chunk.
func (cs *ChunkSource) getSources(chunkIdx int) []string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	result := make([]string, len(cs.chunkPeers[chunkIdx]))
	copy(result, cs.chunkPeers[chunkIdx])
	return result
}

// addFullSource records that a peer has all chunks.
func (cs *ChunkSource) addFullSource(totalChunks int, nodeID string) {
	for i := 0; i < totalChunks; i++ {
		cs.addSource(i, nodeID)
	}
}

// ============================================================================
// MODEL DISTRIBUTOR
// ============================================================================

// ModelDistributor manages the distribution of model files across the mesh
// using chunked parallel downloads. It registers local models, handles
// manifest and chunk serving, and orchestrates downloads.
type ModelDistributor struct {
	nodeID   string
	registry PeerRegistry
	logger   *slog.Logger
	client   *http.Client
	ctx      context.Context

	// modelDir is the base directory for model storage.
	modelDir string

	// manifests holds all known model manifests indexed by ModelID.
	manifests   map[string]*ModelManifest
	manifestsMu sync.RWMutex

	// downloads tracks active downloads indexed by ModelID.
	downloads   map[string]*DownloadState
	downloadsMu sync.RWMutex

	// sources tracks which peers have which chunks of which models.
	sources   map[string]*ChunkSource // modelID -> ChunkSource
	sourcesMu sync.RWMutex

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// ModelDistConfig holds configuration for the ModelDistributor.
type ModelDistConfig struct {
	// NodeID is this node's unique identifier.
	NodeID string

	// ModelDir is the base directory for storing models and chunks.
	ModelDir string
}

// NewModelDistributor creates a new ModelDistributor.
func NewModelDistributor(ctx context.Context, cfg ModelDistConfig, registry PeerRegistry, logger *slog.Logger) *ModelDistributor {
	return &ModelDistributor{
		nodeID:    cfg.NodeID,
		registry:  registry,
		logger:    logger.With("subsystem", "model_dist"),
		client:    &http.Client{Timeout: mdpChunkTransferTimeout},
		ctx:       ctx,
		modelDir:  cfg.ModelDir,
		manifests: make(map[string]*ModelManifest),
		downloads: make(map[string]*DownloadState),
		sources:   make(map[string]*ChunkSource),
		stopCh:    make(chan struct{}),
	}
}

// Start begins the model distributor background operations.
func (md *ModelDistributor) Start() {
	if md.modelDir != "" {
		os.MkdirAll(md.modelDir, 0750)
	}

	md.logger.Info("model distributor started", "model_dir", md.modelDir)
}

// Stop shuts down the model distributor.
func (md *ModelDistributor) Stop() {
	close(md.stopCh)
	md.wg.Wait()
	md.logger.Info("model distributor stopped")
}

// RegisterRoutes attaches model distribution HTTP endpoints to the given mux.
func (md *ModelDistributor) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /mesh/models", md.handleListModels)
	mux.HandleFunc("GET /mesh/models/{id}/manifest", md.handleGetManifest)
	mux.HandleFunc("GET /mesh/models/{id}/chunks/{chunk}", md.handleServeChunk)
	mux.HandleFunc("GET /mesh/models/{id}/status", md.handleDownloadStatus)
	mux.HandleFunc("POST /mesh/models/{id}/download", md.handleStartDownload)

	md.logger.Info("model distribution endpoints registered",
		"endpoints", []string{
			"GET /mesh/models",
			"GET /mesh/models/{id}/manifest",
			"GET /mesh/models/{id}/chunks/{chunk}",
			"GET /mesh/models/{id}/status",
			"POST /mesh/models/{id}/download",
		},
	)
}

// ============================================================================
// MODEL REGISTRATION
// ============================================================================

// RegisterModel creates a manifest for a local model file and makes it
// available for distribution. The model file is chunked and each chunk
// is hashed individually.
func (md *ModelDistributor) RegisterModel(modelPath string, modelID, modelName, quantization, format string) (*ModelManifest, error) {
	if modelPath == "" {
		return nil, fmt.Errorf("model_dist: model path is empty")
	}
	if modelID == "" {
		return nil, fmt.Errorf("model_dist: model ID is empty")
	}

	info, err := os.Stat(modelPath)
	if err != nil {
		return nil, fmt.Errorf("model_dist: stat model: %w", err)
	}
	if info.Size() > mdpMaxModelSize {
		return nil, fmt.Errorf("model_dist: model too large (%d bytes, max %d)", info.Size(), mdpMaxModelSize)
	}

	md.logger.Info("registering model for distribution",
		"model_id", modelID,
		"path", modelPath,
		"size", info.Size(),
	)

	// Compute chunk hashes.
	chunks, fullHash, err := md.computeChunks(modelPath, info.Size())
	if err != nil {
		return nil, fmt.Errorf("model_dist: compute chunks: %w", err)
	}

	manifest := &ModelManifest{
		ModelID:      modelID,
		ModelName:    modelName,
		Quantization: quantization,
		TotalSize:    info.Size(),
		FullHash:     fullHash,
		ChunkSize:    mdpChunkSize,
		Chunks:       chunks,
		OriginNodeID: md.nodeID,
		RegisteredAt: time.Now(),
		Format:       format,
	}

	md.manifestsMu.Lock()
	md.manifests[modelID] = manifest
	md.manifestsMu.Unlock()

	// Record ourselves as a full source for all chunks.
	md.sourcesMu.Lock()
	cs := newChunkSource()
	cs.addFullSource(len(chunks), md.nodeID)
	md.sources[modelID] = cs
	md.sourcesMu.Unlock()

	md.logger.Info("model registered",
		"model_id", modelID,
		"chunks", len(chunks),
		"total_size", info.Size(),
		"full_hash", fullHash[:16],
	)

	return manifest, nil
}

// computeChunks reads a model file and computes per-chunk SHA-256 hashes
// plus the full file hash.
func (md *ModelDistributor) computeChunks(modelPath string, totalSize int64) ([]ChunkInfo, string, error) {
	f, err := os.Open(modelPath)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()

	fullHasher := sha256.New()
	var chunks []ChunkInfo
	buf := make([]byte, mdpChunkSize)
	offset := int64(0)
	index := 0

	for {
		n, readErr := io.ReadFull(f, buf)
		if n > 0 {
			data := buf[:n]

			// Hash for the full file.
			fullHasher.Write(data)

			// Hash for this chunk.
			chunkHasher := sha256.New()
			chunkHasher.Write(data)

			chunks = append(chunks, ChunkInfo{
				Index:  index,
				Hash:   hex.EncodeToString(chunkHasher.Sum(nil)),
				Size:   int64(n),
				Offset: offset,
			})

			offset += int64(n)
			index++
		}

		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return nil, "", readErr
		}
	}

	fullHash := hex.EncodeToString(fullHasher.Sum(nil))
	return chunks, fullHash, nil
}

// ============================================================================
// MODEL DOWNLOAD
// ============================================================================

// DownloadModel begins downloading a model from the mesh. It fetches the
// manifest, identifies peers with chunks, and downloads chunks in parallel
// from multiple peers. The download can be resumed if interrupted.
func (md *ModelDistributor) DownloadModel(ctx context.Context, modelID string, peerAddresses []string) (*DownloadState, error) {
	// Check if we already have this model.
	md.manifestsMu.RLock()
	_, alreadyHave := md.manifests[modelID]
	md.manifestsMu.RUnlock()
	if alreadyHave {
		return nil, fmt.Errorf("model_dist: model %s already registered locally", modelID)
	}

	// Check for existing download (resume support).
	md.downloadsMu.RLock()
	existing, resuming := md.downloads[modelID]
	md.downloadsMu.RUnlock()

	var manifest *ModelManifest
	var state *DownloadState

	if resuming && existing.Manifest != nil {
		manifest = existing.Manifest
		state = existing
		md.logger.Info("resuming model download",
			"model_id", modelID,
			"progress", fmt.Sprintf("%.1f%%", existing.Progress()*100),
		)
	} else {
		// Fetch manifest from a peer.
		var err error
		manifest, err = md.fetchManifest(ctx, modelID, peerAddresses)
		if err != nil {
			return nil, fmt.Errorf("model_dist: fetch manifest: %w", err)
		}

		// Initialize download state.
		outputDir := filepath.Join(md.modelDir, modelID)
		os.MkdirAll(outputDir, 0750)

		state = &DownloadState{
			ModelID:          modelID,
			Manifest:         manifest,
			ChunksCompleted:  make([]bool, manifest.ChunkCount()),
			ChunksInProgress: make([]bool, manifest.ChunkCount()),
			OutputDir:        outputDir,
			StartedAt:        time.Now(),
		}

		// Check for previously downloaded chunks (resume from disk).
		md.detectExistingChunks(state)

		md.downloadsMu.Lock()
		md.downloads[modelID] = state
		md.downloadsMu.Unlock()
	}

	// Discover chunk sources.
	sources := md.discoverSources(modelID, peerAddresses, manifest.ChunkCount())

	// Start parallel chunk downloads.
	md.wg.Add(1)
	go func() {
		defer md.wg.Done()
		md.downloadChunks(ctx, state, sources)
	}()

	return state, nil
}

// fetchManifest downloads the model manifest from a peer.
func (md *ModelDistributor) fetchManifest(ctx context.Context, modelID string, peerAddresses []string) (*ModelManifest, error) {
	// Try each peer address.
	allPeers := append(peerAddresses, md.getPeerAddresses()...)

	for _, addr := range allPeers {
		url := fmt.Sprintf("http://%s/mesh/models/%s/manifest", addr, modelID)

		reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			continue
		}

		resp, err := md.client.Do(req)
		cancel()

		if err != nil {
			continue
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}

		var manifest ModelManifest
		body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
		resp.Body.Close()

		if err != nil {
			continue
		}

		if err := json.Unmarshal(body, &manifest); err != nil {
			continue
		}

		md.logger.Info("manifest fetched",
			"model_id", modelID,
			"source", addr,
			"chunks", manifest.ChunkCount(),
			"total_size", manifest.TotalSize,
		)

		return &manifest, nil
	}

	return nil, fmt.Errorf("no peer had manifest for model %s", modelID)
}

// discoverSources builds a ChunkSource map by querying peers about which
// chunks they have.
func (md *ModelDistributor) discoverSources(modelID string, explicitPeers []string, totalChunks int) *ChunkSource {
	md.sourcesMu.Lock()
	cs, ok := md.sources[modelID]
	if !ok {
		cs = newChunkSource()
		md.sources[modelID] = cs
	}
	md.sourcesMu.Unlock()

	// Assume explicit peers have all chunks (we'll discover otherwise during download).
	for _, addr := range explicitPeers {
		// Find the nodeID for this address.
		for _, peer := range md.registry.List() {
			if peer.Address == addr {
				cs.addFullSource(totalChunks, peer.NodeID)
				break
			}
		}
	}

	// Also add all known peers as potential sources.
	for _, peer := range md.registry.List() {
		if peer.IsOnline(90 * time.Second) {
			cs.addFullSource(totalChunks, peer.NodeID)
		}
	}

	return cs
}

// downloadChunks orchestrates the parallel download of all missing chunks.
func (md *ModelDistributor) downloadChunks(ctx context.Context, state *DownloadState, sources *ChunkSource) {
	manifest := state.Manifest

	md.logger.Info("starting chunk downloads",
		"model_id", state.ModelID,
		"total_chunks", manifest.ChunkCount(),
		"missing", len(state.MissingChunks()),
	)

	progressTicker := time.NewTicker(mdpProgressReportInterval)
	defer progressTicker.Stop()

	// Use a semaphore channel to limit concurrent downloads.
	sem := make(chan struct{}, mdpMaxConcurrentChunks)

	var downloadWG sync.WaitGroup
	var errCount int64
	var errMu sync.Mutex

	for {
		missing := state.MissingChunks()
		if len(missing) == 0 {
			break
		}

		select {
		case <-ctx.Done():
			state.mu.Lock()
			state.Error = "download cancelled"
			state.mu.Unlock()
			return
		case <-md.stopCh:
			state.mu.Lock()
			state.Error = "distributor shutting down"
			state.mu.Unlock()
			return
		default:
		}

		for _, chunkIdx := range missing {
			// Find a peer for this chunk.
			peerSources := sources.getSources(chunkIdx)
			peer := md.selectChunkPeer(peerSources)
			if peer == nil {
				md.logger.Warn("no source for chunk",
					"model_id", state.ModelID,
					"chunk", chunkIdx,
				)
				continue
			}

			state.markInProgress(chunkIdx)

			sem <- struct{}{} // Acquire semaphore
			downloadWG.Add(1)

			go func(idx int, p *Peer) {
				defer downloadWG.Done()
				defer func() { <-sem }() // Release semaphore

				err := md.downloadChunk(ctx, state, p, manifest.Chunks[idx])
				if err != nil {
					state.markFailed(idx)
					errMu.Lock()
					errCount++
					errMu.Unlock()
					md.logger.Warn("chunk download failed",
						"model_id", state.ModelID,
						"chunk", idx,
						"peer", p.NodeID,
						"error", err,
					)
				}
			}(chunkIdx, peer)
		}

		// Wait for current batch.
		downloadWG.Wait()

		// Check if we made progress.
		errMu.Lock()
		currentErrors := errCount
		errMu.Unlock()

		if currentErrors > 0 && len(state.MissingChunks()) == len(missing) {
			// No progress — bail out to avoid infinite loop.
			state.mu.Lock()
			state.Error = "no progress: all chunk downloads failed"
			state.mu.Unlock()
			md.logger.Error("download stalled, no progress",
				"model_id", state.ModelID,
				"missing_chunks", len(missing),
			)
			return
		}
	}

	// All chunks downloaded — assemble and verify.
	if err := md.assembleModel(state); err != nil {
		state.mu.Lock()
		state.Error = fmt.Sprintf("assembly failed: %v", err)
		state.mu.Unlock()
		md.logger.Error("model assembly failed",
			"model_id", state.ModelID,
			"error", err,
		)
		return
	}

	state.mu.Lock()
	state.CompletedAt = time.Now()
	state.mu.Unlock()

	md.logger.Info("model download complete",
		"model_id", state.ModelID,
		"total_size", manifest.TotalSize,
		"duration", time.Since(state.StartedAt).Round(time.Second),
	)
}

// downloadChunk downloads a single chunk from a peer and verifies its hash.
func (md *ModelDistributor) downloadChunk(ctx context.Context, state *DownloadState, peer *Peer, chunk ChunkInfo) error {
	url := fmt.Sprintf("http://%s/mesh/models/%s/chunks/%d", peer.Address, state.ModelID, chunk.Index)

	reqCtx, cancel := context.WithTimeout(ctx, mdpChunkTransferTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("X-Mycelium-Node-ID", md.nodeID)

	resp, err := md.client.Do(req)
	if err != nil {
		return fmt.Errorf("download from %s: %w", peer.Address, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("peer returned %d: %s", resp.StatusCode, string(body))
	}

	// Write chunk to file while computing hash.
	chunkPath := filepath.Join(state.OutputDir, fmt.Sprintf("chunk_%06d", chunk.Index))
	f, err := os.Create(chunkPath)
	if err != nil {
		return fmt.Errorf("create chunk file: %w", err)
	}

	hasher := sha256.New()
	writer := io.MultiWriter(f, hasher)

	written, err := io.Copy(writer, io.LimitReader(resp.Body, chunk.Size+1))
	f.Close()

	if err != nil {
		os.Remove(chunkPath)
		return fmt.Errorf("write chunk: %w", err)
	}

	// Verify hash.
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != chunk.Hash {
		os.Remove(chunkPath)
		return fmt.Errorf("chunk %d hash mismatch: expected %s, got %s",
			chunk.Index, chunk.Hash, actualHash)
	}

	state.markComplete(chunk.Index, written)

	md.logger.Debug("chunk downloaded",
		"model_id", state.ModelID,
		"chunk", chunk.Index,
		"size", written,
		"peer", peer.NodeID,
		"progress", fmt.Sprintf("%.1f%%", state.Progress()*100),
	)

	return nil
}

// assembleModel concatenates all chunk files into the final model file
// and verifies the full file hash.
func (md *ModelDistributor) assembleModel(state *DownloadState) error {
	manifest := state.Manifest

	// Determine the output path.
	ext := ".bin"
	switch manifest.Format {
	case "gguf":
		ext = ".gguf"
	case "safetensors":
		ext = ".safetensors"
	case "gptq":
		ext = ".gptq"
	}
	outputPath := filepath.Join(state.OutputDir, manifest.ModelID+ext)

	md.logger.Info("assembling model",
		"model_id", manifest.ModelID,
		"output", outputPath,
		"chunks", manifest.ChunkCount(),
	)

	outFile, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	defer outFile.Close()

	fullHasher := sha256.New()
	writer := io.MultiWriter(outFile, fullHasher)

	for i := 0; i < manifest.ChunkCount(); i++ {
		chunkPath := filepath.Join(state.OutputDir, fmt.Sprintf("chunk_%06d", i))
		chunkFile, err := os.Open(chunkPath)
		if err != nil {
			return fmt.Errorf("open chunk %d: %w", i, err)
		}

		if _, err := io.Copy(writer, chunkFile); err != nil {
			chunkFile.Close()
			return fmt.Errorf("copy chunk %d: %w", i, err)
		}
		chunkFile.Close()
	}

	// Verify full hash.
	fullHash := hex.EncodeToString(fullHasher.Sum(nil))
	if fullHash != manifest.FullHash {
		os.Remove(outputPath)
		return fmt.Errorf("full model hash mismatch: expected %s, got %s",
			manifest.FullHash, fullHash)
	}

	// Clean up chunk files.
	for i := 0; i < manifest.ChunkCount(); i++ {
		chunkPath := filepath.Join(state.OutputDir, fmt.Sprintf("chunk_%06d", i))
		os.Remove(chunkPath)
	}

	// Register the completed model.
	md.manifestsMu.Lock()
	md.manifests[manifest.ModelID] = manifest
	md.manifestsMu.Unlock()

	md.logger.Info("model assembled and verified",
		"model_id", manifest.ModelID,
		"output", outputPath,
		"full_hash", fullHash[:16],
	)

	return nil
}

// detectExistingChunks checks for previously downloaded chunks on disk
// and marks them as complete in the download state (resume support).
func (md *ModelDistributor) detectExistingChunks(state *DownloadState) {
	manifest := state.Manifest
	recovered := 0

	for i, chunk := range manifest.Chunks {
		chunkPath := filepath.Join(state.OutputDir, fmt.Sprintf("chunk_%06d", i))
		info, err := os.Stat(chunkPath)
		if err != nil || info.Size() != chunk.Size {
			continue
		}

		// Verify hash of existing chunk.
		f, err := os.Open(chunkPath)
		if err != nil {
			continue
		}
		hasher := sha256.New()
		io.Copy(hasher, f)
		f.Close()

		if hex.EncodeToString(hasher.Sum(nil)) == chunk.Hash {
			state.ChunksCompleted[i] = true
			state.BytesDownloaded += chunk.Size
			recovered++
		}
	}

	if recovered > 0 {
		md.logger.Info("recovered existing chunks",
			"model_id", state.ModelID,
			"recovered", recovered,
			"total", manifest.ChunkCount(),
		)
	}
}

// selectChunkPeer selects the best peer from a list of source node IDs.
// Prefers online peers with lower load.
func (md *ModelDistributor) selectChunkPeer(sourceNodeIDs []string) *Peer {
	var candidates []*Peer
	for _, nodeID := range sourceNodeIDs {
		peer := md.registry.Get(nodeID)
		if peer != nil && peer.IsOnline(90*time.Second) {
			candidates = append(candidates, peer)
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	// Sort by load ascending (prefer less loaded peers).
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Load < candidates[j].Load
	})

	return candidates[0]
}

// getPeerAddresses returns addresses of all online peers.
func (md *ModelDistributor) getPeerAddresses() []string {
	peers := md.registry.List()
	var addrs []string
	for _, p := range peers {
		if p.IsOnline(90 * time.Second) {
			addrs = append(addrs, p.Address)
		}
	}
	return addrs
}

// ============================================================================
// HTTP HANDLERS
// ============================================================================

// handleListModels returns a list of locally available model manifests.
func (md *ModelDistributor) handleListModels(w http.ResponseWriter, r *http.Request) {
	md.manifestsMu.RLock()
	models := make([]*ModelManifest, 0, len(md.manifests))
	for _, m := range md.manifests {
		models = append(models, m)
	}
	md.manifestsMu.RUnlock()

	sort.Slice(models, func(i, j int) bool {
		return models[i].RegisteredAt.After(models[j].RegisteredAt)
	})

	writeJSON(w, http.StatusOK, models)
}

// handleGetManifest returns the manifest for a specific model.
func (md *ModelDistributor) handleGetManifest(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model ID required"})
		return
	}

	md.manifestsMu.RLock()
	manifest, ok := md.manifests[modelID]
	md.manifestsMu.RUnlock()

	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}

	writeJSON(w, http.StatusOK, manifest)
}

// handleServeChunk serves a specific chunk of a model file.
func (md *ModelDistributor) handleServeChunk(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	chunkStr := r.PathValue("chunk")

	if modelID == "" || chunkStr == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model ID and chunk index required"})
		return
	}

	chunkIdx, err := strconv.Atoi(chunkStr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid chunk index"})
		return
	}

	md.manifestsMu.RLock()
	manifest, ok := md.manifests[modelID]
	md.manifestsMu.RUnlock()

	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}

	if chunkIdx < 0 || chunkIdx >= manifest.ChunkCount() {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("chunk index out of range (0-%d)", manifest.ChunkCount()-1),
		})
		return
	}

	chunk := manifest.Chunks[chunkIdx]

	// Try to find the chunk: either as a standalone chunk file or read from
	// the assembled model.
	modelDir := filepath.Join(md.modelDir, modelID)
	chunkPath := filepath.Join(modelDir, fmt.Sprintf("chunk_%06d", chunkIdx))

	if _, err := os.Stat(chunkPath); err == nil {
		// Chunk file exists — serve directly.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Mycelium-Chunk-Hash", chunk.Hash)
		w.Header().Set("X-Mycelium-Chunk-Size", strconv.FormatInt(chunk.Size, 10))
		http.ServeFile(w, r, chunkPath)
		return
	}

	// Try reading from the assembled model file.
	ext := ".bin"
	switch manifest.Format {
	case "gguf":
		ext = ".gguf"
	case "safetensors":
		ext = ".safetensors"
	case "gptq":
		ext = ".gptq"
	}
	modelPath := filepath.Join(modelDir, modelID+ext)

	f, err := os.Open(modelPath)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "model file not found"})
		return
	}
	defer f.Close()

	// Seek to the chunk offset and serve the chunk data.
	if _, err := f.Seek(chunk.Offset, io.SeekStart); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "seek failed"})
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Mycelium-Chunk-Hash", chunk.Hash)
	w.Header().Set("X-Mycelium-Chunk-Size", strconv.FormatInt(chunk.Size, 10))
	w.Header().Set("Content-Length", strconv.FormatInt(chunk.Size, 10))
	w.WriteHeader(http.StatusOK)

	io.CopyN(w, f, chunk.Size)
}

// handleDownloadStatus returns the status of a model download.
func (md *ModelDistributor) handleDownloadStatus(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model ID required"})
		return
	}

	md.downloadsMu.RLock()
	state, ok := md.downloads[modelID]
	md.downloadsMu.RUnlock()

	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no download in progress"})
		return
	}

	status := map[string]interface{}{
		"model_id":          state.ModelID,
		"progress":          state.Progress(),
		"bytes_downloaded":  state.BytesDownloaded,
		"total_size":        state.Manifest.TotalSize,
		"chunks_total":      state.Manifest.ChunkCount(),
		"started_at":        state.StartedAt.Format(time.RFC3339),
		"is_complete":       state.IsComplete(),
	}

	state.mu.RLock()
	if state.Error != "" {
		status["error"] = state.Error
	}
	if !state.CompletedAt.IsZero() {
		status["completed_at"] = state.CompletedAt.Format(time.RFC3339)
		status["duration_secs"] = state.CompletedAt.Sub(state.StartedAt).Seconds()
	}
	state.mu.RUnlock()

	// Count completed chunks.
	completed := 0
	state.mu.RLock()
	for _, done := range state.ChunksCompleted {
		if done {
			completed++
		}
	}
	state.mu.RUnlock()
	status["chunks_completed"] = completed

	writeJSON(w, http.StatusOK, status)
}

// handleStartDownload initiates a model download from the mesh.
func (md *ModelDistributor) handleStartDownload(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model ID required"})
		return
	}

	// Parse optional peer addresses from the request body.
	var body struct {
		Peers []string `json:"peers"`
	}
	if r.Body != nil {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		r.Body.Close()
		json.Unmarshal(data, &body)
	}

	state, err := md.DownloadModel(md.ctx, modelID, body.Peers)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error(),
		})
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"message":  "download started",
		"model_id": modelID,
		"progress": state.Progress(),
	})
}

// ============================================================================
// QUERIES
// ============================================================================

// GetManifest returns the manifest for a model, or nil if not known.
func (md *ModelDistributor) GetManifest(modelID string) *ModelManifest {
	md.manifestsMu.RLock()
	defer md.manifestsMu.RUnlock()
	return md.manifests[modelID]
}

// ListModels returns all known model IDs.
func (md *ModelDistributor) ListModels() []string {
	md.manifestsMu.RLock()
	defer md.manifestsMu.RUnlock()

	ids := make([]string, 0, len(md.manifests))
	for id := range md.manifests {
		ids = append(ids, id)
	}
	return ids
}

// GetDownloadState returns the download state for a model, or nil if
// no download is in progress.
func (md *ModelDistributor) GetDownloadState(modelID string) *DownloadState {
	md.downloadsMu.RLock()
	defer md.downloadsMu.RUnlock()
	return md.downloads[modelID]
}
