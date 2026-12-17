// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import "net/http"

// ChatEngine defines the contract for the core chat completion engine.
//
// This interface documents the boundary of the remaining monolithic core in
// Server: streaming chat completions, model listing, and the supporting
// infrastructure (routing, memory, RAG, tools, codegen, research).
//
// Extraction into a standalone service is planned for a future phase — the
// cross-cutting concerns (streaming, project context injection, classification
// routing, tool execution, memory indexing) make it the most complex extraction.
//
// Today the Server struct's unexported methods (handleChatCompletions,
// handleModels) fulfill this contract. When extracted, these will be promoted
// to exported methods on the new ChatEngine service.
type ChatEngine interface {
	// HandleChatCompletions processes OpenAI-compatible /v1/chat/completions
	// requests with streaming SSE support, tool use, and intelligent routing.
	HandleChatCompletions(w http.ResponseWriter, r *http.Request)

	// HandleModels returns the list of available models (Ollama local + cloud).
	HandleModels(w http.ResponseWriter, r *http.Request)
}
