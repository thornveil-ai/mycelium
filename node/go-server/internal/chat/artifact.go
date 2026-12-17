// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// ============================================================================
// ARTIFACT TYPES
// ============================================================================

// ArtifactType defines the kind of artifact content.
type ArtifactType string

const (
	// ArtifactCode is executable or displayable code.
	ArtifactCode ArtifactType = "code"
	// ArtifactDocument is a text document (markdown, plain text, etc.).
	ArtifactDocument ArtifactType = "document"
	// ArtifactMermaid is a Mermaid diagram definition.
	ArtifactMermaid ArtifactType = "mermaid"
	// ArtifactHTML is standalone HTML content.
	ArtifactHTML ArtifactType = "html"
	// ArtifactSVG is an SVG graphic.
	ArtifactSVG ArtifactType = "svg"
	// ArtifactReact is a React component.
	ArtifactReact ArtifactType = "react-component"
)

// ValidArtifactTypes is the set of valid artifact types.
var ValidArtifactTypes = map[ArtifactType]bool{
	ArtifactCode:     true,
	ArtifactDocument: true,
	ArtifactMermaid:  true,
	ArtifactHTML:     true,
	ArtifactSVG:      true,
	ArtifactReact:    true,
}

// ============================================================================
// ARTIFACT VERSION
// ============================================================================

// ArtifactVersion represents a single version of an artifact's content.
type ArtifactVersion struct {
	ID        string    `json:"id"`
	Version   int       `json:"version"`
	Content   string    `json:"content"`
	Language  string    `json:"language,omitempty"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	MessageID string    `json:"message_id"`
}

// ============================================================================
// ARTIFACT
// ============================================================================

// Artifact represents a discrete piece of content (code, document, diagram, etc.)
// created during a conversation, with version history.
type Artifact struct {
	ID             string            `json:"id"`
	ConversationID string            `json:"conversation_id"`
	Type           ArtifactType      `json:"type"`
	Title          string            `json:"title"`
	CurrentVersion int               `json:"current_version"`
	Versions       []ArtifactVersion `json:"versions"`
	Classification string            `json:"classification"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	Metadata       json.RawMessage   `json:"metadata,omitempty"`
}

// NewArtifact creates a new Artifact with the given parameters.
func NewArtifact(conversationID, title string, artType ArtifactType, classification string) *Artifact {
	now := time.Now()
	if classification == "" {
		classification = "unclassified"
	}
	return &Artifact{
		ID:             "art_" + uuid.New().String(),
		ConversationID: conversationID,
		Type:           artType,
		Title:          title,
		CurrentVersion: 0,
		Versions:       []ArtifactVersion{},
		Classification: classification,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

// AddVersion appends a new version to the artifact and returns it.
func (a *Artifact) AddVersion(content, language, title, messageID string) *ArtifactVersion {
	a.CurrentVersion++
	v := ArtifactVersion{
		ID:        "artv_" + uuid.New().String(),
		Version:   a.CurrentVersion,
		Content:   content,
		Language:  language,
		Title:     title,
		CreatedAt: time.Now(),
		MessageID: messageID,
	}
	a.Versions = append(a.Versions, v)
	a.UpdatedAt = v.CreatedAt
	if title != "" {
		a.Title = title
	}
	return &v
}
