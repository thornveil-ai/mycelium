// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// ErrPasswordTooLong is returned when a password exceeds MaxPasswordLength.
var ErrPasswordTooLong = fmt.Errorf("password exceeds maximum length of %d characters", MaxPasswordLength)

// =============================================================================
// PASSWORD CONSTANTS
// =============================================================================

const (
	// MinPasswordLength is the minimum acceptable password length.
	// NIST 800-63B recommends a minimum of 8; we enforce 12 for IL5.
	MinPasswordLength = 12

	// MaxPasswordLength is the maximum acceptable password length.
	// Prevents bcrypt DoS (bcrypt truncates at 72 bytes, but we cap at 128).
	MaxPasswordLength = 128

	// BcryptCost is the bcrypt work factor for password hashing.
	// Cost 12 provides ~250ms hash time on modern hardware.
	BcryptCost = 12

	// PasswordHistorySize is the number of previous password hashes to retain.
	// Prevents password reuse per AC-5 requirements.
	PasswordHistorySize = 12
)

// hasRepeatingChars checks if the string contains 4 or more identical
// consecutive characters (e.g., "aaaa", "1111").
func hasRepeatingChars(s string, threshold int) bool {
	if len(s) < threshold {
		return false
	}
	count := 1
	prev := rune(0)
	for _, r := range s {
		if r == prev {
			count++
			if count >= threshold {
				return true
			}
		} else {
			count = 1
			prev = r
		}
	}
	return false
}

// commonPasswords is a set of the top 100 most common passwords.
// Checked during password validation to prevent trivially guessable credentials.
var commonPasswords = map[string]struct{}{
	"123456":          {},
	"password":        {},
	"12345678":        {},
	"qwerty":          {},
	"123456789":       {},
	"12345":           {},
	"1234":            {},
	"111111":          {},
	"1234567":         {},
	"dragon":          {},
	"123123":          {},
	"baseball":        {},
	"abc123":          {},
	"football":        {},
	"monkey":          {},
	"letmein":         {},
	"shadow":          {},
	"master":          {},
	"666666":          {},
	"qwertyuiop":      {},
	"123321":          {},
	"mustang":         {},
	"1234567890":      {},
	"michael":         {},
	"654321":          {},
	"superman":        {},
	"1qaz2wsx":        {},
	"7777777":         {},
	"121212":          {},
	"000000":          {},
	"qazwsx":          {},
	"123qwe":          {},
	"killer":          {},
	"trustno1":        {},
	"jordan":          {},
	"jennifer":        {},
	"zxcvbnm":         {},
	"asdfgh":          {},
	"hunter":          {},
	"buster":          {},
	"soccer":          {},
	"harley":          {},
	"batman":          {},
	"andrew":          {},
	"tigger":          {},
	"sunshine":        {},
	"iloveyou":        {},
	"2000":            {},
	"charlie":         {},
	"robert":          {},
	"thomas":          {},
	"hockey":          {},
	"ranger":          {},
	"daniel":          {},
	"starwars":        {},
	"klaster":         {},
	"112233":          {},
	"george":          {},
	"computer":        {},
	"michelle":        {},
	"jessica":         {},
	"pepper":          {},
	"1111":            {},
	"zxcvbn":          {},
	"555555":          {},
	"11111111":        {},
	"131313":          {},
	"freedom":         {},
	"777777":          {},
	"pass":            {},
	"maggie":          {},
	"159753":          {},
	"aaaaaa":          {},
	"ginger":          {},
	"princess":        {},
	"joshua":          {},
	"cheese":          {},
	"amanda":          {},
	"summer":          {},
	"love":            {},
	"ashley":          {},
	"nicole":          {},
	"chelsea":         {},
	"biteme":          {},
	"matthew":         {},
	"access":          {},
	"yankees":         {},
	"987654321":       {},
	"dallas":          {},
	"austin":          {},
	"thunder":         {},
	"taylor":          {},
	"matrix":          {},
	"william":         {},
	"corvette":        {},
	"hello":           {},
	"martin":          {},
	"heather":         {},
	"secret":          {},
	"merlin":          {},
	"diamond":         {},
	"password1":       {},
	"password123":     {},
	"password1234":    {},
	"admin":           {},
	"administrator":   {},
	"welcome":         {},
	"welcome1":        {},
	"changeme":        {},
	"p@ssw0rd":        {},
	"passw0rd":        {},
	"letmein1":        {},
}

// =============================================================================
// PASSWORD VALIDATION RESULT
// =============================================================================

// PasswordValidation holds the result of a password policy check.
type PasswordValidation struct {
	// Valid is true if the password meets all policy requirements.
	Valid bool `json:"valid"`

	// Errors contains human-readable descriptions of policy violations.
	Errors []string `json:"errors,omitempty"`
}

// =============================================================================
// PASSWORD FUNCTIONS
// =============================================================================

// HashPassword hashes a plaintext password using bcrypt with the configured cost.
// Returns an error if the password exceeds MaxPasswordLength or bcrypt fails.
func HashPassword(password string) (string, error) {
	if len(password) > MaxPasswordLength {
		return "", ErrPasswordTooLong
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
	if err != nil {
		return "", err
	}

	return string(hash), nil
}

// VerifyPassword checks a plaintext password against a bcrypt hash.
// Uses constant-time comparison internally via bcrypt to prevent timing attacks.
func VerifyPassword(password, hash string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}

// ValidatePasswordPolicy checks a password against the full password policy.
// Parameters:
//   - password: the candidate password to validate
//   - username: the user's username (to prevent inclusion in password)
//   - previousHashes: SHA-256 hex hashes of previous passwords (for history check)
//
// Returns a PasswordValidation with Valid=true if all checks pass, or a list of Errors.
func ValidatePasswordPolicy(password, username string, previousHashes []string) *PasswordValidation {
	result := &PasswordValidation{Valid: true}

	// Check minimum length
	if len(password) < MinPasswordLength {
		result.Valid = false
		result.Errors = append(result.Errors, "password must be at least 12 characters")
	}

	// Check maximum length
	if len(password) > MaxPasswordLength {
		result.Valid = false
		result.Errors = append(result.Errors, "password must not exceed 128 characters")
	}

	// Check complexity: at least 3 of 4 categories (uppercase, lowercase, digit, special)
	categories := 0
	hasUpper := false
	hasLower := false
	hasDigit := false
	hasSpecial := false

	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSpecial = true
		}
	}

	if hasUpper {
		categories++
	}
	if hasLower {
		categories++
	}
	if hasDigit {
		categories++
	}
	if hasSpecial {
		categories++
	}

	if categories < 3 {
		result.Valid = false
		result.Errors = append(result.Errors, "password must contain at least 3 of: uppercase, lowercase, digit, special character")
	}

	// Check that username is not contained in the password (case insensitive)
	if username != "" && strings.Contains(strings.ToLower(password), strings.ToLower(username)) {
		result.Valid = false
		result.Errors = append(result.Errors, "password must not contain your username")
	}

	// Check for sequential/repeating characters (4+ identical chars in a row)
	if hasRepeatingChars(password, 4) {
		result.Valid = false
		result.Errors = append(result.Errors, "password must not contain 4 or more repeating characters")
	}

	// Check against common passwords list (case insensitive)
	if _, found := commonPasswords[strings.ToLower(password)]; found {
		result.Valid = false
		result.Errors = append(result.Errors, "password is too common and easily guessed")
	}

	// Check password history using SHA-256 with constant-time comparison
	if len(previousHashes) > 0 {
		newHash := sha256.Sum256([]byte(password))
		newHashHex := hex.EncodeToString(newHash[:])

		for _, prevHash := range previousHashes {
			if subtle.ConstantTimeCompare([]byte(newHashHex), []byte(prevHash)) == 1 {
				result.Valid = false
				result.Errors = append(result.Errors, "password was recently used; choose a different password")
				break
			}
		}
	}

	return result
}

// HashPasswordSHA256 returns the SHA-256 hex digest of a password.
// Used for password history comparison (not for storage).
func HashPasswordSHA256(password string) string {
	h := sha256.Sum256([]byte(password))
	return hex.EncodeToString(h[:])
}
