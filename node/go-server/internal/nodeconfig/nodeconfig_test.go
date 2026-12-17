// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package nodeconfig

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/architect"
	"github.com/jeranaias/mycelium/internal/hardware"
)

func sampleHardware() hardware.HardwareInfo {
	return hardware.HardwareInfo{
		OS:  hardware.OSInfo{Family: "linux", Arch: "amd64", Platform: "ubuntu 22.04"},
		CPU: hardware.CPUInfo{ModelName: "AMD Ryzen 9 7950X", Cores: 16, Threads: 32},
		RAM: hardware.RAMInfo{TotalBytes: 64 * (1 << 30)},
		GPUs: []hardware.GPUInfo{{
			Vendor:    "nvidia",
			Model:     "NVIDIA GeForce RTX 4090",
			VRAMBytes: 24 * (1 << 30),
		}},
	}
}

func TestDefault_AssignsTierAndModel(t *testing.T) {
	cfg := Default(sampleHardware())
	if cfg.Tier != architect.TierPower {
		t.Fatalf("expected Power tier for 24GB GPU, got %s", cfg.Tier)
	}
	if cfg.Model.Model == "" {
		t.Fatal("model should be populated")
	}
	if cfg.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("schema version %q != current %q", cfg.SchemaVersion, CurrentSchemaVersion)
	}
	if !cfg.Mesh.EnableMDNS {
		t.Fatal("mDNS should default to enabled")
	}
	if cfg.Mesh.ListenPort != 8092 {
		t.Fatalf("default listen port should be 8092, got %d", cfg.Mesh.ListenPort)
	}
	if cfg.Safety.Classification != "UNCLASS" {
		t.Fatalf("default classification should be UNCLASS, got %s", cfg.Safety.Classification)
	}
	if cfg.Safety.EnforcementMode != "enforce" {
		t.Fatalf("default enforcement should be enforce, got %s", cfg.Safety.EnforcementMode)
	}
}

func TestRoundTrip_PreservesFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "node-config.yaml")

	cfg := Default(sampleHardware())
	cfg.NodeID = GenerateNodeID()
	cfg.DisplayName = "test-node"

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if loaded.NodeID != cfg.NodeID {
		t.Errorf("NodeID round-trip: got %q want %q", loaded.NodeID, cfg.NodeID)
	}
	if loaded.DisplayName != cfg.DisplayName {
		t.Errorf("DisplayName round-trip mismatch")
	}
	if loaded.Tier != cfg.Tier {
		t.Errorf("Tier round-trip mismatch")
	}
	if loaded.Hardware.PrimaryGPU().Model != "NVIDIA GeForce RTX 4090" {
		t.Errorf("Hardware GPU did not round-trip")
	}
	if loaded.Hardware.PrimaryGPU().VRAMBytes != 24*(1<<30) {
		t.Errorf("Hardware VRAM did not round-trip: got %d", loaded.Hardware.PrimaryGPU().VRAMBytes)
	}
	if loaded.Mesh.ListenPort != cfg.Mesh.ListenPort {
		t.Errorf("Mesh.ListenPort round-trip mismatch")
	}
	if loaded.Backend.URL != cfg.Backend.URL {
		t.Errorf("Backend.URL round-trip mismatch")
	}
}

func TestSave_CreatesParentDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deep", "nested", "node-config.yaml")
	if err := Save(path, Default(sampleHardware())); err != nil {
		t.Fatalf("Save into nested dir: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config file missing after Save: %v", err)
	}
}

func TestSave_AtomicOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "node-config.yaml")
	cfg := Default(sampleHardware())
	cfg.NodeID = "node-aaaaa"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	cfg.NodeID = "node-bbbbb"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.NodeID != "node-bbbbb" {
		t.Fatalf("overwrite did not take: got %q", loaded.NodeID)
	}
}

func TestLoad_NotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := Load(filepath.Join(dir, "missing.yaml"))
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestLoad_BrokenYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(path, []byte("not: : valid: yaml: ::"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected parse error, got nil")
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatal("parse error should not be ErrNotFound")
	}
}

func TestExists(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.yaml")
	if Exists(missing) {
		t.Fatal("Exists(missing file) should be false")
	}
	present := filepath.Join(dir, "yes.yaml")
	if err := Save(present, Default(sampleHardware())); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if !Exists(present) {
		t.Fatal("Exists(present file) should be true")
	}
}

func TestGenerateNodeID_FormatAndUniqueness(t *testing.T) {
	id1 := GenerateNodeID()
	id2 := GenerateNodeID()
	for _, id := range []string{id1, id2} {
		if !strings.HasPrefix(id, "node-") {
			t.Errorf("ID %q lacks node- prefix", id)
		}
		if len(id) != len("node-")+5 {
			t.Errorf("ID %q wrong length: %d", id, len(id))
		}
	}
	if id1 == id2 {
		t.Error("two IDs should not collide")
	}
}

func TestDefaultPath_OS(t *testing.T) {
	t.Setenv("MYCELIUM_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", `C:\Users\fake\AppData\Roaming`)
	got := DefaultPath()
	switch runtime.GOOS {
	case "windows":
		if !strings.Contains(strings.ReplaceAll(got, `\`, "/"), "Mycelium/node-config.yaml") {
			t.Errorf("Windows default path missing Mycelium\\node-config.yaml: %s", got)
		}
	default:
		if !strings.HasSuffix(got, ".mycelium/node-config.yaml") {
			t.Errorf("Unix default path missing .mycelium/node-config.yaml: %s", got)
		}
	}
}

func TestDefaultPath_EnvOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "custom.yaml")
	t.Setenv("MYCELIUM_CONFIG", override)
	if got := DefaultPath(); got != override {
		t.Errorf("MYCELIUM_CONFIG override ignored: got %s, want %s", got, override)
	}
}

func TestValidate_HappyPath(t *testing.T) {
	cfg := Default(sampleHardware())
	cfg.NodeID = "node-test1"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate, got: %v", err)
	}
}

func TestValidate_RejectsBadFields(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*NodeConfig)
		match  string
	}{
		{"missing schema", func(c *NodeConfig) { c.SchemaVersion = "" }, "schema_version"},
		{"missing node_id", func(c *NodeConfig) { c.NodeID = "" }, "node_id"},
		{"missing tier", func(c *NodeConfig) { c.Tier = "" }, "tier"},
		{"port out of range hi", func(c *NodeConfig) { c.Mesh.ListenPort = 70000 }, "listen_port"},
		{"port out of range lo", func(c *NodeConfig) { c.Mesh.ListenPort = 0 }, "listen_port"},
		{"unknown backend", func(c *NodeConfig) { c.Backend.Type = "weird" }, "backend.type"},
		{"missing backend url", func(c *NodeConfig) { c.Backend.URL = "" }, "backend.url"},
		{"missing enforcement", func(c *NodeConfig) { c.Safety.EnforcementMode = "" }, "enforcement_mode"},
		{"unknown enforcement", func(c *NodeConfig) { c.Safety.EnforcementMode = "yolo" }, "enforcement_mode"},
		{"unknown classification", func(c *NodeConfig) { c.Safety.Classification = "TOPSECRET" }, "classification"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default(sampleHardware())
			cfg.NodeID = "node-x"
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.match)
			}
			if !IsInvalid(err) {
				t.Errorf("expected IsInvalid(err) true, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.match) {
				t.Errorf("error %q missing substring %q", err.Error(), tc.match)
			}
		})
	}
}
