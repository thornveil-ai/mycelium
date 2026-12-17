// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWriteEvent(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	data := map[string]string{"text": "hello"}
	if err := sw.WriteEvent(EventContentDelta, data); err != nil {
		t.Fatal(err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "id: 1\n") {
		t.Errorf("expected id: 1, got: %s", body)
	}
	if !strings.Contains(body, "event: content_delta\n") {
		t.Errorf("expected event: content_delta, got: %s", body)
	}
	if !strings.Contains(body, `data: {"text":"hello"}`) {
		t.Errorf("expected JSON data, got: %s", body)
	}
	if !strings.HasSuffix(body, "\n\n") {
		t.Errorf("expected trailing double newline, got: %q", body)
	}
}

func TestWriteHeartbeat(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	if err := sw.WriteHeartbeat(); err != nil {
		t.Fatal(err)
	}

	expected := ": heartbeat\n\n"
	if got := rec.Body.String(); got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestWriteDone(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	if err := sw.WriteDone(); err != nil {
		t.Fatal(err)
	}

	expected := "data: [DONE]\n\n"
	if got := rec.Body.String(); got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestWriteRetry(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	if err := sw.WriteRetry(5000); err != nil {
		t.Fatal(err)
	}

	expected := "retry: 5000\n\n"
	if got := rec.Body.String(); got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestWriteHeaders(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	sw.WriteHeaders()

	h := rec.Header()
	if ct := h.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if cc := h.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if conn := h.Get("Connection"); conn != "keep-alive" {
		t.Errorf("Connection = %q, want keep-alive", conn)
	}
	if xab := h.Get("X-Accel-Buffering"); xab != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", xab)
	}
	if rec.Code != 200 {
		t.Errorf("status code = %d, want 200", rec.Code)
	}
}

func TestAutoIncrementID(t *testing.T) {	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 5; i++ {
		if err := sw.WriteEvent(EventContentDelta, "tok"); err != nil {
			t.Fatal(err)
		}
	}

	if got := sw.GetLastEventID(); got != 5 {
		t.Errorf("GetLastEventID() = %d, want 5", got)
	}

	body := rec.Body.String()
	for i := 1; i <= 5; i++ {
		needle := "id: " + strings.TrimSpace(strings.Replace("X", "X", "", 0))
		_ = needle
	}
	// Verify sequential IDs appear in output.
	if !strings.Contains(body, "id: 1\n") || !strings.Contains(body, "id: 5\n") {
		t.Errorf("expected sequential IDs 1..5 in output:\n%s", body)
	}
}

func TestReplayFrom(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(10)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(Event{
			ID:        i,
			EventType: EventContentDelta,
			Data:      []byte(`{"seq":` + strings.TrimSpace("") + `}`),
			Timestamp: time.Now(),
		})
	}
	// Overwrite with proper data
	buf.Clear()
	for i := uint64(1); i <= 5; i++ {
		buf.Add(Event{
			ID:        i,
			EventType: EventContentDelta,
			Data:      []byte(`{"seq":` + string(rune('0'+i)) + `}`),
			Timestamp: time.Now(),
		})
	}

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	// Replay events after ID 3 (should get 4 and 5).
	if err := sw.ReplayFrom(buf, 3); err != nil {
		t.Fatal(err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "id: 4\n") {
		t.Errorf("expected replayed event id 4, got:\n%s", body)
	}
	if !strings.Contains(body, "id: 5\n") {
		t.Errorf("expected replayed event id 5, got:\n%s", body)
	}
	if strings.Contains(body, "id: 3\n") {
		t.Errorf("should not contain event id 3, got:\n%s", body)
	}
}

func TestWriteEventBuffered(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	buf := NewEventBuffer(10)
	data := map[string]string{"text": "buffered hello"}

	if err := sw.WriteEventBuffered(EventContentDelta, data, buf); err != nil {
		t.Fatal(err)
	}

	// Verify SSE output contains id, event, and data.
	body := rec.Body.String()
	if !strings.Contains(body, "id: 1\n") {
		t.Errorf("expected id: 1, got: %s", body)
	}
	if !strings.Contains(body, "event: content_delta\n") {
		t.Errorf("expected event: content_delta, got: %s", body)
	}
	if !strings.Contains(body, `"text":"buffered hello"`) {
		t.Errorf("expected JSON data, got: %s", body)
	}

	// Verify event was recorded in buffer.
	if buf.Len() != 1 {
		t.Fatalf("buffer.Len() = %d, want 1", buf.Len())
	}
	events := buf.After(0)
	if len(events) != 1 {
		t.Fatalf("After(0) returned %d events, want 1", len(events))
	}
	if events[0].ID != 1 {
		t.Errorf("buffered event ID = %d, want 1", events[0].ID)
	}
	if events[0].EventType != EventContentDelta {
		t.Errorf("buffered event type = %q, want %q", events[0].EventType, EventContentDelta)
	}
}

func TestWriteEventBuffered_NilBuffer(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	// Should work identically to WriteEvent when buffer is nil.
	if err := sw.WriteEventBuffered(EventContentDelta, "test", nil); err != nil {
		t.Fatal(err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "id: 1\n") {
		t.Errorf("expected id: 1, got: %s", body)
	}
}

func TestWriteDataBuffered(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	buf := NewEventBuffer(10)
	data := map[string]string{"content": "hello world"}

	if err := sw.WriteDataBuffered(data, buf); err != nil {
		t.Fatal(err)
	}

	// Verify SSE output: bare data frame with id but no event type.
	body := rec.Body.String()
	if !strings.Contains(body, "id: 1\n") {
		t.Errorf("expected id: 1, got: %s", body)
	}
	// Should NOT contain "event:" line (bare data frame).
	if strings.Contains(body, "event:") {
		t.Errorf("bare data frame should not have event type, got: %s", body)
	}
	if !strings.Contains(body, `data: {"content":"hello world"}`) {
		t.Errorf("expected JSON data, got: %s", body)
	}

	// Verify buffered.
	if buf.Len() != 1 {
		t.Fatalf("buffer.Len() = %d, want 1", buf.Len())
	}
	events := buf.After(0)
	if events[0].EventType != "" {
		t.Errorf("bare data frame should have empty event type, got %q", events[0].EventType)
	}
}

func TestWriteEventBuffered_MultipleEventsReplayable(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	buf := NewEventBuffer(100)

	// Write 5 events.
	for i := 0; i < 5; i++ {
		if err := sw.WriteEventBuffered(EventContentDelta, map[string]int{"seq": i}, buf); err != nil {
			t.Fatal(err)
		}
	}

	// Buffer should have 5 events.
	if buf.Len() != 5 {
		t.Fatalf("buffer.Len() = %d, want 5", buf.Len())
	}

	// Replay from event 3 onto a new writer (simulates reconnection).
	rec2 := httptest.NewRecorder()
	sw2, err := NewSSEWriter(rec2)
	if err != nil {
		t.Fatal(err)
	}

	if err := sw2.ReplayFrom(buf, 3); err != nil {
		t.Fatal(err)
	}

	body := rec2.Body.String()
	// Should contain events 4 and 5.
	if !strings.Contains(body, "id: 4\n") {
		t.Errorf("expected replayed event id 4, got:\n%s", body)
	}
	if !strings.Contains(body, "id: 5\n") {
		t.Errorf("expected replayed event id 5, got:\n%s", body)
	}
	// Should NOT contain events 1-3.
	if strings.Contains(body, "id: 1\n") || strings.Contains(body, "id: 2\n") || strings.Contains(body, "id: 3\n") {
		t.Errorf("should not contain events 1-3, got:\n%s", body)
	}
}

func TestSSEErrorEvent_WriteEvent(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	errEvt := SSEErrorEvent{
		Code:    "stream_interrupted",
		Message: "Response may be incomplete",
		Retry:   true,
	}

	if err := sw.WriteEvent(EventError, errEvt); err != nil {
		t.Fatal(err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "id: 1\n") {
		t.Errorf("expected id: 1, got: %s", body)
	}
	if !strings.Contains(body, "event: error\n") {
		t.Errorf("expected event: error, got: %s", body)
	}
	if !strings.Contains(body, `"code":"stream_interrupted"`) {
		t.Errorf("expected code field, got: %s", body)
	}
	if !strings.Contains(body, `"message":"Response may be incomplete"`) {
		t.Errorf("expected message field, got: %s", body)
	}
	if !strings.Contains(body, `"retry":true`) {
		t.Errorf("expected retry:true field, got: %s", body)
	}
}

func TestSSEErrorEvent_Buffered(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	sw, err := NewSSEWriter(rec)
	if err != nil {
		t.Fatal(err)
	}

	buf := NewEventBuffer(10)
	errEvt := SSEErrorEvent{
		Code:    "backend_error",
		Message: "Internal error",
		Retry:   false,
	}

	if err := sw.WriteEventBuffered(EventError, errEvt, buf); err != nil {
		t.Fatal(err)
	}

	// Verify buffer captured the error event.
	if buf.Len() != 1 {
		t.Fatalf("buffer.Len() = %d, want 1", buf.Len())
	}
	events := buf.After(0)
	if events[0].EventType != EventError {
		t.Errorf("buffered event type = %q, want %q", events[0].EventType, EventError)
	}
	if !strings.Contains(string(events[0].Data), `"code":"backend_error"`) {
		t.Errorf("buffered data should contain code, got: %s", string(events[0].Data))
	}
}
