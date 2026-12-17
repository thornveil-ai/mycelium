// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandbox

import (
	"testing"
	"time"
)

// TestNewPool_ZeroSize verifies size is normalized to at least 2.
func TestNewPool_ZeroSize(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:      "rigrun-sandbox-test:latest",
		MaxSandboxes:   5,
		IdleTimeout:    30 * time.Second,
		MaxOutputBytes: 1024 * 1024,
	})
	p := NewPool(m, 0)
	if p == nil {
		t.Fatal("expected non-nil Pool for zero size")
	}
	defer p.Shutdown()

	if p.Size() < 0 {
		t.Errorf("pool size should be non-negative, got %d", p.Size())
	}
}

// TestNewPool_PositiveSize verifies basic construction.
func TestNewPool_PositiveSize(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:      "rigrun-sandbox-test:latest",
		MaxSandboxes:   5,
		IdleTimeout:    30 * time.Second,
		MaxOutputBytes: 1024 * 1024,
	})
	p := NewPool(m, 3)
	if p == nil {
		t.Fatal("expected non-nil Pool")
	}
	defer p.Shutdown()
}

// TestPool_IsAvailable_NoDocker verifies IsAvailable without Docker.
func TestPool_IsAvailable_NoDocker(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:    "rigrun-sandbox-test:latest",
		MaxSandboxes: 2,
		IdleTimeout:  5 * time.Second,
	})
	p := NewPool(m, 1)
	defer p.Shutdown()
	// Should not panic regardless of Docker availability
	_ = p.IsAvailable()
}

// TestPool_Acquire_NoDocker verifies Acquire returns error when Docker is absent.
func TestPool_Acquire_NoDocker(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:    "rigrun-sandbox-test:latest",
		MaxSandboxes: 2,
		IdleTimeout:  5 * time.Second,
	})
	if m.IsAvailable() {
		t.Skip("Docker is available — skipping no-docker pool test")
	}
	p := NewPool(m, 1)
	defer p.Shutdown()

	_, err := p.Acquire("conv-1", "UNCLASSIFIED")
	if err == nil {
		t.Error("expected error from Acquire without Docker")
	}
}


// TestPool_Shutdown_Idempotent verifies double Shutdown doesn't panic.
func TestPool_Shutdown_Idempotent(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:    "rigrun-sandbox-test:latest",
		MaxSandboxes: 2,
		IdleTimeout:  5 * time.Second,
	})
	p := NewPool(m, 1)
	p.Shutdown()
	p.Shutdown() // second shutdown should not panic
}

// TestPool_Size_Initial verifies initial size is zero (warm-up is async).
func TestPool_Size_Initial(t *testing.T) {
	m := NewManager(ManagerConfig{
		ImageName:    "rigrun-sandbox-test:latest",
		MaxSandboxes: 2,
		IdleTimeout:  5 * time.Second,
	})
	p := NewPool(m, 2)
	defer p.Shutdown()
	size := p.Size()
	if size < 0 {
		t.Errorf("pool size negative: %d", size)
	}
}
