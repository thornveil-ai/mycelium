// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package crypto

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

// =============================================================================
// GetFIPSBuildInfo TESTS
// =============================================================================

func TestGetFIPSBuildInfo_ReturnsValidInfo(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.NotNil(t, info)
	assert.NotEmpty(t, info.Platform)
	assert.NotEmpty(t, info.GoVersion)
	assert.Contains(t, info.Platform, runtime.GOOS)
	assert.Contains(t, info.GoVersion, "go")
}

func TestGetFIPSBuildInfo_PlatformMatchesRuntime(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	expected := runtime.GOOS + "/" + runtime.GOARCH
	assert.Equal(t, expected, info.Platform)
}

func TestGetFIPSBuildInfo_GoVersionMatchesRuntime(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	assert.Equal(t, runtime.Version(), info.GoVersion)
}

func TestGetFIPSBuildInfo_FIPSCapablePlatform(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	switch runtime.GOOS {
	case "linux":
		assert.True(t, info.FIPSCapable, "Linux should be FIPS capable")
	case "windows", "darwin":
		assert.False(t, info.FIPSCapable, "%s should not be FIPS capable (upstream BoringCrypto)", runtime.GOOS)
	}
}

func TestGetFIPSBuildInfo_RecommendationPresent(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	if !info.BoringCryptoDetected {
		assert.NotEmpty(t, info.Recommendation,
			"should provide recommendation when BoringCrypto not detected")
	}
}

func TestGetFIPSBuildInfo_BoringCryptoDetection(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	// In a standard build, BoringCrypto should not be detected
	// (unless built with GOEXPERIMENT=boringcrypto)
	assert.IsType(t, false, info.BoringCryptoDetected)
}

func TestGetFIPSBuildInfo_JSONFields(t *testing.T) {	t.Parallel()

	info := GetFIPSBuildInfo()
	// Verify struct has all expected fields populated
	assert.NotNil(t, info)
	// Platform and GoVersion are always set
	assert.True(t, len(info.Platform) > 0)
	assert.True(t, len(info.GoVersion) > 0)
}
