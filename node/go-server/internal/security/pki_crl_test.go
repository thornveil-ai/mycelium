// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/offline"
)

func TestFetchCRL_BlockedInOfflineMode(t *testing.T) {
	t.Parallel()
	// Enable offline mode for this test
	offline.SetOfflineMode(true)
	t.Cleanup(func() {
		offline.SetOfflineMode(false)
	})

	// Attempt to fetch a CRL via HTTP — should be blocked by offline guard
	_, err := fetchCRL("https://crl.example.com/root.crl", 0)
	if err == nil {
		t.Fatal("expected error when fetching CRL in offline mode, got nil")
	}

	errMsg := err.Error()
	if !strings.Contains(errMsg, "offline mode") {
		t.Fatalf("expected error to mention 'offline mode', got: %s", errMsg)
	}
}

func TestFetchCRL_AllowedWhenOnline(t *testing.T) {
	t.Parallel()
	// Ensure offline mode is disabled
	offline.SetOfflineMode(false)
	t.Cleanup(func() {
		offline.SetOfflineMode(false)
	})

	// Attempt to fetch a CRL from a non-existent URL — should fail with a
	// network error rather than an offline-mode block.
	_, err := fetchCRL("https://crl.invalid.example.com/nonexistent.crl", 0)
	if err == nil {
		// A network failure is expected (DNS resolution should fail),
		// but it should NOT be an offline-mode error.
		return
	}

	errMsg := err.Error()
	if strings.Contains(errMsg, "offline mode") {
		t.Fatalf("fetch should NOT be blocked by offline mode when online, got: %s", errMsg)
	}
}
