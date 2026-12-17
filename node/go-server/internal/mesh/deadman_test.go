// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeadMan_DisabledWhenTimeoutZero(t *testing.T) {
	d := NewDeadMan(DeadManConfig{Timeout: 0}, silentLogger())
	if d != nil {
		t.Errorf("expected nil DeadMan when Timeout=0, got %v", d)
	}
}

func TestDeadMan_DefaultsAreSensible(t *testing.T) {
	d := NewDeadMan(DeadManConfig{Timeout: 10 * time.Minute}, silentLogger())
	if d.cfg.Action != DeadManZeroize {
		t.Errorf("default action = %v, want %v", d.cfg.Action, DeadManZeroize)
	}
	if d.cfg.CheckInterval != time.Minute {
		t.Errorf("default check interval = %v, want 1m", d.cfg.CheckInterval)
	}
}

func TestDeadMan_FiresAfterTimeout(t *testing.T) {
	var fired atomic.Int32
	d := NewDeadMan(DeadManConfig{
		Timeout:       50 * time.Millisecond,
		Action:        DeadManZeroize,
		CheckInterval: 10 * time.Millisecond,
		OnFire: func(action DeadManAction) {
			if action != DeadManZeroize {
				t.Errorf("OnFire got action=%v want DeadManZeroize", action)
			}
			fired.Add(1)
		},
	}, silentLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	// Wait long enough that the timeout fires.
	time.Sleep(150 * time.Millisecond)
	if fired.Load() != 1 {
		t.Errorf("fire count=%d want 1", fired.Load())
	}
	if !d.Fired() {
		t.Error("Fired() should report true after action ran")
	}
}

func TestDeadMan_TouchPreventsFire(t *testing.T) {
	var fired atomic.Int32
	d := NewDeadMan(DeadManConfig{
		Timeout:       100 * time.Millisecond,
		Action:        DeadManStop,
		CheckInterval: 10 * time.Millisecond,
		OnFire:        func(_ DeadManAction) { fired.Add(1) },
	}, silentLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	// Touch every 25ms for 200ms; should never fire because we keep
	// resetting the activity clock well within the 100ms timeout.
	stop := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(stop) {
		d.Touch()
		time.Sleep(25 * time.Millisecond)
	}
	if fired.Load() != 0 {
		t.Errorf("dead-man fired despite continuous Touch(); count=%d", fired.Load())
	}
}

func TestDeadMan_DoesNotRefire(t *testing.T) {
	var fired atomic.Int32
	d := NewDeadMan(DeadManConfig{
		Timeout:       30 * time.Millisecond,
		CheckInterval: 5 * time.Millisecond,
		OnFire:        func(_ DeadManAction) { fired.Add(1) },
	}, silentLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	time.Sleep(200 * time.Millisecond)
	if fired.Load() != 1 {
		t.Errorf("expected exactly 1 fire, got %d", fired.Load())
	}
}

func TestDeadMan_StopHaltsWatcher(t *testing.T) {
	var fired atomic.Int32
	d := NewDeadMan(DeadManConfig{
		Timeout:       30 * time.Millisecond,
		CheckInterval: 5 * time.Millisecond,
		OnFire:        func(_ DeadManAction) { fired.Add(1) },
	}, silentLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	d.Stop()

	time.Sleep(100 * time.Millisecond)
	if fired.Load() != 0 {
		t.Errorf("watcher fired after Stop; count=%d", fired.Load())
	}
}

func TestDeadMan_NilSafeMethods(t *testing.T) {
	var d *DeadMan // nil
	d.Touch()      // must not panic
	d.Start(context.Background())
	d.Stop()
	if d.Fired() {
		t.Error("nil DeadMan should report Fired()=false")
	}
	if !d.LastActivity().IsZero() {
		t.Error("nil DeadMan should report zero LastActivity")
	}
}

func TestDeadMan_LastActivityReflectsTouch(t *testing.T) {
	d := NewDeadMan(DeadManConfig{Timeout: time.Hour}, silentLogger())
	first := d.LastActivity()
	time.Sleep(5 * time.Millisecond)
	d.Touch()
	second := d.LastActivity()
	if !second.After(first) {
		t.Errorf("LastActivity did not advance: %v -> %v", first, second)
	}
}
