// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import "context"

// ============================================================================
// PROVIDER INTERFACE
// ============================================================================

// ImageGenProvider defines the contract for image generation backends.
// Both ComfyUI and Stable Diffusion WebUI implement this interface.
type ImageGenProvider interface {
	// Name returns the provider type identifier.
	Name() ProviderType

	// IsAvailable checks if the backend is reachable and ready.
	IsAvailable(ctx context.Context) bool

	// Generate executes an image generation request. The onProgress callback
	// is invoked with incremental progress updates (may be nil).
	Generate(ctx context.Context, req GenerationRequest, onProgress func(GenerationProgress)) (*GenerationResult, error)

	// ListModels returns all available models/checkpoints on this backend.
	ListModels(ctx context.Context) ([]ModelInfo, error)

	// GetStatus returns the current backend status including loaded model and GPU info.
	GetStatus(ctx context.Context) (*ProviderStatus, error)

	// SetModel switches the active model/checkpoint on the backend.
	SetModel(ctx context.Context, modelName string) error
}

// ============================================================================
// FILE STORER INTERFACE
// ============================================================================

// FileStorer abstracts file persistence for generated images.
// This matches the pattern used by the existing file handling infrastructure
// (Stage 12 Wave 1A) without coupling to a specific implementation.
type FileStorer interface {
	// SaveFile persists image data and returns a file ID and path.
	SaveFile(name string, data []byte, mimeType string) (fileID string, filePath string, err error)
}
