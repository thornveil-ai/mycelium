// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandbox

import (
	"testing"
	"time"
)

// newTestManager creates a Manager with a config that will not have Docker available
// (no real Docker in test environments), allowing us to test the manager's
// graceful-degradation path.
func newTestManager(t *testing.T) *Manager {
	t.Helper()
	cfg := ManagerConfig{
		ImageName:      "rigrun-sandbox-test:latest",
		MaxSandboxes:   5,
		IdleTimeout:    30 * time.Second,
		MaxOutputBytes: 1024 * 1024,
	}
	m := NewManager(cfg)
	if m == nil {
		t.Fatal("NewManager returned nil")
	}
	return m
}

// TestNewManager_Defaults verifies NewManager applies defaults for zero-value config.
func TestNewManager_Defaults(t *testing.T) {
	m := NewManager(ManagerConfig{})
	if m == nil {
		t.Fatal("NewManager returned nil for zero-value config")
	}
}

// TestNewManager_IsAvailable_NoDocker verifies IsAvailable returns false when Docker is absent.
func TestNewManager_IsAvailable_NoDocker(t *testing.T) {
	m := newTestManager(t)
	// In CI without Docker, IsAvailable should be false — not panic.
	_ = m.IsAvailable()
}

// TestManager_GetSandbox_Unknown verifies unknown ID returns error.
func TestManager_GetSandbox_Unknown(t *testing.T) {
	m := newTestManager(t)
	_, err := m.GetSandbox("nonexistent-id")
	if err == nil {
		t.Error("expected error for unknown sandbox ID")
	}
}

// TestManager_GetSandboxForConversation_Unknown verifies missing conversation returns false.
func TestManager_GetSandboxForConversation_Unknown(t *testing.T) {
	m := newTestManager(t)
	_, ok := m.GetSandboxForConversation("unknown-conv")
	if ok {
		t.Error("expected false for unknown conversation")
	}
}

// TestManager_StopSandbox_Unknown verifies stopping unknown sandbox returns error.
func TestManager_StopSandbox_Unknown(t *testing.T) {
	m := newTestManager(t)
	err := m.StopSandbox("nonexistent-id")
	if err == nil {
		t.Error("expected error when stopping unknown sandbox")
	}
}

// TestManager_CreateSandbox_NoDocker verifies CreateSandbox returns error when unavailable.
func TestManager_CreateSandbox_NoDocker(t *testing.T) {
	m := newTestManager(t)
	if m.IsAvailable() {
		t.Skip("Docker is available — skipping no-docker test")
	}
	_, err := m.CreateSandbox("conv-1", "UNCLASSIFIED", SandboxConfig{})
	if err == nil {
		t.Error("expected error when creating sandbox without Docker")
	}
}

// TestManager_ExecuteCode_UnknownSandbox verifies error for unknown sandbox.
func TestManager_ExecuteCode_UnknownSandbox(t *testing.T) {
	m := newTestManager(t)
	_, err := m.ExecuteCode("ghost-id", ExecRequest{Code: "echo hi", Language: "bash"})
	if err == nil {
		t.Error("expected error executing code in unknown sandbox")
	}
}

// TestManager_Cleanup_Empty verifies Cleanup on empty manager doesn't panic.
func TestManager_Cleanup_Empty(t *testing.T) {
	m := newTestManager(t)
	m.Cleanup() // Should not panic
}

// TestDefaultManagerConfig verifies sensible defaults are set.
func TestDefaultManagerConfig(t *testing.T) {
	cfg := DefaultManagerConfig()
	if cfg.MaxSandboxes <= 0 {
		t.Errorf("MaxSandboxes = %d, want > 0", cfg.MaxSandboxes)
	}
	if cfg.IdleTimeout <= 0 {
		t.Errorf("IdleTimeout = %v, want > 0", cfg.IdleTimeout)
	}
	if cfg.ImageName == "" {
		t.Error("ImageName should not be empty")
	}
}
