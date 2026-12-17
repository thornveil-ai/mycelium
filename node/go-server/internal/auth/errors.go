// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package auth provides JWT RS256 authentication for the RigRun backend.
package auth

import "errors"

var (
	// ErrInvalidCredentials is returned when username/password authentication fails.
	ErrInvalidCredentials = errors.New("invalid credentials")

	// ErrTokenExpired is returned when a JWT access token has expired.
	ErrTokenExpired = errors.New("token expired")

	// ErrInvalidRefreshToken is returned when a refresh token is not found or malformed.
	ErrInvalidRefreshToken = errors.New("invalid refresh token")

	// ErrRefreshTokenExpired is returned when a refresh token has expired.
	ErrRefreshTokenExpired = errors.New("refresh token expired")

	// ErrTokenReuseDetected is returned when a refresh token is reused,
	// indicating a potential token theft / compromise.
	ErrTokenReuseDetected = errors.New("refresh token reused (compromise detected)")

	// ErrAccountLocked is returned when the account is locked due to too many failed attempts.
	ErrAccountLocked = errors.New("account locked")

	// ErrMFARequired is returned when MFA is enabled but no code was provided.
	ErrMFARequired = errors.New("MFA code required")

	// ErrInvalidMFACode is returned when an invalid MFA code is provided.
	ErrInvalidMFACode = errors.New("invalid MFA code")

	// ErrInvalidMFAToken is returned when the MFA token is invalid or expired.
	ErrInvalidMFAToken = errors.New("invalid MFA token")

	// ErrSessionNotFound is returned when the requested session does not exist.
	ErrSessionNotFound = errors.New("session not found")

	// ErrSessionExpired is returned when the session has expired.
	ErrSessionExpired = errors.New("session expired")

	// ErrTokenRevoked is returned when a token has been explicitly revoked.
	ErrTokenRevoked = errors.New("token revoked")

	// ErrUserNotFound is returned when a user cannot be found.
	ErrUserNotFound = errors.New("user not found")

	// ErrUserAlreadyExists is returned when attempting to create a user that already exists.
	ErrUserAlreadyExists = errors.New("user already exists")

	// ErrRefreshTokenNotFound is returned when a refresh token is not found in the store.
	ErrRefreshTokenNotFound = errors.New("refresh token not found")

	// ErrRefreshTokenReused is an alias for ErrTokenReuseDetected for backward compatibility.
	ErrRefreshTokenReused = ErrTokenReuseDetected

	// ErrMFAInvalid is an alias for ErrInvalidMFACode for backward compatibility.
	ErrMFAInvalid = ErrInvalidMFACode

	// ErrResetTokenInvalid is returned when a password reset token is not found.
	ErrResetTokenInvalid = errors.New("invalid reset token")

	// ErrResetTokenExpired is returned when a password reset token has expired.
	ErrResetTokenExpired = errors.New("reset token expired")
)
