// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package tools provides the agentic tool system for rigrun TUI.
// classification.go provides classification-aware tool filtering
// for strict isolation compliance (NIST AC-4).
package tools

import "strings"

// =============================================================================
// CLASSIFICATION-AWARE TOOL FILTERING
//
// Feature 2: Agentic Tool Use
//
// Tools must be filtered based on the data classification level and the
// routing tier (cloud vs local) to prevent data spillage:
//
//   - UNCLASSIFIED + cloud:  Only WebSearch, WebFetch (no local file access)
//   - UNCLASSIFIED + local:  All tools available
//   - CUI / FOUO + local:   All tools available (must be local tier only)
//   - CLASSIFIED:            No tools (blocked entirely)
//
// This filtering is applied before building the tool list for the agentic
// loop to ensure the model never even sees tools that would violate
// classification boundaries.
// =============================================================================

// ClassificationTier represents the combination of classification level and routing tier.
type ClassificationTier struct {
	Classification string // "unclassified", "cui", "fouo", "classified", "secret", "top_secret"
	IsCloud        bool   // true if routing to cloud/OpenRouter, false if local/Ollama
}

// cloudSafeTools lists tools that are safe to expose when routing through cloud.
// These tools do NOT access the local filesystem or execute local commands.
var cloudSafeTools = map[string]bool{
	"WebSearch": true,
	"WebFetch":  true,
}

// FilterToolsByClassification returns a filtered list of tools based on the
// data classification level and routing tier.
//
// Rules:
//   - classified/secret/top_secret: returns nil (no tools allowed)
//   - unclassified + cloud: only WebSearch, WebFetch
//   - unclassified + local: all tools
//   - cui/fouo + local: all tools (CUI is always local-only by AC-4 enforcement)
//
// Returns nil if no tools should be available (classified data).
func FilterToolsByClassification(registry *Registry, classification string, isCloud bool) []*Tool {
	if registry == nil {
		return nil
	}

	normalized := strings.ToLower(strings.TrimSpace(classification))

	// CLASSIFIED data: no tools allowed at all
	switch normalized {
	case "classified", "secret", "top_secret", "top secret", "confidential":
		return nil
	}

	allTools := registry.All()

	// CUI/FOUO: must be local (AC-4 enforces this upstream), all tools available
	if normalized == "cui" || normalized == "fouo" ||
		normalized == "controlled unclassified information" {
		if isCloud {
			// This should never happen (AC-4 blocks CUI from cloud), but
			// defense-in-depth: return no tools if somehow routed to cloud.
			return nil
		}
		return allTools
	}

	// UNCLASSIFIED + local: all tools available
	if !isCloud {
		return allTools
	}

	// UNCLASSIFIED + cloud: only cloud-safe tools (no local file access)
	filtered := make([]*Tool, 0, len(cloudSafeTools))
	for _, tool := range allTools {
		if cloudSafeTools[tool.Name] {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// FilteredToolNames returns just the names of the tools that pass the
// classification filter. Useful for logging and debugging.
func FilteredToolNames(registry *Registry, classification string, isCloud bool) []string {
	tools := FilterToolsByClassification(registry, classification, isCloud)
	if tools == nil {
		return nil
	}

	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return names
}

// IsToolAllowedForClassification checks if a specific tool is allowed given
// the classification and routing tier.
func IsToolAllowedForClassification(toolName string, classification string, isCloud bool) bool {
	normalized := strings.ToLower(strings.TrimSpace(classification))

	// CLASSIFIED: nothing allowed
	switch normalized {
	case "classified", "secret", "top_secret", "top secret", "confidential":
		return false
	}

	// CUI/FOUO + cloud: nothing allowed (defense-in-depth)
	if (normalized == "cui" || normalized == "fouo") && isCloud {
		return false
	}

	// UNCLASSIFIED + cloud: only cloud-safe tools
	if isCloud {
		return cloudSafeTools[toolName]
	}

	// Local: all tools allowed for unclassified/cui/fouo
	return true
}
