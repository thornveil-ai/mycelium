// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// =============================================================================
// ALLOWED MIME TYPES
// =============================================================================

// allowedMimeTypes is the set of permitted MIME types for upload.
var allowedMimeTypes = map[string]bool{
	// Images
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
	"image/svg+xml": true,

	// Documents
	"application/pdf":    true,
	"text/plain":         true,
	"text/markdown":      true,
	"text/csv":           true,
	"application/json":   true,
	"application/xml":    true,
	"text/html":          true,

	// Code
	"text/x-python":     true,
	"text/x-go":         true,
	"text/x-java":       true,
	"text/x-c":          true,
	"text/x-c++":        true,
	"text/x-rust":       true,
	"text/javascript":   true,
	"text/typescript":    true,
	"text/x-yaml":       true,
	"text/x-toml":       true,
	"application/x-yaml": true,

	// Archives
	"application/zip":              true,
	"application/gzip":             true,
	"application/x-tar":            true,
	"application/x-7z-compressed":  true,

	// Office
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   true,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         true,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": true,
}

// IsAllowedMimeType returns true if the MIME type is permitted for upload.
func IsAllowedMimeType(mimeType string) bool {
	// Normalize: strip parameters (e.g., "text/plain; charset=utf-8" -> "text/plain")
	base := mimeType
	if idx := strings.Index(mimeType, ";"); idx != -1 {
		base = strings.TrimSpace(mimeType[:idx])
	}
	return allowedMimeTypes[strings.ToLower(base)]
}

// =============================================================================
// BLOCKED EXTENSIONS
// =============================================================================

// blockedExtensions is the set of file extensions that are never allowed.
var blockedExtensions = map[string]bool{
	".exe":  true,
	".dll":  true,
	".so":   true,
	".dylib": true,
	".bat":  true,
	".cmd":  true,
	".ps1":  true,
	".vbs":  true,
	".msi":  true,
	".app":  true,
	".dmg":  true,
	".com":  true,
	".scr":  true,
	".pif":  true,
	".wsf":  true,
}

// IsBlockedExtension returns true if the filename has a blocked extension.
func IsBlockedExtension(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return blockedExtensions[ext]
}

// =============================================================================
// MAGIC BYTES VALIDATION
// =============================================================================

// ValidateMagicBytes checks the first bytes of file data for executable signatures.
// Returns the detected type description and whether it appears to be an executable.
func ValidateMagicBytes(data []byte) (detectedType string, isExecutable bool) {
	if len(data) < 2 {
		return "unknown", false
	}

	// MZ header - PE executable (Windows .exe, .dll)
	if data[0] == 'M' && data[1] == 'Z' {
		return "PE executable (MZ)", true
	}

	// ELF header - Linux/Unix executables
	if len(data) >= 4 && data[0] == 0x7F && data[1] == 'E' && data[2] == 'L' && data[3] == 'F' {
		return "ELF executable", true
	}

	// Mach-O headers - macOS executables
	if len(data) >= 4 {
		// 32-bit Mach-O
		if data[0] == 0xFE && data[1] == 0xED && data[2] == 0xFA && data[3] == 0xCE {
			return "Mach-O executable (32-bit)", true
		}
		// 64-bit Mach-O
		if data[0] == 0xFE && data[1] == 0xED && data[2] == 0xFA && data[3] == 0xCF {
			return "Mach-O executable (64-bit)", true
		}
		// Reverse byte order
		if data[0] == 0xCE && data[1] == 0xFA && data[2] == 0xED && data[3] == 0xFE {
			return "Mach-O executable (32-bit, reverse)", true
		}
		if data[0] == 0xCF && data[1] == 0xFA && data[2] == 0xED && data[3] == 0xFE {
			return "Mach-O executable (64-bit, reverse)", true
		}
		// Universal binary
		if data[0] == 0xCA && data[1] == 0xFE && data[2] == 0xBA && data[3] == 0xBE {
			return "Mach-O universal binary", true
		}
	}

	// Shebang - script with interpreter
	if data[0] == '#' && data[1] == '!' {
		return "script (shebang)", true
	}

	return "unknown", false
}

// =============================================================================
// SIZE LIMITS
// =============================================================================

const (
	// SizeLimitImages is the max upload size for images (20MB).
	SizeLimitImages int64 = 20 * 1024 * 1024
	// SizeLimitDocs is the max upload size for documents (50MB).
	SizeLimitDocs int64 = 50 * 1024 * 1024
	// SizeLimitCode is the max upload size for code files (10MB).
	SizeLimitCode int64 = 10 * 1024 * 1024
	// SizeLimitArchives is the max upload size for archives (100MB).
	SizeLimitArchives int64 = 100 * 1024 * 1024
	// SizeLimitDefault is the default max upload size (10MB).
	SizeLimitDefault int64 = 10 * 1024 * 1024
)

// GetSizeLimit returns the maximum allowed file size in bytes for the given MIME type.
func GetSizeLimit(mimeType string) int64 {
	base := mimeType
	if idx := strings.Index(mimeType, ";"); idx != -1 {
		base = strings.TrimSpace(mimeType[:idx])
	}
	base = strings.ToLower(base)

	switch {
	case strings.HasPrefix(base, "image/"):
		return SizeLimitImages
	case strings.HasPrefix(base, "application/zip"),
		strings.HasPrefix(base, "application/gzip"),
		strings.HasPrefix(base, "application/x-tar"),
		strings.HasPrefix(base, "application/x-7z"):
		return SizeLimitArchives
	case strings.HasPrefix(base, "application/pdf"),
		strings.HasPrefix(base, "application/vnd.openxmlformats"),
		base == "text/html",
		base == "text/csv":
		return SizeLimitDocs
	case strings.HasPrefix(base, "text/x-"),
		base == "text/javascript",
		base == "text/typescript",
		base == "application/json",
		base == "application/xml",
		base == "application/x-yaml",
		base == "text/x-yaml",
		base == "text/x-toml":
		return SizeLimitCode
	default:
		return SizeLimitDefault
	}
}

// =============================================================================
// FILENAME SANITIZATION
// =============================================================================

// unsafeCharsRegex matches characters not safe for filenames.
var unsafeCharsRegex = regexp.MustCompile(`[^\w\-. ]`)

// SanitizeFilename removes path traversal characters and special characters,
// returning a safe filename suitable for storage.
func SanitizeFilename(name string) string {
	if name == "" {
		return "unnamed"
	}

	// Normalize backslashes to forward slashes before extracting base name,
	// so filepath.Base correctly strips Windows-style directory components.
	name = strings.ReplaceAll(name, "\\", "/")

	// Strip any directory components (path traversal prevention)
	name = filepath.Base(name)

	// Remove null bytes
	name = strings.ReplaceAll(name, "\x00", "")

	// Remove leading/trailing dots and spaces
	name = strings.Trim(name, ". ")

	// Replace unsafe characters with underscore
	name = unsafeCharsRegex.ReplaceAllString(name, "_")

	// Collapse multiple underscores
	for strings.Contains(name, "__") {
		name = strings.ReplaceAll(name, "__", "_")
	}

	// Remove non-printable characters
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name)

	// Truncate to reasonable length (255 is common FS limit)
	if len(cleaned) > 200 {
		ext := filepath.Ext(cleaned)
		base := strings.TrimSuffix(cleaned, ext)
		if len(base) > 200-len(ext) {
			base = base[:200-len(ext)]
		}
		cleaned = base + ext
	}

	if cleaned == "" {
		return "unnamed"
	}

	return cleaned
}
