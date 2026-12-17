// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"strings"

	"github.com/google/uuid"
	"github.com/jeranaias/mycelium/internal/chat"
)

// ============================================================================
// ARTIFACT STREAMING PARSER
//
// A state machine that detects <artifact> tags in LLM streaming output and
// routes content to the appropriate callback. Handles partial tags across
// chunk boundaries by buffering incomplete tag sequences.
// ============================================================================

// ArtifactParserCallbacks defines the callbacks invoked by the parser.
type ArtifactParserCallbacks struct {
	OnArtifactStart func(id string, artType chat.ArtifactType, title string, language string)
	OnArtifactDelta func(id string, content string)
	OnArtifactStop  func(id string)
	OnTextDelta     func(text string)
}

// ArtifactParser is a streaming parser that detects <artifact>...</artifact>
// tags in LLM output and separates artifact content from regular text.
type ArtifactParser struct {
	callbacks    ArtifactParserCallbacks
	buffer       strings.Builder
	inArtifact   bool
	currentID    string
	currentType  chat.ArtifactType
	currentTitle string
	currentLang  string
}

// NewArtifactParser creates a new ArtifactParser with the given callbacks.
func NewArtifactParser(callbacks ArtifactParserCallbacks) *ArtifactParser {
	return &ArtifactParser{
		callbacks: callbacks,
	}
}

// Feed processes a chunk of streaming text. It detects <artifact> opening and
// </artifact> closing tags, routing content to the appropriate callbacks.
// Partial tags at chunk boundaries are buffered until more data arrives.
func (p *ArtifactParser) Feed(text string) {
	p.buffer.WriteString(text)
	p.process()
}

// Flush emits any remaining buffered content. Call this after the stream ends.
func (p *ArtifactParser) Flush() {
	remaining := p.buffer.String()
	if remaining == "" {
		return
	}
	p.buffer.Reset()

	if p.inArtifact {
		// Stream ended mid-artifact; emit remaining as artifact content
		// then close the artifact.
		if p.callbacks.OnArtifactDelta != nil {
			p.callbacks.OnArtifactDelta(p.currentID, remaining)
		}
		if p.callbacks.OnArtifactStop != nil {
			p.callbacks.OnArtifactStop(p.currentID)
		}
		p.inArtifact = false
	} else {
		if p.callbacks.OnTextDelta != nil {
			p.callbacks.OnTextDelta(remaining)
		}
	}
}

// process drains the buffer, emitting callbacks as complete tags are found.
func (p *ArtifactParser) process() {
	for {
		content := p.buffer.String()
		if content == "" {
			return
		}

		if p.inArtifact {
			// Look for closing tag.
			closeIdx := strings.Index(content, "</artifact>")
			if closeIdx >= 0 {
				// Emit content before the closing tag.
				if closeIdx > 0 && p.callbacks.OnArtifactDelta != nil {
					p.callbacks.OnArtifactDelta(p.currentID, content[:closeIdx])
				}
				// Emit artifact stop.
				if p.callbacks.OnArtifactStop != nil {
					p.callbacks.OnArtifactStop(p.currentID)
				}
				p.inArtifact = false
				// Advance past the closing tag.
				p.buffer.Reset()
				p.buffer.WriteString(content[closeIdx+len("</artifact>"):])
				continue
			}

			// Check if we might have a partial closing tag at the end.
			// "</artifact>" is 11 chars; buffer up to 10 chars that could be a partial match.
			if partialCloseLen := p.partialClosingTagLen(content); partialCloseLen > 0 {
				// Emit everything before the potential partial tag.
				safe := content[:len(content)-partialCloseLen]
				if safe != "" && p.callbacks.OnArtifactDelta != nil {
					p.callbacks.OnArtifactDelta(p.currentID, safe)
				}
				p.buffer.Reset()
				p.buffer.WriteString(content[len(content)-partialCloseLen:])
				return // Wait for more data.
			}

			// No closing tag or partial; emit all as artifact content.
			if p.callbacks.OnArtifactDelta != nil {
				p.callbacks.OnArtifactDelta(p.currentID, content)
			}
			p.buffer.Reset()
			return
		}

		// Not in artifact — look for opening tag.
		openIdx := strings.Index(content, "<artifact")
		if openIdx < 0 {
			// Check for partial opening tag at end of buffer.
			if partialOpenLen := p.partialOpeningTagLen(content); partialOpenLen > 0 {
				safe := content[:len(content)-partialOpenLen]
				if safe != "" && p.callbacks.OnTextDelta != nil {
					p.callbacks.OnTextDelta(safe)
				}
				p.buffer.Reset()
				p.buffer.WriteString(content[len(content)-partialOpenLen:])
				return // Wait for more data.
			}
			// No artifact tag; emit all as text.
			if p.callbacks.OnTextDelta != nil {
				p.callbacks.OnTextDelta(content)
			}
			p.buffer.Reset()
			return
		}

		// Emit text before the opening tag.
		if openIdx > 0 && p.callbacks.OnTextDelta != nil {
			p.callbacks.OnTextDelta(content[:openIdx])
		}

		// Find the end of the opening tag (the closing '>').
		tagStart := content[openIdx:]
		closeAngle := strings.Index(tagStart, ">")
		if closeAngle < 0 {
			// Incomplete opening tag; keep it in buffer and wait.
			p.buffer.Reset()
			p.buffer.WriteString(tagStart)
			return
		}

		// Parse the complete opening tag.
		fullTag := tagStart[:closeAngle+1]
		p.parseOpeningTag(fullTag)

		// Advance past the opening tag.
		p.buffer.Reset()
		p.buffer.WriteString(tagStart[closeAngle+1:])
		continue
	}
}

// parseOpeningTag extracts attributes from an <artifact ...> tag and fires the
// OnArtifactStart callback.
func (p *ArtifactParser) parseOpeningTag(tag string) {
	p.currentID = "art_" + uuid.New().String()
	p.currentType = chat.ArtifactCode
	p.currentTitle = ""
	p.currentLang = ""

	// Extract type attribute.
	if val := extractAttr(tag, "type"); val != "" {
		artType := chat.ArtifactType(val)
		if chat.ValidArtifactTypes[artType] {
			p.currentType = artType
		}
	}

	// Extract language attribute.
	if val := extractAttr(tag, "language"); val != "" {
		p.currentLang = val
	}

	// Extract title attribute.
	if val := extractAttr(tag, "title"); val != "" {
		p.currentTitle = val
	}

	p.inArtifact = true

	if p.callbacks.OnArtifactStart != nil {
		p.callbacks.OnArtifactStart(p.currentID, p.currentType, p.currentTitle, p.currentLang)
	}
}

// extractAttr extracts the value of a named attribute from an HTML-like tag string.
// Supports both single and double quoted values.
func extractAttr(tag, name string) string {
	search := name + "=\""
	idx := strings.Index(tag, search)
	if idx < 0 {
		// Try single quotes.
		search = name + "='"
		idx = strings.Index(tag, search)
		if idx < 0 {
			return ""
		}
	}
	start := idx + len(search)
	quote := tag[idx+len(name)+1] // The quote character used.
	end := strings.IndexByte(tag[start:], quote)
	if end < 0 {
		return ""
	}
	return tag[start : start+end]
}

// partialClosingTagLen checks if the end of content could be the start of "</artifact>".
// Returns the length of the potential partial match, or 0 if none.
func (p *ArtifactParser) partialClosingTagLen(content string) int {
	const closeTag = "</artifact>"
	maxCheck := len(closeTag) - 1
	if maxCheck > len(content) {
		maxCheck = len(content)
	}
	for n := maxCheck; n >= 1; n-- {
		if strings.HasSuffix(content, closeTag[:n]) {
			return n
		}
	}
	return 0
}

// partialOpeningTagLen checks if the end of content could be the start of "<artifact".
// Returns the length of the potential partial match, or 0 if none.
func (p *ArtifactParser) partialOpeningTagLen(content string) int {
	const openPrefix = "<artifact"
	maxCheck := len(openPrefix) - 1
	if maxCheck > len(content) {
		maxCheck = len(content)
	}
	for n := maxCheck; n >= 1; n-- {
		if strings.HasSuffix(content, openPrefix[:n]) {
			return n
		}
	}
	return 0
}
