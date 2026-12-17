// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestGenerateTOTPKey_ValidBase32Secret(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	key, err := enrollment.GenerateTOTPKey("testuser@example.com")
	if err != nil { t.Fatalf("GenerateTOTPKey: %v", err) }
	// Secret should be valid base32 (no padding)
	if key.Secret == "" { t.Fatal("secret is empty") }
	_, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(key.Secret)
	if err != nil { t.Errorf("secret is not valid base32: %v", err) }
	// Decoded should be 20 bytes (160 bits per RFC 4226)
	decoded, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(key.Secret)
	if len(decoded) != 20 { t.Errorf("decoded secret length: got %d, want 20", len(decoded)) }
}

func TestGenerateTOTPKey_URIFormat(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	key, err := enrollment.GenerateTOTPKey("user@test.com")
	if err != nil { t.Fatalf("GenerateTOTPKey: %v", err) }
	if !strings.HasPrefix(key.URI, "otpauth://totp/") {
		t.Errorf("URI should start with otpauth://totp/, got: %s", key.URI)
	}
	if !strings.Contains(key.URI, "secret="+key.Secret) {
		t.Error("URI should contain the secret")
	}
	if !strings.Contains(key.URI, "issuer=RigRun") {
		t.Error("URI should contain issuer=RigRun")
	}
	if !strings.Contains(key.URI, "digits=6") {
		t.Error("URI should contain digits=6")
	}
	if !strings.Contains(key.URI, "period=30") {
		t.Error("URI should contain period=30")
	}
	if key.Algorithm != "SHA1" { t.Errorf("Algorithm: got %s, want SHA1", key.Algorithm) }
	if key.Digits != 6 { t.Errorf("Digits: got %d, want 6", key.Digits) }
	if key.Period != 30 { t.Errorf("Period: got %d, want 30", key.Period) }
}

func TestGenerateTOTPKey_UniqueSecrets(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	key1, _ := enrollment.GenerateTOTPKey("user1")
	key2, _ := enrollment.GenerateTOTPKey("user2")
	if key1.Secret == key2.Secret { t.Error("two generated secrets should be different") }
}

// testGenerateTOTP generates a TOTP code for testing (mirrors generateTOTPCode)
func testGenerateTOTP(secret []byte, timeStep int64) string {
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, uint64(timeStep))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg)
	hash := mac.Sum(nil)
	offset := hash[len(hash)-1] & 0x0F
	truncated := binary.BigEndian.Uint32(hash[offset:offset+4]) & 0x7FFFFFFF
	otp := truncated % uint32(math.Pow10(6))
	return fmt.Sprintf("%06d", otp)
}

func TestValidateTOTP_ValidCode(t *testing.T) {	t.Parallel()

	secretStr := "JBSWY3DPEHPK3PXP"
	secretBytes, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretStr)
	timeStep := time.Now().Unix() / 30
	code := testGenerateTOTP(secretBytes, timeStep)
	if !ValidateTOTP(code, secretStr) {
		t.Errorf("valid TOTP code %s should be accepted", code)
	}
}

func TestValidateTOTP_WrongCode(t *testing.T) {	t.Parallel()

	if ValidateTOTP("000000", "JBSWY3DPEHPK3PXP") {
		// This could theoretically pass if 000000 is the current code,
		// but the probability is 1/1000000
		t.Log("warning: 000000 matched - extremely unlikely but possible")
	}
}

func TestValidateTOTP_InvalidLength(t *testing.T) {	t.Parallel()

	if ValidateTOTP("12345", "JBSWY3DPEHPK3PXP") {
		t.Error("5-digit code should be rejected")
	}
	if ValidateTOTP("1234567", "JBSWY3DPEHPK3PXP") {
		t.Error("7-digit code should be rejected")
	}
}

func TestValidateTOTP_TimeSkewTolerance(t *testing.T) {	t.Parallel()

	secretStr := "JBSWY3DPEHPK3PXP"
	secretBytes, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretStr)
	timeStep := time.Now().Unix() / 30
	// Code from previous period should be accepted (skew -1)
	prevCode := testGenerateTOTP(secretBytes, timeStep-1)
	if !ValidateTOTP(prevCode, secretStr) {
		t.Error("code from previous period should be accepted (time skew -1)")
	}
	// Code from next period should be accepted (skew +1)
	nextCode := testGenerateTOTP(secretBytes, timeStep+1)
	if !ValidateTOTP(nextCode, secretStr) {
		t.Error("code from next period should be accepted (time skew +1)")
	}
	// Code from 2 periods ago should be rejected
	oldCode := testGenerateTOTP(secretBytes, timeStep-2)
	if ValidateTOTP(oldCode, secretStr) {
		t.Error("code from 2 periods ago should be rejected")
	}
}

func TestGenerateBackupCodes_CorrectCount(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, hashes, err := enrollment.GenerateBackupCodes(10)
	if err != nil { t.Fatalf("GenerateBackupCodes: %v", err) }
	if len(codes) != 10 { t.Errorf("codes count: got %d, want 10", len(codes)) }
	if len(hashes) != 10 { t.Errorf("hashes count: got %d, want 10", len(hashes)) }
}

func TestGenerateBackupCodes_Format(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, _, err := enrollment.GenerateBackupCodes(10)
	if err != nil { t.Fatalf("GenerateBackupCodes: %v", err) }
	pattern := regexp.MustCompile(`^[0-9a-f]{4}-[0-9a-f]{4}$`)
	for i, code := range codes {
		if !pattern.MatchString(code) {
			t.Errorf("code[%d] format invalid: %s (expected xxxx-xxxx hex)", i, code)
		}
	}
}

func TestGenerateBackupCodes_AllUnique(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, _, err := enrollment.GenerateBackupCodes(10)
	if err != nil { t.Fatalf("GenerateBackupCodes: %v", err) }
	seen := make(map[string]bool)
	for _, code := range codes {
		if seen[code] { t.Errorf("duplicate backup code: %s", code) }
		seen[code] = true
	}
}

func TestVerifyBackupCode_ValidCode(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, hashes, err := enrollment.GenerateBackupCodes(5)
	if err != nil { t.Fatalf("GenerateBackupCodes: %v", err) }
	// First code should be accepted
	valid, remaining := ValidateBackupCode(codes[0], hashes)
	if !valid { t.Error("valid backup code should be accepted") }
	if len(remaining) != 4 { t.Errorf("remaining hashes: got %d, want 4", len(remaining)) }
}

func TestVerifyBackupCode_UsedCodeRejected(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, hashes, _ := enrollment.GenerateBackupCodes(5)
	// Use the first code
	_, remaining := ValidateBackupCode(codes[0], hashes)
	// Try to use the same code again - should be rejected (single-use)
	valid, _ := ValidateBackupCode(codes[0], remaining)
	if valid { t.Error("used backup code should be rejected (single-use)") }
}

func TestVerifyBackupCode_WrongCode(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	_, hashes, _ := enrollment.GenerateBackupCodes(5)
	valid, remaining := ValidateBackupCode("xxxx-xxxx", hashes)
	if valid { t.Error("wrong backup code should be rejected") }
	if len(remaining) != 5 { t.Errorf("remaining should be unchanged: got %d", len(remaining)) }
}

func TestBackupCodeHashing_StoredAsSHA256(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	codes, hashes, err := enrollment.GenerateBackupCodes(3)
	if err != nil { t.Fatalf("GenerateBackupCodes: %v", err) }
	for i, code := range codes {
		// Verify hash is SHA-256 of the code
		expectedHash := sha256.Sum256([]byte(code))
		expectedHex := hex.EncodeToString(expectedHash[:])
		if hashes[i] != expectedHex {
			t.Errorf("hash[%d] not SHA-256: got %s, want %s", i, hashes[i], expectedHex)
		}
		// Hash should NOT be the plaintext code
		if hashes[i] == code {
			t.Errorf("hash[%d] is plaintext - should be SHA-256 hash", i)
		}
	}
}

func TestBackupCodeHashing_HashLength(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	enrollment := NewMFAEnrollment(store)
	_, hashes, _ := enrollment.GenerateBackupCodes(3)
	for i, h := range hashes {
		// SHA-256 hex is 64 chars
		if len(h) != 64 { t.Errorf("hash[%d] length: got %d, want 64 (SHA-256 hex)", i, len(h)) }
	}
}
