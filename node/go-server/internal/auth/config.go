// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import "time"

// AuthConfig holds the full authentication configuration for the RigRun backend.
type AuthConfig struct {
	// JWT holds the JWT service configuration.
	JWT JWTConfig

	// EnableMFA controls whether multi-factor authentication is required.
	EnableMFA bool

	// LockoutMaxAttempts is the number of failed login attempts before account lockout.
	LockoutMaxAttempts int

	// LockoutBaseDuration is the base lockout duration after exceeding max attempts.
	LockoutBaseDuration time.Duration

	// SessionInactivityTimeout is the maximum idle time before a session expires.
	SessionInactivityTimeout time.Duration

	// SessionMaxDuration is the absolute maximum duration of a session.
	SessionMaxDuration time.Duration

	// PasswordMinLength is the minimum password length.
	PasswordMinLength int

	// PasswordMaxLength is the maximum password length.
	PasswordMaxLength int

	// BcryptCost is the bcrypt hashing cost factor.
	BcryptCost int

	// RefreshTokenMaxAge is the maximum age of a refresh token.
	RefreshTokenMaxAge time.Duration
}

// DefaultAuthConfig returns an AuthConfig with secure defaults.
func DefaultAuthConfig() AuthConfig {
	return AuthConfig{
		JWT: JWTConfig{
			Issuer:          "rigrun",
			AccessTokenTTL:  15 * time.Minute,
			RefreshTokenTTL: 7 * 24 * time.Hour,
		},
		EnableMFA:                true, // IA-2(1): MFA enabled by default for IL5 compliance
		LockoutMaxAttempts:       5,
		LockoutBaseDuration:      15 * time.Minute,
		SessionInactivityTimeout: 15 * time.Minute,
		SessionMaxDuration:       24 * time.Hour,
		PasswordMinLength:        12,
		PasswordMaxLength:        128,
		BcryptCost:               12,
		RefreshTokenMaxAge:       7 * 24 * time.Hour,
	}
}
