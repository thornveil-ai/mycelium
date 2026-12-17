// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build !airgap

package cloud

import (
	"testing"
)

// makeChunk creates a StreamChunk for testing with the given content, role, and finish reason.
func makeChunk(id, model, content, role, finishReason string) StreamChunk {
	chunk := StreamChunk{
		ID:    id,
		Model: model,
	}
	chunk.Choices = append(chunk.Choices, struct {
		Delta struct {
			Content string `json:"content"`
			Role    string `json:"role,omitempty"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	}{
		Delta: struct {
			Content string `json:"content"`
			Role    string `json:"role,omitempty"`
		}{
			Content: content,
			Role:    role,
		},
		FinishReason: finishReason,
	})
	return chunk
}

func TestTypedStreamEmitsMessageStart(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-1"}

	// First chunk with role
	chunk := makeChunk("msg-1", "anthropic/claude-3-sonnet", "Hello", "assistant", "")
	events := client.mapChunkToEvents(chunk, state)

	if len(events) < 1 {
		t.Fatalf("expected at least 1 event, got %d", len(events))
	}

	first := events[0]
	if first.EventType != EventMessageStart {
		t.Errorf("expected event type %q, got %q", EventMessageStart, first.EventType)
	}
	if first.StreamID != "test-stream-1" {
		t.Errorf("expected stream ID %q, got %q", "test-stream-1", first.StreamID)
	}

	data, ok := first.Data.(MessageStartData)
	if !ok {
		t.Fatalf("expected MessageStartData, got %T", first.Data)
	}
	if data.ID != "msg-1" {
		t.Errorf("expected ID %q, got %q", "msg-1", data.ID)
	}
	if data.Model != "anthropic/claude-3-sonnet" {
		t.Errorf("expected Model %q, got %q", "anthropic/claude-3-sonnet", data.Model)
	}
	if data.Role != "assistant" {
		t.Errorf("expected Role %q, got %q", "assistant", data.Role)
	}
}

func TestTypedStreamEmitsContentDelta(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-2", started: true}

	chunk := makeChunk("msg-1", "anthropic/claude-3-sonnet", "world", "", "")
	events := client.mapChunkToEvents(chunk, state)

	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}

	ev := events[0]
	if ev.EventType != EventContentDelta {
		t.Errorf("expected event type %q, got %q", EventContentDelta, ev.EventType)
	}

	data, ok := ev.Data.(ContentDeltaData)
	if !ok {
		t.Fatalf("expected ContentDeltaData, got %T", ev.Data)
	}
	if data.Content != "world" {
		t.Errorf("expected content %q, got %q", "world", data.Content)
	}
	if data.Index != 0 {
		t.Errorf("expected index 0, got %d", data.Index)
	}
}

func TestTypedStreamEmitsContentStop(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-3", started: true}

	chunk := makeChunk("msg-1", "anthropic/claude-3-sonnet", "", "", "stop")
	events := client.mapChunkToEvents(chunk, state)

	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}

	ev := events[0]
	if ev.EventType != EventContentStop {
		t.Errorf("expected event type %q, got %q", EventContentStop, ev.EventType)
	}

	data, ok := ev.Data.(ContentStopData)
	if !ok {
		t.Fatalf("expected ContentStopData, got %T", ev.Data)
	}
	if data.FinishReason != "stop" {
		t.Errorf("expected finish reason %q, got %q", "stop", data.FinishReason)
	}
}

func TestTypedStreamEventSequence(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-4"}

	var allEvents []TypedStreamEvent

	// First chunk: role + content
	chunk1 := makeChunk("msg-1", "gpt-4o", "Hello", "assistant", "")
	allEvents = append(allEvents, client.mapChunkToEvents(chunk1, state)...)

	// Second chunk: content only
	chunk2 := makeChunk("msg-1", "gpt-4o", " world", "", "")
	allEvents = append(allEvents, client.mapChunkToEvents(chunk2, state)...)

	// Third chunk: content only
	chunk3 := makeChunk("msg-1", "gpt-4o", "!", "", "")
	allEvents = append(allEvents, client.mapChunkToEvents(chunk3, state)...)

	// Fourth chunk: done
	chunk4 := makeChunk("msg-1", "gpt-4o", "", "", "stop")
	allEvents = append(allEvents, client.mapChunkToEvents(chunk4, state)...)

	// Expected sequence: message_start, content_delta, content_delta, content_delta, content_stop
	expectedTypes := []string{
		EventMessageStart,
		EventContentDelta,
		EventContentDelta,
		EventContentDelta,
		EventContentStop,
	}

	if len(allEvents) != len(expectedTypes) {
		t.Fatalf("expected %d events, got %d", len(expectedTypes), len(allEvents))
	}

	for i, expected := range expectedTypes {
		if allEvents[i].EventType != expected {
			t.Errorf("event[%d]: expected type %q, got %q", i, expected, allEvents[i].EventType)
		}
		if allEvents[i].StreamID != "test-stream-4" {
			t.Errorf("event[%d]: expected stream ID %q, got %q", i, "test-stream-4", allEvents[i].StreamID)
		}
	}

	// Verify monotonically increasing event IDs
	for i := 1; i < len(allEvents); i++ {
		if allEvents[i].EventID <= allEvents[i-1].EventID {
			t.Errorf("event IDs not monotonically increasing: event[%d]=%d, event[%d]=%d",
				i-1, allEvents[i-1].EventID, i, allEvents[i].EventID)
		}
	}

	// Verify content delta indices
	deltaIdx := 0
	for _, ev := range allEvents {
		if ev.EventType == EventContentDelta {
			data := ev.Data.(ContentDeltaData)
			if data.Index != deltaIdx {
				t.Errorf("expected delta index %d, got %d", deltaIdx, data.Index)
			}
			deltaIdx++
		}
	}
}

func TestTypedStreamEmptyContent(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-5", started: true}

	// Chunk with empty content and no finish reason
	chunk := makeChunk("msg-1", "gpt-4o", "", "", "")
	events := client.mapChunkToEvents(chunk, state)

	if len(events) != 0 {
		t.Errorf("expected 0 events for empty content chunk, got %d", len(events))
		for i, ev := range events {
			t.Errorf("  event[%d]: type=%q", i, ev.EventType)
		}
	}
}

func TestTypedStreamDefaultRole(t *testing.T) {	t.Parallel()

	client := &OpenRouterClient{}
	state := &typedStreamState{streamID: "test-stream-6"}

	// First chunk without explicit role
	chunk := makeChunk("msg-1", "gpt-4o", "Hi", "", "")
	events := client.mapChunkToEvents(chunk, state)

	if len(events) < 1 {
		t.Fatalf("expected at least 1 event, got %d", len(events))
	}

	data, ok := events[0].Data.(MessageStartData)
	if !ok {
		t.Fatalf("expected MessageStartData, got %T", events[0].Data)
	}
	if data.Role != "assistant" {
		t.Errorf("expected default role %q, got %q", "assistant", data.Role)
	}
}

func TestTypedStreamFormatStreamID(t *testing.T) {	t.Parallel()

	tests := []struct {
		input    uint64
		expected string
	}{
		{0, "stream-0"},
		{1, "stream-1"},
		{42, "stream-42"},
		{1000000, "stream-1000000"},
	}

	for _, tt := range tests {
		result := formatStreamID(tt.input)
		if result != tt.expected {
			t.Errorf("formatStreamID(%d) = %q, want %q", tt.input, result, tt.expected)
		}
	}
}

// =============================================================================
// T9-3: NormalizeOpenRouterToolEvent Tests
// =============================================================================

func TestNormalizeOpenRouterToolEvent_FullSequence(t *testing.T) {	t.Parallel()

	accumulators := make(map[int]*ToolUseAccumulator)

	// content_block_start with tool_use
	result := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_start",
		Index: 1,
		ContentBlock: &ContentBlock{
			Type: "tool_use",
			ID:   "toolu_01",
			Name: "get_weather",
		},
	}, accumulators)

	if result != nil {
		t.Fatal("expected nil on content_block_start")
	}
	if len(accumulators) != 1 {
		t.Fatalf("expected 1 accumulator, got %d", len(accumulators))
	}

	// content_block_delta with input_json_delta (part 1)
	result = NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_delta",
		Index: 1,
		Delta: &BlockDelta{
			Type:        "input_json_delta",
			PartialJSON: `{"location":`,
		},
	}, accumulators)

	if result != nil {
		t.Fatal("expected nil on content_block_delta")
	}

	// content_block_delta with input_json_delta (part 2)
	result = NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_delta",
		Index: 1,
		Delta: &BlockDelta{
			Type:        "input_json_delta",
			PartialJSON: `"San Francisco"}`,
		},
	}, accumulators)

	if result != nil {
		t.Fatal("expected nil on second content_block_delta")
	}

	// content_block_stop → finalize
	result = NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_stop",
		Index: 1,
	}, accumulators)

	if result == nil {
		t.Fatal("expected ToolUseData on content_block_stop")
	}
	if result.ToolCallID != "toolu_01" {
		t.Errorf("ToolCallID = %q, want %q", result.ToolCallID, "toolu_01")
	}
	if result.ToolName != "get_weather" {
		t.Errorf("ToolName = %q, want %q", result.ToolName, "get_weather")
	}
	loc, ok := result.ToolInput["location"]
	if !ok || loc != "San Francisco" {
		t.Errorf("ToolInput[location] = %v, want %q", loc, "San Francisco")
	}

	// Accumulator should be cleaned up
	if len(accumulators) != 0 {
		t.Errorf("expected 0 accumulators after stop, got %d", len(accumulators))
	}
}

func TestNormalizeOpenRouterToolEvent_TextBlockIgnored(t *testing.T) {	t.Parallel()

	accumulators := make(map[int]*ToolUseAccumulator)

	// content_block_start with text type — should not create accumulator
	result := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_start",
		Index: 0,
		ContentBlock: &ContentBlock{
			Type: "text",
		},
	}, accumulators)

	if result != nil {
		t.Fatal("expected nil for text block start")
	}
	if len(accumulators) != 0 {
		t.Fatalf("expected 0 accumulators for text block, got %d", len(accumulators))
	}
}

func TestNormalizeOpenRouterToolEvent_StopWithoutStart(t *testing.T) {	t.Parallel()

	accumulators := make(map[int]*ToolUseAccumulator)

	// content_block_stop without a prior start
	result := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_stop",
		Index: 5,
	}, accumulators)

	if result != nil {
		t.Fatal("expected nil for orphan stop")
	}
}

func TestNormalizeOpenRouterToolEvent_EmptyInput(t *testing.T) {	t.Parallel()

	accumulators := make(map[int]*ToolUseAccumulator)

	// Start a tool call
	NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_start",
		Index: 0,
		ContentBlock: &ContentBlock{
			Type: "tool_use",
			ID:   "toolu_02",
			Name: "list_files",
		},
	}, accumulators)

	// Stop immediately with no deltas
	result := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_stop",
		Index: 0,
	}, accumulators)

	if result == nil {
		t.Fatal("expected ToolUseData on stop")
	}
	if result.ToolCallID != "toolu_02" {
		t.Errorf("ToolCallID = %q, want %q", result.ToolCallID, "toolu_02")
	}
	if len(result.ToolInput) != 0 {
		t.Errorf("expected empty ToolInput, got %v", result.ToolInput)
	}
}

func TestNormalizeOpenRouterToolEvent_ConcurrentBlocks(t *testing.T) {
	accumulators := make(map[int]*ToolUseAccumulator)

	// Start two tool calls at different indices
	NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:         "content_block_start",
		Index:        1,
		ContentBlock: &ContentBlock{Type: "tool_use", ID: "t1", Name: "tool_a"},
	}, accumulators)

	NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:         "content_block_start",
		Index:        2,
		ContentBlock: &ContentBlock{Type: "tool_use", ID: "t2", Name: "tool_b"},
	}, accumulators)

	if len(accumulators) != 2 {
		t.Fatalf("expected 2 accumulators, got %d", len(accumulators))
	}

	// Feed deltas to each
	NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_delta",
		Index: 1,
		Delta: &BlockDelta{Type: "input_json_delta", PartialJSON: `{"a":1}`},
	}, accumulators)

	NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_delta",
		Index: 2,
		Delta: &BlockDelta{Type: "input_json_delta", PartialJSON: `{"b":2}`},
	}, accumulators)

	// Stop block 2 first
	r2 := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_stop",
		Index: 2,
	}, accumulators)

	if r2 == nil || r2.ToolName != "tool_b" {
		t.Fatalf("expected tool_b, got %v", r2)
	}

	// Stop block 1
	r1 := NormalizeOpenRouterToolEvent(OpenRouterToolEvent{
		Type:  "content_block_stop",
		Index: 1,
	}, accumulators)

	if r1 == nil || r1.ToolName != "tool_a" {
		t.Fatalf("expected tool_a, got %v", r1)
	}
}
