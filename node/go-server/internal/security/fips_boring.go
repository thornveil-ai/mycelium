//go:build boringcrypto

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

// isBoringCryptoEnabled returns true when built with BoringCrypto.
// This file is only compiled when the boringcrypto build tag is set.
// Build with: CGO_ENABLED=1 GOEXPERIMENT=boringcrypto
func isBoringCryptoEnabled() bool {
	return true
}
