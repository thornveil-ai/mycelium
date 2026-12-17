// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package modelpool

import (
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Enabled {
		t.Error("default config should not be enabled")
	}
	if cfg.PrimaryModel != "qwen3:4b" {
		t.Errorf("expected primary model qwen3:4b, got %s", cfg.PrimaryModel)
	}
}

func TestPoolDisabled(t *testing.T) {
	pool := New(nil, DefaultConfig())
	if pool.IsEnabled() {
		t.Error("pool should not be enabled with default config")
	}
	if pool.PrimaryModel() != "qwen3:4b" {
		t.Errorf("expected primary model qwen3:4b, got %s", pool.PrimaryModel())
	}
}

func TestPoolRoles(t *testing.T) {
	cfg := Config{
		Enabled:         true,
		PrimaryModel:    "qwen3:72b",
		ClassifierModel: "qwen3:0.6b",
		EmbeddingModel:  "nomic-embed-text",
		TotalVRAMMB:     98304,
		ReservedMB:      8192,
	}
	pool := New(nil, cfg)

	tests := []struct {
		model string
		role  string
	}{
		{"qwen3:72b", "primary"},
		{"qwen3:0.6b", "classifier"},
		{"nomic-embed-text", "embedding"},
		{"some-other-model", "secondary"},
	}

	for _, tt := range tests {
		got := pool.getRole(tt.model)
		if got != tt.role {
			t.Errorf("getRole(%s) = %s, want %s", tt.model, got, tt.role)
		}
	}
}

func TestPoolSetRole(t *testing.T) {
	pool := New(nil, Config{Enabled: true})
	pool.SetRole("rigrun-elite:v1", "finetuned")

	got := pool.getRole("rigrun-elite:v1")
	if got != "finetuned" {
		t.Errorf("expected finetuned, got %s", got)
	}
}

func TestPoolDisabledNoOps(t *testing.T) {
	pool := New(nil, DefaultConfig())

	// Status should return disabled status, no error
	status, err := pool.Status(nil)
	if err != nil {
		t.Errorf("Status() on disabled pool should not error: %v", err)
	}
	if status.Enabled {
		t.Error("status should show disabled")
	}

	// EnsureLoaded should be a no-op
	if err := pool.EnsureLoaded(nil, "qwen3:72b"); err != nil {
		t.Errorf("EnsureLoaded on disabled pool should not error: %v", err)
	}

	// Evict should be a no-op
	if err := pool.Evict(nil, "qwen3:72b"); err != nil {
		t.Errorf("Evict on disabled pool should not error: %v", err)
	}
}
