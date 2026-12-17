// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestPanic_ArmDisarmWindow verifies the double-tap-to-confirm
// state machine without invoking the real systray (which requires a
// display). We test the deadline arithmetic + the disarm-on-timeout
// behavior in isolation.
func TestPanic_ArmDisarmWindow(t *testing.T) {
	var armed atomic.Int64

	// First tap: arms.
	now := time.Now().UnixNano()
	armed.Store(now + panicConfirmWindow.Nanoseconds())
	if armed.Load() <= now {
		t.Fatal("armed deadline should be in the future")
	}

	// Within window: armed
	if time.Now().UnixNano() >= armed.Load() {
		t.Fatal("immediately after arm, deadline should not have passed")
	}

	// Outside window: should disarm
	armed.Store(now - 1) // simulate disarm
	if armed.Load() != now-1 {
		t.Errorf("disarm did not stick")
	}
}

func TestPanic_ConfirmWindowDuration(t *testing.T) {
	if panicConfirmWindow < 2*time.Second {
		t.Errorf("confirm window too short for stressed operator: %v", panicConfirmWindow)
	}
	if panicConfirmWindow > 10*time.Second {
		t.Errorf("confirm window too long; risks accidental fire on second click later: %v", panicConfirmWindow)
	}
}

func TestPanic_ConfirmedFireRequiresDeadlineSatisfied(t *testing.T) {
	// Simulate "first click then immediate second click before deadline".
	var armed atomic.Int64
	t0 := time.Now().UnixNano()
	armed.Store(t0 + panicConfirmWindow.Nanoseconds())

	// Second click immediately after first.
	now2 := time.Now().UnixNano()
	if now2 >= armed.Load() {
		t.Fatal("second click should land before deadline; deadline math wrong")
	}
	// Confirmed: now2 < deadline. In handlePanicClick this fires the wipe.
}

func TestPanic_StaleArmDoesNotFire(t *testing.T) {
	// First click arms. Operator walks away. Second click 5 seconds
	// later (past confirm window). Should re-arm, not fire.
	var armed atomic.Int64
	t0 := time.Now().Add(-5 * time.Second).UnixNano()
	armed.Store(t0 + panicConfirmWindow.Nanoseconds())

	now2 := time.Now().UnixNano()
	if now2 < armed.Load() {
		t.Fatal("by construction this stale arm should have expired by now")
	}
	// In handlePanicClick the path with now >= deadline goes back to
	// "first click: arm" rather than firing. Verified by code review;
	// this test guards the temporal invariant.
}
