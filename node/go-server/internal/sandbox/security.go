// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
// Proprietary and confidential — Thornveil LLC trade secret. Unauthorized use or disclosure prohibited.

package sandbox

import (
	"fmt"
	"regexp"
	"strings"
)

// =============================================================================
// CLASSIFICATION-BASED SECURITY POLICY
//
// Enforces Docker security arguments based on the data classification level.
// This is the primary mechanism for CUI air-gapping: CUI/FOUO sandboxes get
// --network none, completely preventing data exfiltration.
//
// NIST 800-171 mapping:
//   - SC-7  (Boundary Protection): network isolation per classification
//   - AC-4  (Information Flow): blocked at container network level
//   - SC-8  (Transmission Confidentiality): no transmission possible when air-gapped
//   - IR-9  (Information Spillage): sandboxed execution prevents spillage
// =============================================================================

// SecurityArgsForClassification returns Docker CLI arguments appropriate for
// the given classification level. Returns an error for classification levels
// that must not execute code (SECRET, TOPSECRET).
func SecurityArgsForClassification(classification string) ([]string, error) {
	switch strings.ToUpper(strings.TrimSpace(classification)) {
	case "UNCLASSIFIED", "U", "":
		// UNCLASSIFIED: network access permitted (pip install, download)
		return []string{
			"--network", "bridge",
		}, nil

	case "CUI", "FOUO", "CUI//SP-EXPT", "CUI//SP-PRVCY":
		// CUI/FOUO: complete air-gap — no network access
		// NIST 800-171 3.1.3: Control information flow
		return []string{
			"--network", "none",
		}, nil

	case "SECRET", "S":
		return nil, fmt.Errorf("code execution not permitted at SECRET classification level")

	case "TOPSECRET", "TS", "TS//SCI":
		return nil, fmt.Errorf("code execution not permitted at TOP SECRET classification level")

	default:
		// Unknown classification — block by default (fail-closed)
		return nil, fmt.Errorf("unknown classification level %q: code execution blocked (fail-closed)", classification)
	}
}

// =============================================================================
// CODE VALIDATION
//
// Basic syntax and security checks before code enters the sandbox. These are
// defense-in-depth; the container security (no network, read-only, etc.) is
// the primary security boundary.
// =============================================================================

// blockedPythonPatterns are dangerous patterns blocked even inside containers.
var sandboxBlockedPythonPatterns = []*regexp.Regexp{
	// Reverse shell attempts
	regexp.MustCompile(`(?i)reverse.?shell|bind.?shell|/dev/tcp`),
	// Base64 decode piped to exec (obfuscation pattern)
	regexp.MustCompile(`(?i)base64.*decode.*exec`),
	// Accessing host filesystem markers
	regexp.MustCompile(`(?m)['"](/etc/passwd|/etc/shadow|/proc/1/|/host/)`),
	// Container escape attempts
	regexp.MustCompile(`(?i)docker\.sock|/var/run/docker|nsenter|chroot`),
	// Kernel module loading
	regexp.MustCompile(`(?i)insmod|modprobe|rmmod`),
}

// blockedPythonImportsCUI are additional imports blocked for CUI sandboxes.
// These are not blocked for UNCLASSIFIED because the sandbox has network access.
var blockedPythonImportsCUI = []string{
	"socket",
	"http.server",
	"http.client",
	"urllib.request",
	"ftplib",
	"smtplib",
	"telnetlib",
	"xmlrpc",
}

// blockedJSPatternsCUI are JavaScript patterns blocked in CUI sandboxes.
var blockedJSPatternsCUI = []*regexp.Regexp{
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]child_process['"]\)`),
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]net['"]\)`),
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]http['"]\)`),
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]https['"]\)`),
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]dgram['"]\)`),
	regexp.MustCompile(`(?m)\brequire\s*\(\s*['"]dns['"]\)`),
}

// ValidateCode performs basic security validation on code before execution.
// The classification parameter controls which checks are applied.
func ValidateCode(code, language, classification string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("code is empty")
	}

	// Max code size: 1MB
	if len(code) > 1024*1024 {
		return fmt.Errorf("code exceeds maximum size (1MB)")
	}

	// Universal blocked patterns (all classification levels)
	for _, pattern := range sandboxBlockedPythonPatterns {
		if pattern.MatchString(code) {
			return fmt.Errorf("blocked security pattern detected: %s", pattern.String())
		}
	}

	isCUI := isCUIClassification(classification)

	switch strings.ToLower(language) {
	case "python", "py", "python3":
		return validatePython(code, isCUI)
	case "javascript", "js", "node":
		return validateJavaScript(code, isCUI)
	default:
		return fmt.Errorf("unsupported language: %s", language)
	}
}

// validatePython checks Python code for dangerous patterns.
func validatePython(code string, isCUI bool) error {
	// CUI: block network-capable imports
	if isCUI {
		for _, imp := range blockedPythonImportsCUI {
			patterns := []string{
				fmt.Sprintf(`(?m)^\s*import\s+%s\b`, regexp.QuoteMeta(imp)),
				fmt.Sprintf(`(?m)^\s*from\s+%s\b`, regexp.QuoteMeta(imp)),
			}
			for _, p := range patterns {
				re := regexp.MustCompile(p)
				if re.MatchString(code) {
					return fmt.Errorf("blocked import for CUI sandbox: %s (network-capable imports not allowed)", imp)
				}
			}
		}
	}

	return nil
}

// validateJavaScript checks JavaScript code for dangerous patterns.
func validateJavaScript(code string, isCUI bool) error {
	// CUI: block network-capable modules
	if isCUI {
		for _, pattern := range blockedJSPatternsCUI {
			if pattern.MatchString(code) {
				return fmt.Errorf("blocked pattern for CUI sandbox: %s (network-capable modules not allowed)", pattern.String())
			}
		}
	}

	return nil
}

// =============================================================================
// OUTPUT SANITIZATION
// =============================================================================

// secretPatterns are regex patterns that may indicate leaked secrets in output.
var secretPatterns = []*regexp.Regexp{
	// AWS keys
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	// Generic API keys / tokens (long hex or base64 strings preceded by key-like labels)
	regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password|passwd|credential)\s*[=:]\s*['"]?[A-Za-z0-9+/=]{20,}`),
	// Private key blocks
	regexp.MustCompile(`-----BEGIN\s+(RSA\s+)?PRIVATE KEY-----`),
	// DoD-specific: SSN pattern
	regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`),
	// DoD-specific: EDIPI (10-digit number often in CAC context)
	regexp.MustCompile(`(?i)edipi\s*[=:]\s*\d{10}\b`),
}

// SanitizeOutput truncates output to maxBytes and redacts potential secrets.
// Returns the sanitized output and a boolean indicating whether truncation occurred.
func SanitizeOutput(output string, maxBytes int64) (string, bool) {
	truncated := false

	if maxBytes > 0 && int64(len(output)) > maxBytes {
		output = output[:maxBytes] + "\n... (output truncated)"
		truncated = true
	}

	// Redact potential secrets
	for _, pattern := range secretPatterns {
		output = pattern.ReplaceAllString(output, "[REDACTED]")
	}

	return output, truncated
}

// =============================================================================
// HELPERS
// =============================================================================

// isCUIClassification returns true if the classification requires air-gapping.
func isCUIClassification(classification string) bool {
	switch strings.ToUpper(strings.TrimSpace(classification)) {
	case "CUI", "FOUO", "CUI//SP-EXPT", "CUI//SP-PRVCY":
		return true
	default:
		return false
	}
}
