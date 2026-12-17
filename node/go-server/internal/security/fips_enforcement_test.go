// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/tls"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// =============================================================================
// IsFIPSMode / SetFIPSMode TESTS
// =============================================================================

func TestIsFIPSMode_ReturnsBool(t *testing.T) {	t.Parallel()

	// IsFIPSMode should return a bool without panicking.
	got := IsFIPSMode()
	// We cannot predict the value, but it must be a bool (type enforced by compiler).
	t.Logf("IsFIPSMode() = %v", got)
}

func TestSetFIPSMode_Disable(t *testing.T) {	t.Parallel()

	original := IsFIPSMode()
	defer SetFIPSMode(original)

	// Disabling FIPS should always succeed.
	err := SetFIPSMode(false)
	if err != nil {
		t.Errorf("SetFIPSMode(false) returned unexpected error: %v", err)
	}
	if IsFIPSMode() {
		t.Error("IsFIPSMode() should return false after SetFIPSMode(false)")
	}
}

func TestSetFIPSMode_EnableWithoutBoringCrypto(t *testing.T) {	t.Parallel()

	// On standard builds (no boringcrypto), enabling FIPS should return error.
	if IsFIPSAvailable() {
		t.Skip("BoringCrypto is available; skipping non-boring test")
	}
	original := IsFIPSMode()
	defer SetFIPSMode(original)

	err := SetFIPSMode(true)
	if err == nil {
		t.Error("SetFIPSMode(true) should return error when BoringCrypto is not available")
	}
	if err != nil && !strings.Contains(err.Error(), "BoringCrypto") {
		t.Errorf("Error should mention BoringCrypto, got: %v", err)
	}
}

// =============================================================================
// IsFIPSAvailable TESTS
// =============================================================================

func TestIsFIPSAvailable_ReturnsBool(t *testing.T) {	t.Parallel()

	available := IsFIPSAvailable()
	t.Logf("IsFIPSAvailable() = %v", available)
	// On standard builds, should be false.
	if !isBoringCryptoEnabled() && available {
		t.Error("IsFIPSAvailable() should be false when BoringCrypto is not enabled")
	}
}

// =============================================================================
// GetSupportedAlgorithms TESTS
// =============================================================================

func TestGetSupportedAlgorithms_NonEmpty(t *testing.T) {	t.Parallel()

	algs := GetSupportedAlgorithms()
	if len(algs) == 0 {
		t.Fatal("GetSupportedAlgorithms() returned empty list")
	}
	// Should contain both FIPS and non-FIPS algorithms
	fipsCount := 0
	nonFIPSCount := 0
	for _, a := range algs {
		if a.FIPSApproved {
			fipsCount++
		} else {
			nonFIPSCount++
		}
	}
	if fipsCount == 0 {
		t.Error("Should contain FIPS-approved algorithms")
	}
	if nonFIPSCount == 0 {
		t.Error("Should contain non-FIPS algorithms (deprecated list)")
	}
}

// =============================================================================
// GetFIPSApprovedAlgorithms TESTS
// =============================================================================

func TestGetFIPSApprovedAlgorithms_SubsetOfSupported(t *testing.T) {	t.Parallel()

	approved := GetFIPSApprovedAlgorithms()
	all := GetSupportedAlgorithms()

	if len(approved) == 0 {
		t.Fatal("GetFIPSApprovedAlgorithms() returned empty list")
	}
	if len(approved) >= len(all) {
		t.Errorf("FIPS-approved (%d) should be a strict subset of all supported (%d)",
			len(approved), len(all))
	}
	// Every approved algorithm should be marked FIPSApproved=true
	for _, a := range approved {
		if !a.FIPSApproved {
			t.Errorf("Algorithm %q in FIPS-approved list has FIPSApproved=false", a.Name)
		}
	}
}

// =============================================================================
// IsAlgorithmFIPSApproved TESTS
// =============================================================================

func TestIsAlgorithmFIPSApproved_AES256GCM(t *testing.T) {	t.Parallel()

	if !IsAlgorithmFIPSApproved("AES-256-GCM") {
		t.Error("AES-256-GCM should be FIPS-approved")
	}
}

func TestIsAlgorithmFIPSApproved_DES(t *testing.T) {	t.Parallel()

	if IsAlgorithmFIPSApproved("DES") {
		t.Error("DES should NOT be FIPS-approved")
	}
}

func TestIsAlgorithmFIPSApproved_CaseInsensitive(t *testing.T) {	t.Parallel()

	if !IsAlgorithmFIPSApproved("aes-256-gcm") {
		t.Error("IsAlgorithmFIPSApproved should be case-insensitive")
	}
}

// =============================================================================
// GetCryptoStatus TESTS
// =============================================================================

func TestGetCryptoStatus_NonNil(t *testing.T) {	t.Parallel()

	status := GetCryptoStatus()
	if status == nil {
		t.Fatal("GetCryptoStatus() returned nil")
	}
	if status.Platform == "" {
		t.Error("CryptoStatus.Platform should not be empty")
	}
	if status.GoVersion == "" {
		t.Error("CryptoStatus.GoVersion should not be empty")
	}
	if len(status.Algorithms) == 0 {
		t.Error("CryptoStatus.Algorithms should not be empty")
	}
}

// =============================================================================
// VerifyFIPSCompliance TESTS
// =============================================================================

func TestVerifyFIPSCompliance_NonNil(t *testing.T) {	t.Parallel()

	result := VerifyFIPSCompliance()
	if result == nil {
		t.Fatal("VerifyFIPSCompliance() returned nil")
	}
	// On a non-FIPS system with FIPS mode disabled, should still return a valid result
	if result.Issues == nil {
		t.Error("Issues slice should be initialized (not nil)")
	}
	if result.Warnings == nil {
		t.Error("Warnings slice should be initialized (not nil)")
	}
}

func TestVerifyFIPSCompliance_WarnsWhenDisabled(t *testing.T) {	t.Parallel()

	original := IsFIPSMode()
	defer SetFIPSMode(original)

	SetFIPSMode(false)
	result := VerifyFIPSCompliance()

	found := false
	for _, w := range result.Warnings {
		if strings.Contains(w, "FIPS mode is not enabled") {
			found = true
			break
		}
	}
	if !found {
		t.Error("Should warn when FIPS mode is not enabled")
	}
}

// =============================================================================
// GetSecureTLSConfig TESTS
// =============================================================================

func TestGetSecureTLSConfig_MinTLS12(t *testing.T) {	t.Parallel()

	cfg := GetSecureTLSConfig()
	if cfg == nil {
		t.Fatal("GetSecureTLSConfig() returned nil")
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = 0x%04x, want 0x%04x (TLS 1.2)", cfg.MinVersion, tls.VersionTLS12)
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		t.Error("TLS minimum version must be at least TLS 1.2 for FIPS compliance")
	}
}

func TestGetSecureTLSConfig_HasCipherSuites(t *testing.T) {	t.Parallel()

	cfg := GetSecureTLSConfig()
	if len(cfg.CipherSuites) == 0 {
		t.Error("CipherSuites should not be empty")
	}
}

func TestGetSecureTLSConfig_HasCurvePreferences(t *testing.T) {	t.Parallel()

	cfg := GetSecureTLSConfig()
	if len(cfg.CurvePreferences) == 0 {
		t.Error("CurvePreferences should not be empty")
	}
	// P-384 should be preferred (first in list)
	if cfg.CurvePreferences[0] != tls.CurveP384 {
		t.Error("P-384 should be the first (preferred) curve")
	}
}

// =============================================================================
// VerifyFIPSRuntime TESTS
// =============================================================================

// TestVerifyFIPSRuntime_RequiredButUnavailable verifies that requiring FIPS
// on a standard (non-BoringCrypto) build returns an error.
func TestVerifyFIPSRuntime_RequiredButUnavailable(t *testing.T) {	t.Parallel()

	// On standard builds, BoringCrypto is not available
	if isBoringCryptoEnabled() {
		t.Skip("BoringCrypto is enabled in this build — test only applies to standard builds")
	}
	err := VerifyFIPSRuntime(true)
	assert.Error(t, err, "FIPS required on non-boring build must error")
	assert.Contains(t, err.Error(), "BoringCrypto")
}

// TestVerifyFIPSRuntime_NotRequired verifies that not requiring FIPS succeeds
// regardless of BoringCrypto availability.
func TestVerifyFIPSRuntime_NotRequired(t *testing.T) {	t.Parallel()

	err := VerifyFIPSRuntime(false)
	assert.NoError(t, err, "FIPS not required must succeed")
}

// TestSelfTestAES256GCM verifies the AES self-test passes on any build.
func TestSelfTestAES256GCM(t *testing.T) {	t.Parallel()

	err := selfTestAES256GCM()
	assert.NoError(t, err, "AES-256-GCM self-test must pass")
}

// TestIsFIPSAvailable_Enforcement verifies the function returns a valid boolean.
func TestIsFIPSAvailable_Enforcement(t *testing.T) {	t.Parallel()

	result := IsFIPSAvailable()
	// Just verify it returns without panic — actual value depends on build
	assert.IsType(t, true, result)
}
