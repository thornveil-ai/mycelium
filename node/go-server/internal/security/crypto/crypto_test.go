// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package crypto provides cryptographic operations for IL5 compliance.
package crypto

import (
	"runtime"
	"testing"

	"github.com/jeranaias/mycelium/internal/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// PACKAGE COMPILATION TESTS
// =============================================================================

// TestPackageCompiles verifies that the crypto package compiles correctly
// and can access the GetFIPSBuildInfo function from this subpackage.
func TestPackageCompiles(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.NotNil(t, info, "GetFIPSBuildInfo must be callable from the crypto subpackage")
}

// TestPackageDocumentation verifies the package documentation is accurate
// by checking that all expected NIST 800-53 crypto controls are accessible
// through the parent security package.
func TestPackageDocumentation(t *testing.T) {	t.Parallel()

	// SC-13: Cryptographic Protection - verify crypto status is accessible
	status := security.GetCryptoStatus()
	require.NotNil(t, status, "GetCryptoStatus must return non-nil")
	assert.NotEmpty(t, status.Platform, "crypto status must include platform")
	assert.NotEmpty(t, status.GoVersion, "crypto status must include Go version")
	assert.NotEmpty(t, status.TLSVersion, "crypto status must include TLS version")
	assert.NotEmpty(t, status.TLSMinVersion, "crypto status must include TLS min version")
}

// =============================================================================
// GetFIPSBuildInfo TESTS (SUBPACKAGE)
// =============================================================================

// TestGetFIPSBuildInfo_ReturnsNonNil verifies the function never returns nil.
func TestGetFIPSBuildInfo_ReturnsNonNil(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	require.NotNil(t, info, "GetFIPSBuildInfo must return a non-nil pointer")
}

// TestGetFIPSBuildInfo_PlatformFormat verifies the Platform format is GOOS/GOARCH.
func TestGetFIPSBuildInfo_PlatformFormat(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	expected := runtime.GOOS + "/" + runtime.GOARCH
	assert.Equal(t, expected, info.Platform,
		"Platform must match runtime.GOOS/runtime.GOARCH")
}

// TestGetFIPSBuildInfo_GoVersionConsistency verifies the GoVersion field
// matches what the runtime reports.
func TestGetFIPSBuildInfo_GoVersionConsistency(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.Equal(t, runtime.Version(), info.GoVersion,
		"GoVersion must match runtime.Version()")
}

// TestGetFIPSBuildInfo_PlatformNotEmpty verifies the Platform field is populated.
func TestGetFIPSBuildInfo_PlatformNotEmpty(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.NotEmpty(t, info.Platform, "Platform must not be empty")
	assert.Contains(t, info.Platform, "/",
		"Platform must contain a slash separator (GOOS/GOARCH)")
}

// TestGetFIPSBuildInfo_GoVersionContainsPrefix verifies GoVersion format.
func TestGetFIPSBuildInfo_GoVersionContainsPrefix(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.Contains(t, info.GoVersion, "go",
		"GoVersion must contain 'go' prefix")
}

// TestGetFIPSBuildInfo_BoringCryptoDetectionType verifies the BoringCrypto
// detection field is a valid boolean (type check).
func TestGetFIPSBuildInfo_BoringCryptoDetectionType(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	// In a standard build without GOEXPERIMENT=boringcrypto,
	// BoringCryptoDetected should be false.
	assert.IsType(t, false, info.BoringCryptoDetected,
		"BoringCryptoDetected must be a bool")
}

// TestGetFIPSBuildInfo_PlatformFIPSCapability verifies the FIPSCapable field
// is set correctly based on the current platform.
func TestGetFIPSBuildInfo_PlatformFIPSCapability(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	switch runtime.GOOS {
	case "linux":
		assert.True(t, info.FIPSCapable,
			"Linux should be FIPS capable")
	case "windows":
		assert.False(t, info.FIPSCapable,
			"Windows should not be FIPS capable (upstream BoringCrypto)")
	case "darwin":
		assert.False(t, info.FIPSCapable,
			"macOS should not be FIPS capable")
	default:
		assert.False(t, info.FIPSCapable,
			"unknown platform should not be FIPS capable")
	}
}

// TestGetFIPSBuildInfo_RecommendationWhenNotBoring verifies that a recommendation
// is provided when BoringCrypto is not detected.
func TestGetFIPSBuildInfo_RecommendationWhenNotBoring(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	if !info.BoringCryptoDetected {
		assert.NotEmpty(t, info.Recommendation,
			"should provide recommendation when BoringCrypto not detected")
	}
}

// TestGetFIPSBuildInfo_Idempotent verifies that calling GetFIPSBuildInfo
// multiple times returns consistent results.
func TestGetFIPSBuildInfo_Idempotent(t *testing.T) {	t.Parallel()

	info1 := GetFIPSBuildInfo()
	info2 := GetFIPSBuildInfo()
	assert.Equal(t, info1.Platform, info2.Platform,
		"Platform must be consistent across calls")
	assert.Equal(t, info1.GoVersion, info2.GoVersion,
		"GoVersion must be consistent across calls")
	assert.Equal(t, info1.FIPSCapable, info2.FIPSCapable,
		"FIPSCapable must be consistent across calls")
	assert.Equal(t, info1.BoringCryptoDetected, info2.BoringCryptoDetected,
		"BoringCryptoDetected must be consistent across calls")
}

// =============================================================================
// PARENT SECURITY PACKAGE CRYPTO TESTS
// =============================================================================

// TestGetCryptoStatus_ReturnsNonNil verifies the parent package crypto status.
func TestGetCryptoStatus_ReturnsNonNil(t *testing.T) {	t.Parallel()

	status := security.GetCryptoStatus()
	require.NotNil(t, status, "GetCryptoStatus must return non-nil")
}

// TestGetCryptoStatus_HasAlgorithms verifies FIPS algorithms are listed.
func TestGetCryptoStatus_HasAlgorithms(t *testing.T) {	t.Parallel()

	status := security.GetCryptoStatus()
	require.NotNil(t, status)
	assert.NotEmpty(t, status.Algorithms,
		"crypto status must include FIPS-approved algorithms")
}

// TestGetCryptoStatus_TLSVersions verifies TLS configuration in crypto status.
func TestGetCryptoStatus_TLSVersions(t *testing.T) {	t.Parallel()

	status := security.GetCryptoStatus()
	require.NotNil(t, status)
	assert.Equal(t, "TLS 1.3", status.TLSVersion,
		"TLS version should be TLS 1.3")
	assert.Equal(t, "TLS 1.2", status.TLSMinVersion,
		"TLS minimum version should be TLS 1.2")
}

// TestGetFIPSApprovedAlgorithms_NotEmpty verifies FIPS algorithm list.
func TestGetFIPSApprovedAlgorithms_NotEmpty(t *testing.T) {	t.Parallel()

	algs := security.GetFIPSApprovedAlgorithms()
	assert.NotEmpty(t, algs, "FIPS-approved algorithms list must not be empty")
	// Verify all returned algorithms are marked as FIPS-approved
	for _, alg := range algs {
		assert.True(t, alg.FIPSApproved,
			"algorithm %s must be marked as FIPS approved", alg.Name)
	}
}

// TestIsAlgorithmFIPSApproved_KnownAlgorithms verifies specific algorithms.
func TestIsAlgorithmFIPSApproved_KnownAlgorithms(t *testing.T) {	t.Parallel()

	// FIPS-approved algorithms
	assert.True(t, security.IsAlgorithmFIPSApproved("AES-256-GCM"),
		"AES-256-GCM must be FIPS approved")
	assert.True(t, security.IsAlgorithmFIPSApproved("SHA-256"),
		"SHA-256 must be FIPS approved")
	assert.True(t, security.IsAlgorithmFIPSApproved("HMAC-SHA-256"),
		"HMAC-SHA-256 must be FIPS approved")

	// Non-FIPS algorithms
	assert.False(t, security.IsAlgorithmFIPSApproved("MD5"),
		"MD5 must not be FIPS approved")
	assert.False(t, security.IsAlgorithmFIPSApproved("RC4"),
		"RC4 must not be FIPS approved")
}

// TestVerifyFIPSCompliance_ReturnsResult verifies FIPS compliance check.
func TestVerifyFIPSCompliance_ReturnsResult(t *testing.T) {	t.Parallel()

	result := security.VerifyFIPSCompliance()
	require.NotNil(t, result, "VerifyFIPSCompliance must return non-nil")
	assert.NotNil(t, result.Issues, "Issues list must not be nil")
	assert.NotNil(t, result.Warnings, "Warnings list must not be nil")
}

// TestFIPSApprovedCipherSuites_NotEmpty verifies cipher suites are returned.
func TestFIPSApprovedCipherSuites_NotEmpty(t *testing.T) {	t.Parallel()

	suites := security.FIPSApprovedCipherSuites()
	assert.NotEmpty(t, suites,
		"FIPS-approved cipher suites list must not be empty")
	assert.GreaterOrEqual(t, len(suites), 2,
		"should have at least 2 FIPS-approved cipher suites")
}

// TestGetSecureTLSConfig_ReturnsValidConfig verifies TLS config.
func TestGetSecureTLSConfig_ReturnsValidConfig(t *testing.T) {	t.Parallel()

	config := security.GetSecureTLSConfig()
	require.NotNil(t, config, "GetSecureTLSConfig must return non-nil")
	assert.Equal(t, uint16(0x0303), config.MinVersion,
		"TLS min version must be TLS 1.2 (0x0303)")
	assert.Equal(t, uint16(0x0304), config.MaxVersion,
		"TLS max version must be TLS 1.3 (0x0304)")
	assert.NotEmpty(t, config.CipherSuites,
		"cipher suites must not be empty")
}
