// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"context"
	"fmt"
	"strings"
)

// ============================================================================
// MODEL MANAGEMENT
// ============================================================================

// GetAllModels returns all available models from all configured providers.
func (s *Service) GetAllModels(ctx context.Context) ([]ModelInfo, error) {
	modelsByProvider, err := s.ListModels(ctx)
	if err != nil {
		return nil, err
	}

	var all []ModelInfo
	for _, models := range modelsByProvider {
		all = append(all, models...)
	}

	return all, nil
}

// GetActiveModel returns the currently loaded model for the specified provider.
func (s *Service) GetActiveModel(ctx context.Context, provider ProviderType) (string, error) {
	s.mu.RLock()
	p, ok := s.providers[provider]
	s.mu.RUnlock()

	if !ok {
		return "", fmt.Errorf("provider %s is not configured", provider)
	}

	status, err := p.GetStatus(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get status for %s: %w", provider, err)
	}

	return status.CurrentModel, nil
}

// ============================================================================
// MODEL DETECTION HELPERS
// ============================================================================

// ModelGeneration represents the Stable Diffusion model generation/architecture.
type ModelGeneration string

const (
	// ModelGenSD15 is Stable Diffusion 1.5 (512x512 native).
	ModelGenSD15 ModelGeneration = "sd15"

	// ModelGenSDXL is Stable Diffusion XL (1024x1024 native).
	ModelGenSDXL ModelGeneration = "sdxl"

	// ModelGenSD3 is Stable Diffusion 3 (1024x1024 native).
	ModelGenSD3 ModelGeneration = "sd3"

	// ModelGenFlux is FLUX models (1024x1024 native).
	ModelGenFlux ModelGeneration = "flux"

	// ModelGenUnknown is for unrecognized model architectures.
	ModelGenUnknown ModelGeneration = "unknown"
)

// DetectModelGeneration attempts to determine the model architecture from its name.
// This enables automatic resolution defaults (e.g., 512x512 for SD1.5, 1024x1024 for SDXL).
func DetectModelGeneration(modelName string) ModelGeneration {
	lower := strings.ToLower(modelName)

	// FLUX models
	if strings.Contains(lower, "flux") {
		return ModelGenFlux
	}

	// SD3 models
	if strings.Contains(lower, "sd3") || strings.Contains(lower, "stable-diffusion-3") {
		return ModelGenSD3
	}

	// SDXL models
	if strings.Contains(lower, "sdxl") ||
		strings.Contains(lower, "xl") ||
		strings.Contains(lower, "juggernaut") ||
		strings.Contains(lower, "pony") ||
		strings.Contains(lower, "animagine") {
		return ModelGenSDXL
	}

	// SD 1.5 models (check last since many names don't have explicit version markers)
	if strings.Contains(lower, "v1-5") ||
		strings.Contains(lower, "v1.5") ||
		strings.Contains(lower, "sd-v1") ||
		strings.Contains(lower, "sd1") ||
		strings.Contains(lower, "dreamshaper") ||
		strings.Contains(lower, "deliberate") ||
		strings.Contains(lower, "realistic") ||
		strings.Contains(lower, "epicrealism") {
		return ModelGenSD15
	}

	return ModelGenUnknown
}

// DefaultResolution returns the recommended width and height for a model generation.
func DefaultResolution(gen ModelGeneration) (width, height int) {
	switch gen {
	case ModelGenSD15:
		return 512, 512
	case ModelGenSDXL, ModelGenSD3, ModelGenFlux:
		return 1024, 1024
	default:
		return 1024, 1024
	}
}

// AutoDetectResolution examines a model name and returns appropriate default dimensions.
// Returns the provided defaults if the model generation cannot be determined.
func AutoDetectResolution(modelName string, defaultWidth, defaultHeight int) (width, height int) {
	gen := DetectModelGeneration(modelName)
	if gen == ModelGenUnknown {
		return defaultWidth, defaultHeight
	}
	return DefaultResolution(gen)
}
