// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/jeranaias/mycelium/internal/security"
)

// newTestLockoutManager creates a LockoutManager suitable for testing with
// 5 max attempts (matching attemptsPerLockout) and a short lockout duration.
func newTestLockoutManager() *security.LockoutManager {
	return security.NewLockoutManager(
		security.WithMaxAttempts(attemptsPerLockout),
		security.WithLockoutDuration(baseLockoutDuration),
		security.WithPersistPath(""), // no persistence for tests
	)
}

func TestProgressiveBackoff_FirstLockout(t *testing.T) {
	duration := GetLockoutDuration(1)
	assert.Equal(t, 15*time.Minute, duration, "first lockout should be 15 minutes")
}

func TestProgressiveBackoff_SecondLockout(t *testing.T) {
	duration := GetLockoutDuration(2)
	assert.Equal(t, 30*time.Minute, duration, "second lockout should be 30 minutes")
}

func TestProgressiveBackoff_ThirdLockout(t *testing.T) {
	duration := GetLockoutDuration(3)
	assert.Equal(t, 60*time.Minute, duration, "third lockout should be 60 minutes")
}

func TestProgressiveBackoff_Cap(t *testing.T) {
	// 4th lockout would be 120 min but is capped at 60 min
	duration := GetLockoutDuration(4)
	assert.Equal(t, 60*time.Minute, duration, "lockout duration should be capped at 60 minutes")

	// 10th lockout should also be capped
	duration = GetLockoutDuration(10)
	assert.Equal(t, 60*time.Minute, duration, "lockout duration should remain capped at 60 minutes")
}

func TestProgressiveBackoff_AdminRequired(t *testing.T) {
	mgr := newTestLockoutManager()
	pl := NewProgressiveLockout(mgr)

	identifier := "user@example.com"

	// Simulate 20 failed login attempts
	var lastResult *LockoutResult
	for i := 0; i < adminRequiredThreshold; i++ {
		lastResult = pl.RecordLoginAttempt(identifier, false)
	}

	assert.True(t, lastResult.Locked, "account should be locked after 20 failures")
	assert.True(t, lastResult.RequiresAdmin, "account should require admin after 20 failures")
	assert.Equal(t, 0, lastResult.AttemptsRemaining)
}

func TestProgressiveBackoff_SuccessResetsLockout(t *testing.T) {
	mgr := newTestLockoutManager()
	pl := NewProgressiveLockout(mgr)

	identifier := "user@example.com"

	// Record a few failures (but not enough to lock)
	for i := 0; i < 3; i++ {
		pl.RecordLoginAttempt(identifier, false)
	}

	// Successful login should reset
	result := pl.RecordLoginAttempt(identifier, true)
	assert.False(t, result.Locked)
	assert.False(t, result.RequiresAdmin)
	assert.Equal(t, attemptsPerLockout, result.AttemptsRemaining)
}

func TestProgressiveBackoff_ZeroCount(t *testing.T) {
	duration := GetLockoutDuration(0)
	assert.Equal(t, time.Duration(0), duration, "zero lockout count should return zero duration")

	duration = GetLockoutDuration(-1)
	assert.Equal(t, time.Duration(0), duration, "negative lockout count should return zero duration")
}
