// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package rag

import (
	"strings"
	"testing"
)

func TestAssembledContext_FormatSystemContext_Empty(t *testing.T) {
	ac := &AssembledContext{}
	result := ac.FormatSystemContext()
	if result != "" {
		t.Errorf("expected empty string for empty context, got %q", result)
	}
}

func TestAssembledContext_FormatSystemContext_SystemOnly(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt: "You are a helpful assistant.",
	}
	result := ac.FormatSystemContext()
	if result != "You are a helpful assistant." {
		t.Errorf("unexpected result: %q", result)
	}
}

func TestAssembledContext_FormatSystemContext_Full(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt: "You are a helpful assistant.",
		Facts:        []string{"User prefers Go", "User works on RigRun"},
		Summary:      "The user asked about implementing RAG pipelines.",
		EpisodicChunks: []RetrievedChunk{
			{Text: "Previous discussion about vector stores"},
		},
	}

	result := ac.FormatSystemContext()

	// Check all sections present
	if !strings.Contains(result, "You are a helpful assistant.") {
		t.Error("missing system prompt")
	}
	if !strings.Contains(result, "User prefers Go") {
		t.Error("missing fact 1")
	}
	if !strings.Contains(result, "User works on RigRun") {
		t.Error("missing fact 2")
	}
	if !strings.Contains(result, "implementing RAG pipelines") {
		t.Error("missing summary")
	}
	if !strings.Contains(result, "vector stores") {
		t.Error("missing episodic chunk")
	}
}

func TestAssembledContext_FormatSystemContext_Order(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt:   "SYSTEM",
		Facts:          []string{"FACT"},
		Summary:        "SUMMARY",
		EpisodicChunks: []RetrievedChunk{{Text: "EPISODIC"}},
	}

	result := ac.FormatSystemContext()

	// Verify order: system → facts → summary → episodic
	systemIdx := strings.Index(result, "SYSTEM")
	factIdx := strings.Index(result, "FACT")
	summaryIdx := strings.Index(result, "SUMMARY")
	episodicIdx := strings.Index(result, "EPISODIC")

	if systemIdx >= factIdx {
		t.Error("system prompt should come before facts")
	}
	if factIdx >= summaryIdx {
		t.Error("facts should come before summary")
	}
	if summaryIdx >= episodicIdx {
		t.Error("summary should come before episodic chunks")
	}
}

func TestAssembledContext_TrimToFit_NoTrimNeeded(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt: "short",
	}

	ac.TrimToFit(1000)

	if ac.SystemPrompt != "short" {
		t.Error("should not modify when within budget")
	}
}

func TestAssembledContext_TrimToFit_RemovesEpisodicFirst(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt: "You are helpful.",
		Facts:        []string{"fact 1"},
		Summary:      "summary text",
		EpisodicChunks: []RetrievedChunk{
			{Text: strings.Repeat("long episodic text ", 100)},
			{Text: strings.Repeat("another long text ", 100)},
		},
	}

	// Set a tight budget that should force trimming
	ac.TrimToFit(100)

	if len(ac.EpisodicChunks) == 2 {
		t.Error("expected episodic chunks to be trimmed first")
	}
}

func TestAssembledContext_TrimToFit_PreservesSystemPrompt(t *testing.T) {
	ac := &AssembledContext{
		SystemPrompt: "You are helpful.",
		Facts:        []string{"fact"},
		Summary:      "summary",
		EpisodicChunks: []RetrievedChunk{
			{Text: "episodic"},
		},
	}

	// Even with a very tight budget, system prompt is never cut
	ac.TrimToFit(10)

	if ac.SystemPrompt != "You are helpful." {
		t.Error("system prompt should never be removed")
	}
}
