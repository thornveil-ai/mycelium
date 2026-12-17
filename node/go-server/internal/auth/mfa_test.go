// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// generateValidTOTP produces a valid 6-digit TOTP code for the given base32 secret.
// This duplicates the TOTP algorithm so tests can generate codes without an
// external authenticator app.
func generateValidTOTP(secret string) string {
	secretBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		panic("invalid base32 secret in test: " + err.Error())
	}
	timeStep := time.Now().Unix() / 30
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, uint64(timeStep))

	mac := hmac.New(sha1.New, secretBytes)
	mac.Write(msg)
	hash := mac.Sum(nil)

	offset := hash[len(hash)-1] & 0x0F
	truncated := binary.BigEndian.Uint32(hash[offset:offset+4]) & 0x7FFFFFFF
	otp := truncated % uint32(math.Pow10(6))

	return fmt.Sprintf("%06d", otp)
}

// newTestMFAService creates an MFAService backed by temp directories, suitable for tests.
// It also creates a test user with the given password.
func newTestMFAService(t *testing.T, userID, email, password string) *MFAService {
	t.Helper()

	tmpDir := t.TempDir()

	// Create MFA store with a random key.
	encKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, encKey); err != nil {
		t.Fatalf("failed to generate enc key: %v", err)
	}
	storePath := filepath.Join(tmpDir, "mfa_store.enc")
	mfaStore := security.NewMFAStore(storePath, encKey)

	// Create user store (in-memory, no persistence path).
	userStore, err := NewPersistableUserStore("")
	if err != nil {
		t.Fatalf("failed to create user store: %v", err)
	}

	// Directly insert a test user with a pre-hashed password.
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatalf("failed to hash password: %v", err)
	}
	now := time.Now()
	userStore.mu.Lock()
	userStore.users[userID] = &PersistableUser{
		ID:           userID,
		Email:        email,
		PasswordHash: hash,
		Role:         "user",
		MFAEnabled:   false,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	userStore.emailIndex[email] = userID
	userStore.mu.Unlock()

	// Create audit logger writing to a discard logger.
	auditLog := NewAuthAuditLogger(log.New(os.Stderr, "", 0))

	return NewMFAService(mfaStore, userStore, auditLog)
}

// =============================================================================
// TESTS
// =============================================================================

func TestMFAEnrollmentFlow(t *testing.T) {	t.Parallel()

	userID := "user_test_enroll"
	email := "enroll@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Step 1: Begin enrollment.
	resp, err := svc.BeginEnrollment(userID, email)
	if err != nil {
		t.Fatalf("BeginEnrollment failed: %v", err)
	}
	if resp.Secret == "" {
		t.Fatal("expected non-empty secret")
	}
	if resp.URI == "" {
		t.Fatal("expected non-empty URI")
	}
	if len(resp.BackupCodes) != 10 {
		t.Fatalf("expected 10 backup codes, got %d", len(resp.BackupCodes))
	}

	// Step 2: Confirm with a valid TOTP code.
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}

	// Step 3: User should now be MFA-enabled.
	user, _ := svc.userStore.GetByID(userID)
	if !user.MFAEnabled {
		t.Fatal("expected user.MFAEnabled to be true after enrollment")
	}

	// MFA store should report enrolled.
	if !svc.store.IsEnrolled() {
		t.Fatal("expected MFA store to report enrolled")
	}
}

func TestMFAEnrollmentInvalidCode(t *testing.T) {	t.Parallel()

	userID := "user_test_invalid"
	email := "invalid@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Begin enrollment.
	_, err := svc.BeginEnrollment(userID, email)
	if err != nil {
		t.Fatalf("BeginEnrollment failed: %v", err)
	}

	// Confirm with an invalid code.
	err = svc.ConfirmEnrollment(userID, "000000")
	if err == nil {
		t.Fatal("expected error for invalid TOTP code")
	}

	// User should NOT be MFA-enabled.
	user, _ := svc.userStore.GetByID(userID)
	if user.MFAEnabled {
		t.Fatal("expected user.MFAEnabled to be false after failed enrollment")
	}
}

func TestMFAVerifyValidCode(t *testing.T) {	t.Parallel()

	userID := "user_test_verify"
	email := "verify@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Enroll.
	resp, _ := svc.BeginEnrollment(userID, email)
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}

	// Verify with a valid TOTP code.
	freshCode := generateValidTOTP(resp.Secret)
	if err := svc.VerifyTOTP(userID, freshCode); err != nil {
		t.Fatalf("VerifyTOTP failed: %v", err)
	}
}

func TestMFAVerifyInvalidCode(t *testing.T) {	t.Parallel()

	userID := "user_test_verify_bad"
	email := "verifybad@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Enroll.
	resp, _ := svc.BeginEnrollment(userID, email)
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}

	// Verify with an invalid code.
	err := svc.VerifyTOTP(userID, "999999")
	if err == nil {
		t.Fatal("expected error for invalid TOTP code")
	}
}

func TestMFAVerifyBackupCode(t *testing.T) {	t.Parallel()

	userID := "user_test_backup"
	email := "backup@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Enroll.
	resp, _ := svc.BeginEnrollment(userID, email)
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}

	// Get initial backup code count.
	initialCount, err := svc.GetBackupCodes(userID)
	if err != nil {
		t.Fatalf("GetBackupCodes failed: %v", err)
	}
	if initialCount != 10 {
		t.Fatalf("expected 10 backup codes, got %d", initialCount)
	}

	// Verify with a backup code (TOTP will fail, falls through to backup).
	backupCode := resp.BackupCodes[0]
	if err := svc.VerifyTOTP(userID, backupCode); err != nil {
		t.Fatalf("VerifyTOTP with backup code failed: %v", err)
	}

	// Backup code count should be decremented.
	newCount, err := svc.GetBackupCodes(userID)
	if err != nil {
		t.Fatalf("GetBackupCodes failed: %v", err)
	}
	if newCount != initialCount-1 {
		t.Fatalf("expected %d backup codes after use, got %d", initialCount-1, newCount)
	}

	// Same backup code should NOT work again (single-use).
	err = svc.VerifyTOTP(userID, backupCode)
	if err == nil {
		t.Fatal("expected error when reusing backup code")
	}
}

func TestMFADisable(t *testing.T) {	t.Parallel()

	userID := "user_test_disable"
	email := "disable@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Enroll.
	resp, _ := svc.BeginEnrollment(userID, email)
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}

	// Disable MFA with correct password.
	if err := svc.DisableMFA(userID, password); err != nil {
		t.Fatalf("DisableMFA failed: %v", err)
	}

	// User should no longer be MFA-enabled.
	user, _ := svc.userStore.GetByID(userID)
	if user.MFAEnabled {
		t.Fatal("expected user.MFAEnabled to be false after disable")
	}

	// Store should no longer report enrolled.
	if svc.store.IsEnrolled() {
		t.Fatal("expected MFA store to report not enrolled")
	}
}

func TestMFARegenerateBackupCodes(t *testing.T) {	t.Parallel()

	userID := "user_test_regen"
	email := "regen@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Enroll.
	resp, _ := svc.BeginEnrollment(userID, email)
	code := generateValidTOTP(resp.Secret)
	if err := svc.ConfirmEnrollment(userID, code); err != nil {
		t.Fatalf("ConfirmEnrollment failed: %v", err)
	}
	oldBackupCode := resp.BackupCodes[0]

	// Regenerate backup codes.
	newCodes, err := svc.RegenerateBackupCodes(userID, password)
	if err != nil {
		t.Fatalf("RegenerateBackupCodes failed: %v", err)
	}
	if len(newCodes) != 10 {
		t.Fatalf("expected 10 new backup codes, got %d", len(newCodes))
	}

	// Old backup code should no longer work.
	err = svc.VerifyTOTP(userID, oldBackupCode)
	if err == nil {
		t.Fatal("expected old backup code to be invalid after regeneration")
	}

	// New backup code should work.
	if err := svc.VerifyTOTP(userID, newCodes[0]); err != nil {
		t.Fatalf("new backup code should be valid: %v", err)
	}
}

func TestMFAPendingEnrollmentExpiry(t *testing.T) {	t.Parallel()

	userID := "user_test_expiry"
	email := "expiry@test.com"
	password := "Test!Passw0rd99"
	svc := newTestMFAService(t, userID, email, password)

	// Set a very short TTL for testing.
	svc.SetPendingTTL(1 * time.Millisecond)

	// Begin enrollment.
	resp, err := svc.BeginEnrollment(userID, email)
	if err != nil {
		t.Fatalf("BeginEnrollment failed: %v", err)
	}

	// Wait for the pending enrollment to expire.
	time.Sleep(10 * time.Millisecond)

	// Confirm should fail due to expiry.
	code := generateValidTOTP(resp.Secret)
	err = svc.ConfirmEnrollment(userID, code)
	if err == nil {
		t.Fatal("expected error for expired pending enrollment")
	}

	// User should NOT be MFA-enabled.
	user, _ := svc.userStore.GetByID(userID)
	if user.MFAEnabled {
		t.Fatal("expected user.MFAEnabled to be false after expired enrollment")
	}
}
