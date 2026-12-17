// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"testing"
)

// =============================================================================
// MIME TYPE TESTS
// =============================================================================

func TestIsAllowedMimeType(t *testing.T) {
	tests := []struct {
		mimeType string
		allowed  bool
	}{
		{"image/png", true},
		{"image/jpeg", true},
		{"image/gif", true},
		{"image/webp", true},
		{"application/pdf", true},
		{"text/plain", true},
		{"text/markdown", true},
		{"text/plain; charset=utf-8", true},
		{"application/json", true},
		{"application/zip", true},
		{"text/javascript", true},

		// Blocked
		{"application/octet-stream", false},
		{"application/x-executable", false},
		{"application/x-msdos-program", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.mimeType, func(t *testing.T) {
			got := IsAllowedMimeType(tt.mimeType)
			if got != tt.allowed {
				t.Errorf("IsAllowedMimeType(%q) = %v, want %v", tt.mimeType, got, tt.allowed)
			}
		})
	}
}

// =============================================================================
// BLOCKED EXTENSION TESTS
// =============================================================================

func TestIsBlockedExtension(t *testing.T) {
	tests := []struct {
		filename string
		blocked  bool
	}{
		{"malware.exe", true},
		{"library.dll", true},
		{"lib.so", true},
		{"lib.dylib", true},
		{"script.bat", true},
		{"script.cmd", true},
		{"script.ps1", true},
		{"script.vbs", true},
		{"installer.msi", true},
		{"app.app", true},
		{"disk.dmg", true},
		{"command.com", true},
		{"screen.scr", true},
		{"shortcut.pif", true},
		{"wscript.wsf", true},

		// Safe extensions
		{"document.pdf", false},
		{"image.png", false},
		{"code.go", false},
		{"readme.md", false},
		{"data.json", false},
		{"archive.zip", false},
		{"noext", false},

		// Case insensitive
		{"MALWARE.EXE", true},
		{"Script.Bat", true},
	}

	for _, tt := range tests {
		t.Run(tt.filename, func(t *testing.T) {
			got := IsBlockedExtension(tt.filename)
			if got != tt.blocked {
				t.Errorf("IsBlockedExtension(%q) = %v, want %v", tt.filename, got, tt.blocked)
			}
		})
	}
}

// =============================================================================
// MAGIC BYTES TESTS
// =============================================================================

func TestValidateMagicBytes(t *testing.T) {
	tests := []struct {
		name         string
		data         []byte
		wantExec     bool
		wantContains string
	}{
		{
			name:         "PE executable (MZ)",
			data:         []byte{'M', 'Z', 0x90, 0x00},
			wantExec:     true,
			wantContains: "PE",
		},
		{
			name:         "ELF executable",
			data:         []byte{0x7F, 'E', 'L', 'F', 0x02},
			wantExec:     true,
			wantContains: "ELF",
		},
		{
			name:         "Mach-O 64-bit",
			data:         []byte{0xFE, 0xED, 0xFA, 0xCF},
			wantExec:     true,
			wantContains: "Mach-O",
		},
		{
			name:         "Mach-O 32-bit",
			data:         []byte{0xFE, 0xED, 0xFA, 0xCE},
			wantExec:     true,
			wantContains: "Mach-O",
		},
		{
			name:         "Mach-O universal",
			data:         []byte{0xCA, 0xFE, 0xBA, 0xBE},
			wantExec:     true,
			wantContains: "Mach-O",
		},
		{
			name:         "Shebang script",
			data:         []byte{'#', '!', '/', 'b', 'i', 'n', '/', 's', 'h'},
			wantExec:     true,
			wantContains: "shebang",
		},
		{
			name:     "PNG image (safe)",
			data:     []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
			wantExec: false,
		},
		{
			name:     "JSON text (safe)",
			data:     []byte{'{', '"', 'k', 'e', 'y', '"', ':'},
			wantExec: false,
		},
		{
			name:     "Empty data",
			data:     []byte{},
			wantExec: false,
		},
		{
			name:     "Single byte",
			data:     []byte{0x00},
			wantExec: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			detectedType, isExec := ValidateMagicBytes(tt.data)
			if isExec != tt.wantExec {
				t.Errorf("ValidateMagicBytes: isExecutable = %v, want %v (detected: %s)", isExec, tt.wantExec, detectedType)
			}
			if tt.wantContains != "" && !contains(detectedType, tt.wantContains) {
				t.Errorf("ValidateMagicBytes: detectedType = %q, want to contain %q", detectedType, tt.wantContains)
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && containsStr(s, substr)
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// =============================================================================
// SIZE LIMIT TESTS
// =============================================================================

func TestGetSizeLimit(t *testing.T) {
	tests := []struct {
		mimeType string
		want     int64
	}{
		{"image/png", SizeLimitImages},
		{"image/jpeg", SizeLimitImages},
		{"application/pdf", SizeLimitDocs},
		{"text/html", SizeLimitDocs},
		{"text/csv", SizeLimitDocs},
		{"text/x-python", SizeLimitCode},
		{"text/javascript", SizeLimitCode},
		{"application/json", SizeLimitCode},
		{"application/zip", SizeLimitArchives},
		{"application/gzip", SizeLimitArchives},
		{"application/x-tar", SizeLimitArchives},
		{"text/plain", SizeLimitDefault},
		{"text/markdown", SizeLimitDefault},
	}

	for _, tt := range tests {
		t.Run(tt.mimeType, func(t *testing.T) {
			got := GetSizeLimit(tt.mimeType)
			if got != tt.want {
				t.Errorf("GetSizeLimit(%q) = %d, want %d", tt.mimeType, got, tt.want)
			}
		})
	}
}

// =============================================================================
// FILENAME SANITIZATION TESTS
// =============================================================================

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		// Normal filenames
		{"photo.png", "photo.png"},
		{"my-file.txt", "my-file.txt"},
		{"document_v2.pdf", "document_v2.pdf"},

		// Path traversal
		{"../../../etc/passwd", "passwd"},
		{"..\\..\\windows\\system32\\cmd.exe", "cmd.exe"},

		// Special characters
		{"file<script>.txt", "file_script_.txt"},
		{"drop;table.sql", "drop_table.sql"},

		// Empty/dots
		{"", "unnamed"},
		{"...", "unnamed"},
		{"   ", "unnamed"},
		{".hidden", "hidden"},

		// Null bytes
		{"file\x00name.txt", "filename.txt"},

		// Spaces (allowed)
		{"my file.txt", "my file.txt"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := SanitizeFilename(tt.input)
			if got != tt.want {
				t.Errorf("SanitizeFilename(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestSanitizeFilename_NoPathTraversal(t *testing.T) {
	dangerous := []string{
		"../secret.txt",
		"../../etc/shadow",
		"..\\..\\windows\\win.ini",
		"/etc/passwd",
		"C:\\Windows\\System32\\config\\SAM",
	}

	for _, input := range dangerous {
		got := SanitizeFilename(input)
		if containsStr(got, "..") {
			t.Errorf("SanitizeFilename(%q) still contains '..': %q", input, got)
		}
		if containsStr(got, "/") {
			t.Errorf("SanitizeFilename(%q) still contains '/': %q", input, got)
		}
		if containsStr(got, "\\") {
			t.Errorf("SanitizeFilename(%q) still contains '\\': %q", input, got)
		}
	}
}
