//go:build !boringcrypto

// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

// isBoringCryptoEnabled returns false when built without BoringCrypto.
// This file is compiled by default (when boringcrypto build tag is not set).
func isBoringCryptoEnabled() bool {
	return false
}
