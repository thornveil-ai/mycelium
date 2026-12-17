// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build airgap

package cloud

import (
	"context"
	"strings"
	"testing"
)

func TestAirgapMode_BlocksCloudRequests(t *testing.T) {
	t.Parallel()
	if !AirgapMode {
		t.Fatal("AirgapMode should be true in airgap build")
	}

	client := NewOpenRouterClient("fake-key")
	_, err := client.ChatWithModel(context.Background(), "test-model", nil)
	if err == nil {
		t.Fatal("Expected error from airgap guard, got nil")
	}
	if !strings.Contains(err.Error(), "airgap") {
		t.Fatalf("Expected airgap error, got: %v", err)
	}
}
