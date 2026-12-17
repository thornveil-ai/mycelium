// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

// This file provides a generic OpenAI-compatible backend adapter, suitable
// for any local server that implements the /v1/chat/completions and
// /v1/completions endpoints (vLLM, LM Studio, llama-server, text-generation-
// webui, mistral.rs, and similar).
//
// The adapter is implemented as a thin specialization of LlamaCppClient
// because the wire protocol is identical. The differences from
// BackendLlamaCpp are:
//
//   1. Default URL targets a generic local OpenAI-compat server. We pick
//      :8080 (llama-server's default) since it is the most common but
//      every backend overrides via Config.BaseURL.
//   2. ModelsDir + MaxModels are not used (no GGUF file scanning); these
//      concepts are llama.cpp-specific and should be ignored on vLLM /
//      LM Studio etc.
//   3. Type() returns BackendOpenAICompat so callers can disambiguate.
//
// Common URLs:
//
//	llama-server:  http://127.0.0.1:8080  (default)
//	LM Studio:     http://127.0.0.1:1234
//	vLLM:          http://127.0.0.1:8000
//	text-gen-webui http://127.0.0.1:5000
//	Ollama (compat) http://127.0.0.1:11434/v1
//
// If you need Ollama-native semantics (model listing, pull/delete), use
// BackendOllama instead. Ollama also exposes an OpenAI-compatible adapter
// at /v1/* but its model lifecycle endpoints are non-standard.

import (
	"context"
)

// BackendOpenAICompat targets any OpenAI-compatible upstream server.
// It is the recommended backend for new installs that point at LM Studio,
// llama-server, vLLM, mistral.rs, or any other inference server that
// speaks the OpenAI wire protocol.
const BackendOpenAICompat BackendType = "openai-compat"

// OpenAICompatClient is an OpenAI-compatible HTTP client. It wraps the
// existing LlamaCppClient (which already speaks the OpenAI protocol)
// and overrides the Type() method so callers can disambiguate.
//
// Compile-time interface check: OpenAICompatClient satisfies FullBackend.
var _ FullBackend = (*OpenAICompatClient)(nil)

// OpenAICompatClient embeds LlamaCppClient. All FullBackend methods come
// for free; only Type() is overridden.
type OpenAICompatClient struct {
	*LlamaCppClient
}

// Type returns BackendOpenAICompat. Callers that need to know the
// concrete backend kind should use this; protocol-level callers should
// not care.
func (c *OpenAICompatClient) Type() BackendType { return BackendOpenAICompat }

// NewOpenAICompatClient constructs an OpenAICompatClient.
//
// The supplied LlamaCppConfig.ModelsDir and MaxModels fields are ignored
// (they are llama.cpp-specific). Defaults follow the same rules as
// NewLlamaCppClient: empty BaseURL becomes http://127.0.0.1:8080.
func NewOpenAICompatClient(cfg LlamaCppConfig) *OpenAICompatClient {
	cfg.ModelsDir = "" // ignore: not applicable to non-llama.cpp backends
	cfg.MaxModels = 0
	return &OpenAICompatClient{LlamaCppClient: NewLlamaCppClient(cfg)}
}

// HealthCheck delegates to the underlying client. Defined explicitly so
// the override site shows up in `grep` when adjusting health semantics.
func (c *OpenAICompatClient) HealthCheck(ctx context.Context) error {
	return c.LlamaCppClient.HealthCheck(ctx)
}
