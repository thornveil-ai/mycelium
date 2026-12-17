// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package config

import (
	"strings"
	"sync"
	"testing"
)

// TestConfig_ConcurrentAccess tests that Global(), SetGlobal(), and ReloadGlobal()
// can be safely called concurrently without race conditions.
// Run with: go test -race -v ./internal/config/
func TestConfig_ConcurrentAccess(t *testing.T) {
	// Reset state before test
	ResetGlobalForTesting()

	var wg sync.WaitGroup

	// 50 writers using SetGlobal, 50 readers using Global
	for i := 0; i < 50; i++ {
		wg.Add(2)

		// Writer goroutine
		go func(id int) {
			defer wg.Done()
			c := &Config{
				Version:      "test",
				DefaultModel: "test-model",
				Routing: RoutingConfig{
					DefaultMode: "auto",
					MaxTier:     "opus",
				},
			}
			SetGlobal(c)
		}(i)

		// Reader goroutine
		go func(id int) {
			defer wg.Done()
			cfg := Global()
			if cfg == nil {
				t.Error("Global() returned nil")
			}
		}(i)
	}

	wg.Wait()
}

// TestConfig_ConcurrentReload tests concurrent ReloadGlobal and Global calls.
func TestConfig_ConcurrentReload(t *testing.T) {
	// Reset state before test
	ResetGlobalForTesting()

	// Initialize config first
	_ = Global()

	var wg sync.WaitGroup

	// 20 reloaders, 80 readers
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// ReloadGlobal may fail if config file doesn't exist, that's ok
			_ = ReloadGlobal()
		}()
	}

	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg := Global()
			if cfg == nil {
				t.Error("Global() returned nil")
			}
		}()
	}

	wg.Wait()
}

// TestConfig_GlobalInitialization tests that Global() properly initializes
// the config on first access.
func TestConfig_GlobalInitialization(t *testing.T) {
	// NOT parallel: calls ResetGlobalForTesting() which modifies global state

	// Reset state before test
	ResetGlobalForTesting()

	cfg := Global()
	if cfg == nil {
		t.Fatal("Global() returned nil")
	}

	// Verify defaults are applied
	if cfg.Version == "" {
		t.Error("Config version should not be empty")
	}
	if cfg.Routing.DefaultMode == "" {
		t.Error("Routing default mode should not be empty")
	}
}

// TestConfig_SetGlobalOverwrites tests that SetGlobal properly overwrites
// the existing global config.
func TestConfig_SetGlobalOverwrites(t *testing.T) {
	// NOT parallel: calls ResetGlobalForTesting() which modifies global state

	// Reset state before test
	ResetGlobalForTesting()

	// Initialize with defaults
	_ = Global()

	// Set custom config
	customCfg := &Config{
		Version:      "custom-version",
		DefaultModel: "custom-model",
	}
	SetGlobal(customCfg)

	// Verify the custom config is returned
	result := Global()
	if result.Version != "custom-version" {
		t.Errorf("Expected version 'custom-version', got '%s'", result.Version)
	}
	if result.DefaultModel != "custom-model" {
		t.Errorf("Expected model 'custom-model', got '%s'", result.DefaultModel)
	}
}

// TestConfig_ConcurrentMixedOperations tests a mix of all global operations
// happening concurrently.
func TestConfig_ConcurrentMixedOperations(t *testing.T) {
	// Reset state before test
	ResetGlobalForTesting()

	var wg sync.WaitGroup

	// Mix of operations: Global, SetGlobal, ReloadGlobal
	for i := 0; i < 100; i++ {
		wg.Add(1)
		switch i % 3 {
		case 0:
			// Reader
			go func() {
				defer wg.Done()
				cfg := Global()
				if cfg == nil {
					t.Error("Global() returned nil")
				}
			}()
		case 1:
			// SetGlobal writer
			go func() {
				defer wg.Done()
				c := Default()
				c.Version = "concurrent-test"
				SetGlobal(c)
			}()
		case 2:
			// ReloadGlobal
			go func() {
				defer wg.Done()
				_ = ReloadGlobal()
			}()
		}
	}

	wg.Wait()
}

// TestConfig_Default tests that Default() returns a valid config with defaults.
func TestConfig_Default(t *testing.T) {	t.Parallel()

	cfg := Default()

	if cfg == nil {
		t.Fatal("Default() returned nil")
	}

	if cfg.Version == "" {
		t.Error("Default config should have a version")
	}

	if cfg.Routing.DefaultMode != "auto" {
		t.Errorf("Expected default routing mode 'auto', got '%s'", cfg.Routing.DefaultMode)
	}

	if cfg.Local.OllamaURL == "" {
		t.Error("Default config should have an Ollama URL")
	}

	if cfg.Security.SessionTimeoutSecs == 0 {
		t.Error("Default config should have a session timeout")
	}
}

// TestConfig_Validate tests configuration validation.
func TestConfig_Validate(t *testing.T) {	t.Parallel()

	tests := []struct {
		name    string
		config  *Config
		wantErr bool
	}{
		{
			name:    "valid default config",
			config:  Default(),
			wantErr: false,
		},
		{
			name: "invalid routing mode",
			config: func() *Config {
				c := Default()
				c.Routing.DefaultMode = "invalid"
				return c
			}(),
			wantErr: true,
		},
		{
			name: "invalid max tier",
			config: func() *Config {
				c := Default()
				c.Routing.MaxTier = "invalid"
				return c
			}(),
			wantErr: true,
		},
		{
			name: "invalid theme",
			config: func() *Config {
				c := Default()
				c.UI.Theme = "invalid"
				return c
			}(),
			wantErr: true,
		},
		{
			name: "negative auto_max_cost",
			config: func() *Config {
				c := Default()
				c.Routing.AutoMaxCost = -1
				return c
			}(),
			wantErr: true,
		},
		{
			name: "invalid semantic threshold",
			config: func() *Config {
				c := Default()
				c.Cache.SemanticThreshold = 1.5
				return c
			}(),
			wantErr: true,
		},
		{
			name: "session timeout disabled (zero)",
			config: func() *Config {
				c := Default()
				c.Security.SessionTimeoutSecs = 0
				return c
			}(),
			wantErr: true,
		},
		{
			name: "session timeout below minimum",
			config: func() *Config {
				c := Default()
				c.Security.SessionTimeoutSecs = 500
				return c
			}(),
			wantErr: true,
		},
		{
			name: "session timeout above maximum",
			config: func() *Config {
				c := Default()
				c.Security.SessionTimeoutSecs = 2000
				return c
			}(),
			wantErr: true,
		},
		{
			name: "session timeout at minimum (900)",
			config: func() *Config {
				c := Default()
				c.Security.SessionTimeoutSecs = 900
				return c
			}(),
			wantErr: false,
		},
		{
			name: "session timeout at maximum (1800)",
			config: func() *Config {
				c := Default()
				c.Security.SessionTimeoutSecs = 1800
				return c
			}(),
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestConfig_GetSet tests Get and Set methods with dot notation.
func TestConfig_GetSet(t *testing.T) {	t.Parallel()

	cfg := Default()

	// Test Get
	val, err := cfg.Get("routing.default_mode")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if val != "auto" {
		t.Errorf("Get('routing.default_mode') = %v, want 'auto'", val)
	}

	// Test Set
	err = cfg.Set("routing.max_tier", "sonnet")
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	val, _ = cfg.Get("routing.max_tier")
	if val != "sonnet" {
		t.Errorf("Get('routing.max_tier') after Set = %v, want 'sonnet'", val)
	}

	// Test Get with invalid key
	_, err = cfg.Get("invalid.key")
	if err == nil {
		t.Error("Get() with invalid key should return error")
	}
}

// TestConfig_Clone tests that Clone creates an independent copy.
func TestConfig_Clone(t *testing.T) {	t.Parallel()

	original := Default()
	original.Version = "original"

	clone := original.Clone()

	// Modify clone
	clone.Version = "cloned"

	// Verify original unchanged
	if original.Version != "original" {
		t.Error("Clone should create an independent copy")
	}
	if clone.Version != "cloned" {
		t.Error("Clone version should be modified")
	}
}

// TestConfig_Merge tests merging two configs.
func TestConfig_Merge(t *testing.T) {	t.Parallel()

	base := Default()
	base.Version = "base"

	other := &Config{
		Version:      "merged",
		DefaultModel: "merged-model",
	}

	base.Merge(other)

	if base.Version != "merged" {
		t.Errorf("Merge should overwrite Version, got '%s'", base.Version)
	}
	if base.DefaultModel != "merged-model" {
		t.Errorf("Merge should overwrite DefaultModel, got '%s'", base.DefaultModel)
	}
	// Verify non-overwritten values remain
	if base.Routing.DefaultMode != "auto" {
		t.Error("Merge should not overwrite unset fields")
	}
}

// =============================================================================
// DEPLOYMENT PROFILE + MFA TESTS (Phase 1.2)
// =============================================================================

// TestConfig_DefaultMFAEnabled verifies that Default() has MFA enabled and required.
func TestConfig_DefaultMFAEnabled(t *testing.T) {	t.Parallel()

	cfg := Default()

	if !cfg.Security.MFAEnabled {
		t.Error("Default config must have MFAEnabled=true for IL5 compliance (IA-2(1))")
	}
	if !cfg.Security.MFARequired {
		t.Error("Default config must have MFARequired=true for IL5 compliance (IA-2(1))")
	}
}

// TestConfig_DefaultDeploymentProfile verifies the default deployment profile is "production".
func TestConfig_DefaultDeploymentProfile(t *testing.T) {	t.Parallel()

	cfg := Default()

	if cfg.DeploymentProfile != "production" {
		t.Errorf("Default DeploymentProfile should be 'production', got '%s'", cfg.DeploymentProfile)
	}
}

// TestConfig_ValidateSecurityProfile tests deployment profile validation.
func TestConfig_ValidateSecurityProfile(t *testing.T) {	t.Parallel()

	tests := []struct {
		name       string
		config     func() *Config
		wantErr    bool
		errContain string
	}{
		{
			name: "il5 profile with MFA enabled and required passes",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "il5"
				c.Security.MFAEnabled = true
				c.Security.MFARequired = true
				c.Security.EncryptAudit = true
				return c
			},
			wantErr: false,
		},
		{
			name: "il5 profile rejects MFA disabled",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "il5"
				c.Security.MFAEnabled = false
				c.Security.MFARequired = true
				c.Security.EncryptAudit = true
				return c
			},
			wantErr:    true,
			errContain: "mfa_enabled",
		},
		{
			name: "il5 profile rejects MFA not required",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "il5"
				c.Security.MFAEnabled = true
				c.Security.MFARequired = false
				c.Security.EncryptAudit = true
				return c
			},
			wantErr:    true,
			errContain: "mfa_required",
		},
		{
			name: "il5 profile rejects EncryptAudit disabled",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "il5"
				c.Security.MFAEnabled = true
				c.Security.MFARequired = true
				c.Security.EncryptAudit = false
				return c
			},
			wantErr:    true,
			errContain: "encrypt_audit",
		},
		{
			name: "development profile allows MFA disabled",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "development"
				c.Security.MFAEnabled = false
				c.Security.MFARequired = false
				return c
			},
			wantErr: false,
		},
		{
			name: "production profile passes with defaults",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "production"
				return c
			},
			wantErr: false,
		},
		{
			name: "invalid profile is rejected",
			config: func() *Config {
				c := Default()
				c.DeploymentProfile = "staging"
				return c
			},
			wantErr:    true,
			errContain: "invalid value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			cfg := tt.config()
			err := cfg.ValidateSecurityProfile()
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateSecurityProfile() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errContain != "" {
				if !strings.Contains(err.Error(), tt.errContain) {
					t.Errorf("ValidateSecurityProfile() error = %q, want it to contain %q", err.Error(), tt.errContain)
				}
			}
		})
	}
}
