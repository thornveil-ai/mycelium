// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// SSEWriter writes typed SSE events to an http.ResponseWriter with flushing.
type SSEWriter struct {
	w            http.ResponseWriter
	flusher      http.Flusher
	eventID      atomic.Uint64
	mu           sync.Mutex
	writeTimeout time.Duration
	traceID      string // if set, injected into all JSON event data
}

// NewSSEWriter creates a new SSEWriter. Returns an error if the ResponseWriter
// does not implement http.Flusher.
func NewSSEWriter(w http.ResponseWriter) (*SSEWriter, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("streaming: ResponseWriter does not implement http.Flusher")
	}
	return &SSEWriter{
		w:            w,
		flusher:      flusher,
		writeTimeout: DefaultWriteTimeout,
	}, nil
}

// WriteHeaders sets the required HTTP headers for SSE streaming.
func (sw *SSEWriter) WriteHeaders() {
	h := sw.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	sw.w.WriteHeader(http.StatusOK)
	sw.flusher.Flush()
}

// SetTraceID sets the trace ID that will be injected into all subsequent
// JSON event data as a "trace_id" field.
func (sw *SSEWriter) SetTraceID(id string) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.traceID = id
}

// WriteEvent writes a typed SSE event with auto-incrementing ID and JSON-encoded data.
func (sw *SSEWriter) WriteEvent(eventType string, data interface{}) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("streaming: marshal event data: %w", err)
	}

	// Inject trace_id into JSON objects when set.
	if sw.traceID != "" && len(encoded) > 0 && encoded[0] == '{' {
		encoded = injectTraceID(encoded, sw.traceID)
	}

	id := sw.eventID.Add(1)

	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err = fmt.Fprintf(sw.w, "id: %d\nevent: %s\ndata: %s\n\n", id, eventType, encoded)
	if err != nil {
		return fmt.Errorf("streaming: write event: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// injectTraceID prepends a "trace_id" field into a JSON object byte slice.
func injectTraceID(encoded []byte, traceID string) []byte {
	prefix := []byte(`{"trace_id":"` + traceID + `",`)
	// Replace the leading '{' with the prefix.
	return append(prefix, encoded[1:]...)
}

// WriteHeartbeat writes a comment-only heartbeat event.
func (sw *SSEWriter) WriteHeartbeat() error {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err := fmt.Fprint(sw.w, ": heartbeat\n\n")
	if err != nil {
		return fmt.Errorf("streaming: write heartbeat: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// WriteDone writes the stream termination sentinel.
func (sw *SSEWriter) WriteDone() error {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err := fmt.Fprint(sw.w, "data: [DONE]\n\n")
	if err != nil {
		return fmt.Errorf("streaming: write done: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// WriteRetry writes an SSE retry directive with the given interval in milliseconds.
func (sw *SSEWriter) WriteRetry(ms int) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err := fmt.Fprintf(sw.w, "retry: %d\n\n", ms)
	if err != nil {
		return fmt.Errorf("streaming: write retry: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// ReplayFrom replays buffered events starting after the given lastEventID.
// Holds the write lock for the entire replay to prevent new events from
// interleaving with replayed events (which would cause out-of-order delivery).
func (sw *SSEWriter) ReplayFrom(buffer *EventBuffer, lastEventID uint64) error {
	events := buffer.After(lastEventID)
	if len(events) == 0 {
		return nil
	}

	sw.mu.Lock()
	defer sw.mu.Unlock()

	for _, evt := range events {
		_, err := fmt.Fprintf(sw.w, "id: %d\nevent: %s\ndata: %s\n\n", evt.ID, evt.EventType, evt.Data)
		if err != nil {
			return fmt.Errorf("streaming: replay event %d: %w", evt.ID, err)
		}
		sw.flusher.Flush()
	}

	// Update eventID to the latest replayed event so subsequent WriteEvent
	// calls generate IDs that follow the replayed sequence.
	lastReplayed := events[len(events)-1].ID
	for {
		current := sw.eventID.Load()
		if lastReplayed <= current {
			break
		}
		if sw.eventID.CompareAndSwap(current, lastReplayed) {
			break
		}
	}
	return nil
}

// WriteEventBuffered writes a typed SSE event and simultaneously records it
// in the given EventBuffer for reconnection replay. If buffer is nil, it
// behaves identically to WriteEvent.
func (sw *SSEWriter) WriteEventBuffered(eventType string, data interface{}, buffer *EventBuffer) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("streaming: marshal event data: %w", err)
	}

	// Inject trace_id into JSON objects when set.
	if sw.traceID != "" && len(encoded) > 0 && encoded[0] == '{' {
		encoded = injectTraceID(encoded, sw.traceID)
	}

	id := sw.eventID.Add(1)

	// Record in buffer before writing to ensure the event is replayable
	// even if the write fails partway through.
	if buffer != nil {
		buffer.Add(Event{
			ID:        id,
			EventType: eventType,
			Data:      encoded,
			Timestamp: time.Now(),
		})
	}

	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err = fmt.Fprintf(sw.w, "id: %d\nevent: %s\ndata: %s\n\n", id, eventType, encoded)
	if err != nil {
		return fmt.Errorf("streaming: write event: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// WriteDataBuffered writes a bare SSE data frame (no event type) with auto-incrementing
// ID and records it in the given EventBuffer. Used for OpenAI-compatible "data: {...}\n\n"
// chunks where the event type is omitted.
func (sw *SSEWriter) WriteDataBuffered(data interface{}, buffer *EventBuffer) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("streaming: marshal data: %w", err)
	}

	// Inject trace_id into JSON objects when set.
	if sw.traceID != "" && len(encoded) > 0 && encoded[0] == '{' {
		encoded = injectTraceID(encoded, sw.traceID)
	}

	id := sw.eventID.Add(1)

	if buffer != nil {
		buffer.Add(Event{
			ID:        id,
			EventType: "", // bare data frame
			Data:      encoded,
			Timestamp: time.Now(),
		})
	}

	sw.mu.Lock()
	defer sw.mu.Unlock()

	_, err = fmt.Fprintf(sw.w, "id: %d\ndata: %s\n\n", id, encoded)
	if err != nil {
		return fmt.Errorf("streaming: write data: %w", err)
	}
	sw.flusher.Flush()
	return nil
}

// GetLastEventID returns the current event counter value.
func (sw *SSEWriter) GetLastEventID() uint64 {
	return sw.eventID.Load()
}
