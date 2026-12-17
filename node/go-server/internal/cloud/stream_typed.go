// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package cloud

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
)

// =============================================================================
// TYPED SSE EVENT TYPES
// =============================================================================

// Event type constants matching the Stage 2 streaming spec.
const (
	EventMessageStart = "message_start"
	EventContentDelta = "content_delta"
	EventContentStop  = "content_stop"
	EventToolUse      = "tool_use"
	EventError        = "error"
)

// TypedStreamEvent represents a RigRun-typed SSE event from cloud streaming.
type TypedStreamEvent struct {
	EventType string      `json:"event_type"` // message_start, content_delta, content_stop, tool_use, error
	EventID   uint64      `json:"event_id"`
	Data      interface{} `json:"data"`
	StreamID  string      `json:"stream_id"`
}

// MessageStartData is the data for message_start events.
type MessageStartData struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Role  string `json:"role"`
}

// ContentDeltaData is the data for content_delta events.
type ContentDeltaData struct {
	Content string `json:"content"`
	Index   int    `json:"index"` // token index within stream
}

// ContentStopData is the data for content_stop events.
type ContentStopData struct {
	FinishReason string            `json:"finish_reason"`
	Usage        *StreamUsageStats `json:"usage,omitempty"`
}

// StreamUsageStats holds token usage for the stream.
type StreamUsageStats struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// TypedStreamCallback is called for each typed event.
type TypedStreamCallback func(event TypedStreamEvent)

// =============================================================================
// TYPED STREAM STATE
// =============================================================================

// typedStreamState tracks internal state during typed stream mapping.
type typedStreamState struct {
	started    bool
	tokenIndex int
	streamID   string
	eventSeq   uint64
}

// nextEventID returns the next monotonically increasing event ID.
func (s *typedStreamState) nextEventID() uint64 {
	id := s.eventSeq
	s.eventSeq++
	return id
}

// =============================================================================
// TYPED STREAM GLOBAL ID GENERATOR
// =============================================================================

// globalStreamID is a monotonically increasing counter for unique stream IDs.
var globalStreamID uint64

// nextStreamID returns a unique stream identifier.
func nextStreamID() string {
	id := atomic.AddUint64(&globalStreamID, 1)
	return formatStreamID(id)
}

// formatStreamID formats a numeric ID into a stream identifier string.
func formatStreamID(id uint64) string {
	// Simple format: "stream-<id>"
	buf := make([]byte, 0, 16)
	buf = append(buf, "stream-"...)
	buf = appendUint(buf, id)
	return string(buf)
}

// appendUint appends a uint64 as decimal digits to a byte slice.
func appendUint(buf []byte, v uint64) []byte {
	if v == 0 {
		return append(buf, '0')
	}
	// Find the number of digits
	var digits [20]byte
	pos := len(digits)
	for v > 0 {
		pos--
		digits[pos] = byte('0' + v%10)
		v /= 10
	}
	return append(buf, digits[pos:]...)
}

// =============================================================================
// CHUNK TO TYPED EVENT MAPPING
// =============================================================================

// mapChunkToEvents maps an OpenRouter StreamChunk to zero or more TypedStreamEvents.
// On the first chunk, a message_start event is emitted before any content_delta.
// Chunks with empty content are skipped (no delta emitted).
// When IsDone() is true, a content_stop event is emitted.
func (c *OpenRouterClient) mapChunkToEvents(chunk StreamChunk, state *typedStreamState) []TypedStreamEvent {
	var events []TypedStreamEvent

	// Emit message_start on first chunk
	if !state.started {
		state.started = true
		role := chunk.GetRole()
		if role == "" {
			role = "assistant"
		}
		events = append(events, TypedStreamEvent{
			EventType: EventMessageStart,
			EventID:   state.nextEventID(),
			StreamID:  state.streamID,
			Data: MessageStartData{
				ID:    chunk.ID,
				Model: chunk.Model,
				Role:  role,
			},
		})
	}

	// Emit content_delta for non-empty content
	content := chunk.GetContent()
	if content != "" {
		events = append(events, TypedStreamEvent{
			EventType: EventContentDelta,
			EventID:   state.nextEventID(),
			StreamID:  state.streamID,
			Data: ContentDeltaData{
				Content: content,
				Index:   state.tokenIndex,
			},
		})
		state.tokenIndex++
	}

	// Emit content_stop when stream is done
	if chunk.IsDone() {
		events = append(events, TypedStreamEvent{
			EventType: EventContentStop,
			EventID:   state.nextEventID(),
			StreamID:  state.streamID,
			Data: ContentStopData{
				FinishReason: chunk.GetFinishReason(),
			},
		})
	}

	return events
}

// =============================================================================
// TYPED STREAMING CHAT
// =============================================================================

// ChatStreamTyped performs a streaming chat completion, emitting typed events
// via the callback. It wraps ChatStream, translating raw OpenRouter chunks
// into RigRun's typed event model (message_start, content_delta, content_stop).
func (c *OpenRouterClient) ChatStreamTyped(ctx context.Context, messages []ChatMessage, callback TypedStreamCallback) error {
	state := &typedStreamState{
		streamID: nextStreamID(),
	}

	return c.ChatStream(ctx, messages, func(chunk StreamChunk) {
		events := c.mapChunkToEvents(chunk, state)
		for _, event := range events {
			callback(event)
		}
	})
}

// =============================================================================
// TOOL USE EVENT NORMALIZATION (Wave 9 T9-3)
//
// OpenRouter Anthropic models emit content_block_start/delta/stop SSE events
// for tool_use. This normalizer accumulates input_json_delta fragments and
// emits a finalized ToolUseData when content_block_stop is received.
// =============================================================================

// ToolUseData is the normalized payload for a completed tool call from OpenRouter.
type ToolUseData struct {
	ToolCallID string                 `json:"tool_call_id"`
	ToolName   string                 `json:"tool_name"`
	ToolInput  map[string]interface{} `json:"tool_input"`
}

// OpenRouterToolEvent represents a raw tool-related SSE event from OpenRouter.
// Anthropic models on OpenRouter emit content_block_start/delta/stop for tool_use.
type OpenRouterToolEvent struct {
	Type         string        `json:"type"`
	Index        int           `json:"index"`
	ContentBlock *ContentBlock `json:"content_block,omitempty"`
	Delta        *BlockDelta   `json:"delta,omitempty"`
}

// ContentBlock describes a content block within a streamed message.
type ContentBlock struct {
	Type string `json:"type"` // "text" or "tool_use"
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// BlockDelta carries incremental data for a content block.
type BlockDelta struct {
	Type        string `json:"type"`                   // "text_delta" or "input_json_delta"
	Text        string `json:"text,omitempty"`          // for text_delta
	PartialJSON string `json:"partial_json,omitempty"` // for input_json_delta
}

// ToolUseAccumulator collects streamed input_json_delta fragments for a tool call.
type ToolUseAccumulator struct {
	ToolCallID string
	ToolName   string
	jsonBuf    strings.Builder
}

// NormalizeOpenRouterToolEvent processes a raw OpenRouter SSE event and returns
// a finalized ToolUseData when a complete tool call has been received.
//
// The caller maintains accumulators keyed by content block index:
//   - content_block_start (type=tool_use) → creates accumulator
//   - content_block_delta (type=input_json_delta) → appends JSON fragment
//   - content_block_stop → finalizes and returns completed ToolUseData
func NormalizeOpenRouterToolEvent(event OpenRouterToolEvent, accumulators map[int]*ToolUseAccumulator) *ToolUseData {
	switch event.Type {
	case "content_block_start":
		if event.ContentBlock != nil && event.ContentBlock.Type == "tool_use" {
			accumulators[event.Index] = &ToolUseAccumulator{
				ToolCallID: event.ContentBlock.ID,
				ToolName:   event.ContentBlock.Name,
			}
		}
		return nil

	case "content_block_delta":
		if event.Delta != nil && event.Delta.Type == "input_json_delta" {
			if acc, ok := accumulators[event.Index]; ok {
				acc.jsonBuf.WriteString(event.Delta.PartialJSON)
			}
		}
		return nil

	case "content_block_stop":
		acc, ok := accumulators[event.Index]
		if !ok {
			return nil
		}
		delete(accumulators, event.Index)

		input := make(map[string]interface{})
		if raw := acc.jsonBuf.String(); raw != "" {
			_ = json.Unmarshal([]byte(raw), &input)
		}

		return &ToolUseData{
			ToolCallID: acc.ToolCallID,
			ToolName:   acc.ToolName,
			ToolInput:  input,
		}
	}

	return nil
}

// ToolStreamCallback is called for each completed tool call during streaming.
type ToolStreamCallback func(tool ToolUseData)
