// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds configuration for a backend instance.
type Config struct {
	// Type selects the backend implementation (ollama or llamacpp).
	Type BackendType

	// BaseURL is the backend server's HTTP base URL.
	BaseURL string

	// DefaultModel is the model to use when none is specified.
	DefaultModel string

	// Timeout for non-streaming requests.
	Timeout time.Duration

	// StreamTimeout for establishing streaming connections.
	StreamTimeout time.Duration

	// MaxRetries for transient connection failures.
	MaxRetries int

	// RetryDelay between retry attempts.
	RetryDelay time.Duration

	// ModelsDir is the directory containing GGUF models (llama.cpp only).
	ModelsDir string

	// MaxModels is the maximum number of models to load concurrently (llama.cpp only).
	MaxModels int
}

// DefaultConfig returns the default configuration targeting Ollama.
func DefaultConfig() Config {
	return Config{
		Type:          BackendOllama,
		BaseURL:       "http://127.0.0.1:11434",
		DefaultModel:  "qwen3:4b",
		Timeout:       30 * time.Second,
		StreamTimeout: 5 * time.Second,
		MaxRetries:    3,
		RetryDelay:    1 * time.Second,
		MaxModels:     4,
	}
}

// ConfigFromEnv reads configuration from environment variables, falling back
// to DefaultConfig() for any values not set.
//
// Environment variables:
//
//	RIGRUN_MODEL_BACKEND   - "ollama" or "llamacpp" (default: "ollama")
//	RIGRUN_BACKEND_URL     - backend server URL
//	RIGRUN_DEFAULT_MODEL   - default model name
//	RIGRUN_BACKEND_TIMEOUT - non-streaming timeout (Go duration string)
//	RIGRUN_STREAM_TIMEOUT  - streaming timeout (Go duration string)
//	RIGRUN_MAX_RETRIES     - max retry count
//	RIGRUN_RETRY_DELAY     - delay between retries (Go duration string)
//	RIGRUN_MODELS_DIR      - GGUF model directory (llama.cpp)
//	RIGRUN_MAX_MODELS      - max concurrent models (llama.cpp)
func ConfigFromEnv() Config {
	cfg := DefaultConfig()

	if v := os.Getenv("RIGRUN_MODEL_BACKEND"); v != "" {
		switch strings.ToLower(v) {
		case "llamacpp", "llama.cpp", "llama-cpp":
			cfg.Type = BackendLlamaCpp
		default:
			cfg.Type = BackendOllama
		}
	}

	if v := os.Getenv("RIGRUN_BACKEND_URL"); v != "" {
		cfg.BaseURL = v
	} else if cfg.Type == BackendLlamaCpp {
		// Default llama.cpp server URL
		cfg.BaseURL = "http://127.0.0.1:8080"
	}

	if v := os.Getenv("RIGRUN_DEFAULT_MODEL"); v != "" {
		cfg.DefaultModel = v
	}

	if v := os.Getenv("RIGRUN_BACKEND_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.Timeout = d
		}
	}

	if v := os.Getenv("RIGRUN_STREAM_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.StreamTimeout = d
		}
	}

	if v := os.Getenv("RIGRUN_MAX_RETRIES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.MaxRetries = n
		}
	}

	if v := os.Getenv("RIGRUN_RETRY_DELAY"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.RetryDelay = d
		}
	}

	if v := os.Getenv("RIGRUN_MODELS_DIR"); v != "" {
		cfg.ModelsDir = v
	}

	if v := os.Getenv("RIGRUN_MAX_MODELS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.MaxModels = n
		}
	}

	return cfg
}
