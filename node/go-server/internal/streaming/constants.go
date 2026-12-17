// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import "time"

// SSE Event Types (from Stage 2 API Contract Section 3.2)
const (
	EventMessageStart  = "message_start"
	EventContentDelta  = "content_delta"
	EventContentStop   = "content_stop"
	EventToolUse       = "tool_use"
	EventError         = "error"
	EventHeartbeat     = "" // Comment-only event (: heartbeat)
	EventThinkingStart = "thinking_start"
	EventThinkingDelta = "thinking_delta"
	EventThinkingStop  = "thinking_stop"
)

// StreamState represents the current state of a streaming connection.
type StreamState string

const (
	StateInitializing StreamState = "initializing"
	StateStreaming     StreamState = "streaming"
	StatePaused       StreamState = "paused"
	StateComplete     StreamState = "complete"
	StateCancelled    StreamState = "cancelled"
	StateError        StreamState = "error"
)

// SSEErrorEvent is a structured error payload for SSE error events.
// Use with SSEWriter.WriteEvent("error", SSEErrorEvent{...}) to send
// a machine-parseable error to the client before closing the stream.
type SSEErrorEvent struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Retry   bool   `json:"retry"`
}

// Default configuration values
const (
	DefaultHeartbeatInterval   = 15 * time.Second
	DefaultBatchInterval       = 50 * time.Millisecond
	DefaultMaxStreamDuration   = 30 * time.Minute
	DefaultIdleTimeout         = 120 * time.Second
	DefaultEventBufferSize     = 100
	DefaultBufferRetention     = 60 * time.Second
	DefaultWriteTimeout        = 5 * time.Second
	DefaultMaxConcurrentStreams = 3
)
