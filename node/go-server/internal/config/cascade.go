// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

// =============================================================================
// SYSTEM CONFIG CASCADE
// =============================================================================

// SystemConfig represents a system-level configuration file that can lock fields.
// System administrators deploy this to enforce organizational policy.
type SystemConfig struct {
	// AdminLockFields lists dot-notation config keys that users cannot override.
	// Example: ["security.fips_mode", "routing.paranoid_mode"]
	AdminLockFields []string `toml:"admin_lock_fields" json:"admin_lock_fields"`

	// The embedded configuration values from the system config file.
	Config Config `toml:"config" json:"config"`
}

// SystemConfigPath returns the platform-aware system configuration directory.
//
// On Windows: %PROGRAMDATA%\rigrun\config.toml
// On Linux/macOS: /etc/rigrun/config.toml
func SystemConfigPath() string {
	if runtime.GOOS == "windows" {
		programData := os.Getenv("PROGRAMDATA")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return filepath.Join(programData, "rigrun", "config.toml")
	}
	return "/etc/rigrun/config.toml"
}

// UserConfigPath returns the platform-aware user configuration directory.
//
// On Windows: %APPDATA%\rigrun\config.toml
// On Linux/macOS: ~/.rigrun/config.toml
func UserConfigPath() string {
	if runtime.GOOS == "windows" {
		appData := os.Getenv("APPDATA")
		if appData != "" {
			return filepath.Join(appData, "rigrun", "config.toml")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".rigrun", "config.toml")
}

// LoadSystemConfig loads the system-level configuration file.
// Returns nil SystemConfig if the file does not exist (not an error).
func LoadSystemConfig() (*SystemConfig, error) {
	path := SystemConfigPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	}

	var sysCfg SystemConfig
	if _, err := toml.DecodeFile(path, &sysCfg); err != nil {
		return nil, fmt.Errorf("failed to load system config from %s: %w", path, err)
	}
	return &sysCfg, nil
}

// isFieldLocked checks if a given dot-notation field key is in the admin lock list.
func isFieldLocked(field string, lockedFields []string) bool {
	lowerField := strings.ToLower(field)
	for _, locked := range lockedFields {
		if strings.ToLower(locked) == lowerField {
			return true
		}
	}
	return false
}

// applyLockedFields reverts any user-overridden locked fields back to system values.
// This enforces admin-locked fields by restoring the system config value.
func applyLockedFields(cfg *Config, sysCfg *SystemConfig) {
	if sysCfg == nil || len(sysCfg.AdminLockFields) == 0 {
		return
	}

	for _, field := range sysCfg.AdminLockFields {
		sysVal, err := sysCfg.Config.Get(field)
		if err != nil {
			continue // Field not found in system config, skip
		}
		// Overwrite user value with system-locked value
		_ = cfg.Set(field, sysVal)
	}
}

// LoadConfigCascade loads configuration using the full cascade priority:
//
//  1. Environment variables (highest priority, except admin-locked fields)
//  2. User config (~/.rigrun/config.toml or %APPDATA%\rigrun\config.toml)
//  3. System config (/etc/rigrun/config.toml or %PROGRAMDATA%\rigrun\config.toml)
//  4. Built-in defaults (lowest priority)
//
// AdminLockFields in the system config prevent users and environment variables
// from overriding specific fields, enforcing organizational security policy.
func LoadConfigCascade() (*Config, error) {
	// Layer 4: Start with built-in defaults
	cfg := Default()

	// Layer 3: Apply system config
	sysCfg, sysErr := LoadSystemConfig()
	if sysErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to load system config: %v\n", sysErr)
	}
	if sysCfg != nil {
		cfg.Merge(&sysCfg.Config)
	}

	// Layer 2: Apply user config
	userPath := UserConfigPath()
	if userPath != "" {
		if _, err := os.Stat(userPath); err == nil {
			userCfg := &Config{}
			if err := LoadTOML(userCfg, userPath); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to load user config from %s: %v\n", userPath, err)
			} else {
				cfg.Merge(userCfg)
			}
		}
	}

	// Layer 1: Apply environment variable overrides (highest priority)
	cfg.ApplyEnvOverrides()
	// Also apply the new cascade-specific env overrides
	applyCascadeEnvOverrides(cfg)

	// Enforce admin-locked fields: revert any locked fields to system values
	// This runs AFTER env overrides to ensure locked fields cannot be bypassed
	if sysCfg != nil {
		applyLockedFields(cfg, sysCfg)
	}

	// Apply migration, defaults, and validation
	if err := cfg.Migrate(); err != nil {
		return nil, fmt.Errorf("config migration failed: %w", err)
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config after cascade: %w", err)
	}

	return cfg, nil
}

// applyCascadeEnvOverrides applies additional environment variable overrides
// specific to the cascade system. These supplement the existing ApplyEnvOverrides.
//
// Supported:
//   - RIGRUN_CLOUD_API_KEY: alias for RIGRUN_OPENROUTER_KEY
//   - RIGRUN_FIPS_MODE: set to "1" or "true" to enable FIPS mode
//   - RIGRUN_SECURITY_LEVEL: sets classification (UNCLASSIFIED, CUI, SECRET, etc.)
//   - RIGRUN_MFA_REQUIRED: set to "1" or "true" to require MFA
//   - RIGRUN_AUDIT_ENABLED: set to "1" or "true" to enable audit logging
func applyCascadeEnvOverrides(cfg *Config) {
	// RIGRUN_CLOUD_API_KEY (alias for RIGRUN_OPENROUTER_KEY)
	if key := os.Getenv("RIGRUN_CLOUD_API_KEY"); key != "" {
		cfg.Cloud.OpenRouterKey = key
	}

	// RIGRUN_FIPS_MODE
	if fips := os.Getenv("RIGRUN_FIPS_MODE"); fips != "" {
		cfg.Security.FIPSMode = fips == "1" || strings.ToLower(fips) == "true"
	}

	// RIGRUN_SECURITY_LEVEL
	if level := os.Getenv("RIGRUN_SECURITY_LEVEL"); level != "" {
		cfg.Security.Classification = strings.ToUpper(level)
	}

	// RIGRUN_MFA_REQUIRED
	if mfa := os.Getenv("RIGRUN_MFA_REQUIRED"); mfa != "" {
		cfg.Security.MFARequired = mfa == "1" || strings.ToLower(mfa) == "true"
		if cfg.Security.MFARequired {
			cfg.Security.MFAEnabled = true
		}
	}

	// RIGRUN_AUDIT_ENABLED
	if audit := os.Getenv("RIGRUN_AUDIT_ENABLED"); audit != "" {
		cfg.Security.AuditEnabled = audit == "1" || strings.ToLower(audit) == "true"
	}
}
