// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package nodeconfig

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ErrNotFound is returned by Load when no config file exists at the
// requested path. Callers use this to decide whether to prompt the user
// to run `mycelium-node init`.
var ErrNotFound = errors.New("nodeconfig: file not found")

// errInvalidConfig wraps a validation error with a stable sentinel for
// callers that want to errors.Is-test it.
var errInvalidBase = errors.New("nodeconfig: invalid")

func errInvalidConfig(msg string) error {
	return fmt.Errorf("%w: %s", errInvalidBase, msg)
}

func errInvalidConfigf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalidBase, fmt.Sprintf(format, args...))
}

// IsInvalid reports whether err originated from Validate.
func IsInvalid(err error) bool {
	return errors.Is(err, errInvalidBase)
}

// DefaultPath returns the conventional location for the node-config.yaml
// file on the current OS. Honors MYCELIUM_CONFIG and XDG_CONFIG_HOME
// when set.
//
// Conventions:
//
//	Linux/macOS: $XDG_CONFIG_HOME/mycelium/node-config.yaml
//	             else $HOME/.mycelium/node-config.yaml
//	Windows:     %APPDATA%\Mycelium\node-config.yaml
//
// MYCELIUM_CONFIG (env) overrides everything when set to an absolute path.
func DefaultPath() string {
	if env := strings.TrimSpace(os.Getenv("MYCELIUM_CONFIG")); env != "" {
		return env
	}
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("APPDATA")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(base, "Mycelium", "node-config.yaml")
	default:
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "mycelium", "node-config.yaml")
		}
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".mycelium", "node-config.yaml")
	}
}

// Load reads and parses a NodeConfig from path. Returns ErrNotFound if
// the file does not exist (so callers can distinguish "needs init" from
// "config is broken").
func Load(path string) (NodeConfig, error) {
	if path == "" {
		path = DefaultPath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NodeConfig{}, ErrNotFound
		}
		return NodeConfig{}, fmt.Errorf("nodeconfig: read %s: %w", path, err)
	}
	var cfg NodeConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return NodeConfig{}, fmt.Errorf("nodeconfig: parse %s: %w", path, err)
	}
	return cfg, nil
}

// Save serializes cfg to YAML and atomically writes it to path. Creates
// parent directories as needed. UpdatedAt is bumped on every save.
//
// Atomicity is achieved by writing to a tempfile in the same directory
// then renaming over the target. On Windows os.Rename will fail if the
// target exists; we work around by removing the target first.
func Save(path string, cfg NodeConfig) error {
	if path == "" {
		path = DefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("nodeconfig: mkdir parent: %w", err)
	}
	if cfg.SchemaVersion == "" {
		cfg.SchemaVersion = CurrentSchemaVersion
	}
	now := time.Now().UTC()
	if cfg.CreatedAt.IsZero() {
		cfg.CreatedAt = now
	}
	cfg.UpdatedAt = now

	out, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("nodeconfig: marshal: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "node-config-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("nodeconfig: tempfile: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // no-op if rename succeeded
	}()
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return fmt.Errorf("nodeconfig: write tempfile: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("nodeconfig: close tempfile: %w", err)
	}

	if runtime.GOOS == "windows" {
		// os.Rename does not overwrite existing files on Windows.
		_ = os.Remove(path)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("nodeconfig: rename %s -> %s: %w", tmpName, path, err)
	}
	return nil
}

// Exists reports whether a config file is present at path.
func Exists(path string) bool {
	if path == "" {
		path = DefaultPath()
	}
	_, err := os.Stat(path)
	return err == nil
}

// GenerateNodeID returns a fresh stable identifier of the form
// "node-XXXXX" where the suffix is 5 hex characters of random data.
// Calling code combines this with the OS hostname for the DisplayName.
func GenerateNodeID() string {
	var buf [3]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// Extremely unlikely; degrade to time-based ID.
		return fmt.Sprintf("node-%x", time.Now().UnixNano()&0xfffff)
	}
	return "node-" + hex.EncodeToString(buf[:])[:5]
}

// HostnameOrFallback returns the OS hostname or "mycelium-node" if the
// hostname syscall fails. Used for the DisplayName default.
func HostnameOrFallback() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "mycelium-node"
	}
	return h
}
