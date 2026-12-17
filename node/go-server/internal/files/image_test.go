// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// =============================================================================
// HELPERS
// =============================================================================

// createTestPNG writes a solid-color PNG image to the given path.
func createTestPNG(t *testing.T, path string, width, height int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create test PNG: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("failed to encode test PNG: %v", err)
	}
}

// createTestJPEG writes a solid-color JPEG image to the given path.
func createTestJPEG(t *testing.T, path string, width, height int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 0, G: 128, B: 255, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create test JPEG: %v", err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("failed to encode test JPEG: %v", err)
	}
}

// createTestGIF writes a single-frame GIF image to the given path.
func createTestGIF(t *testing.T, path string, width, height int) {
	t.Helper()

	palette := color.Palette{color.White, color.RGBA{R: 0, G: 255, B: 0, A: 255}}
	frame := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			frame.SetColorIndex(x, y, 1)
		}
	}

	g := &gif.GIF{
		Image: []*image.Paletted{frame},
		Delay: []int{0},
	}

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create test GIF: %v", err)
	}
	defer f.Close()
	if err := gif.EncodeAll(f, g); err != nil {
		t.Fatalf("failed to encode test GIF: %v", err)
	}
}

// =============================================================================
// IsImageMimeType TESTS
// =============================================================================

func TestIsImageMimeType(t *testing.T) {
	tests := []struct {
		mime     string
		expected bool
	}{
		{"image/jpeg", true},
		{"image/png", true},
		{"image/webp", true},
		{"image/gif", true},
		{"IMAGE/JPEG", true},
		{"image/jpeg; charset=utf-8", true},
		{"text/plain", false},
		{"application/pdf", false},
		{"image/bmp", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.mime, func(t *testing.T) {
			got := IsImageMimeType(tt.mime)
			if got != tt.expected {
				t.Errorf("IsImageMimeType(%q) = %v, want %v", tt.mime, got, tt.expected)
			}
		})
	}
}

// =============================================================================
// ResolveImageForLLM TESTS
// =============================================================================

func TestResolveImageForLLM_PNG(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.png")
	createTestPNG(t, path, 100, 100)

	b64, dataURI, err := ResolveImageForLLM(path, "image/png")
	if err != nil {
		t.Fatalf("ResolveImageForLLM failed: %v", err)
	}

	if b64 == "" {
		t.Error("expected non-empty base64 data")
	}

	// For small PNGs, the output should be PNG format
	if !strings.HasPrefix(dataURI, "data:image/png;base64,") {
		t.Errorf("expected PNG data URI prefix, got: %s", dataURI[:40])
	}

	// Verify base64 decodes successfully
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("failed to decode base64: %v", err)
	}
	if len(decoded) == 0 {
		t.Error("decoded data is empty")
	}
}

func TestResolveImageForLLM_JPEG(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.jpg")
	createTestJPEG(t, path, 200, 150)

	b64, dataURI, err := ResolveImageForLLM(path, "image/jpeg")
	if err != nil {
		t.Fatalf("ResolveImageForLLM failed: %v", err)
	}

	if b64 == "" {
		t.Error("expected non-empty base64 data")
	}

	if !strings.HasPrefix(dataURI, "data:image/jpeg;base64,") {
		t.Errorf("expected JPEG data URI prefix, got: %s", dataURI[:40])
	}

	// Data URI should contain the base64 data
	if !strings.Contains(dataURI, b64) {
		t.Error("data URI should contain the base64 data")
	}
}

func TestResolveImageForLLM_GIF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.gif")
	createTestGIF(t, path, 80, 60)

	b64, dataURI, err := ResolveImageForLLM(path, "image/gif")
	if err != nil {
		t.Fatalf("ResolveImageForLLM failed: %v", err)
	}

	if b64 == "" {
		t.Error("expected non-empty base64 data")
	}

	// GIF input should be re-encoded as JPEG
	if !strings.HasPrefix(dataURI, "data:image/jpeg;base64,") {
		t.Errorf("expected JPEG data URI for GIF input, got: %s", dataURI[:40])
	}
}

func TestResolveImageForLLM_Downscale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.png")
	// Create an image larger than MaxImageDimension (2048)
	createTestPNG(t, path, 3000, 2000)

	b64, _, err := ResolveImageForLLM(path, "image/png")
	if err != nil {
		t.Fatalf("ResolveImageForLLM failed: %v", err)
	}

	if b64 == "" {
		t.Error("expected non-empty base64 data")
	}

	// Decode the result and verify dimensions
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("failed to decode base64: %v", err)
	}

	// Try decoding as JPEG (the output format for large images)
	img, _, err := image.Decode(strings.NewReader(string(decoded)))
	if err != nil {
		t.Fatalf("failed to decode output image: %v", err)
	}

	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()

	// Longest side should be <= MaxImageDimension
	longest := w
	if h > longest {
		longest = h
	}
	if longest > MaxImageDimension {
		t.Errorf("expected longest side <= %d after downscale, got %d (w=%d, h=%d)", MaxImageDimension, longest, w, h)
	}
}

func TestResolveImageForLLM_NoDownscaleNeeded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "small.png")
	createTestPNG(t, path, 100, 100)

	_, _, err := ResolveImageForLLM(path, "image/png")
	if err != nil {
		t.Fatalf("ResolveImageForLLM failed for small image: %v", err)
	}
}

func TestResolveImageForLLM_UnsupportedMimeType(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.bmp")
	// Write some junk data
	if err := os.WriteFile(path, []byte("fake bmp"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, _, err := ResolveImageForLLM(path, "image/bmp")
	if err == nil {
		t.Fatal("expected error for unsupported MIME type")
	}
	if !strings.Contains(err.Error(), "unsupported image MIME type") {
		t.Errorf("expected 'unsupported image MIME type' error, got: %v", err)
	}
}

func TestResolveImageForLLM_FileNotFound(t *testing.T) {
	_, _, err := ResolveImageForLLM("/nonexistent/path/image.png", "image/png")
	if err == nil {
		t.Fatal("expected error for non-existent file")
	}
	if !strings.Contains(err.Error(), "failed to stat image file") {
		t.Errorf("expected 'failed to stat image file' error, got: %v", err)
	}
}

func TestResolveImageForLLM_CorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "corrupt.png")
	// Write garbage data as a PNG
	if err := os.WriteFile(path, []byte("this is not a valid PNG file"), 0644); err != nil {
		t.Fatalf("failed to write corrupt file: %v", err)
	}

	_, _, err := ResolveImageForLLM(path, "image/png")
	if err == nil {
		t.Fatal("expected error for corrupt image file")
	}
	if !strings.Contains(err.Error(), "failed to decode image") {
		t.Errorf("expected 'failed to decode image' error, got: %v", err)
	}
}

func TestResolveImageForLLM_FileTooLarge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.png")

	// Create a file slightly over MaxImageSizeForLLM (20MB)
	// We just write zeros — the content doesn't matter, only size does
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	// Write MaxImageSizeForLLM + 1 bytes
	buf := make([]byte, 1024*1024) // 1MB chunks
	written := int64(0)
	for written < MaxImageSizeForLLM+1 {
		n := int64(len(buf))
		if written+n > MaxImageSizeForLLM+1 {
			n = MaxImageSizeForLLM + 1 - written
		}
		if _, err := f.Write(buf[:n]); err != nil {
			f.Close()
			t.Fatalf("failed to write data: %v", err)
		}
		written += n
	}
	f.Close()

	_, _, err = ResolveImageForLLM(path, "image/png")
	if err == nil {
		t.Fatal("expected error for file exceeding size limit")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected 'too large' error, got: %v", err)
	}
}

// =============================================================================
// normalizeMime TESTS
// =============================================================================

func TestNormalizeMime(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"image/jpeg", "image/jpeg"},
		{"IMAGE/PNG", "image/png"},
		{"image/gif; charset=utf-8", "image/gif"},
		{"text/plain", "text/plain"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := normalizeMime(tt.input)
			if got != tt.expected {
				t.Errorf("normalizeMime(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}
