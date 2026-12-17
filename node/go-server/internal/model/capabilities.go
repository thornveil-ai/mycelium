// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package model

// ModelCapability describes the runtime capabilities of a model.
// Used by the router to filter eligible models for a given query.
type ModelCapability struct {
	// ContextWindow is the maximum context window in tokens.
	ContextWindow int `json:"context_window"`

	// SupportsVision indicates the model can process image inputs.
	SupportsVision bool `json:"supports_vision"`

	// SupportsTools indicates the model supports tool/function calling.
	SupportsTools bool `json:"supports_tools"`

	// TypicalLatencyMs is the expected end-to-end latency in milliseconds.
	TypicalLatencyMs int `json:"typical_latency_ms"`
}

// ModelCapabilities is a registry mapping model short names to their capabilities.
var ModelCapabilities = map[string]ModelCapability{
	// Anthropic models
	"haiku": {
		ContextWindow:    200000,
		SupportsVision:   true,
		SupportsTools:    true,
		TypicalLatencyMs: 800,
	},
	"sonnet": {
		ContextWindow:    200000,
		SupportsVision:   true,
		SupportsTools:    true,
		TypicalLatencyMs: 1500,
	},
	"opus": {
		ContextWindow:    200000,
		SupportsVision:   true,
		SupportsTools:    true,
		TypicalLatencyMs: 3000,
	},

	// OpenAI models
	"gpt-4o": {
		ContextWindow:    128000,
		SupportsVision:   true,
		SupportsTools:    true,
		TypicalLatencyMs: 1200,
	},
	"gpt-4o-mini": {
		ContextWindow:    128000,
		SupportsVision:   true,
		SupportsTools:    true,
		TypicalLatencyMs: 600,
	},

	// Local models — generally no vision or tool support
	"llama3.2:1b": {
		ContextWindow:    131072,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 50,
	},
	"llama3.2:3b": {
		ContextWindow:    131072,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 100,
	},
	"mistral:7b": {
		ContextWindow:    32768,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 200,
	},
	"qwen3:0.6b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 30,
	},
	"qwen3:1.7b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 60,
	},
	"qwen3:4b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 100,
	},
	"qwen3:8b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 200,
	},
	"qwen3:14b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 350,
	},
	"qwen3:32b": {
		ContextWindow:    40960,
		SupportsVision:   false,
		SupportsTools:    false,
		TypicalLatencyMs: 600,
	},
}

// GetModelCapability returns the capability for a model by short name.
// Returns a zero-value and false if the model is not found.
func GetModelCapability(name string) (ModelCapability, bool) {
	cap, ok := ModelCapabilities[name]
	return cap, ok
}

// VisionCapableModels returns the short names of all models that support vision.
func VisionCapableModels() []string {
	var result []string
	for name, cap := range ModelCapabilities {
		if cap.SupportsVision {
			result = append(result, name)
		}
	}
	return result
}

// ToolCapableModels returns the short names of all models that support tool calling.
func ToolCapableModels() []string {
	var result []string
	for name, cap := range ModelCapabilities {
		if cap.SupportsTools {
			result = append(result, name)
		}
	}
	return result
}
