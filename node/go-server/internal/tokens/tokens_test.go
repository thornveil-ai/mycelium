// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tokens

import (
	"testing"
)

func TestCountTokens(t *testing.T) {
	t.Parallel()
	t.Run("non-empty string returns non-zero count", func(t *testing.T) {
		count, err := CountTokens("Hello, world!", "cl100k_base")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count == 0 {
			t.Error("expected non-zero token count for 'Hello, world!'")
		}
	})

	t.Run("empty string returns zero tokens", func(t *testing.T) {
		count, err := CountTokens("", "cl100k_base")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count != 0 {
			t.Errorf("expected 0 tokens for empty string, got %d", count)
		}
	})

	t.Run("invalid encoding returns error", func(t *testing.T) {
		_, err := CountTokens("test", "nonexistent_encoding")
		if err == nil {
			t.Error("expected error for invalid encoding, got nil")
		}
	})
}

func TestCountTokensForModel(t *testing.T) {
	t.Parallel()
	t.Run("claude model uses cl100k_base", func(t *testing.T) {
		count, err := CountTokensForModel("Hello, world!", "claude-3.5-sonnet")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count == 0 {
			t.Error("expected non-zero token count")
		}

		// Verify it matches direct cl100k_base count
		expected, _ := CountTokens("Hello, world!", "cl100k_base")
		if count != expected {
			t.Errorf("claude-3.5-sonnet count %d != cl100k_base count %d", count, expected)
		}
	})

	t.Run("gpt-4o uses o200k_base", func(t *testing.T) {
		count, err := CountTokensForModel("Hello, world!", "gpt-4o")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count == 0 {
			t.Error("expected non-zero token count")
		}

		// Verify it matches direct o200k_base count
		expected, _ := CountTokens("Hello, world!", "o200k_base")
		if count != expected {
			t.Errorf("gpt-4o count %d != o200k_base count %d", count, expected)
		}
	})
}

func TestEncodingForModel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		model    string
		expected string
	}{
		{"gpt-4o", "o200k_base"},
		{"gpt-4o-mini", "o200k_base"},
		{"claude-3.5-sonnet", "cl100k_base"},
		{"claude-3-opus", "cl100k_base"},
		{"gpt-4", "cl100k_base"},
		{"unknown-model", "cl100k_base"},
		{"", "cl100k_base"},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			got := EncodingForModel(tt.model)
			if got != tt.expected {
				t.Errorf("EncodingForModel(%q) = %q, want %q", tt.model, got, tt.expected)
			}
		})
	}
}

func TestEncodingCache(t *testing.T) {
	// Clear cache state by doing a fresh encode
	enc1, err := getEncoding("cl100k_base")
	if err != nil {
		t.Fatalf("unexpected error on first call: %v", err)
	}

	enc2, err := getEncoding("cl100k_base")
	if err != nil {
		t.Fatalf("unexpected error on second call: %v", err)
	}

	// Pointer equality: same object returned from cache
	if enc1 != enc2 {
		t.Error("expected same encoding pointer on second call (cache hit), got different pointers")
	}
}
