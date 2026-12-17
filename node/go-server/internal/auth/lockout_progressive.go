// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// PROGRESSIVE LOCKOUT CONSTANTS
// =============================================================================

const (
	// baseLockoutDuration is the initial lockout duration after the first lockout event.
	baseLockoutDuration = 15 * time.Minute

	// maxLockoutDuration is the maximum lockout duration cap.
	maxLockoutDuration = 60 * time.Minute

	// attemptsPerLockout is the number of failed attempts that triggers one lockout cycle.
	attemptsPerLockout = 5

	// adminRequiredThreshold is the total failure count after which admin intervention is required.
	adminRequiredThreshold = 20

	// adminRequiredLockoutCycles is the number of lockout cycles (adminRequiredThreshold / attemptsPerLockout)
	// after which the account requires administrator intervention.
	adminRequiredLockoutCycles = adminRequiredThreshold / attemptsPerLockout // 4
)

// =============================================================================
// LOCKOUT RESULT
// =============================================================================

// LockoutResult describes the outcome of a login attempt with respect to lockout state.
type LockoutResult struct {
	// Locked is true if the account is currently locked out.
	Locked bool `json:"locked"`

	// Duration is how long the lockout lasts (zero if not locked).
	Duration time.Duration `json:"duration,omitempty"`

	// AttemptsRemaining is the number of attempts left before the next lockout.
	// Zero when locked.
	AttemptsRemaining int `json:"attempts_remaining"`

	// RequiresAdmin is true when the account has been disabled and requires
	// administrator intervention to unlock.
	RequiresAdmin bool `json:"requires_admin,omitempty"`
}

// =============================================================================
// PROGRESSIVE LOCKOUT
// =============================================================================

// ProgressiveLockout wraps the existing security.LockoutManager with progressive
// backoff behavior. Each successive lockout cycle doubles the lockout duration,
// capped at 60 minutes. After 20 cumulative failures (4 lockout cycles) the
// account is disabled and requires administrator action.
//
// The underlying LockoutManager tracks per-cycle counts and LockoutCount.
// ProgressiveLockout additionally tracks cumulative failure totals per identifier
// so that the admin-required threshold (20 total failures) can be enforced even
// though the base manager resets its Count on each lockout cycle.
type ProgressiveLockout struct {
	// mgr is the underlying LockoutManager from the security package.
	mgr *security.LockoutManager

	mu              sync.Mutex
	cumulativeFails map[string]int // identifier -> total cumulative failures
}

// NewProgressiveLockout creates a ProgressiveLockout backed by the given LockoutManager.
func NewProgressiveLockout(lockoutMgr *security.LockoutManager) *ProgressiveLockout {
	return &ProgressiveLockout{
		mgr:             lockoutMgr,
		cumulativeFails: make(map[string]int),
	}
}

// GetLockoutDuration returns the lockout duration for the given lockout cycle number.
//
// Formula: base * 2^(count-1), capped at maxLockoutDuration.
//
//	1st lockout (5 fails):  15 min
//	2nd lockout (10 fails): 30 min
//	3rd lockout (15 fails): 60 min
//	4th+ lockout (20+ fails): account disabled, requires admin
func GetLockoutDuration(lockoutCount int) time.Duration {
	if lockoutCount <= 0 {
		return 0
	}

	// Exponential backoff: base * 2^(count-1)
	multiplier := 1 << (lockoutCount - 1) // 2^(count-1)
	duration := baseLockoutDuration * time.Duration(multiplier)

	// Cap at maximum
	if duration > maxLockoutDuration {
		duration = maxLockoutDuration
	}

	return duration
}

// RecordLoginAttempt records a login attempt and returns the resulting lockout state.
//
// On success the underlying lockout manager is reset for the identifier and
// the cumulative failure counter is cleared.
// On failure the attempt is recorded and progressive lockout rules are evaluated.
func (p *ProgressiveLockout) RecordLoginAttempt(identifier string, success bool) *LockoutResult {
	p.mu.Lock()
	defer p.mu.Unlock()

	if success {
		// Reset cumulative failures on successful login
		delete(p.cumulativeFails, identifier)
		_ = p.mgr.RecordAttempt(identifier, true)
		return &LockoutResult{
			Locked:            false,
			AttemptsRemaining: attemptsPerLockout,
		}
	}

	// Increment cumulative failure count
	p.cumulativeFails[identifier]++
	totalFails := p.cumulativeFails[identifier]

	// Record the attempt in the underlying manager.
	// The manager may return ErrLocked if the account is already locked.
	_ = p.mgr.RecordAttempt(identifier, false)

	// Check if admin intervention is required (20+ cumulative failures)
	if totalFails >= adminRequiredThreshold {
		return &LockoutResult{
			Locked:            true,
			Duration:          0,
			AttemptsRemaining: 0,
			RequiresAdmin:     true,
		}
	}

	// Retrieve current status from the underlying manager
	status := p.mgr.GetStatus(identifier)

	// If currently locked, compute progressive duration based on lockout cycle
	if status != nil && status.Locked {
		lockoutCycle := status.LockoutCount
		duration := GetLockoutDuration(lockoutCycle)
		return &LockoutResult{
			Locked:            true,
			Duration:          duration,
			AttemptsRemaining: 0,
			RequiresAdmin:     false,
		}
	}

	// Not locked yet — compute remaining attempts until next lockout
	remaining := attemptsPerLockout - (totalFails % attemptsPerLockout)
	if remaining == attemptsPerLockout {
		remaining = attemptsPerLockout
	}

	return &LockoutResult{
		Locked:            false,
		AttemptsRemaining: remaining,
		RequiresAdmin:     false,
	}
}
