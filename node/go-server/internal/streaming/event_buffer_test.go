// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func makeEvent(id uint64) Event {
	return Event{
		ID:        id,
		EventType: EventContentDelta,
		Data:      []byte(fmt.Sprintf(`{"id":%d}`, id)),
		Timestamp: time.Now(),
	}
}

func TestAddWithinCapacity(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(10)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(makeEvent(i))
	}
	if buf.Len() != 5 {
		t.Errorf("Len() = %d, want 5", buf.Len())
	}
	events := buf.After(0)
	if len(events) != 5 {
		t.Errorf("After(0) returned %d events, want 5", len(events))
	}
	for i, e := range events {
		if e.ID != uint64(i+1) {
			t.Errorf("event[%d].ID = %d, want %d", i, e.ID, i+1)
		}
	}
}

func TestAddOverflow(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(3)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(makeEvent(i))
	}
	if buf.Len() != 3 {
		t.Errorf("Len() = %d, want 3", buf.Len())
	}
	events := buf.After(0)
	if len(events) != 3 {
		t.Errorf("After(0) returned %d events, want 3", len(events))
	}
	// Should have events 3, 4, 5 (oldest 1,2 overwritten).
	for i, expected := range []uint64{3, 4, 5} {
		if events[i].ID != expected {
			t.Errorf("event[%d].ID = %d, want %d", i, events[i].ID, expected)
		}
	}
}

func TestAfterValidID(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(10)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(makeEvent(i))
	}
	events := buf.After(3)
	if len(events) != 2 {
		t.Fatalf("After(3) returned %d events, want 2", len(events))
	}
	if events[0].ID != 4 || events[1].ID != 5 {
		t.Errorf("got IDs %d,%d, want 4,5", events[0].ID, events[1].ID)
	}
}

func TestAfterInvalidID(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(3)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(makeEvent(i))
	}
	// ID 1 was overwritten, asking for After(0) still returns what's in the buffer.
	// But asking for After(10) should return nothing.
	events := buf.After(10)
	if len(events) != 0 {
		t.Errorf("After(10) returned %d events, want 0", len(events))
	}
}

func TestAfterZero(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(10)
	for i := uint64(1); i <= 3; i++ {
		buf.Add(makeEvent(i))
	}
	events := buf.After(0)
	if len(events) != 3 {
		t.Errorf("After(0) returned %d events, want 3", len(events))
	}
}

func TestConcurrentAccess(t *testing.T) {
	buf := NewEventBuffer(100)
	var wg sync.WaitGroup

	// Writers
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(base uint64) {
			defer wg.Done()
			for i := uint64(0); i < 50; i++ {
				buf.Add(makeEvent(base*1000 + i))
			}
		}(uint64(g))
	}

	// Readers
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_ = buf.After(0)
				_ = buf.Len()
			}
		}()
	}

	wg.Wait()

	// Just verify no panic and count is reasonable.
	if buf.Len() > 100 {
		t.Errorf("Len() = %d, exceeds capacity 100", buf.Len())
	}
}

func TestClear(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(10)
	for i := uint64(1); i <= 5; i++ {
		buf.Add(makeEvent(i))
	}
	buf.Clear()
	if buf.Len() != 0 {
		t.Errorf("Len() after Clear() = %d, want 0", buf.Len())
	}
	events := buf.After(0)
	if len(events) != 0 {
		t.Errorf("After(0) after Clear() returned %d events, want 0", len(events))
	}
}

func TestLen(t *testing.T) {	t.Parallel()

	buf := NewEventBuffer(5)
	if buf.Len() != 0 {
		t.Errorf("empty buffer Len() = %d, want 0", buf.Len())
	}
	buf.Add(makeEvent(1))
	if buf.Len() != 1 {
		t.Errorf("Len() = %d, want 1", buf.Len())
	}
	buf.Add(makeEvent(2))
	buf.Add(makeEvent(3))
	if buf.Len() != 3 {
		t.Errorf("Len() = %d, want 3", buf.Len())
	}
}
