// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"sync"
	"time"
)

// Event represents a buffered SSE event for replay.
type Event struct {
	ID        uint64
	EventType string
	Data      []byte
	Timestamp time.Time
}

// EventBuffer is a fixed-capacity ring buffer for SSE events.
type EventBuffer struct {
	events   []Event
	capacity int
	head     int // write position
	count    int // current count
	mu       sync.RWMutex
}

// NewEventBuffer creates a new ring buffer with the given capacity.
func NewEventBuffer(capacity int) *EventBuffer {
	if capacity <= 0 {
		capacity = DefaultEventBufferSize
	}
	return &EventBuffer{
		events:   make([]Event, capacity),
		capacity: capacity,
	}
}

// Add inserts an event into the buffer, overwriting the oldest if full.
func (eb *EventBuffer) Add(event Event) {
	eb.mu.Lock()
	defer eb.mu.Unlock()

	eb.events[eb.head] = event
	eb.head = (eb.head + 1) % eb.capacity
	if eb.count < eb.capacity {
		eb.count++
	}
}

// After returns all buffered events with an ID strictly greater than eventID.
// Returns events in chronological order. If eventID is 0, all buffered events
// are returned.
func (eb *EventBuffer) After(eventID uint64) []Event {
	eb.mu.RLock()
	defer eb.mu.RUnlock()

	if eb.count == 0 {
		return nil
	}

	// Calculate the start index of the oldest event in the ring.
	start := (eb.head - eb.count + eb.capacity) % eb.capacity

	var result []Event
	for i := 0; i < eb.count; i++ {
		idx := (start + i) % eb.capacity
		if eb.events[idx].ID > eventID {
			result = append(result, eb.events[idx])
		}
	}
	return result
}

// Len returns the current number of events in the buffer.
func (eb *EventBuffer) Len() int {
	eb.mu.RLock()
	defer eb.mu.RUnlock()
	return eb.count
}

// Clear resets the buffer.
func (eb *EventBuffer) Clear() {
	eb.mu.Lock()
	defer eb.mu.Unlock()
	eb.head = 0
	eb.count = 0
}
