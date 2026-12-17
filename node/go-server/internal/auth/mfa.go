// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// MFA SERVICE TYPES
// =============================================================================

// MFAEnrollmentResponse is returned by BeginEnrollment. It contains everything
// the client needs to set up their authenticator app and store backup codes.
type MFAEnrollmentResponse struct {
	Secret      string   `json:"secret"`
	URI         string   `json:"uri"`
	BackupCodes []string `json:"backup_codes"`
}

// pendingEnrollment holds in-flight enrollment data awaiting TOTP confirmation.
type pendingEnrollment struct {
	secret           string
	backupCodeHashes []string
	backupCodes      []string
	createdAt        time.Time
}

// MFAService wraps the security package's MFA primitives into a higher-level
// enrollment, verification, and management API for the auth layer.
type MFAService struct {
	enrollment *security.MFAEnrollment
	store      *security.MFAStore
	userStore  *PersistableUserStore
	auditLog   *AuthAuditLogger
	rateLimit  *MFARateLimiter

	pendingMu   sync.Mutex
	pending     map[string]*pendingEnrollment // userID -> pending
	pendingTTL  time.Duration
}

// =============================================================================
// CONSTRUCTOR
// =============================================================================

// NewMFAService creates a new MFAService with the provided dependencies.
// The rate limiter is initialised with sensible defaults (5 attempts / 5 minutes).
func NewMFAService(mfaStore *security.MFAStore, userStore *PersistableUserStore, auditLog *AuthAuditLogger) *MFAService {
	return &MFAService{
		enrollment: security.NewMFAEnrollment(mfaStore),
		store:      mfaStore,
		userStore:  userStore,
		auditLog:   auditLog,
		rateLimit:  NewMFARateLimiter(5, 5*time.Minute),
		pending:    make(map[string]*pendingEnrollment),
		pendingTTL: 10 * time.Minute,
	}
}

// =============================================================================
// ENROLLMENT
// =============================================================================

// BeginEnrollment generates a TOTP key and backup codes for the user.
// The enrollment is NOT persisted until ConfirmEnrollment is called with a
// valid TOTP code, proving the user has configured their authenticator app.
// Pending enrollments expire after 10 minutes.
func (s *MFAService) BeginEnrollment(userID, email string) (*MFAEnrollmentResponse, error) {
	// Generate TOTP key.
	keyInfo, err := s.enrollment.GenerateTOTPKey(email)
	if err != nil {
		if s.auditLog != nil {
			s.auditLog.LogEvent(EventMFAEnrollStart, userID, "", "", false, map[string]string{
				"error": "key_generation_failed",
			})
		}
		return nil, fmt.Errorf("failed to generate TOTP key: %w", err)
	}

	// Generate 10 backup codes.
	codes, hashes, err := s.enrollment.GenerateBackupCodes(10)
	if err != nil {
		return nil, fmt.Errorf("failed to generate backup codes: %w", err)
	}

	// Store as pending (not yet persisted).
	s.pendingMu.Lock()
	s.pending[userID] = &pendingEnrollment{
		secret:           keyInfo.Secret,
		backupCodeHashes: hashes,
		backupCodes:      codes,
		createdAt:        time.Now(),
	}
	s.pendingMu.Unlock()

	if s.auditLog != nil {
		s.auditLog.LogEvent(EventMFAEnrollStart, userID, "", "", true, nil)
	}

	return &MFAEnrollmentResponse{
		Secret:      keyInfo.Secret,
		URI:         keyInfo.URI,
		BackupCodes: codes,
	}, nil
}

// ConfirmEnrollment validates a TOTP code against the pending enrollment secret.
// On success it persists the enrollment and sets user.MFAEnabled=true.
func (s *MFAService) ConfirmEnrollment(userID, totpCode string) error {
	s.pendingMu.Lock()
	pe, exists := s.pending[userID]
	if !exists {
		s.pendingMu.Unlock()
		return fmt.Errorf("no pending enrollment for user")
	}

	// Check expiry.
	if time.Since(pe.createdAt) > s.pendingTTL {
		delete(s.pending, userID)
		s.pendingMu.Unlock()
		return fmt.Errorf("pending enrollment expired")
	}
	s.pendingMu.Unlock()

	// Validate the TOTP code against the pending secret.
	if !security.ValidateTOTP(totpCode, pe.secret) {
		if s.auditLog != nil {
			s.auditLog.LogEvent(EventMFAEnrollComplete, userID, "", "", false, map[string]string{
				"reason": "invalid_code",
			})
		}
		return ErrInvalidMFACode
	}

	// Persist the enrollment via the security package.
	if err := s.enrollment.CompleteEnrollment(pe.secret, pe.backupCodeHashes); err != nil {
		return fmt.Errorf("failed to complete enrollment: %w", err)
	}

	// Mark user as MFA-enabled via the store's public API (avoids accessing
	// internal mutex/map directly — T-17 audit fix).
	if s.userStore != nil {
		if err := s.userStore.UpdateUser(userID, func(user *PersistableUser) {
			user.MFAEnabled = true
			user.UpdatedAt = time.Now()
		}); err != nil {
			log.Printf("MFA_ENROLL_USER_UPDATE_WARN | user=%s err=%v", userID, err)
		}
	}

	// Clean up pending state.
	s.pendingMu.Lock()
	delete(s.pending, userID)
	s.pendingMu.Unlock()

	if s.auditLog != nil {
		s.auditLog.LogEvent(EventMFAEnrollComplete, userID, "", "", true, nil)
	}

	return nil
}

// =============================================================================
// VERIFICATION
// =============================================================================

// VerifyTOTP validates a TOTP code (or backup code) for an enrolled user during login.
// Rate limiting is enforced before each attempt.
func (s *MFAService) VerifyTOTP(userID, code string) error {
	// Rate limit check.
	if !s.rateLimit.Allow(userID) {
		if s.auditLog != nil {
			s.auditLog.LogEvent(EventMFAVerifyFailure, userID, "", "", false, map[string]string{
				"reason": "rate_limited",
			})
		}
		return fmt.Errorf("MFA rate limit exceeded, try again later")
	}

	// Load enrolled MFA data.
	data, err := s.store.Load()
	if err != nil {
		return fmt.Errorf("MFA not enrolled: %w", err)
	}

	// Try TOTP first.
	if security.ValidateTOTP(code, data.TOTPSecret) {
		s.rateLimit.Reset(userID)

		// Update LastUsed — must persist to prevent TOTP replay after restart.
		data.LastUsed = time.Now()
		if err := s.store.Save(data); err != nil {
			return fmt.Errorf("failed to persist MFA verification state: %w", err)
		}

		if s.auditLog != nil {
			s.auditLog.LogEvent(EventMFAVerifySuccess, userID, "", "", true, map[string]string{
				"method": "totp",
			})
		}
		return nil
	}

	// Fall back to backup code.
	valid, updatedHashes := security.ValidateBackupCode(code, data.BackupCodeHashes)
	if valid {
		s.rateLimit.Reset(userID)

		data.BackupCodeHashes = updatedHashes
		data.LastUsed = time.Now()
		// Must persist backup code consumption to prevent reuse after restart.
		if err := s.store.Save(data); err != nil {
			return fmt.Errorf("failed to persist backup code consumption: %w", err)
		}

		if s.auditLog != nil {
			s.auditLog.LogEvent(EventMFABackupCodeUsed, userID, "", "", true, map[string]string{
				"remaining": fmt.Sprintf("%d", len(updatedHashes)),
			})
		}
		return nil
	}

	// Both failed: record the attempt.
	s.rateLimit.Record(userID)
	if s.auditLog != nil {
		s.auditLog.LogEvent(EventMFAVerifyFailure, userID, "", "", false, map[string]string{
			"reason": "invalid_code",
		})
	}

	return ErrInvalidMFACode
}

// =============================================================================
// MANAGEMENT
// =============================================================================

// DisableMFA disables MFA for a user after re-verifying their password.
func (s *MFAService) DisableMFA(userID, password string) error {
	// Verify the password.
	if s.userStore != nil {
		user, err := s.userStore.GetByID(userID)
		if err != nil {
			return ErrUserNotFound
		}
		if !VerifyPassword(password, user.PasswordHash) {
			return ErrInvalidCredentials
		}
	}

	// Delete the MFA store.
	if err := s.store.Delete(); err != nil {
		return fmt.Errorf("failed to delete MFA data: %w", err)
	}

	// Clear MFA flag on user via the store's public API (avoids accessing
	// internal mutex/map directly — T-17 audit fix).
	if s.userStore != nil {
		if err := s.userStore.UpdateUser(userID, func(user *PersistableUser) {
			user.MFAEnabled = false
			user.UpdatedAt = time.Now()
		}); err != nil {
			log.Printf("MFA_DISABLE_USER_UPDATE_WARN | user=%s err=%v", userID, err)
		}
	}

	if s.auditLog != nil {
		s.auditLog.LogEvent(EventMFADisable, userID, "", "", true, nil)
	}

	return nil
}

// GetBackupCodes returns the number of remaining backup codes for the user.
// It never returns the codes themselves.
func (s *MFAService) GetBackupCodes(userID string) (int, error) {
	data, err := s.store.Load()
	if err != nil {
		return 0, fmt.Errorf("MFA not enrolled: %w", err)
	}
	return len(data.BackupCodeHashes), nil
}

// RegenerateBackupCodes generates new backup codes after re-verifying the password.
// Returns the new plaintext codes (displayed once to the user). Old codes are invalidated.
func (s *MFAService) RegenerateBackupCodes(userID, password string) ([]string, error) {
	// Verify the password.
	if s.userStore != nil {
		user, err := s.userStore.GetByID(userID)
		if err != nil {
			return nil, ErrUserNotFound
		}
		if !VerifyPassword(password, user.PasswordHash) {
			return nil, ErrInvalidCredentials
		}
	}

	// Load current MFA data.
	data, err := s.store.Load()
	if err != nil {
		return nil, fmt.Errorf("MFA not enrolled: %w", err)
	}

	// Generate new codes.
	codes, hashes, err := s.enrollment.GenerateBackupCodes(10)
	if err != nil {
		return nil, fmt.Errorf("failed to generate backup codes: %w", err)
	}

	// Persist updated hashes.
	data.BackupCodeHashes = hashes
	if err := s.store.Save(data); err != nil {
		return nil, fmt.Errorf("failed to save new backup codes: %w", err)
	}

	return codes, nil
}

// =============================================================================
// TEST HELPERS
// =============================================================================

// SetPendingTTL overrides the pending enrollment TTL. Intended for testing only.
func (s *MFAService) SetPendingTTL(d time.Duration) {
	s.pendingTTL = d
}
