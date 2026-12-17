// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()

	assert.Equal(t, BackendOllama, cfg.Type)
	assert.Equal(t, "http://127.0.0.1:11434", cfg.BaseURL)
	assert.Equal(t, "qwen3:4b", cfg.DefaultModel)
	assert.Equal(t, 30*time.Second, cfg.Timeout)
	assert.Equal(t, 5*time.Second, cfg.StreamTimeout)
	assert.Equal(t, 3, cfg.MaxRetries)
	assert.Equal(t, 1*time.Second, cfg.RetryDelay)
	assert.Equal(t, 4, cfg.MaxModels)
	assert.Empty(t, cfg.ModelsDir)
}

func TestConfigFromEnv(t *testing.T) {
	// Not parallel: t.Setenv mutates the process environment.

	tests := []struct {
		name   string
		envs   map[string]string
		check  func(t *testing.T, cfg Config)
	}{
		{
			name: "defaults when no env set",
			envs: map[string]string{},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendOllama, cfg.Type)
				assert.Equal(t, "http://127.0.0.1:11434", cfg.BaseURL)
			},
		},
		{
			name: "RIGRUN_MODEL_BACKEND llamacpp",
			envs: map[string]string{"RIGRUN_MODEL_BACKEND": "llamacpp"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendLlamaCpp, cfg.Type)
				// Default URL for llamacpp when RIGRUN_BACKEND_URL is not set
				assert.Equal(t, "http://127.0.0.1:8080", cfg.BaseURL)
			},
		},
		{
			name: "RIGRUN_MODEL_BACKEND llama.cpp variant",
			envs: map[string]string{"RIGRUN_MODEL_BACKEND": "llama.cpp"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendLlamaCpp, cfg.Type)
			},
		},
		{
			name: "RIGRUN_MODEL_BACKEND llama-cpp variant",
			envs: map[string]string{"RIGRUN_MODEL_BACKEND": "llama-cpp"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendLlamaCpp, cfg.Type)
			},
		},
		{
			name: "RIGRUN_MODEL_BACKEND ollama explicit",
			envs: map[string]string{"RIGRUN_MODEL_BACKEND": "ollama"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendOllama, cfg.Type)
			},
		},
		{
			name: "RIGRUN_MODEL_BACKEND unknown falls back to ollama",
			envs: map[string]string{"RIGRUN_MODEL_BACKEND": "vllm"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, BackendOllama, cfg.Type)
			},
		},
		{
			name: "RIGRUN_BACKEND_URL",
			envs: map[string]string{"RIGRUN_BACKEND_URL": "http://gpu:8080"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, "http://gpu:8080", cfg.BaseURL)
			},
		},
		{
			name: "RIGRUN_DEFAULT_MODEL",
			envs: map[string]string{"RIGRUN_DEFAULT_MODEL": "llama3:70b"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, "llama3:70b", cfg.DefaultModel)
			},
		},
		{
			name: "RIGRUN_BACKEND_TIMEOUT valid",
			envs: map[string]string{"RIGRUN_BACKEND_TIMEOUT": "60s"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 60*time.Second, cfg.Timeout)
			},
		},
		{
			name: "RIGRUN_BACKEND_TIMEOUT invalid keeps default",
			envs: map[string]string{"RIGRUN_BACKEND_TIMEOUT": "not-a-duration"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 30*time.Second, cfg.Timeout)
			},
		},
		{
			name: "RIGRUN_STREAM_TIMEOUT valid",
			envs: map[string]string{"RIGRUN_STREAM_TIMEOUT": "10s"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 10*time.Second, cfg.StreamTimeout)
			},
		},
		{
			name: "RIGRUN_STREAM_TIMEOUT invalid keeps default",
			envs: map[string]string{"RIGRUN_STREAM_TIMEOUT": "bad"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 5*time.Second, cfg.StreamTimeout)
			},
		},
		{
			name: "RIGRUN_RETRY_DELAY valid",
			envs: map[string]string{"RIGRUN_RETRY_DELAY": "2s"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 2*time.Second, cfg.RetryDelay)
			},
		},
		{
			name: "RIGRUN_RETRY_DELAY invalid keeps default",
			envs: map[string]string{"RIGRUN_RETRY_DELAY": "xxx"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 1*time.Second, cfg.RetryDelay)
			},
		},
		{
			name: "RIGRUN_MAX_RETRIES valid",
			envs: map[string]string{"RIGRUN_MAX_RETRIES": "5"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 5, cfg.MaxRetries)
			},
		},
		{
			name: "RIGRUN_MAX_RETRIES invalid keeps default",
			envs: map[string]string{"RIGRUN_MAX_RETRIES": "abc"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 3, cfg.MaxRetries)
			},
		},
		{
			name: "RIGRUN_MAX_RETRIES negative keeps default",
			envs: map[string]string{"RIGRUN_MAX_RETRIES": "-1"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 3, cfg.MaxRetries)
			},
		},
		{
			name: "RIGRUN_MAX_MODELS valid",
			envs: map[string]string{"RIGRUN_MAX_MODELS": "8"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 8, cfg.MaxModels)
			},
		},
		{
			name: "RIGRUN_MAX_MODELS zero keeps default",
			envs: map[string]string{"RIGRUN_MAX_MODELS": "0"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 4, cfg.MaxModels)
			},
		},
		{
			name: "RIGRUN_MAX_MODELS invalid keeps default",
			envs: map[string]string{"RIGRUN_MAX_MODELS": "nope"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, 4, cfg.MaxModels)
			},
		},
		{
			name: "RIGRUN_MODELS_DIR",
			envs: map[string]string{"RIGRUN_MODELS_DIR": "/opt/models"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				assert.Equal(t, "/opt/models", cfg.ModelsDir)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Not parallel: t.Setenv mutates the process environment.
			for k, v := range tt.envs {
				t.Setenv(k, v)
			}
			cfg := ConfigFromEnv()
			tt.check(t, cfg)
		})
	}
}
