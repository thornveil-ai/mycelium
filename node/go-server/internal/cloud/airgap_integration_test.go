// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build airgap

package cloud

import (
	"context"
	"errors"
	"testing"
)

func TestAirgapBuild_ModeEnabled(t *testing.T) {
	t.Parallel()
	if !AirgapMode {
		t.Fatal("AirgapMode should be true when built with airgap tag")
	}
}

func TestAirgapBuild_ChatReturnsErrAirgapMode(t *testing.T) {
	t.Parallel()
	client := NewOpenRouterClient("sk-or-fake-key-for-airgap-test-1234567890abcdef")
	_, err := client.Chat(context.Background(), []ChatMessage{
		NewUserMessage("hello"),
	})
	if err == nil {
		t.Fatal("expected error from Chat in airgap build, got nil")
	}
	if !errors.Is(err, ErrAirgapMode) {
		t.Fatalf("expected ErrAirgapMode, got: %v", err)
	}
}

func TestAirgapBuild_ChatWithModelReturnsErrAirgapMode(t *testing.T) {
	t.Parallel()
	client := NewOpenRouterClient("sk-or-fake-key-for-airgap-test-1234567890abcdef")
	_, err := client.ChatWithModel(context.Background(), "anthropic/claude-3-haiku", []ChatMessage{
		NewUserMessage("hello"),
	})
	if err == nil {
		t.Fatal("expected error from ChatWithModel in airgap build, got nil")
	}
	if !errors.Is(err, ErrAirgapMode) {
		t.Fatalf("expected ErrAirgapMode, got: %v", err)
	}
}

func TestAirgapBuild_GenerateReturnsErrAirgapMode(t *testing.T) {
	t.Parallel()
	client := NewOpenRouterClient("sk-or-fake-key-for-airgap-test-1234567890abcdef")
	_, err := client.Generate(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected error from Generate in airgap build, got nil")
	}
	if !errors.Is(err, ErrAirgapMode) {
		t.Fatalf("expected ErrAirgapMode, got: %v", err)
	}
}

func TestAirgapBuild_ErrAirgapModeMessage(t *testing.T) {
	t.Parallel()
	msg := ErrAirgapMode.Error()
	if msg == "" {
		t.Fatal("ErrAirgapMode message should not be empty")
	}
	// Verify it mentions airgap and the NIST control
	if !containsAll(msg, "airgap", "SC-7") {
		t.Fatalf("ErrAirgapMode message should mention airgap and SC-7, got: %s", msg)
	}
}

// containsAll checks that s contains all of the given substrings.
func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
