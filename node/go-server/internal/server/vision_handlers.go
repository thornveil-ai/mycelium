// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"log"
	"path/filepath"

	"github.com/jeranaias/mycelium/internal/cloud"
	"github.com/jeranaias/mycelium/internal/files"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/security"
)

// =============================================================================
// IMAGE RESOLUTION FOR LLM BACKENDS
// =============================================================================

// ResolvedImage holds the base64-encoded image data in both Ollama and
// OpenRouter formats, along with metadata for audit logging.
type ResolvedImage struct {
	// FileID is the ID of the source file.
	FileID string

	// Base64Data is the raw base64 string (no data URI prefix) for Ollama.
	Base64Data string

	// DataURI is the full data URI (data:image/jpeg;base64,...) for OpenRouter.
	DataURI string

	// MimeType is the resolved MIME type of the image.
	MimeType string

	// OriginalFilename is the original filename from metadata, for audit logging.
	OriginalFilename string
}

// resolveImageFiles resolves file IDs to base64-encoded image data for LLM backends.
// Returns a slice of resolved images and a slice of non-image file IDs that
// should be handled by the existing text-injection path.
//
// NIST AU-2: Logs classification audit events for image submissions.
func (s *Server) resolveImageFiles(fileIDs []string, userID string) (images []ResolvedImage, textFileIDs []string) {
	s.mu.RLock()
	store := s.fileStore
	storagePath := s.fileStoragePath
	s.mu.RUnlock()

	if store == nil || storagePath == "" {
		return nil, fileIDs
	}

	for _, fileID := range fileIDs {
		meta, err := store.Get(fileID)
		if err != nil {
			log.Printf("[vision] file %s not found: %v", fileID, err)
			textFileIDs = append(textFileIDs, fileID)
			continue
		}

		// Verify ownership
		if userID != "" && meta.UserID != userID {
			log.Printf("[vision] file %s ownership mismatch", fileID)
			continue
		}

		// Check if it's an image
		if !files.IsImageMimeType(meta.MimeType) {
			textFileIDs = append(textFileIDs, fileID)
			continue
		}

		// Resolve file path on disk
		ext := filepath.Ext(meta.Filename)
		filePath := filepath.Join(storagePath, meta.UserID, meta.ID+ext)

		// Resolve image to base64
		base64Data, dataURI, resolveErr := files.ResolveImageForLLM(filePath, meta.MimeType)
		if resolveErr != nil {
			log.Printf("[vision] failed to resolve image %s: %v", fileID, resolveErr)
			continue
		}

		images = append(images, ResolvedImage{
			FileID:           fileID,
			Base64Data:       base64Data,
			DataURI:          dataURI,
			MimeType:         meta.MimeType,
			OriginalFilename: meta.OriginalFilename,
		})

		// AU-2: Classification audit for image submission
		security.AuditLogEvent(userID, "IMAGE_SUBMITTED_TO_LLM", map[string]string{
			"file_id":  fileID,
			"filename": meta.OriginalFilename,
			"mime":     meta.MimeType,
		})
	}

	return images, textFileIDs
}

// injectImagesToOllamaMessages adds resolved images to the last user message
// in an Ollama message slice. Images are added as base64 data in the Images field.
func injectImagesToOllamaMessages(messages []ollama.Message, images []ResolvedImage) []ollama.Message {
	if len(images) == 0 {
		return messages
	}

	// Find the last user message and add images to it
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			imageData := make([]string, len(images))
			for j, img := range images {
				imageData[j] = img.Base64Data
			}
			messages[i].Images = imageData
			log.Printf("VISION_INJECT_OLLAMA | images=%d last_user_msg_idx=%d", len(images), i)
			break
		}
	}

	return messages
}

// injectImagesToCloudMessages adds resolved images to the last user message
// in a cloud ChatMessage slice. Images are added as data URIs for multimodal content.
func injectImagesToCloudMessages(messages []cloud.ChatMessage, images []ResolvedImage) []cloud.ChatMessage {
	if len(images) == 0 {
		return messages
	}

	// Find the last user message and add images to it
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			imageURIs := make([]string, len(images))
			for j, img := range images {
				imageURIs[j] = img.DataURI
			}
			messages[i].Images = imageURIs
			log.Printf("VISION_INJECT_CLOUD | images=%d last_user_msg_idx=%d", len(images), i)
			break
		}
	}

	return messages
}
