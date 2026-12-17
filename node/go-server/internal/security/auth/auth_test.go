// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package auth provides authentication and session management.
package auth

import (
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// PACKAGE COMPILATION TESTS
// =============================================================================

// TestPackageCompiles verifies that the auth package compiles correctly.
// The actual authentication implementation is in the parent security package.
// See security/auth_test.go and security/auth_extended_test.go for full tests.
func TestPackageCompiles(t *testing.T) {	t.Parallel()

	// This test verifies the package can be imported and
	// the parent security package symbols are accessible.
	assert.NotNil(t, security.NewAuthManager, "NewAuthManager function must exist")
}

// TestPackageDocumentation verifies the package documentation is accurate.
func TestPackageDocumentation(t *testing.T) {	t.Parallel()

	// Package implements NIST 800-53 controls:
	// - IA-2: Identification and Authentication (Organizational Users)
	// - IA-2(1): Multi-factor Authentication for Network Access
	// - IA-2(8): Network Access to Privileged Accounts - Replay Resistant
	// - IA-5: Authenticator Management
	// - AC-11: Session Lock
	// - AC-12: Session Termination
	//
	// Verify the parent package exports the expected auth method constants.
	assert.Equal(t, security.AuthMethod("api_key"), security.AuthMethodAPIKey)
	assert.Equal(t, security.AuthMethod("password"), security.AuthMethodPassword)
	assert.Equal(t, security.AuthMethod("mfa"), security.AuthMethodMFA)
	assert.Equal(t, security.AuthMethod("certificate"), security.AuthMethodCertificate)
}

// =============================================================================
// AUTH MANAGER CONSTRUCTOR TESTS
// =============================================================================

// TestNewAuthManager_ReturnsNonNil verifies that NewAuthManager returns a
// valid, non-nil manager instance with default configuration.
func TestNewAuthManager_ReturnsNonNil(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	require.NotNil(t, am, "NewAuthManager() must return a non-nil manager")
}

// TestNewAuthManager_WithOptions verifies functional options are applied.
func TestNewAuthManager_WithOptions(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager(
		security.WithMFAEnabled(true),
	)
	require.NotNil(t, am, "NewAuthManager with options must return non-nil")
	assert.True(t, am.IsMFARequired(), "MFA should be required when WithMFAEnabled(true) is used")
}

// =============================================================================
// AUTHENTICATE TESTS
// =============================================================================

// TestAuthenticate_InvalidMethod verifies that authentication with an
// unsupported method returns an error (may be "unsupported" or "locked"
// from the global AC-7 lockout counter).
func TestAuthenticate_InvalidMethod(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	session, err := am.Authenticate(security.AuthMethod("invalid_method"), "some-credential")
	assert.Nil(t, session, "session must be nil for unsupported auth method")
	assert.Error(t, err, "unsupported auth method must return an error")
}

// TestAuthenticate_PasswordNotImplemented verifies that password auth
// returns an error (either "not implemented" or "locked" from AC-7).
func TestAuthenticate_PasswordNotImplemented(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	session, err := am.Authenticate(security.AuthMethodPassword, "password123")
	assert.Nil(t, session, "session must be nil for unimplemented password auth")
	assert.Error(t, err, "password auth must return an error")
}

// TestAuthenticate_MFARequiresExistingSession verifies that MFA auth
// without an existing session returns an error (either session-required
// or lockout from prior failed attempts — both are valid rejections).
func TestAuthenticate_MFARequiresExistingSession(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	session, err := am.Authenticate(security.AuthMethodMFA, "123456")
	assert.Nil(t, session, "session must be nil for MFA without existing session")
	assert.Error(t, err, "MFA auth without session must return an error")
}

// =============================================================================
// VALIDATE API KEY TESTS
// =============================================================================

// TestValidateAPIKey_EmptyKey verifies that an empty API key returns false.
func TestValidateAPIKey_EmptyKey(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	result := am.ValidateAPIKey("")
	assert.False(t, result, "empty API key must return false")
}

// TestValidateAPIKey_TooShort verifies that a key shorter than the minimum
// length (32 chars) returns false.
func TestValidateAPIKey_TooShort(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	result := am.ValidateAPIKey("short-key")
	assert.False(t, result, "API key shorter than minimum length must return false")
}

// TestValidateAPIKey_ValidFormat verifies that a properly formatted
// API key returns true.
func TestValidateAPIKey_ValidFormat(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	// OpenRouter-style key (sk-or- prefix, >20 chars, >= 32 chars total)
	validKey := "sk-or-v1-abcdefghij1234567890abcdef"
	result := am.ValidateAPIKey(validKey)
	assert.True(t, result, "valid OpenRouter-style API key must return true")
}

// TestValidateAPIKey_CustomValidator verifies that a custom validator
// function is used when provided.
func TestValidateAPIKey_CustomValidator(t *testing.T) {	t.Parallel()

	customCalled := false
	am := security.NewAuthManager(
		security.WithAPIKeyValidator(func(key string) bool {
			customCalled = true
			return key == "custom-valid-key-that-is-long-enough-for-validation"
		}),
	)

	result := am.ValidateAPIKey("custom-valid-key-that-is-long-enough-for-validation")
	assert.True(t, customCalled, "custom validator must be called")
	assert.True(t, result, "custom validator returning true must make ValidateAPIKey return true")
}

// =============================================================================
// SESSION MANAGEMENT TESTS
// =============================================================================

// TestGetSession_NonExistentID verifies that GetSession returns nil
// for a session ID that does not exist.
func TestGetSession_NonExistentID(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	session := am.GetSession("non-existent-session-id")
	assert.Nil(t, session, "GetSession with non-existent ID must return nil")
}

// TestGetUserSession_NonExistentUser verifies that GetUserSession returns nil
// for a user ID that does not have an active session.
func TestGetUserSession_NonExistentUser(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	session := am.GetUserSession("non-existent-user-id")
	assert.Nil(t, session, "GetUserSession with non-existent user must return nil")
}

// =============================================================================
// MFA CONFIGURATION TESTS
// =============================================================================

// TestIsMFARequired_DefaultFalse verifies that MFA is not required
// by default when no options are provided.
func TestIsMFARequired_DefaultFalse(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	result := am.IsMFARequired()
	assert.False(t, result, "MFA should not be required by default")
}

// TestIsMFARequired_EnabledViaOption verifies that MFA can be enabled
// using the WithMFAEnabled option.
func TestIsMFARequired_EnabledViaOption(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager(security.WithMFAEnabled(true))
	result := am.IsMFARequired()
	assert.True(t, result, "MFA should be required when enabled via option")
}

// TestGetMFAConfig_ReturnsNonNil verifies that GetMFAConfig always
// returns a non-nil configuration.
func TestGetMFAConfig_ReturnsNonNil(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	config := am.GetMFAConfig()
	require.NotNil(t, config, "GetMFAConfig must return non-nil config")
}

// TestGetMFAConfig_DefaultContainsTOTP verifies the default MFA config
// includes TOTP as an allowed method.
func TestGetMFAConfig_DefaultContainsTOTP(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	config := am.GetMFAConfig()
	require.NotNil(t, config, "GetMFAConfig must return non-nil config")

	hasTOTP := false
	for _, method := range config.AllowedMethods {
		if method == security.MFAMethodTOTP {
			hasTOTP = true
			break
		}
	}
	assert.True(t, hasTOTP, "default MFA config must include TOTP as an allowed method")
}

// TestGetMFAConfig_DefaultChallengeDuration verifies the default MFA challenge
// duration is 5 minutes.
func TestGetMFAConfig_DefaultChallengeDuration(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	config := am.GetMFAConfig()
	require.NotNil(t, config)
	assert.Equal(t, security.DefaultMFAChallengeDuration, config.ChallengeDuration,
		"default MFA challenge duration should be 5 minutes")
}

// =============================================================================
// SESSION LIFECYCLE TEST
// =============================================================================

// TestSessionLifecycle_CreateGetLogoutGet verifies the full session lifecycle:
// create a session via Authenticate, retrieve it via GetSession,
// log out, and verify the session is no longer accessible.
func TestSessionLifecycle_CreateGetLogoutGet(t *testing.T) {	t.Parallel()

	// Use a custom validator that accepts our test key
	testKey := "sk-or-v1-test-session-lifecycle-key-12345678"
	am := security.NewAuthManager(
		security.WithAPIKeyValidator(func(key string) bool {
			return key == testKey
		}),
	)

	// Step 1: Authenticate to create a session
	session, err := am.Authenticate(security.AuthMethodAPIKey, testKey)
	require.NoError(t, err, "authentication must succeed with valid key")
	require.NotNil(t, session, "session must not be nil after successful auth")
	assert.NotEmpty(t, session.SessionID, "session ID must not be empty")
	assert.True(t, strings.HasPrefix(session.SessionID, security.AuthSessionIDPrefix),
		"session ID must start with the auth session prefix")
	assert.Equal(t, security.AuthMethodAPIKey, session.AuthMethod,
		"session auth method must be API key")

	sessionID := session.SessionID

	// Step 2: Retrieve the session by ID
	retrieved := am.GetSession(sessionID)
	require.NotNil(t, retrieved, "GetSession must return the active session")
	assert.Equal(t, sessionID, retrieved.SessionID, "retrieved session ID must match")

	// Step 3: Log out
	am.Logout(sessionID)

	// Step 4: Verify session is gone
	afterLogout := am.GetSession(sessionID)
	assert.Nil(t, afterLogout, "GetSession must return nil after logout")
}

// =============================================================================
// AUTH STATS TEST
// =============================================================================

// TestGetStats_EmptyManager verifies that statistics reflect an empty manager.
func TestGetStats_EmptyManager(t *testing.T) {	t.Parallel()

	am := security.NewAuthManager()
	stats := am.GetStats()
	assert.Equal(t, 0, stats.ActiveSessions, "new manager should have 0 active sessions")
	assert.Equal(t, 0, stats.ExpiredSessions, "new manager should have 0 expired sessions")
	assert.False(t, stats.MFAEnabled, "MFA should not be enabled by default")
}

// TestGetStats_AfterAuthentication verifies that statistics update after auth.
func TestGetStats_AfterAuthentication(t *testing.T) {	t.Parallel()

	testKey := "sk-or-v1-stats-test-key-1234567890abcdef"
	am := security.NewAuthManager(
		security.WithAPIKeyValidator(func(key string) bool {
			return key == testKey
		}),
	)

	_, err := am.Authenticate(security.AuthMethodAPIKey, testKey)
	require.NoError(t, err)

	stats := am.GetStats()
	assert.Equal(t, 1, stats.ActiveSessions, "should have 1 active session after auth")
}
