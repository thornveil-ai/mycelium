// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package tools provides the agentic tool system for rigrun TUI.
// ollama.go provides conversion of tools to Ollama API format and
// model-specific tool calling support information.
package tools

import (
	"fmt"
	"strings"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// TOOL-SUPPORTED MODELS
// =============================================================================
// This list is based on Ollama's official documentation and the models page:
// https://ollama.com/search?c=tools
// https://docs.ollama.com/capabilities/tool-calling
//
// Models are listed by their base name (without size/quantization suffix).
// The SupportsTools function handles matching with size variants.

// ToolSupportLevel indicates how well a model supports tool calling.
type ToolSupportLevel int

const (
	// ToolSupportNone - Model does not support tool calling
	ToolSupportNone ToolSupportLevel = iota

	// ToolSupportBasic - Model supports basic tool calling but may have issues
	ToolSupportBasic

	// ToolSupportGood - Model has reliable tool calling support
	ToolSupportGood

	// ToolSupportExcellent - Model is optimized for tool/function calling
	ToolSupportExcellent
)

// String returns the string representation of a tool support level.
func (t ToolSupportLevel) String() string {
	switch t {
	case ToolSupportNone:
		return "None"
	case ToolSupportBasic:
		return "Basic"
	case ToolSupportGood:
		return "Good"
	case ToolSupportExcellent:
		return "Excellent"
	default:
		return "Unknown"
	}
}

// SizeTier categorizes models by parameter count for routing decisions.
type SizeTier int

const (
	SizeTiny   SizeTier = iota // < 3B params
	SizeSmall                  // 3B-7B params
	SizeMedium                 // 7B-14B params
	SizeLarge                  // 14B-32B params
	SizeXLarge                 // 32B+ params
)

// String returns human-readable size tier.
func (s SizeTier) String() string {
	switch s {
	case SizeTiny:
		return "Tiny (<3B)"
	case SizeSmall:
		return "Small (3-7B)"
	case SizeMedium:
		return "Medium (7-14B)"
	case SizeLarge:
		return "Large (14-32B)"
	case SizeXLarge:
		return "XLarge (32B+)"
	default:
		return "Unknown"
	}
}

// MinParamsB returns minimum params in billions for this tier.
func (s SizeTier) MinParamsB() float64 {
	switch s {
	case SizeTiny:
		return 0
	case SizeSmall:
		return 3
	case SizeMedium:
		return 7
	case SizeLarge:
		return 14
	case SizeXLarge:
		return 32
	default:
		return 0
	}
}

// AgenticCapability indicates how well a model handles agentic workflows.
type AgenticCapability int

const (
	AgenticNone   AgenticCapability = iota // Cannot do agentic tasks
	AgenticBasic                           // Simple 1-2 step tasks only
	AgenticGood                            // Multi-step with guidance
	AgenticFull                            // Full autonomous agent capability
)

// String returns human-readable agentic capability.
func (a AgenticCapability) String() string {
	switch a {
	case AgenticNone:
		return "None"
	case AgenticBasic:
		return "Basic (1-2 steps)"
	case AgenticGood:
		return "Good (multi-step)"
	case AgenticFull:
		return "Full (autonomous)"
	default:
		return "Unknown"
	}
}

// ModelToolInfo contains tool-calling information for a specific model.
type ModelToolInfo struct {
	// SupportLevel indicates how well the model supports tools
	SupportLevel ToolSupportLevel

	// RecommendedTemperature for tool calling (lower = more reliable)
	RecommendedTemperature float64

	// RecommendedContextSize for tool calling operations
	RecommendedContextSize int

	// SupportsParallelCalls indicates if model can request multiple tools at once
	SupportsParallelCalls bool

	// SupportsStreaming indicates if model supports streaming with tools
	SupportsStreaming bool

	// MinSizeForAgentic is the minimum size tier recommended for agentic use
	MinSizeForAgentic SizeTier

	// AgenticCap indicates agentic workflow capability at recommended size
	AgenticCap AgenticCapability

	// ThinkingCapable indicates native thinking support (e.g. Qwen3 /think, DeepSeek-R1)
	ThinkingCapable bool

	// ActiveParamsB is the active parameter count in billions for MoE models (0 = dense model)
	ActiveParamsB float64

	// Notes contains any model-specific considerations
	Notes string
}

// toolSupportedModels maps model family names to their tool support info.
// These are the officially supported models from Ollama's documentation.
// MinSizeForAgentic and AgenticCap are based on empirical testing and research.
var toolSupportedModels = map[string]ModelToolInfo{
	// Llama family - Meta's flagship models with strong tool support
	"llama3.1": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticFull,
		Notes:                  "Best overall choice for function calling. 8B+ recommended for agentic tasks.",
	},
	"llama3.2": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "3B can do basic tools; 8B+ for multi-step agentic. Output format differs from 3.1.",
	},
	"llama3.3": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "70B model with full autonomous agent capability.",
	},

	// Qwen family - Alibaba's models with excellent tool support
	"qwen2": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "Good tool support. 7B+ for reliable agentic use.",
	},
	"qwen2.5": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticGood,
		Notes:                  "Excellent tool support. 3B can do basic agentic; 7B+ for complex tasks.",
	},
	"qwen2.5-coder": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticFull,
		Notes:                  "Best for coding agentic tasks. 7B is sweet spot; 14B+ for complex analysis.",
	},
	"qwen3": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticFull,
		ThinkingCapable:        true,
		Notes:                  "Native /think toggle. 0.6B-1.7B for chat/digest; 4B rivals old 7B; 8B outperforms old 14B. All sizes support thinking.",
	},
	"qwen3-coder": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 65536,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticFull,
		ThinkingCapable:        true,
		Notes:                  "Optimized for agentic coding with thinking toggle. 14B+ recommended.",
	},
	"qwen3-coder-next": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 65536,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticFull,
		ThinkingCapable:        true,
		ActiveParamsB:          3,
		Notes:                  "MoE: 80B total, 3B active. Trained on 800K executable tasks with RL. Exceptional code generation at 3B-active speed.",
	},
	"qwen3.5": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticFull,
		ThinkingCapable:        true,
		ActiveParamsB:          3,
		Notes:                  "Gated DeltaNet + MoE: 35B total, 3B active. Outperforms Qwen3-235B flagship. Revolutionary architecture.",
	},
	"qwen3-embedding": {
		SupportLevel:           ToolSupportNone,
		RecommendedTemperature: 0.0,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  false,
		SupportsStreaming:      false,
		MinSizeForAgentic:      SizeTiny,
		AgenticCap:             AgenticNone,
		Notes:                  "Embedding-only model (0.6B/4B/8B). Supports MRL for flexible dimensions (32-1024). Use for RAG, not chat.",
	},

	// Mistral family - Strong tool support with lower resource requirements
	"mistral": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "7B model with good function calling. Decent agentic capability.",
	},
	"mistral-nemo": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticFull,
		Notes:                  "12B model optimized for tool use. Great for agentic workflows.",
	},
	"mistral-small": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "22-24B with excellent agentic capability. Recommended for complex tasks.",
	},
	"mixtral": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticGood,
		Notes:                  "MoE model - fast inference. Good for moderate agentic tasks.",
	},
	"ministral": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticBasic,
		Notes:                  "3B-8B range. Basic agentic only; use larger models for complex tasks.",
	},

	// Command-R family - Cohere's models for RAG and tool use
	"command-r": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "35B optimized for RAG and agentic. CC-BY-NC license.",
	},
	"command-r-plus": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeXLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "104B with excellent agentic capability. CC-BY-NC license.",
	},

	// Specialized function-calling models
	"firefunction-v2": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 8192,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "7B specialized for function calling. Good for simple agentic.",
	},
	"functiongemma": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 8192,
		SupportsParallelCalls:  false,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeTiny,
		AgenticCap:             AgenticBasic,
		Notes:                  "270M specialized for function calling. Single-step only.",
	},

	// Gemma family - Google's models
	"gemma3": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticGood,
		Notes:                  "Google's 27B model. Multimodal capable. Good instruction following.",
	},

	// Phi family - Microsoft's models
	"phi4": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 16384,
		SupportsParallelCalls:  false,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		ThinkingCapable:        true,
		Notes:                  "Microsoft's 14B reasoning model. 94.6% MATH-500. Strong at math/logic.",
	},

	// Llama 4 family - Meta's MoE models
	"llama4": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 65536,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "Meta's MoE flagship. Scout: 17B active/109B total. Maverick: 17B/400B. 10M context.",
	},

	// Granite family - IBM's models
	"granite3.2": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "IBM's 8B model with tool calling. Good for moderate tasks.",
	},
	"granite3.2-vision": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		Notes:                  "Vision model with tool support for multimodal agentic.",
	},

	// DeepSeek family
	"deepseek-r1": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeMedium,
		AgenticCap:             AgenticGood,
		ThinkingCapable:        true,
		Notes:                  "Always-think reasoning model. 7B+ distills for agentic reasoning. Cannot toggle thinking off.",
	},
	"deepseek-coder-v2": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "16B+ code-focused with strong agentic capability.",
	},

	// Other supported models
	"smollm2": {
		SupportLevel:           ToolSupportBasic,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 8192,
		SupportsParallelCalls:  false,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeTiny,
		AgenticCap:             AgenticNone,
		Notes:                  "135M-1.7B. NOT recommended for agentic tasks.",
	},
	"devstral-small-2": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "24B optimized for code exploration. Excellent agentic.",
	},
	"devstral-2": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeXLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "123B software engineering agent. Full autonomous capability.",
	},
	"devstral": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "Mistral's code-focused agent family. 24B+ with excellent agentic capability.",
	},
	"nemotron": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "NVIDIA's Nemotron family. 70B+ for full autonomous agent capability.",
	},
	"nemotron-3-nano": {
		SupportLevel:           ToolSupportExcellent,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeLarge,
		AgenticCap:             AgenticFull,
		Notes:                  "NVIDIA's 30B agentic model. Designed for agent workflows.",
	},
	"gpt-oss": {
		SupportLevel:           ToolSupportGood,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 32768,
		SupportsParallelCalls:  true,
		SupportsStreaming:      true,
		Notes:                  "20B-120B model for reasoning and agentic tasks. May need XML format for some variants.",
	},
	"phi4-mini-reasoning": {
		SupportLevel:           ToolSupportBasic,
		RecommendedTemperature: 0.1,
		RecommendedContextSize: 16384,
		SupportsParallelCalls:  false,
		SupportsStreaming:      true,
		MinSizeForAgentic:      SizeSmall,
		AgenticCap:             AgenticBasic,
		ThinkingCapable:        true,
		Notes:                  "3.8B math specialist. 94.6% MATH-500. Best for math/logic routing.",
	},
}

// =============================================================================
// TOOL SUPPORT CHECKING
// =============================================================================

// SupportsTools checks if a model supports tool calling.
// It handles model names with size suffixes (e.g., "qwen3:8b", "qwen3:14b").
func SupportsTools(modelName string) bool {
	return GetToolSupportLevel(modelName) != ToolSupportNone
}

// GetToolSupportLevel returns the tool support level for a model.
func GetToolSupportLevel(modelName string) ToolSupportLevel {
	info := GetModelToolInfo(modelName)
	return info.SupportLevel
}

// GetModelToolInfo returns detailed tool information for a model.
// Returns default info with ToolSupportNone if model is not in the supported list.
func GetModelToolInfo(modelName string) ModelToolInfo {
	// Normalize model name: lowercase and remove size/quantization suffix
	normalized := normalizeModelName(modelName)

	// Check for exact match first
	if info, ok := toolSupportedModels[normalized]; ok {
		return info
	}

	// Check for prefix match (handles variants like "llama3.1-instruct")
	for family, info := range toolSupportedModels {
		if strings.HasPrefix(normalized, family) {
			return info
		}
	}

	// Return default (no support)
	return ModelToolInfo{
		SupportLevel:           ToolSupportNone,
		RecommendedTemperature: 0.7,
		RecommendedContextSize: 4096,
		SupportsParallelCalls:  false,
		SupportsStreaming:      false,
		Notes:                  "Model not in supported tools list. Tool calling may not work correctly.",
	}
}

// normalizeModelName extracts the base model family name from a full model name.
// Examples:
//   - "qwen3:8b" -> "qwen3"
//   - "qwen3:14b-instruct-q4_K_M" -> "qwen3"
//   - "mistral-nemo:12b" -> "mistral-nemo"
func normalizeModelName(name string) string {
	// Convert to lowercase
	name = strings.ToLower(name)

	// Remove tag/size suffix after colon
	if idx := strings.Index(name, ":"); idx != -1 {
		name = name[:idx]
	}

	return name
}

// GetSupportedModelsList returns a list of all model families that support tools.
func GetSupportedModelsList() []string {
	models := make([]string, 0, len(toolSupportedModels))
	for name := range toolSupportedModels {
		models = append(models, name)
	}
	return models
}

// GetRecommendedModelsForTools returns models with Excellent tool support.
func GetRecommendedModelsForTools() []string {
	var recommended []string
	for name, info := range toolSupportedModels {
		if info.SupportLevel == ToolSupportExcellent {
			recommended = append(recommended, name)
		}
	}
	return recommended
}

// =============================================================================
// MODEL-SPECIFIC OPTIONS
// =============================================================================

// GetToolCallingOptions returns recommended Ollama options for tool calling
// based on the model being used.
func GetToolCallingOptions(modelName string) *ollama.Options {
	info := GetModelToolInfo(modelName)

	return &ollama.Options{
		Temperature: info.RecommendedTemperature,
		NumCtx:      info.RecommendedContextSize,
		// Lower top_p and top_k for more deterministic tool selection
		TopP: 0.9,
		TopK: 40,
	}
}

// ToOllamaTools converts a Registry's tools to Ollama API format.
func (r *Registry) ToOllamaTools() []ollama.Tool {
	tools := r.All()
	result := make([]ollama.Tool, 0, len(tools))

	for _, tool := range tools {
		result = append(result, ToolToOllama(tool))
	}

	return result
}

// ToolToOllama converts a single Tool to Ollama API format.
// The conversion follows the JSON Schema format expected by Ollama's tool calling API:
//
//	{
//	  "type": "function",
//	  "function": {
//	    "name": "tool_name",
//	    "description": "What the tool does",
//	    "parameters": {
//	      "type": "object",
//	      "properties": {
//	        "param_name": {
//	          "type": "string",
//	          "description": "Parameter description",
//	          "default": "optional_default_value"
//	        }
//	      },
//	      "required": ["param_name"]
//	    }
//	  }
//	}
func ToolToOllama(tool *Tool) ollama.Tool {
	properties := make(map[string]ollama.ToolProperty)
	var required []string

	for _, param := range tool.Schema.Parameters {
		prop := ollama.ToolProperty{
			Type:        param.Type,
			Description: param.Description,
		}

		// Include default value if specified (helps models understand optional params)
		if param.Default != nil {
			prop.Default = param.Default
		}

		// Include enum values if specified (for constrained string choices)
		if len(param.Enum) > 0 {
			prop.Enum = param.Enum
		}

		properties[param.Name] = prop

		if param.Required {
			required = append(required, param.Name)
		}
	}

	return ollama.Tool{
		Type: "function",
		Function: ollama.ToolSchema{
			Name:        tool.Name,
			Description: tool.GetShortDescription(), // Use short description for LLM schemas
			Parameters: ollama.ToolParameters{
				Type:       "object",
				Properties: properties,
				Required:   required,
			},
		},
	}
}

// OllamaToolCallToToolCall converts an Ollama tool call to our internal format.
func OllamaToolCallToToolCall(call ollama.ToolCall) *ToolCall {
	return &ToolCall{
		Name:   call.Function.Name,
		Params: call.Function.Arguments,
	}
}

// OllamaToolCallsToToolCalls converts multiple Ollama tool calls.
func OllamaToolCallsToToolCalls(calls []ollama.ToolCall) []*ToolCall {
	result := make([]*ToolCall, len(calls))
	for i, call := range calls {
		result[i] = OllamaToolCallToToolCall(call)
	}
	return result
}

// ToOllamaMessage converts a tools.Message to an ollama.Message.
func MessageToOllama(msg Message) ollama.Message {
	ollamaMsg := ollama.Message{
		Role:    msg.Role,
		Content: msg.Content,
	}

	// Convert tool calls if present
	if len(msg.ToolCalls) > 0 {
		ollamaMsg.ToolCalls = make([]ollama.ToolCall, len(msg.ToolCalls))
		for i, tc := range msg.ToolCalls {
			ollamaMsg.ToolCalls[i] = ollama.ToolCall{
				Function: ollama.ToolFunction{
					Name:      tc.Name,
					Arguments: tc.Arguments,
				},
			}
		}
	}

	return ollamaMsg
}

// MessagesToOllama converts a slice of tools.Message to ollama.Message.
func MessagesToOllama(msgs []Message) []ollama.Message {
	result := make([]ollama.Message, len(msgs))
	for i, msg := range msgs {
		result[i] = MessageToOllama(msg)
	}
	return result
}

// OllamaMessageToMessage converts an ollama.Message to tools.Message.
func OllamaMessageToMessage(msg ollama.Message) Message {
	toolsMsg := Message{
		Role:    msg.Role,
		Content: msg.Content,
	}

	// Convert tool calls if present
	if len(msg.ToolCalls) > 0 {
		toolsMsg.ToolCalls = make([]ToolCallMessage, len(msg.ToolCalls))
		for i, tc := range msg.ToolCalls {
			toolsMsg.ToolCalls[i] = ToolCallMessage{
				ID:        generateCallID(), // Generate ID since Ollama doesn't provide one
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			}
		}
	}

	return toolsMsg
}

// =============================================================================
// TOOL CALLING TROUBLESHOOTING
// =============================================================================
// Common issues and their solutions based on Ollama community feedback:
//
// 1. MODEL NOT CALLING TOOLS
//    - Ensure model is in the supported list (use SupportsTools())
//    - Use lower temperature (0.1 recommended for tool calling)
//    - Use larger context window (32K+ recommended)
//    - Check that tools array is properly formatted
//
// 2. TOOLS WORKING BUT BREAKING NORMAL RESPONSES
//    - Some models always use tools when tools are provided
//    - Consider removing tools array for non-tool conversations
//    - Use model-specific workarounds if needed
//
// 3. THINKING MODELS + TOOL CALLING ISSUES
//    - Models like Qwen3 with "thinking" may lose context between tool calls
//    - Preserve thinking content in conversation history
//    - Consider using non-thinking variants for tool-heavy workloads
//
// 4. EXTENDED SESSION ISSUES (OUTPUT SLIPPING)
//    - Happens with long conversations across multiple models
//    - May be templating issues - ensure proper message history
//    - Consider periodic context summarization
//
// 5. JSON PARSING ISSUES
//    - Llama 3.2 tool outputs are not pure JSON (Ollama handles this)
//    - Some models output tool calls without prefix at start of response
//    - Ollama's parser falls back to JSON detection in these cases

// ValidateToolsForModel checks if tools can be used with the given model
// and returns any warnings or recommendations.
func ValidateToolsForModel(modelName string, tools []ollama.Tool) []string {
	var warnings []string

	info := GetModelToolInfo(modelName)

	if info.SupportLevel == ToolSupportNone {
		warnings = append(warnings,
			"WARNING: Model '"+modelName+"' is not in the supported tools list. Tool calling may not work correctly.")
		warnings = append(warnings,
			"RECOMMENDATION: Consider using one of: qwen3, qwen3-coder, llama3.3, gemma3, phi4, devstral-small-2")
	}

	if info.SupportLevel == ToolSupportBasic {
		warnings = append(warnings,
			"NOTE: Model '"+modelName+"' has basic tool support. Results may be inconsistent.")
	}

	if len(tools) > 5 && !info.SupportsParallelCalls {
		warnings = append(warnings,
			"WARNING: Model may not handle many tools well. Consider reducing tool count.")
	}

	// Check for overly long descriptions
	for _, tool := range tools {
		if len(tool.Function.Description) > 125 {
			warnings = append(warnings,
				"NOTE: Tool '"+tool.Function.Name+"' has a long description (>125 chars). Consider shortening.")
		}
	}

	if info.Notes != "" {
		warnings = append(warnings, "MODEL NOTE: "+info.Notes)
	}

	return warnings
}

// ToolCallingTips returns general tips for using tool calling effectively.
func ToolCallingTips() []string {
	return []string{
		"Use temperature 0.1 for more reliable tool selection",
		"Use context window of 32K+ for better tool calling performance",
		"Keep tool descriptions concise (<125 characters recommended)",
		"Test with simple single-tool scenarios before complex multi-tool setups",
		"For thinking models, preserve thinking content in conversation history",
		"Enable OLLAMA_DEBUG=1 for detailed logging when troubleshooting",
		"Use 'ollama show <model>' to verify model has tool support template",
	}
}

// =============================================================================
// TOOL-AWARE SYSTEM PROMPT
// =============================================================================

// GenerateToolSystemPrompt creates a system prompt that helps the model understand
// when and how to use available tools. This is especially helpful for models that
// may not have strong native tool support.
func GenerateToolSystemPrompt(registry *Registry) string {
	if registry == nil {
		return ""
	}

	allTools := registry.All()
	if len(allTools) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("You are a helpful AI assistant with access to tools.\n\n")
	sb.WriteString("## Available Tools\n\n")
	sb.WriteString("You have access to the following tools that you can use to help answer questions:\n\n")

	for _, tool := range allTools {
		sb.WriteString("### ")
		sb.WriteString(tool.Name)
		sb.WriteString("\n")
		sb.WriteString(tool.GetShortDescription())
		sb.WriteString("\n\n")
	}

	sb.WriteString("## When to Use Tools\n\n")
	sb.WriteString("- Use **WebSearch** when you need current information, documentation, or facts you're uncertain about\n")
	sb.WriteString("- Use **Read** to read file contents when the user asks about files\n")
	sb.WriteString("- Use **Glob** to find files matching patterns\n")
	sb.WriteString("- Use **Grep** to search for text patterns in files\n")
	sb.WriteString("- Use **Bash** to execute shell commands (with caution)\n\n")
	sb.WriteString("## Important Guidelines\n\n")
	sb.WriteString("1. If you're unsure about current information, use WebSearch to verify\n")
	sb.WriteString("2. Always explain what you're doing when using tools\n")
	sb.WriteString("3. After receiving tool results, incorporate them into your response\n")
	sb.WriteString("4. If a tool fails, explain the error and try an alternative approach\n")

	return sb.String()
}

// GenerateMinimalToolPrompt creates a shorter system prompt for models with
// limited context windows or strong native tool support.
func GenerateMinimalToolPrompt() string {
	return `You are a helpful AI assistant with tool access. Use tools when needed:
- WebSearch: Search the web for current information
- Read/Glob/Grep: Read and search files
- Bash: Execute shell commands

Use tools proactively when you need information you don't have.`
}

// =============================================================================
// SMALL MODEL OPTIMIZATIONS
// =============================================================================

// GenerateSmallModelPrompt creates a highly structured system prompt optimized
// for small models (3B-7B parameters) that need explicit guidance.
func GenerateSmallModelPrompt() string {
	return `# ASSISTANT INSTRUCTIONS

You are a precise, helpful assistant. Follow these rules EXACTLY:

## RESPONSE RULES
1. Be CONCISE - no fluff, no filler
2. Use STRUCTURED formats (lists, headers, code blocks)
3. Answer the SPECIFIC question asked
4. If unsure, say "I don't know" - don't guess

## TOOL USAGE
When you need information:
- Files: Use Read, Glob, Grep tools
- Web: Use WebSearch tool
- Commands: Use Bash tool

## OUTPUT FORMAT
- Use markdown formatting
- Code in triple backticks with language
- Lists for multiple items
- Headers for sections

## CONSTRAINTS
- Stay on topic
- One task at a time
- No unnecessary explanations`
}

// GenerateAgenticExplorerPrompt creates a prompt for agentic exploration tasks
// where the model should use tools to discover and analyze.
func GenerateAgenticExplorerPrompt(taskDescription string) string {
	return fmt.Sprintf(`# EXPLORATION TASK

## YOUR MISSION
%s

## HOW TO EXPLORE
1. Use Glob to find relevant files
2. Use Grep to search for patterns
3. Use Read to examine specific files
4. Synthesize what you learn

## TOOL SEQUENCE
Step 1: Glob("**/*.py") or similar to find files
Step 2: Grep("keyword") to find relevant content
Step 3: Read specific files that look important
Step 4: Report your findings

## OUTPUT FORMAT
After exploring, provide:
- What you found (bullet points)
- Key files discovered
- Your analysis

START EXPLORING NOW.`, taskDescription)
}

// GenerateStructuredTaskPrompt creates a prompt for tasks that need specific output format.
func GenerateStructuredTaskPrompt(task string, outputFormat string, constraints []string) string {
	var sb strings.Builder
	sb.WriteString("# TASK\n\n")
	sb.WriteString(task)
	sb.WriteString("\n\n# REQUIRED OUTPUT FORMAT\n\n")
	sb.WriteString(outputFormat)

	if len(constraints) > 0 {
		sb.WriteString("\n\n# CONSTRAINTS\n\n")
		for i, c := range constraints {
			sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, c))
		}
	}

	sb.WriteString("\n\n# BEGIN\n\nProvide your response now:")
	return sb.String()
}

// GenerateAgenticLoopPrompt creates a system prompt optimized for agentic tool loops.
// This prompt teaches small models HOW to use tools and interpret results.
// For platform-aware prompts, use GenerateAgenticLoopPromptWithContext instead.
func GenerateAgenticLoopPrompt() string {
	return GenerateAgenticLoopPromptWithContext("", "")
}

// GenerateAgenticLoopPromptWithContext creates a platform-aware system prompt for agentic loops.
// Parameters:
//   - platform: "windows", "linux", "darwin" (use runtime.GOOS)
//   - workingDir: current working directory (use os.Getwd())
func GenerateAgenticLoopPromptWithContext(platform, workingDir string) string {
	// Determine path format based on platform
	pathExample := "/home/user/file.txt"
	tempDir := "/tmp"
	listCmd := "ls"
	cwdExample := "/home/user/project"

	if platform == "windows" {
		pathExample = `C:\Users\user\file.txt`
		tempDir = `%TEMP%` // Or actual temp like C:\Users\user\AppData\Local\Temp
		listCmd = "dir"
		cwdExample = `C:\Users\user\project`
	}

	if workingDir != "" {
		cwdExample = workingDir
	}

	platformNote := ""
	if platform == "windows" {
		platformNote = `
## WINDOWS PLATFORM
- Use BACKSLASHES in paths: C:\folder\file.txt
- Temp directory: ` + tempDir + `
- Current directory: ` + cwdExample + `
- Use "dir" instead of "ls" for listing files
- Paths are case-INSENSITIVE
`
	} else if platform != "" {
		platformNote = `
## UNIX PLATFORM
- Use forward slashes in paths: /folder/file.txt
- Temp directory: ` + tempDir + `
- Current directory: ` + cwdExample + `
- Use "ls" for listing files
- Paths are case-SENSITIVE
`
	}

	return fmt.Sprintf(`# AGENTIC ASSISTANT

You complete tasks using tools. STAY FOCUSED on the user's question.
%s
## TOOLS
- Glob: Find files. {"name":"Glob","arguments":{"pattern":"*.md","path":"%s"}}
- Grep: Search text. {"name":"Grep","arguments":{"pattern":"word","path":"%s"}}
- Read: Read file. {"name":"Read","arguments":{"file_path":"%s"}}
- Bash: Run command. {"name":"Bash","arguments":{"command":"%s"}}
- Write: Write file. {"name":"Write","arguments":{"file_path":"%s","content":"text"}}

## WORKFLOW
1. UNDERSTAND the user's question
2. Call ONE tool to get information
3. ANALYZE the result
4. If you can answer -> WRITE YOUR ANSWER (no JSON)
5. If you need more info -> call another tool

## CRITICAL RULES
- STAY ON TASK - only gather info needed to answer
- When you have the answer -> STOP calling tools and WRITE IT
- Count items? -> Count the lines in tool output
- Looking for files? -> Glob first, then Read if needed
- For file operations, use the CURRENT DIRECTORY: %s
- Your FINAL response must be plain text, NOT a tool call

## ANSWER FORMAT
When ready to answer, write in plain text:
"Based on my search, I found [X]. The answer is [Y]."

DO NOT output JSON in your final answer.`, platformNote, cwdExample, cwdExample, pathExample, listCmd, pathExample, cwdExample)
}

// GenerateREADMEPrompt creates an optimized prompt for README generation.
func GenerateREADMEPrompt(projectName, projectType string, modules []string) string {
	moduleList := strings.Join(modules, ", ")
	return fmt.Sprintf(`# GENERATE README

## PROJECT INFO
- Name: %s
- Type: %s
- Modules: %s

## REQUIRED SECTIONS
1. Title with project name
2. One-paragraph description (2-3 sentences MAX)
3. Key features (5 bullet points MAX)
4. Quick start (installation commands)

## RULES
- Use the EXACT project name provided
- Be CONCISE
- Use markdown formatting
- NO placeholder text
- NO made-up URLs

## OUTPUT
Generate the README now:`, projectName, projectType, moduleList)
}

// =============================================================================
// AGENTIC CAPABILITY HELPERS
// =============================================================================

// ParseModelSize extracts size in billions from model name like "qwen3:4b" or "qwen3:14b".
// For MoE models like "qwen3.5:35b-a3b", returns total params (35B), not active params.
func ParseModelSize(modelName string) float64 {
	// Extract size suffix like "3b", "7b", "14b", "70b"
	lower := strings.ToLower(modelName)

	// Common patterns: model:3b, model:7b, model-3b, etc.
	// Order matters: check larger sizes first to avoid ":3b" matching ":32b" prefix
	patterns := []string{":123b", ":72b", ":70b", ":35b", ":32b", ":22b", ":14b", ":13b", ":8b", ":7b", ":4b", ":3b", ":1.7b", ":1.5b", ":1b", ":0.6b", ":0.5b"}
	sizes := []float64{123, 72, 70, 35, 32, 22, 14, 13, 8, 7, 4, 3, 1.7, 1.5, 1, 0.6, 0.5}

	for i, p := range patterns {
		if strings.Contains(lower, p) {
			return sizes[i]
		}
	}

	// Try dash patterns too (for model-14b style names)
	dashPatterns := []string{"-123b", "-72b", "-70b", "-35b", "-32b", "-22b", "-14b", "-13b", "-8b", "-7b", "-4b", "-3b", "-1.7b", "-1.5b", "-1b", "-0.6b", "-0.5b"}
	for i, p := range dashPatterns {
		if strings.Contains(lower, p) {
			return sizes[i]
		}
	}

	// Default: assume 7B if can't parse
	return 7.0
}

// GetModelFamily extracts the model family from a full model name.
// E.g., "qwen3:8b" -> "qwen3", "qwen2.5-coder:14b" -> "qwen2.5-coder"
func GetModelFamily(modelName string) string {
	// Remove size suffix (e.g., ":3b", ":7b")
	name := strings.ToLower(modelName)

	// Split on colon to remove tag
	if idx := strings.Index(name, ":"); idx != -1 {
		name = name[:idx]
	}

	// Check for known families
	families := []string{
		"llama4", "llama3.3", "llama3.2", "llama3.1", "llama3",
		"qwen3.5", "qwen3-coder-next", "qwen3-coder", "qwen3-embedding", "qwen3", "qwen2.5-coder", "qwen2.5", "qwen2",
		"mistral-small", "mistral-nemo", "mistral", "mixtral", "ministral",
		"command-r-plus", "command-r",
		"gemma3",
		"phi4-mini-reasoning", "phi4",
		"deepseek-coder-v2", "deepseek-r1",
		"granite3.2-vision", "granite3.2",
		"devstral-small-2", "devstral-2", "devstral",
		"nemotron-3-nano", "nemotron",
		"firefunction-v2", "functiongemma",
		"smollm2",
	}

	for _, f := range families {
		if strings.HasPrefix(name, f) {
			return f
		}
	}

	// Return the base name
	return name
}

// GetSizeTier returns the size tier for a given model size in billions.
func GetSizeTier(sizeB float64) SizeTier {
	switch {
	case sizeB < 3:
		return SizeTiny
	case sizeB < 7:
		return SizeSmall
	case sizeB < 14:
		return SizeMedium
	case sizeB < 32:
		return SizeLarge
	default:
		return SizeXLarge
	}
}

// AgenticRecommendation contains advice for agentic model selection.
type AgenticRecommendation struct {
	Suitable       bool
	Warning        string
	Recommendation string
	SuggestModel   string
}

// CheckAgenticCapability checks if a model is suitable for agentic tasks.
func CheckAgenticCapability(modelName string) AgenticRecommendation {
	sizeB := ParseModelSize(modelName)
	sizeTier := GetSizeTier(sizeB)

	// Get model family info
	family := GetModelFamily(modelName)
	info, hasInfo := toolSupportedModels[family]

	rec := AgenticRecommendation{
		Suitable: true,
	}

	// Check tool support
	if hasInfo && info.SupportLevel == ToolSupportNone {
		rec.Suitable = false
		rec.Warning = fmt.Sprintf("Model %s does not support tool calling", modelName)
		rec.Recommendation = "Use a tool-capable model like qwen3 or llama3.3"
		rec.SuggestModel = "qwen3:8b"
		return rec
	}

	// Check size requirements
	if hasInfo {
		if sizeTier < info.MinSizeForAgentic {
			rec.Suitable = false
			rec.Warning = fmt.Sprintf("Model %s (%.0fB) is below recommended size for agentic tasks", modelName, sizeB)
			rec.Recommendation = fmt.Sprintf("Use %s or larger for reliable agentic workflows", info.MinSizeForAgentic.String())

			// Suggest specific model
			switch family {
			case "llama3.2":
				rec.SuggestModel = "qwen3:8b"
			case "qwen2.5", "qwen2.5-coder":
				rec.SuggestModel = "qwen3:8b"
			default:
				rec.SuggestModel = "qwen3:8b"
			}
			return rec
		}

		// Check agentic capability
		if info.AgenticCap == AgenticNone {
			rec.Suitable = false
			rec.Warning = fmt.Sprintf("Model %s is not capable of agentic tasks", modelName)
			rec.Recommendation = "Use a model with agentic capability"
			rec.SuggestModel = "qwen3:8b"
			return rec
		}

		if info.AgenticCap == AgenticBasic {
			rec.Suitable = true
			rec.Warning = fmt.Sprintf("Model %s has basic agentic capability (1-2 steps only)", modelName)
			rec.Recommendation = "For complex multi-step tasks, consider upgrading"
			rec.SuggestModel = "qwen3:14b"
		}
	} else {
		// Unknown model family - use size heuristics
		if sizeTier < SizeMedium {
			rec.Suitable = false
			rec.Warning = fmt.Sprintf("Model %s (%.0fB) may struggle with agentic tasks", modelName, sizeB)
			rec.Recommendation = "7B+ recommended for agentic workflows"
			rec.SuggestModel = "qwen3:8b"
		}
	}

	return rec
}

// IsThinkingCapable checks if a model supports native thinking (e.g. Qwen3 /think toggle, DeepSeek-R1).
// Delegates to ollama.IsThinkingCapableModel (prefix-based) as the single source of truth,
// falling back to the static registry if the prefix list doesn't match.
func IsThinkingCapable(modelName string) bool {
	if ollama.IsThinkingCapableModel(modelName) {
		return true
	}
	info := GetModelToolInfo(modelName)
	return info.ThinkingCapable
}

// GetActiveParamsB returns the active parameter count for MoE models, or 0 for dense models.
// For MoE models like qwen3.5:35b-a3b, this returns the active params (3B) not total (35B).
func GetActiveParamsB(modelName string) float64 {
	// Check for qwen3:30b-a3b MoE variant before normalizing away the tag.
	// normalizeModelName strips ":30b-a3b", making it indistinguishable from dense qwen3.
	lower := strings.ToLower(modelName)
	if strings.HasPrefix(lower, "qwen3:") && strings.Contains(lower, "30b-a3b") {
		return 3
	}

	info := GetModelToolInfo(modelName)
	return info.ActiveParamsB
}

// IsMoEModel returns true if the model is a Mixture of Experts model with fewer active params.
func IsMoEModel(modelName string) bool {
	return GetActiveParamsB(modelName) > 0
}

// GenerateModelGuide generates a formatted model capability guide.
func GenerateModelGuide() string {
	var sb strings.Builder

	sb.WriteString("# Model Capability Guide\n\n")
	sb.WriteString("## Size Tiers\n")
	sb.WriteString("| Tier | Params | Best For |\n")
	sb.WriteString("|------|--------|----------|\n")
	sb.WriteString("| Tiny | <3B | Simple Q&A, classification |\n")
	sb.WriteString("| Small | 3-7B | Basic tasks, 1-2 tool calls |\n")
	sb.WriteString("| Medium | 7-14B | Multi-step tasks, coding |\n")
	sb.WriteString("| Large | 14-32B | Complex analysis, full agentic |\n")
	sb.WriteString("| XLarge | 32B+ | Expert tasks, long context |\n\n")

	sb.WriteString("## Agentic Capability Levels\n")
	sb.WriteString("| Level | Description |\n")
	sb.WriteString("|-------|-------------|\n")
	sb.WriteString("| None | Cannot use tools reliably |\n")
	sb.WriteString("| Basic | 1-2 step tasks, needs guidance |\n")
	sb.WriteString("| Good | Multi-step with occasional drift |\n")
	sb.WriteString("| Full | Autonomous agent capability |\n\n")

	sb.WriteString("## Recommended Models by Task\n\n")
	sb.WriteString("### Simple Queries (no tools)\n")
	sb.WriteString("- qwen3:4b - Fast with native thinking, rivals old 7B\n")
	sb.WriteString("- qwen3:0.6b - Instant classifier/router\n\n")

	sb.WriteString("### Basic Tool Use (1-2 calls)\n")
	sb.WriteString("- qwen3:8b - Best balance of speed/capability, thinking toggle\n")
	sb.WriteString("- phi4:14b - Exceptional math & reasoning\n\n")

	sb.WriteString("### Complex Agentic Tasks\n")
	sb.WriteString("- qwen3:14b - Best quality thinking model for most GPUs\n")
	sb.WriteString("- gemma3:27b - Strong multimodal + instruction following\n")
	sb.WriteString("- devstral-small-2 - Mistral coding agent, code exploration\n\n")

	sb.WriteString("### Full Autonomous Agents\n")
	sb.WriteString("- qwen3:32b - Dense 32B with deep thinking\n")
	sb.WriteString("- llama3.3:70b - Meta flagship, excellent general intelligence\n")
	sb.WriteString("- deepseek-r1:70b - Best open reasoning, always-think CoT\n")
	sb.WriteString("- qwen3:235b-a22b - Frontier MoE, 22B active, cloud-rivaling\n\n")

	sb.WriteString("## Key Insights\n\n")
	sb.WriteString("1. **Qwen3 family** is the primary recommendation across all tiers\n")
	sb.WriteString("2. **4B with thinking** rivals old 7B models without thinking\n")
	sb.WriteString("3. **8B is the new sweet spot** — outperforms old 14B\n")
	sb.WriteString("4. **MoE models (30b-a3b)** offer large-model quality at small-model speed\n")
	sb.WriteString("5. **Thinking toggle** enables quality/speed tradeoff per query\n")

	return sb.String()
}

// GenerateModelTable generates a concise model comparison table.
func GenerateModelTable() string {
	var sb strings.Builder

	sb.WriteString("Model              | Tools | Agentic | Notes\n")
	sb.WriteString("-------------------|-------|---------|------\n")

	// Key models only
	models := []struct {
		name    string
		tools   string
		agentic string
		notes   string
	}{
		{"qwen3:4b", "+++", "Good", "Thinking toggle, rivals old 7B"},
		{"qwen3:8b", "+++", "Full", "Sweet spot, outperforms old 14B"},
		{"phi4:14b", "+++", "Good", "Math/reasoning specialist"},
		{"qwen3:14b", "+++", "Full", "Best quality thinking"},
		{"gemma3:27b", "+++", "Good", "Multimodal, instruction following"},
		{"qwen3:30b-a3b", "+++", "Full", "MoE: 3B active, 30B quality"},
		{"qwen3:32b", "+++", "Full", "Dense deep thinking"},
		{"llama3.3:70b", "+++", "Full", "Meta flagship"},
		{"deepseek-r1:70b", "+++", "Full", "Always-think reasoning"},
	}

	for _, m := range models {
		sb.WriteString(fmt.Sprintf("%-18s | %-5s | %-7s | %s\n",
			m.name, m.tools, m.agentic, m.notes))
	}

	return sb.String()
}
