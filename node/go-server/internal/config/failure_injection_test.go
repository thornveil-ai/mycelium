//go:build stress

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFailure_ConfigFileMissing verifies that when no configuration file
// exists, the config system falls back to sensible defaults without panicking.
// This tests graceful degradation for first-time users or after file deletion.
func TestFailure_ConfigFileMissing(t *testing.T) {
	tmpDir := t.TempDir()

	// Try loading from a non-existent TOML file
	nonExistentTOML := filepath.Join(tmpDir, "nonexistent", "config.toml")
	cfg := &Config{}
	err := LoadTOML(cfg, nonExistentTOML)
	if err == nil {
		t.Fatal("LoadTOML should return an error for non-existent file")
	}
	t.Logf("LoadTOML correctly returned error: %v", err)

	// Try loading from a non-existent JSON file
	nonExistentJSON := filepath.Join(tmpDir, "nonexistent", "config.json")
	cfg2 := &Config{}
	err = LoadJSON(cfg2, nonExistentJSON)
	if err == nil {
		t.Fatal("LoadJSON should return an error for non-existent file")
	}
	t.Logf("LoadJSON correctly returned error: %v", err)

	// Verify Default() never panics and returns a valid config
	defaults := Default()
	if defaults == nil {
		t.Fatal("Default() returned nil")
	}
	if defaults.Version == "" {
		t.Error("Default config should have a version")
	}
	if defaults.Local.OllamaURL == "" {
		t.Error("Default config should have an Ollama URL")
	}
	if defaults.Security.SessionTimeoutSecs < 900 {
		t.Errorf("Default session timeout should be >= 900 (IL5 AC-12), got %d",
			defaults.Security.SessionTimeoutSecs)
	}
	t.Logf("Default config is valid: version=%s, model=%s, timeout=%d",
		defaults.Version, defaults.DefaultModel, defaults.Security.SessionTimeoutSecs)

	// Verify Validate() passes on defaults
	if err := defaults.Validate(); err != nil {
		t.Errorf("Default config should pass validation: %v", err)
	}
}

// TestFailure_ConfigFileCorrupted verifies that corrupted config files are
// handled gracefully with meaningful error messages.
func TestFailure_ConfigFileCorrupted(t *testing.T) {
	tmpDir := t.TempDir()

	// Test with corrupted TOML
	corruptTOML := filepath.Join(tmpDir, "corrupt.toml")
	if err := os.WriteFile(corruptTOML, []byte("[[[invalid toml syntax{{{"), 0600); err != nil {
		t.Fatalf("failed to write corrupt TOML: %v", err)
	}

	cfg := &Config{}
	err := LoadTOML(cfg, corruptTOML)
	if err == nil {
		t.Fatal("LoadTOML should return error for corrupted TOML")
	}
	t.Logf("LoadTOML correctly returned error for corrupt data: %v", err)

	// Test with corrupted JSON
	corruptJSON := filepath.Join(tmpDir, "corrupt.json")
	if err := os.WriteFile(corruptJSON, []byte("{not json at all!!!}}}"), 0600); err != nil {
		t.Fatalf("failed to write corrupt JSON: %v", err)
	}

	cfg2 := &Config{}
	err = LoadJSON(cfg2, corruptJSON)
	if err == nil {
		t.Fatal("LoadJSON should return error for corrupted JSON")
	}
	t.Logf("LoadJSON correctly returned error for corrupt data: %v", err)

	// Test with empty files
	emptyTOML := filepath.Join(tmpDir, "empty.toml")
	if err := os.WriteFile(emptyTOML, []byte(""), 0600); err != nil {
		t.Fatalf("failed to write empty TOML: %v", err)
	}

	cfg3 := Default()
	err = LoadTOML(cfg3, emptyTOML)
	if err != nil {
		t.Logf("LoadTOML on empty file returned error (acceptable): %v", err)
	} else {
		t.Log("LoadTOML correctly handled empty file by using defaults")
		// Verify defaults are preserved
		if cfg3.Version == "" {
			t.Error("Config should retain default version after loading empty TOML")
		}
	}

	emptyJSON := filepath.Join(tmpDir, "empty.json")
	if err := os.WriteFile(emptyJSON, []byte(""), 0600); err != nil {
		t.Fatalf("failed to write empty JSON: %v", err)
	}

	cfg4 := Default()
	err = LoadJSON(cfg4, emptyJSON)
	if err != nil {
		t.Logf("LoadJSON on empty file returned error (acceptable): %v", err)
	}
}

// TestFailure_ConfigInvalidValues verifies that validation catches invalid
// security parameters and rejects them before they can cause harm.
func TestFailure_ConfigInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		modify  func(cfg *Config)
		wantErr bool
	}{
		{
			name: "session timeout too low",
			modify: func(cfg *Config) {
				cfg.Security.SessionTimeoutSecs = 60 // Below 900 minimum
			},
			wantErr: true,
		},
		{
			name: "session timeout too high",
			modify: func(cfg *Config) {
				cfg.Security.SessionTimeoutSecs = 7200 // Above 1800 maximum
			},
			wantErr: true,
		},
		{
			name: "invalid routing mode",
			modify: func(cfg *Config) {
				cfg.Routing.DefaultMode = "invalid_mode"
			},
			wantErr: true,
		},
		{
			name: "negative cache TTL",
			modify: func(cfg *Config) {
				cfg.Cache.TTLHours = -1
			},
			wantErr: true,
		},
		{
			name: "invalid TLS version",
			modify: func(cfg *Config) {
				cfg.Security.TLSMinVersion = "TLS1.0" // Prohibited per FIPS
			},
			wantErr: true,
		},
		{
			name: "valid default config",
			modify: func(cfg *Config) {
				// No changes - defaults should be valid
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Default()
			tt.modify(cfg)
			err := cfg.Validate()
			if tt.wantErr && err == nil {
				t.Errorf("expected validation error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("expected no validation error but got: %v", err)
			}
			if err != nil {
				t.Logf("Validation error: %v", err)
			}
		})
	}
}

// TestFailure_ConfigLoadFromPathMissing verifies LoadFromPath handles
// missing files gracefully.
func TestFailure_ConfigLoadFromPathMissing(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing TOML
	_, err := LoadFromPath(filepath.Join(tmpDir, "missing.toml"))
	if err == nil {
		t.Fatal("LoadFromPath should fail for missing file")
	}
	t.Logf("LoadFromPath correctly failed: %v", err)

	// Missing JSON
	_, err = LoadFromPath(filepath.Join(tmpDir, "missing.json"))
	if err == nil {
		t.Fatal("LoadFromPath should fail for missing JSON file")
	}
	t.Logf("LoadFromPath correctly failed for JSON: %v", err)
}
