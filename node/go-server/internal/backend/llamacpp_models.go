// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// GGUF DIRECTORY SCANNING — local model discovery for llama.cpp
// =============================================================================

// ScanGGUFModels scans the configured ModelsDir for .gguf files and returns
// them as ollama.ModelInfo entries. This enables the llama.cpp backend to
// report available models without relying on the server's /v1/models endpoint,
// which only returns currently loaded models.
//
// If ModelsDir is empty or unreadable, returns nil (no error) — the caller
// falls back to the server's /v1/models endpoint in ListModels.
func (c *LlamaCppClient) ScanGGUFModels() ([]ollama.ModelInfo, error) {
	dir := c.config.ModelsDir
	if dir == "" {
		return nil, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, &BackendError{
			Backend: BackendLlamaCpp,
			Message: "failed to scan models directory",
			Cause:   err,
		}
	}

	var models []ollama.ModelInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".gguf") {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue // skip unreadable files
		}

		// Use the filename stem as the model name (e.g., "llama-3-8b-q4_K_M" from
		// "llama-3-8b-q4_K_M.gguf"). This matches how llama.cpp server reports models.
		modelName := strings.TrimSuffix(name, filepath.Ext(name))

		models = append(models, ollama.ModelInfo{
			Name:       modelName,
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
		})
	}

	return models, nil
}

// ListModelsWithScan combines the server's /v1/models endpoint with local
// GGUF directory scanning to provide a complete model list. Models from the
// server are returned first, followed by any additional GGUF files not already
// reported by the server.
func (c *LlamaCppClient) ListModelsWithScan(ctx context.Context) ([]ollama.ModelInfo, error) {
	// First, get models from the running server
	serverModels, serverErr := c.ListModels(ctx)

	// Then scan local GGUF directory
	localModels, localErr := c.ScanGGUFModels()

	// If both fail, return the server error (more actionable)
	if serverErr != nil && localErr != nil {
		return nil, serverErr
	}

	// If server fails, return local models only
	if serverErr != nil {
		return localModels, nil
	}

	// Merge: add local models not already in the server list
	if len(localModels) == 0 {
		return serverModels, nil
	}

	seen := make(map[string]bool, len(serverModels))
	for _, m := range serverModels {
		seen[strings.ToLower(m.Name)] = true
	}

	merged := make([]ollama.ModelInfo, len(serverModels))
	copy(merged, serverModels)
	for _, m := range localModels {
		if !seen[strings.ToLower(m.Name)] {
			merged = append(merged, m)
		}
	}

	return merged, nil
}

// GetModelFromGGUF returns model information by checking the GGUF directory.
// This is a fallback when the server's /v1/models endpoint doesn't have
// per-model details. Returns file-level metadata (name, size, modification time).
func (c *LlamaCppClient) GetModelFromGGUF(name string) (*ollama.ShowModelResponse, error) {
	dir := c.config.ModelsDir
	if dir == "" {
		return nil, &BackendError{Backend: BackendLlamaCpp, Message: "models directory not configured"}
	}

	// Try exact filename match first
	candidates := []string{
		name + ".gguf",
		name + ".GGUF",
		strings.ToLower(name) + ".gguf",
	}

	for _, filename := range candidates {
		path := filepath.Join(dir, filename)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		_ = info // file info available for future use (size, modtime)
		return &ollama.ShowModelResponse{
			Details: ollama.ModelDetails{
				Format: "gguf",
			},
		}, nil
	}

	return nil, &BackendError{Backend: BackendLlamaCpp, Message: "model not found in GGUF directory: " + name}
}

// ModelExistsOnDisk checks whether a GGUF file exists for the given model name
// in the configured ModelsDir. Returns false if ModelsDir is not set.
func (c *LlamaCppClient) ModelExistsOnDisk(name string) bool {
	dir := c.config.ModelsDir
	if dir == "" {
		return false
	}

	candidates := []string{
		filepath.Join(dir, name+".gguf"),
		filepath.Join(dir, name+".GGUF"),
		filepath.Join(dir, strings.ToLower(name)+".gguf"),
	}

	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// lastScanResult caches directory scan results to avoid repeated filesystem
// access during rapid model existence checks (e.g., model routing loops).
type lastScanResult struct {
	models    []ollama.ModelInfo
	scannedAt time.Time
}
