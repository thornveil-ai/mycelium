// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashAndVerifyPassword(t *testing.T) {	t.Parallel()

	password := "Str0ng!Pass#2024"

	hash, err := HashPassword(password)
	require.NoError(t, err)
	assert.NotEmpty(t, hash)
	assert.NotEqual(t, password, hash)

	// Verify correct password
	assert.True(t, VerifyPassword(password, hash))

	// Verify wrong password
	assert.False(t, VerifyPassword("wrongpassword", hash))
}

func TestPasswordTooShort(t *testing.T) {	t.Parallel()

	// 11 characters — below MinPasswordLength of 12
	password := "Sh0rt!Pass1"
	assert.Len(t, password, 11)

	result := ValidatePasswordPolicy(password, "testuser", nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "at least 12 characters")
}

func TestPasswordTooLong(t *testing.T) {	t.Parallel()

	// 129 characters — above MaxPasswordLength of 128
	password := strings.Repeat("A", 126) + "b1!"
	assert.Len(t, password, 129)

	result := ValidatePasswordPolicy(password, "testuser", nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "must not exceed 128 characters")
}

func TestPasswordComplexity(t *testing.T) {	t.Parallel()

	// Only lowercase and digits — missing 2 of 4 categories, has only 2
	password := "alllowercase12"

	result := ValidatePasswordPolicy(password, "testuser", nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "at least 3 of")
}

func TestPasswordContainsUsername(t *testing.T) {	t.Parallel()

	password := "MyTestUser!234"
	username := "testuser"

	result := ValidatePasswordPolicy(password, username, nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "must not contain your username")
}

func TestPasswordSequentialChars(t *testing.T) {	t.Parallel()

	// Contains "aaaa" — 4 repeating characters
	password := "Str0ng!aaaa9X"

	result := ValidatePasswordPolicy(password, "user", nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "repeating characters")
}

func TestPasswordCommonPassword(t *testing.T) {	t.Parallel()

	password := "password1234"

	result := ValidatePasswordPolicy(password, "user", nil)
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "too common")
}

func TestPasswordHistoryCheck(t *testing.T) {	t.Parallel()

	password := "Str0ng!Pass#2024"
	prevHash := HashPasswordSHA256(password)

	result := ValidatePasswordPolicy(password, "user", []string{prevHash})
	assert.False(t, result.Valid)
	assert.Contains(t, strings.Join(result.Errors, "; "), "recently used")
}

func TestValidPasswordAccepted(t *testing.T) {	t.Parallel()

	password := "C0mplex!Passw0rd#9"

	result := ValidatePasswordPolicy(password, "differentuser", nil)
	assert.True(t, result.Valid)
	assert.Empty(t, result.Errors)
}

func TestHashPasswordRejectsOverMaxLength(t *testing.T) {	t.Parallel()

	password := strings.Repeat("A", MaxPasswordLength+1)

	_, err := HashPassword(password)
	assert.Error(t, err)
}

func TestHashPasswordSHA256Deterministic(t *testing.T) {	t.Parallel()

	password := "TestPassword123!"
	h1 := HashPasswordSHA256(password)
	h2 := HashPasswordSHA256(password)
	assert.Equal(t, h1, h2)
	assert.Len(t, h1, 64) // SHA-256 hex is 64 chars
}
