// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"encoding/base64"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"strings"

	// Register WebP decoder
	_ "golang.org/x/image/webp"

	"golang.org/x/image/draw"
)

// =============================================================================
// IMAGE MIME TYPE DETECTION
// =============================================================================

// imageMimeTypes is the set of MIME types considered images for LLM vision input.
var imageMimeTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
	"image/gif":  true,
}

// IsImageMimeType returns true if the MIME type is an image type supported
// for LLM vision input (JPEG, PNG, WebP, GIF).
func IsImageMimeType(mime string) bool {
	// Strip parameters (e.g., "image/jpeg; charset=utf-8" -> "image/jpeg")
	base := mime
	if idx := strings.Index(mime, ";"); idx != -1 {
		base = strings.TrimSpace(mime[:idx])
	}
	return imageMimeTypes[strings.ToLower(base)]
}

// =============================================================================
// IMAGE SIZE LIMITS
// =============================================================================

const (
	// MaxImageSizeForLLM is the maximum file size accepted for LLM image input (20MB).
	MaxImageSizeForLLM int64 = 20 * 1024 * 1024

	// MaxImageDimension is the longest side in pixels before downscaling for LLM input.
	MaxImageDimension = 2048
)

// =============================================================================
// IMAGE RESOLUTION FOR LLM
// =============================================================================

// ResolveImageForLLM reads an image file from disk, validates it is an image,
// downscales if the longest side exceeds MaxImageDimension, and returns the
// base64-encoded data and MIME type.
//
// The storagePath is the full path to the file on disk.
// The mimeType is the MIME type from file metadata.
//
// Returns:
//   - base64Data: raw base64 string (no data URI prefix) suitable for Ollama
//   - dataURI: full data URI (data:image/jpeg;base64,...) suitable for OpenRouter
//   - err: any error encountered
func ResolveImageForLLM(storagePath string, mimeType string) (base64Data string, dataURI string, err error) {
	if !IsImageMimeType(mimeType) {
		return "", "", fmt.Errorf("unsupported image MIME type: %s", mimeType)
	}

	// Check file size before reading
	info, err := os.Stat(storagePath)
	if err != nil {
		return "", "", fmt.Errorf("failed to stat image file: %w", err)
	}
	if info.Size() > MaxImageSizeForLLM {
		return "", "", fmt.Errorf("image file too large for LLM input: %d bytes (max %d)", info.Size(), MaxImageSizeForLLM)
	}

	// Open and decode the image
	f, err := os.Open(storagePath)
	if err != nil {
		return "", "", fmt.Errorf("failed to open image file: %w", err)
	}
	defer f.Close()

	var img image.Image
	baseMime := normalizeMime(mimeType)

	switch baseMime {
	case "image/gif":
		// For GIF, extract only the first frame
		gifImg, decErr := gif.DecodeAll(f)
		if decErr != nil {
			return "", "", fmt.Errorf("failed to decode GIF: %w", decErr)
		}
		if len(gifImg.Image) == 0 {
			return "", "", fmt.Errorf("GIF contains no frames")
		}
		img = gifImg.Image[0]
	default:
		// image.Decode handles JPEG, PNG, WebP (registered via import)
		var decErr error
		img, _, decErr = image.Decode(f)
		if decErr != nil {
			return "", "", fmt.Errorf("failed to decode image: %w", decErr)
		}
	}

	// Downscale if needed
	img = downscaleIfNeeded(img, MaxImageDimension)

	// Encode to JPEG for consistent output (good balance of quality and size)
	var buf strings.Builder
	encoder := base64.NewEncoder(base64.StdEncoding, &buf)

	if err := jpeg.Encode(encoder, img, &jpeg.Options{Quality: 85}); err != nil {
		return "", "", fmt.Errorf("failed to encode image as JPEG: %w", err)
	}
	encoder.Close()

	base64Data = buf.String()
	outputMime := "image/jpeg"

	// If the original was PNG and relatively small, preserve PNG format to keep transparency
	if baseMime == "image/png" && info.Size() < 5*1024*1024 {
		buf.Reset()
		encoder = base64.NewEncoder(base64.StdEncoding, &buf)
		if encErr := png.Encode(encoder, img); encErr == nil {
			encoder.Close()
			base64Data = buf.String()
			outputMime = "image/png"
		}
	}

	dataURI = "data:" + outputMime + ";base64," + base64Data
	return base64Data, dataURI, nil
}

// =============================================================================
// HELPERS
// =============================================================================

// normalizeMime strips parameters and lowercases a MIME type.
func normalizeMime(mime string) string {
	base := mime
	if idx := strings.Index(mime, ";"); idx != -1 {
		base = strings.TrimSpace(mime[:idx])
	}
	return strings.ToLower(base)
}

// downscaleIfNeeded resizes an image if its longest side exceeds maxDim.
// Uses high-quality CatmullRom interpolation. Returns the original image
// if no downscaling is needed.
func downscaleIfNeeded(img image.Image, maxDim int) image.Image {
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()

	longest := w
	if h > longest {
		longest = h
	}

	if longest <= maxDim {
		return img
	}

	// Calculate new dimensions preserving aspect ratio
	scale := float64(maxDim) / float64(longest)
	newW := int(float64(w) * scale)
	newH := int(float64(h) * scale)

	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)

	return dst
}
