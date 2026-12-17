// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 PS-6: Access Agreements.
// Covers agreement lifecycle: creation, listing, signing, revocation,
// expiration checks, and statistics.
package security

import (
	"path/filepath"
	"testing"
	"time"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestAgreementManager creates an AgreementManager for testing that writes
// to a temporary directory instead of the user's home directory.
func newTestAgreementManager(t *testing.T) *AgreementManager {
	t.Helper()
	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "agreements.json")

	am := NewAgreementManager(
		WithAgreementStoragePath(storagePath),
	)
	return am
}

// =============================================================================
// TESTS: MANAGER CREATION AND LISTING
// =============================================================================

func TestNewAgreementManager(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	if am == nil {
		t.Fatal("NewAgreementManager returned nil")
	}

	// Verify default agreements are initialized
	agreements := am.ListAgreements()
	if len(agreements) < 4 {
		t.Fatalf("expected at least 4 default agreements (NDA, AUP, Security, PII), got %d", len(agreements))
	}

	// Verify the four expected agreement types exist
	found := map[AgreementType]bool{}
	for _, a := range agreements {
		found[a.Type] = true
	}

	for _, expected := range []AgreementType{AgreementTypeNDA, AgreementTypeAUP, AgreementTypeSecurity, AgreementTypePII} {
		if !found[expected] {
			t.Errorf("expected default agreement type %q not found", expected)
		}
	}
}

func TestGetRequiredAgreements(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	// Default agreements have empty RequiredFor, meaning required for all users
	required := am.GetRequiredAgreements("admin")
	if len(required) == 0 {
		t.Fatal("expected at least one required agreement for 'admin' user type")
	}

	// Every returned agreement should be active
	for _, a := range required {
		if !a.Active {
			t.Errorf("returned inactive agreement %q as required", a.ID)
		}
	}
}

// =============================================================================
// TESTS: GET AGREEMENT
// =============================================================================

func TestGetAgreement(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	t.Run("existing agreement", func(t *testing.T) {		t.Parallel()

		a, err := am.GetAgreement("nda")
		if err != nil {
			t.Fatalf("GetAgreement('nda') returned error: %v", err)
		}
		if a == nil {
			t.Fatal("GetAgreement('nda') returned nil agreement")
		}
		if a.Type != AgreementTypeNDA {
			t.Errorf("expected type %q, got %q", AgreementTypeNDA, a.Type)
		}
		if a.Version == "" {
			t.Error("expected non-empty version")
		}
	})

	t.Run("nonexistent agreement", func(t *testing.T) {		t.Parallel()

		_, err := am.GetAgreement("nonexistent")
		if err == nil {
			t.Fatal("expected error for nonexistent agreement, got nil")
		}
	})
}

// =============================================================================
// TESTS: SIGN, CHECK, AND REVOKE
// =============================================================================

func TestSignAndCheckAgreement(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	userID := "test-user-001"
	agreementID := "nda"

	// Before signing, should not be signed
	if am.HasSignedAgreement(userID, agreementID) {
		t.Fatal("HasSignedAgreement returned true before signing")
	}

	// Sign the agreement
	err := am.SignAgreement(userID, agreementID)
	if err != nil {
		t.Fatalf("SignAgreement failed: %v", err)
	}

	// After signing, should be signed
	if !am.HasSignedAgreement(userID, agreementID) {
		t.Fatal("HasSignedAgreement returned false after signing")
	}

	// Sign nonexistent agreement should fail
	err = am.SignAgreement(userID, "nonexistent-agreement")
	if err == nil {
		t.Fatal("expected error when signing nonexistent agreement")
	}
}

func TestRevokeAgreement(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	userID := "test-user-002"
	agreementID := "aup"

	// Sign first
	if err := am.SignAgreement(userID, agreementID); err != nil {
		t.Fatalf("SignAgreement failed: %v", err)
	}

	if !am.HasSignedAgreement(userID, agreementID) {
		t.Fatal("HasSignedAgreement returned false after signing")
	}

	// Revoke
	if err := am.RevokeAgreement(userID, agreementID, "policy violation"); err != nil {
		t.Fatalf("RevokeAgreement failed: %v", err)
	}

	// After revocation, should no longer be valid
	if am.HasSignedAgreement(userID, agreementID) {
		t.Fatal("HasSignedAgreement returned true after revocation")
	}

	// Revoking for a user with no agreements should fail
	err := am.RevokeAgreement("unknown-user", agreementID, "test")
	if err == nil {
		t.Fatal("expected error revoking for unknown user")
	}
}

// =============================================================================
// TESTS: VALIDITY, EXPIRATION, AND STATS
// =============================================================================

func TestCheckAgreementsValid(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)
	userID := "test-user-003"

	// Before signing anything, user should have missing agreements
	valid, missing := am.CheckAgreementsValid(userID)
	if valid {
		t.Fatal("expected agreements to be invalid before any signing")
	}
	if len(missing) == 0 {
		t.Fatal("expected missing agreements list to be non-empty")
	}

	// Sign all default agreements
	for _, id := range []string{"nda", "aup", "security", "pii"} {
		if err := am.SignAgreement(userID, id); err != nil {
			t.Fatalf("SignAgreement(%q) failed: %v", id, err)
		}
	}

	// Now all agreements should be valid
	valid, missing = am.CheckAgreementsValid(userID)
	if !valid {
		t.Fatalf("expected all agreements valid after signing, missing: %v", missing)
	}
	if len(missing) != 0 {
		t.Fatalf("expected no missing agreements, got: %v", missing)
	}
}

func TestGetExpiringAgreements(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)
	userID := "test-user-004"

	// Sign an agreement (expiration is 365 days by default)
	if err := am.SignAgreement(userID, "nda"); err != nil {
		t.Fatalf("SignAgreement failed: %v", err)
	}

	// Freshly signed agreement should NOT be expiring within 30 days
	expiring := am.GetExpiringAgreements(30)
	for _, ua := range expiring {
		if ua.UserID == userID && ua.AgreementID == "nda" {
			t.Fatal("freshly signed agreement should not appear in 30-day expiring list")
		}
	}
}

func TestGetAgreementStats(t *testing.T) {	t.Parallel()

	am := newTestAgreementManager(t)

	stats := am.GetAgreementStats()
	if stats == nil {
		t.Fatal("GetAgreementStats returned nil")
	}

	// Check that expected keys exist
	for _, key := range []string{"total_agreements", "total_users", "total_signed", "compliance_status"} {
		if _, ok := stats[key]; !ok {
			t.Errorf("expected key %q in stats map", key)
		}
	}

	// total_agreements should match number of default agreements
	if totalAgr, ok := stats["total_agreements"].(int); ok {
		if totalAgr < 4 {
			t.Errorf("expected at least 4 total agreements, got %d", totalAgr)
		}
	}
}

// =============================================================================
// TESTS: AGREEMENT STRUCT METHODS
// =============================================================================

func TestAgreementIsExpired(t *testing.T) {	t.Parallel()

	t.Run("no expiration", func(t *testing.T) {		t.Parallel()

		a := &Agreement{ExpiresAfter: 0}
		if a.IsExpired(time.Now().Add(-10 * 365 * 24 * time.Hour)) {
			t.Error("agreement with no expiration should never be expired")
		}
	})

	t.Run("recently signed", func(t *testing.T) {		t.Parallel()

		a := &Agreement{ExpiresAfter: 365 * 24 * time.Hour}
		if a.IsExpired(time.Now()) {
			t.Error("recently signed agreement should not be expired")
		}
	})

	t.Run("old signature", func(t *testing.T) {		t.Parallel()

		a := &Agreement{ExpiresAfter: 24 * time.Hour}
		signedAt := time.Now().Add(-48 * time.Hour) // 2 days ago, threshold is 1 day
		if !a.IsExpired(signedAt) {
			t.Error("agreement signed 2 days ago with 1-day expiry should be expired")
		}
	})
}

func TestAgreementRequiredForUserType(t *testing.T) {	t.Parallel()

	t.Run("empty RequiredFor means all users", func(t *testing.T) {		t.Parallel()

		a := &Agreement{RequiredFor: []string{}, Active: true}
		if !a.RequiredForUserType("admin") {
			t.Error("active agreement with empty RequiredFor should be required for all users")
		}
		if !a.RequiredForUserType("operator") {
			t.Error("active agreement with empty RequiredFor should be required for all users")
		}
	})

	t.Run("specific role required", func(t *testing.T) {		t.Parallel()

		a := &Agreement{RequiredFor: []string{"admin", "supervisor"}, Active: true}
		if !a.RequiredForUserType("admin") {
			t.Error("expected agreement to be required for 'admin'")
		}
		if a.RequiredForUserType("viewer") {
			t.Error("expected agreement NOT to be required for 'viewer'")
		}
	})

	t.Run("inactive agreement", func(t *testing.T) {		t.Parallel()

		a := &Agreement{RequiredFor: []string{}, Active: false}
		if a.RequiredForUserType("admin") {
			t.Error("inactive agreement should not be required for any user")
		}
	})
}
