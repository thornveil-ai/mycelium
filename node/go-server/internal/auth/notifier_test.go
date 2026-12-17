// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import "testing"

func TestLogNotifier_SendPasswordReset(t *testing.T) {	t.Parallel()

	var n Notifier = &LogNotifier{}
	if err := n.SendPasswordReset("user@example.com", "abc123"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
