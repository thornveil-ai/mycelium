// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"fmt"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// New creates a FullBackend from the given configuration.
// For BackendOllama, it creates an ollama.Client and wraps it.
// For BackendLlamaCpp, it creates a LlamaCppClient.
func New(cfg Config) (FullBackend, error) {
	switch cfg.Type {
	case BackendOllama:
		ollamaCfg := &ollama.ClientConfig{
			BaseURL:       cfg.BaseURL,
			Timeout:       cfg.Timeout,
			StreamTimeout: cfg.StreamTimeout,
			DefaultModel:  cfg.DefaultModel,
			MaxRetries:    cfg.MaxRetries,
			RetryDelay:    cfg.RetryDelay,
		}
		client := ollama.NewClientWithConfig(ollamaCfg)
		return WrapOllamaClient(client), nil

	case BackendLlamaCpp:
		llamaCfg := LlamaCppConfig{
			BaseURL:       cfg.BaseURL,
			DefaultModel:  cfg.DefaultModel,
			Timeout:       cfg.Timeout,
			StreamTimeout: cfg.StreamTimeout,
			MaxRetries:    cfg.MaxRetries,
			RetryDelay:    cfg.RetryDelay,
			ModelsDir:     cfg.ModelsDir,
			MaxModels:     cfg.MaxModels,
		}
		return NewLlamaCppClient(llamaCfg), nil

	case BackendOpenAICompat:
		llamaCfg := LlamaCppConfig{
			BaseURL:       cfg.BaseURL,
			DefaultModel:  cfg.DefaultModel,
			Timeout:       cfg.Timeout,
			StreamTimeout: cfg.StreamTimeout,
			MaxRetries:    cfg.MaxRetries,
			RetryDelay:    cfg.RetryDelay,
		}
		return NewOpenAICompatClient(llamaCfg), nil

	default:
		return nil, fmt.Errorf("unknown backend type: %q", cfg.Type)
	}
}
