// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides DoD STIG-compliant security features.
//
// This file defines all session timeout constants per DoD STIG AC-12 requirements.
// This is the single source of truth for timeout values across the codebase.
//
// # DoD STIG Requirements
//
//   - AC-12 (Session Termination): Sessions MUST terminate after 15 minutes (900 seconds)
//     of inactivity per DoD STIG for IL5 environments.
//   - AC-11 (Session Lock): Session lock with re-authentication required.
//
// # Compliance Notes
//
// The 15-minute timeout is a DoD STIG requirement for IL5 systems and cannot be exceeded.
// Any deviation from these values must be documented and approved through the appropriate
// security authorization process.

package security

import "time"

// =============================================================================
// SESSION TIMEOUT CONSTANTS (DoD STIG AC-12)
// =============================================================================

// SessionInactivityTimeout is the maximum idle time before session lock (AC-11/AC-12).
// This is set to 15 minutes per DoD STIG requirements for IL5 environments.
// This is the MAXIMUM allowed timeout and should not be exceeded.
const SessionInactivityTimeout = 15 * time.Minute

// SessionWarningDuration is how long before timeout to show warning to the user.
// Users will be notified 2 minutes before their session expires, giving them
// time to save work and extend their session if still active.
const SessionWarningDuration = 2 * time.Minute

// SessionLockToTerminate is additional time after lock before forced termination.
// After a session locks due to inactivity, the user has an additional 15 minutes
// to re-authenticate before the session is completely terminated.
const SessionLockToTerminate = 15 * time.Minute

// SessionMaxDuration is the maximum total session duration (24 hours).
// Regardless of activity, sessions must be rotated after this time for security.
// This prevents indefinite session persistence and forces periodic re-authentication.
const SessionMaxDuration = 24 * time.Hour

// =============================================================================
// TIMEOUT VALIDATION LIMITS
// =============================================================================

// MinSessionTimeout is the minimum allowed session timeout for configuration.
// Sessions shorter than 5 minutes are too disruptive for practical use.
const MinSessionTimeout = 5 * time.Minute

// MaxSessionTimeout is the maximum allowed session timeout for IL5 compliance.
// This is set to 30 minutes as the absolute maximum, though 15 minutes is preferred.
// Deployments requiring the 30-minute timeout must document the exception.
const MaxSessionTimeout = 30 * time.Minute

// AbsoluteSessionMaxDuration is the absolute maximum session duration before rotation.
// This was previously defined as 12 hours but has been standardized to 24 hours.
// This constant is kept for backwards compatibility but new code should use SessionMaxDuration.
const AbsoluteSessionMaxDuration = SessionMaxDuration
