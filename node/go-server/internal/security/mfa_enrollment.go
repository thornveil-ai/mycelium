// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// MFA Enrollment - NIST 800-53 IA-2(1) compliance.
//
// Handles TOTP key generation, backup code creation, and TOTP validation.
// Implements RFC 6238 TOTP with HMAC-SHA1, 6 digits, 30-second period.
// No external dependencies - uses only crypto/hmac, crypto/sha1, encoding/base32.
package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

// =============================================================================
// MFA ENROLLMENT TYPES
// =============================================================================

// MFAEnrollment handles TOTP key generation and backup code creation.
type MFAEnrollment struct {
	store  *MFAStore
	issuer string
}

// TOTPKeyInfo holds TOTP key information for enrollment display.
type TOTPKeyInfo struct {
	Secret    string // base32 encoded secret
	URI       string // otpauth://totp/Issuer:account?secret=...&issuer=...&digits=6&period=30
	Algorithm string // SHA1
	Digits    int    // 6
	Period    int    // 30
}

// =============================================================================
// CONSTRUCTOR
// =============================================================================

// NewMFAEnrollment creates a new MFAEnrollment with the given store.
func NewMFAEnrollment(store *MFAStore) *MFAEnrollment {
	return &MFAEnrollment{
		store:  store,
		issuer: "RigRun",
	}
}

// =============================================================================
// TOTP KEY GENERATION
// =============================================================================

// GenerateTOTPKey generates a new TOTP secret key for enrollment.
// Returns key info including the base32-encoded secret and otpauth:// URI.
// Uses 20 bytes of crypto/rand entropy (160 bits, per RFC 4226 recommendation).
func (e *MFAEnrollment) GenerateTOTPKey(accountName string) (*TOTPKeyInfo, error) {
	// Generate 20 bytes of random secret (160 bits per RFC 4226 section 4)
	secretBytes := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, secretBytes); err != nil {
		return nil, fmt.Errorf("failed to generate TOTP secret: %w", err)
	}

	// Base32 encode without padding (standard for TOTP)
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secretBytes)

	// Build otpauth:// URI per https://github.com/google/google-authenticator/wiki/Key-Uri-Format
	label := fmt.Sprintf("%s:%s", e.issuer, accountName)
	uri := fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=%s&digits=6&period=30&algorithm=SHA1",
		label, secret, e.issuer)

	return &TOTPKeyInfo{
		Secret:    secret,
		URI:       uri,
		Algorithm: "SHA1",
		Digits:    6,
		Period:    30,
	}, nil
}

// =============================================================================
// BACKUP CODE GENERATION
// =============================================================================

// GenerateBackupCodes generates single-use backup codes in xxxx-xxxx format.
// Returns plaintext codes (to display once) and their SHA-256 hashes (for storage).
func (e *MFAEnrollment) GenerateBackupCodes(count int) ([]string, []string, error) {
	if count <= 0 {
		return nil, nil, fmt.Errorf("backup code count must be positive")
	}

	codes := make([]string, count)
	hashes := make([]string, count)

	for i := 0; i < count; i++ {
		// Generate 4 random bytes (8 hex characters)
		randomBytes := make([]byte, 4)
		if _, err := io.ReadFull(rand.Reader, randomBytes); err != nil {
			return nil, nil, fmt.Errorf("failed to generate backup code: %w", err)
		}

		hexStr := hex.EncodeToString(randomBytes)
		// Format as xxxx-xxxx
		codes[i] = hexStr[:4] + "-" + hexStr[4:]

		// SHA-256 hash for storage
		hash := sha256.Sum256([]byte(codes[i]))
		hashes[i] = hex.EncodeToString(hash[:])
	}

	return codes, hashes, nil
}

// =============================================================================
// ENROLLMENT COMPLETION
// =============================================================================

// CompleteEnrollment persists TOTP secret and backup code hashes to the MFA store.
func (e *MFAEnrollment) CompleteEnrollment(totpSecret string, backupCodeHashes []string) error {
	if totpSecret == "" {
		return fmt.Errorf("TOTP secret is required")
	}

	data := &MFAStoreData{
		TOTPSecret:       totpSecret,
		BackupCodeHashes: backupCodeHashes,
		EnrolledAt:       time.Now(),
		LastUsed:         time.Time{},
		IsEnrolled:       true,
	}

	return e.store.Save(data)
}

// =============================================================================
// TOTP VALIDATION (RFC 6238)
// =============================================================================

// ValidateTOTP validates a 6-digit TOTP code against the given secret.
// Implements RFC 6238 with HMAC-SHA1, 30-second time step, and +/-1 window for clock skew.
func ValidateTOTP(code string, secret string) bool {
	if len(code) != 6 {
		return false
	}

	// Decode the base32 secret
	secretBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(
		strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return false
	}

	// Get current time step
	now := time.Now().Unix()
	timeStep := now / 30

	// Check current window and +/-1 adjacent windows for clock skew tolerance
	for _, offset := range []int64{0, -1, 1} {
		expectedCode := generateTOTPCode(secretBytes, timeStep+offset)
		if hmac.Equal([]byte(code), []byte(expectedCode)) {
			return true
		}
	}

	return false
}

// generateTOTPCode generates a 6-digit TOTP code for the given time step.
// Implements RFC 4226 HOTP with HMAC-SHA1 and dynamic truncation.
func generateTOTPCode(secret []byte, timeStep int64) string {
	// Step 1: Convert time step to 8-byte big-endian
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, uint64(timeStep))

	// Step 2: HMAC-SHA1
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg)
	hash := mac.Sum(nil)

	// Step 3: Dynamic truncation (RFC 4226 section 5.4)
	offset := hash[len(hash)-1] & 0x0F
	truncated := binary.BigEndian.Uint32(hash[offset:offset+4]) & 0x7FFFFFFF

	// Step 4: Compute 6-digit code
	otp := truncated % uint32(math.Pow10(6))

	return fmt.Sprintf("%06d", otp)
}

// =============================================================================
// BACKUP CODE VALIDATION
// =============================================================================

// ValidateBackupCode validates a backup code against stored hashes.
// Returns whether the code is valid and the updated hash list (with the used code removed).
// Backup codes are single-use: once validated, the hash is removed.
func ValidateBackupCode(code string, hashes []string) (bool, []string) {
	if code == "" || len(hashes) == 0 {
		return false, hashes
	}

	// Normalize the code
	code = strings.TrimSpace(strings.ToLower(code))

	// Hash the provided code
	codeHash := sha256.Sum256([]byte(code))
	codeHashStr := hex.EncodeToString(codeHash[:])

	// Search for matching hash
	for i, h := range hashes {
		if hmac.Equal([]byte(h), []byte(codeHashStr)) {
			// Remove the used code (single-use)
			updatedHashes := make([]string, 0, len(hashes)-1)
			updatedHashes = append(updatedHashes, hashes[:i]...)
			updatedHashes = append(updatedHashes, hashes[i+1:]...)
			return true, updatedHashes
		}
	}

	return false, hashes
}
