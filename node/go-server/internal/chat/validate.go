// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"fmt"
	"unicode/utf8"
)

// ============================================================================
// VALIDATION CONSTANTS
// ============================================================================

const (
	// MaxTitleLength is the maximum length for a conversation title.
	MaxTitleLength = 200

	// MaxContentLength is the maximum length for message text content (100KB).
	MaxContentLength = 100 * 1024

	// MaxTags is the maximum number of tags on a conversation.
	MaxTags = 20

	// MaxTagLength is the maximum length for a single tag.
	MaxTagLength = 50
)

// ============================================================================
// VALIDATION ERRORS
// ============================================================================

// ValidationError represents an input validation failure.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("validation error: %s: %s", e.Field, e.Message)
}

// ============================================================================
// VALIDATORS
// ============================================================================

// ValidateTitle checks that a title is between 1 and MaxTitleLength characters.
func ValidateTitle(title string) error {
	n := utf8.RuneCountInString(title)
	if n == 0 {
		return &ValidationError{Field: "title", Message: "title is required"}
	}
	if n > MaxTitleLength {
		return &ValidationError{Field: "title", Message: fmt.Sprintf("title must be at most %d characters", MaxTitleLength)}
	}
	return nil
}

// ValidateModel checks that a model name is non-empty.
func ValidateModel(model string) error {
	if model == "" {
		return &ValidationError{Field: "model", Message: "model is required"}
	}
	return nil
}

// ValidateClassification checks that the classification is a valid enum value.
func ValidateClassification(classification string) error {
	if !ValidClassifications[classification] {
		return &ValidationError{Field: "classification", Message: fmt.Sprintf("classification must be one of: unclassified, cui, confidential, secret, top_secret")}
	}
	return nil
}

// ValidateRole checks that a message role is valid.
func ValidateRole(role MessageRole) error {
	if !ValidRoles[role] {
		return &ValidationError{Field: "role", Message: fmt.Sprintf("role must be one of: user, assistant, system, tool")}
	}
	return nil
}

// ValidateContentText checks that message text content does not exceed MaxContentLength.
func ValidateContentText(text string) error {
	if len(text) > MaxContentLength {
		return &ValidationError{Field: "content.text", Message: fmt.Sprintf("content text must be at most %d bytes", MaxContentLength)}
	}
	return nil
}

// ValidateTags checks that the tags list has at most MaxTags entries, each at most MaxTagLength.
func ValidateTags(tags []string) error {
	if len(tags) > MaxTags {
		return &ValidationError{Field: "tags", Message: fmt.Sprintf("at most %d tags allowed", MaxTags)}
	}
	for i, tag := range tags {
		n := utf8.RuneCountInString(tag)
		if n == 0 {
			return &ValidationError{Field: "tags", Message: fmt.Sprintf("tag at index %d is empty", i)}
		}
		if n > MaxTagLength {
			return &ValidationError{Field: "tags", Message: fmt.Sprintf("tag at index %d exceeds %d characters", i, MaxTagLength)}
		}
	}
	return nil
}

// ValidateCreateConversation validates a CreateConversationRequest.
func ValidateCreateConversation(req CreateConversationRequest) error {
	if err := ValidateTitle(req.Title); err != nil {
		return err
	}
	if err := ValidateModel(req.Model); err != nil {
		return err
	}
	classification := req.Classification
	if classification == "" {
		classification = "unclassified"
	}
	if err := ValidateClassification(classification); err != nil {
		return err
	}
	return nil
}

// ValidateAddMessage validates an AddMessageRequest.
func ValidateAddMessage(req AddMessageRequest) error {
	if err := ValidateRole(req.Role); err != nil {
		return err
	}
	if req.Content.Type == "text" {
		if err := ValidateContentText(req.Content.Text); err != nil {
			return err
		}
	}
	return nil
}
