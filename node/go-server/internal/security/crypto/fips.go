// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package crypto provides cryptographic operations for IL5 compliance.
//
// This file documents the FIPS 140-2/3 build process and provides
// detection logic for BoringCrypto-enabled builds.
package crypto

import (
	"runtime"
	"strings"
)

// =============================================================================
// FIPS BUILD CONFIGURATION
// =============================================================================
//
// RigRun supports FIPS 140-2 validated cryptography through Go's BoringCrypto
// experiment. When built with GOEXPERIMENT=boringcrypto, all standard library
// crypto operations are transparently routed through BoringSSL, which has
// FIPS 140-2 validation (certificate #4407).
//
// Build Requirements:
//   - Linux (BoringCrypto is Linux-only in upstream Go)
//   - CGO_ENABLED=1 (BoringCrypto requires cgo)
//   - Go 1.21+ (GOEXPERIMENT=boringcrypto)
//
// Build Command (Linux):
//   GOEXPERIMENT=boringcrypto CGO_ENABLED=1 go build -tags boringcrypto ./...
//
// Or use the provided build script:
//   ./scripts/build_fips.sh [output_path]
//
// Windows FIPS:
//   Windows does not support Go BoringCrypto. For Windows FIPS 140-2
//   compliance, use Microsoft's Go fork with CNG backend:
//   https://github.com/microsoft/go
//   Build with: GOEXPERIMENT=cngcrypto go build ...
//
// Verification:
//   go tool nm <binary> | grep -i boring
//   If BoringSSL symbols are present, the binary uses FIPS-validated crypto.
//
// Detection at Runtime:
//   The build-tagged files fips_boring.go and fips_notboring.go (in the parent
//   security package) provide isBoringCryptoEnabled() which returns true/false
//   based on the build tag. This is exposed via security.IsFIPSAvailable().
//
// Algorithms Covered by BoringCrypto:
//   - AES (ECB, CBC, CTR, GCM)
//   - SHA-1, SHA-224, SHA-256, SHA-384, SHA-512
//   - HMAC
//   - ECDSA (P-224, P-256, P-384, P-521)
//   - ECDH (P-224, P-256, P-384, P-521)
//   - RSA (sign, verify, encrypt, decrypt)
//   - HKDF
//   - TLS (key exchange and record layer)
// =============================================================================

// FIPSBuildInfo contains information about the FIPS build configuration.
type FIPSBuildInfo struct {
	// BoringCryptoDetected indicates whether BoringCrypto symbols were
	// detected at runtime via Go version string inspection.
	BoringCryptoDetected bool `json:"boring_crypto_detected"`

	// Platform is the current OS/architecture.
	Platform string `json:"platform"`

	// GoVersion is the Go version used to build the binary.
	GoVersion string `json:"go_version"`

	// FIPSCapable indicates whether the platform supports FIPS builds.
	// Linux with cgo is required for upstream Go BoringCrypto.
	FIPSCapable bool `json:"fips_capable"`

	// Recommendation provides guidance on achieving FIPS compliance.
	Recommendation string `json:"recommendation,omitempty"`
}

// GetFIPSBuildInfo returns information about the current FIPS build status.
// This inspects the Go runtime version string for BoringCrypto indicators
// and provides platform-specific guidance.
func GetFIPSBuildInfo() *FIPSBuildInfo {
	info := &FIPSBuildInfo{
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion: runtime.Version(),
	}

	// Check if Go version string contains boring indicators.
	// When built with GOEXPERIMENT=boringcrypto, the version string
	// includes "X:boringcrypto" on Go 1.21+.
	goVer := runtime.Version()
	info.BoringCryptoDetected = strings.Contains(goVer, "boringcrypto") ||
		strings.Contains(goVer, "X:boringcrypto")

	// Determine platform FIPS capability
	switch runtime.GOOS {
	case "linux":
		info.FIPSCapable = true
		if !info.BoringCryptoDetected {
			info.Recommendation = "Rebuild with: GOEXPERIMENT=boringcrypto CGO_ENABLED=1 go build -tags boringcrypto"
		}
	case "windows":
		info.FIPSCapable = false
		info.Recommendation = "Use Microsoft Go fork (https://github.com/microsoft/go) with GOEXPERIMENT=cngcrypto for Windows FIPS"
	case "darwin":
		info.FIPSCapable = false
		info.Recommendation = "BoringCrypto is not supported on macOS; cross-compile for Linux or use a Linux build environment"
	default:
		info.FIPSCapable = false
		info.Recommendation = "FIPS builds require Linux with CGO_ENABLED=1"
	}

	return info
}
