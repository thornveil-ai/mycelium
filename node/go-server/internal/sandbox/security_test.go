// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandbox

import (
	"strings"
	"testing"
)

// =============================================================================
// SecurityArgsForClassification TESTS
// =============================================================================

func TestSecurityArgsForClassification_Unclassified(t *testing.T) {
	cases := []string{"UNCLASSIFIED", "U", "", "  UNCLASSIFIED  ", "  U  "}
	for _, c := range cases {
		t.Run("input_"+c, func(t *testing.T) {
			args, err := SecurityArgsForClassification(c)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", c, err)
			}
			if len(args) != 2 || args[0] != "--network" || args[1] != "bridge" {
				t.Errorf("expected [--network bridge] for %q, got %v", c, args)
			}
		})
	}
}

func TestSecurityArgsForClassification_CUI(t *testing.T) {
	cases := []string{"CUI", "FOUO", "CUI//SP-EXPT", "CUI//SP-PRVCY"}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			args, err := SecurityArgsForClassification(c)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", c, err)
			}
			if len(args) != 2 || args[0] != "--network" || args[1] != "none" {
				t.Errorf("expected [--network none] for %q, got %v", c, args)
			}
		})
	}
}

func TestSecurityArgsForClassification_Secret(t *testing.T) {
	cases := []string{"SECRET", "S"}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			_, err := SecurityArgsForClassification(c)
			if err == nil {
				t.Fatalf("expected error for %q", c)
			}
			if !strings.Contains(err.Error(), "SECRET") {
				t.Errorf("expected error mentioning SECRET for %q, got: %v", c, err)
			}
		})
	}
}

func TestSecurityArgsForClassification_TopSecret(t *testing.T) {
	cases := []string{"TOPSECRET", "TS", "TS//SCI"}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			_, err := SecurityArgsForClassification(c)
			if err == nil {
				t.Fatalf("expected error for %q", c)
			}
			if !strings.Contains(err.Error(), "TOP SECRET") {
				t.Errorf("expected error mentioning TOP SECRET for %q, got: %v", c, err)
			}
		})
	}
}

func TestSecurityArgsForClassification_Unknown(t *testing.T) {
	cases := []string{"BOGUS", "INVALID", "level9", "NATO-SECRET"}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			_, err := SecurityArgsForClassification(c)
			if err == nil {
				t.Fatalf("expected error for unknown classification %q (fail-closed)", c)
			}
			if !strings.Contains(err.Error(), "fail-closed") {
				t.Errorf("expected 'fail-closed' in error for %q, got: %v", c, err)
			}
		})
	}
}

// =============================================================================
// ValidateCode TESTS
// =============================================================================

func TestValidateCode_EmptyCode(t *testing.T) {
	err := ValidateCode("", "python", "UNCLASSIFIED")
	if err == nil {
		t.Fatal("expected error for empty code")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("expected 'empty' in error, got: %v", err)
	}
}

func TestValidateCode_WhitespaceOnlyCode(t *testing.T) {
	err := ValidateCode("   \t\n  ", "python", "UNCLASSIFIED")
	if err == nil {
		t.Fatal("expected error for whitespace-only code")
	}
}

func TestValidateCode_TooLargeCode(t *testing.T) {
	bigCode := strings.Repeat("x = 1\n", 200000) // well over 1MB
	err := ValidateCode(bigCode, "python", "UNCLASSIFIED")
	if err == nil {
		t.Fatal("expected error for code exceeding 1MB")
	}
	if !strings.Contains(err.Error(), "maximum size") {
		t.Errorf("expected 'maximum size' in error, got: %v", err)
	}
}

func TestValidateCode_UnsupportedLanguage(t *testing.T) {
	err := ValidateCode("fn main() {}", "rust", "UNCLASSIFIED")
	if err == nil {
		t.Fatal("expected error for unsupported language")
	}
	if !strings.Contains(err.Error(), "unsupported language") {
		t.Errorf("expected 'unsupported language' error, got: %v", err)
	}
}

func TestValidateCode_UniversalBlockedPatterns(t *testing.T) {
	tests := []struct {
		name string
		code string
	}{
		{"reverse shell", "code = 'reverse_shell attempt'"},
		{"base64 exec", "data = base64.decode(x); exec(data)"},
		{"host filesystem", "open('/etc/passwd')"},
		{"docker socket", "connect to docker.sock"},
		{"container escape", "nsenter --target 1"},
		{"kernel module", "insmod evil.ko"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateCode(tt.code, "python", "UNCLASSIFIED")
			if err == nil {
				t.Errorf("expected blocked pattern error for %q", tt.name)
			}
			if err != nil && !strings.Contains(err.Error(), "blocked security pattern") {
				t.Errorf("expected 'blocked security pattern' error, got: %v", err)
			}
		})
	}
}

func TestValidateCode_PythonCUIBlockedImports(t *testing.T) {
	blockedImports := []string{
		"import socket",
		"from http.server import HTTPServer",
		"import urllib.request",
		"from ftplib import FTP",
		"import smtplib",
		"from telnetlib import Telnet",
	}

	for _, imp := range blockedImports {
		t.Run("CUI_"+imp, func(t *testing.T) {
			code := imp + "\nprint('hello')"
			err := ValidateCode(code, "python", "CUI")
			if err == nil {
				t.Errorf("expected blocked import error for CUI: %q", imp)
			}
			if err != nil && !strings.Contains(err.Error(), "blocked import for CUI") {
				t.Errorf("expected 'blocked import for CUI' error, got: %v", err)
			}
		})
	}

	// Same imports should be ALLOWED for UNCLASSIFIED
	for _, imp := range blockedImports {
		t.Run("UNCLASS_"+imp, func(t *testing.T) {
			code := imp + "\nprint('hello')"
			err := ValidateCode(code, "python", "UNCLASSIFIED")
			if err != nil {
				t.Errorf("import %q should be allowed for UNCLASSIFIED, got: %v", imp, err)
			}
		})
	}
}

func TestValidateCode_SafePythonCode(t *testing.T) {
	safeCode := `
import json
import math

def fibonacci(n):
    if n <= 1:
        return n
    return fibonacci(n-1) + fibonacci(n-2)

result = fibonacci(10)
print(f"Result: {result}")
`
	err := ValidateCode(safeCode, "python", "CUI")
	if err != nil {
		t.Errorf("expected no error for safe Python code, got: %v", err)
	}
}

func TestValidateCode_JavaScriptCUIBlockedModules(t *testing.T) {
	blockedModules := []string{
		"const cp = require('child_process')",
		"const net = require('net')",
		"const http = require('http')",
		"const https = require('https')",
	}

	for _, mod := range blockedModules {
		t.Run("CUI_"+mod, func(t *testing.T) {
			err := ValidateCode(mod, "javascript", "CUI")
			if err == nil {
				t.Errorf("expected blocked pattern error for CUI JS: %q", mod)
			}
		})
	}

	// Same should be allowed for UNCLASSIFIED
	for _, mod := range blockedModules {
		t.Run("UNCLASS_"+mod, func(t *testing.T) {
			err := ValidateCode(mod, "javascript", "UNCLASSIFIED")
			if err != nil {
				t.Errorf("module %q should be allowed for UNCLASSIFIED JS, got: %v", mod, err)
			}
		})
	}
}

func TestValidateCode_LanguageAliases(t *testing.T) {
	code := "print('hello')"
	aliases := []string{"python", "py", "python3"}
	for _, alias := range aliases {
		t.Run(alias, func(t *testing.T) {
			err := ValidateCode(code, alias, "UNCLASSIFIED")
			if err != nil {
				t.Errorf("expected no error for language alias %q, got: %v", alias, err)
			}
		})
	}

	jsCode := "console.log('hello')"
	jsAliases := []string{"javascript", "js", "node"}
	for _, alias := range jsAliases {
		t.Run(alias, func(t *testing.T) {
			err := ValidateCode(jsCode, alias, "UNCLASSIFIED")
			if err != nil {
				t.Errorf("expected no error for JS alias %q, got: %v", alias, err)
			}
		})
	}
}

// =============================================================================
// SanitizeOutput TESTS
// =============================================================================

func TestSanitizeOutput_Truncation(t *testing.T) {
	output := strings.Repeat("a", 1000)

	result, truncated := SanitizeOutput(output, 500)
	if !truncated {
		t.Error("expected truncated = true")
	}
	if !strings.Contains(result, "output truncated") {
		t.Error("expected truncation notice in output")
	}
}

func TestSanitizeOutput_NoTruncation(t *testing.T) {
	output := "short output"

	result, truncated := SanitizeOutput(output, 1000)
	if truncated {
		t.Error("expected truncated = false for short output")
	}
	if result != output {
		t.Errorf("expected output unchanged, got %q", result)
	}
}

func TestSanitizeOutput_AWSKeyRedaction(t *testing.T) {
	awsDummy := "AKIA" + "IOSFODNN7EXAMPLE"
	output := "key is " + awsDummy + " and done"

	result, _ := SanitizeOutput(output, 10000)
	if strings.Contains(result, awsDummy) {
		t.Error("expected AWS key to be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("expected [REDACTED] placeholder")
	}
}

func TestSanitizeOutput_PrivateKeyRedaction(t *testing.T) {
	pemHeader := "-----BEGIN RSA " + "PRIVATE KEY-----"
	output := pemHeader + "\nMIIEpAIBAAK...\n-----END RSA " + "PRIVATE KEY-----"

	result, _ := SanitizeOutput(output, 10000)
	if strings.Contains(result, pemHeader) {
		t.Error("expected private key block to be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("expected [REDACTED] placeholder")
	}
}

func TestSanitizeOutput_SSNRedaction(t *testing.T) {
	output := "SSN: 123-45-6789 is sensitive"

	result, _ := SanitizeOutput(output, 10000)
	if strings.Contains(result, "123-45-6789") {
		t.Error("expected SSN to be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("expected [REDACTED] placeholder")
	}
}

func TestSanitizeOutput_APIKeyRedaction(t *testing.T) {
	// Pattern matches: (api_key|secret|token|...) followed by =: and 20+ alnum/base64 chars
	output := "api_key=ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

	result, _ := SanitizeOutput(output, 10000)
	if strings.Contains(result, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef") {
		t.Error("expected API key to be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("expected [REDACTED] placeholder")
	}
}

func TestSanitizeOutput_EDIPIRedaction(t *testing.T) {
	output := "EDIPI=1234567890 on the CAC"

	result, _ := SanitizeOutput(output, 10000)
	if strings.Contains(result, "1234567890") {
		t.Error("expected EDIPI to be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("expected [REDACTED] placeholder")
	}
}

func TestSanitizeOutput_SafeOutputUnchanged(t *testing.T) {
	output := "Hello world! The result is 42.\nAll tests passed."

	result, truncated := SanitizeOutput(output, 10000)
	if truncated {
		t.Error("expected no truncation")
	}
	if result != output {
		t.Errorf("expected safe output unchanged, got %q", result)
	}
}

func TestSanitizeOutput_ZeroMaxBytes(t *testing.T) {
	output := "some output"

	// maxBytes=0 should not truncate (0 is treated as no limit per the code)
	result, truncated := SanitizeOutput(output, 0)
	if truncated {
		t.Error("expected no truncation with maxBytes=0")
	}
	if result != output {
		t.Errorf("expected output unchanged with maxBytes=0, got %q", result)
	}
}

// =============================================================================
// isCUIClassification TESTS
// =============================================================================

func TestIsCUIClassification(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"CUI", true},
		{"FOUO", true},
		{"CUI//SP-EXPT", true},
		{"CUI//SP-PRVCY", true},
		{"UNCLASSIFIED", false},
		{"SECRET", false},
		{"TOPSECRET", false},
		{"", false},
		{"  CUI  ", true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := isCUIClassification(tt.input)
			if got != tt.expected {
				t.Errorf("isCUIClassification(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}
