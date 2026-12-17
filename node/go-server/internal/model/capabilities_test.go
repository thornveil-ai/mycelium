// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package model

import "testing"

func TestModelCapability_CloudModelsHaveVision(t *testing.T) {	t.Parallel()

	visionModels := []string{"haiku", "sonnet", "opus", "gpt-4o", "gpt-4o-mini"}
	for _, name := range visionModels {
		cap, ok := GetModelCapability(name)
		if !ok {
			t.Errorf("model %q not found in capabilities", name)
			continue
		}
		if !cap.SupportsVision {
			t.Errorf("model %q should support vision", name)
		}
	}
}

func TestModelCapability_CloudModelsHaveTools(t *testing.T) {	t.Parallel()

	toolModels := []string{"haiku", "sonnet", "opus", "gpt-4o", "gpt-4o-mini"}
	for _, name := range toolModels {
		cap, ok := GetModelCapability(name)
		if !ok {
			t.Errorf("model %q not found in capabilities", name)
			continue
		}
		if !cap.SupportsTools {
			t.Errorf("model %q should support tools", name)
		}
	}
}

func TestModelCapability_LocalModelsNoVision(t *testing.T) {	t.Parallel()

	localModels := []string{"llama3.2:1b", "llama3.2:3b", "mistral:7b", "qwen3:8b"}
	for _, name := range localModels {
		cap, ok := GetModelCapability(name)
		if !ok {
			t.Errorf("model %q not found in capabilities", name)
			continue
		}
		if cap.SupportsVision {
			t.Errorf("local model %q should not support vision", name)
		}
	}
}

func TestModelCapability_ContextWindowPositive(t *testing.T) {	t.Parallel()

	for name, cap := range ModelCapabilities {
		if cap.ContextWindow <= 0 {
			t.Errorf("model %q has non-positive context window: %d", name, cap.ContextWindow)
		}
	}
}

func TestModelCapability_LatencyPositive(t *testing.T) {	t.Parallel()

	for name, cap := range ModelCapabilities {
		if cap.TypicalLatencyMs <= 0 {
			t.Errorf("model %q has non-positive latency: %d", name, cap.TypicalLatencyMs)
		}
	}
}

func TestGetModelCapability_NotFound(t *testing.T) {	t.Parallel()

	_, ok := GetModelCapability("nonexistent-model-xyz")
	if ok {
		t.Error("expected false for nonexistent model")
	}
}

func TestVisionCapableModels(t *testing.T) {	t.Parallel()

	models := VisionCapableModels()
	if len(models) == 0 {
		t.Error("expected at least one vision-capable model")
	}
	// All returned models should actually support vision
	for _, name := range models {
		cap, ok := GetModelCapability(name)
		if !ok {
			t.Errorf("VisionCapableModels returned unknown model %q", name)
			continue
		}
		if !cap.SupportsVision {
			t.Errorf("VisionCapableModels returned %q which does not support vision", name)
		}
	}
}

func TestToolCapableModels(t *testing.T) {	t.Parallel()

	models := ToolCapableModels()
	if len(models) == 0 {
		t.Error("expected at least one tool-capable model")
	}
	for _, name := range models {
		cap, ok := GetModelCapability(name)
		if !ok {
			t.Errorf("ToolCapableModels returned unknown model %q", name)
			continue
		}
		if !cap.SupportsTools {
			t.Errorf("ToolCapableModels returned %q which does not support tools", name)
		}
	}
}
