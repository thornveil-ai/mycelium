// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// benchResponseWriter is a minimal http.ResponseWriter + http.Flusher for benchmarks.
type benchResponseWriter struct {
	header http.Header
}

func newBenchResponseWriter() *benchResponseWriter {
	return &benchResponseWriter{header: make(http.Header)}
}

func (b *benchResponseWriter) Header() http.Header          { return b.header }
func (b *benchResponseWriter) Write(data []byte) (int, error) { return len(data), nil }
func (b *benchResponseWriter) WriteHeader(statusCode int)     {}
func (b *benchResponseWriter) Flush()                         {}

// BenchmarkSSEWriter_WriteEvent benchmarks writing single events.
func BenchmarkSSEWriter_WriteEvent(b *testing.B) {
	bw := newBenchResponseWriter()
	sw, err := NewSSEWriter(bw)
	if err != nil {
		b.Fatal(err)
	}
	data := map[string]string{"text": "hello world token"}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := sw.WriteEvent(EventContentDelta, data); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSSEWriter_WriteEvent_Parallel benchmarks concurrent event writes.
func BenchmarkSSEWriter_WriteEvent_Parallel(b *testing.B) {
	bw := newBenchResponseWriter()
	sw, err := NewSSEWriter(bw)
	if err != nil {
		b.Fatal(err)
	}
	data := map[string]string{"text": "hello world token"}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := sw.WriteEvent(EventContentDelta, data); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkEventBuffer_Add benchmarks adding events to the buffer.
func BenchmarkEventBuffer_Add(b *testing.B) {
	buf := NewEventBuffer(1000)
	evt := Event{
		ID:        1,
		EventType: EventContentDelta,
		Data:      []byte(`{"text":"benchmark token"}`),
		Timestamp: time.Now(),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		evt.ID = uint64(i + 1)
		buf.Add(evt)
	}
}

// BenchmarkEventBuffer_After benchmarks replay queries with varying lastEventID.
func BenchmarkEventBuffer_After(b *testing.B) {
	buf := NewEventBuffer(1000)
	for i := uint64(1); i <= 1000; i++ {
		buf.Add(Event{
			ID:        i,
			EventType: EventContentDelta,
			Data:      []byte(`{"text":"benchmark"}`),
			Timestamp: time.Now(),
		})
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Query from the midpoint.
		_ = buf.After(500)
	}
}

// BenchmarkTokenBatcher_Add benchmarks token batching throughput.
func BenchmarkTokenBatcher_Add(b *testing.B) {
	tb := NewTokenBatcher(50*time.Millisecond, func(content string) error {
		return nil
	})
	defer tb.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tb.Add("tok")
	}
}

// BenchmarkStreamRegistry_RegisterCancel benchmarks register/cancel cycles.
func BenchmarkStreamRegistry_RegisterCancel(b *testing.B) {
	m := NewStreamMetrics()
	r := NewStreamRegistry(m, WithMaxPerUser(b.N+1))

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("bench-stream-%d", i)
		_, cancel := context.WithCancel(context.Background())
		_, err := r.Register(id, "bench-user", nil, cancel)
		if err != nil {
			b.Fatal(err)
		}
		_ = r.Cancel(id)
	}
}

// TestLoad_100ConcurrentStreams creates 100 streams each processing 1000 events,
// verifying all complete correctly.
func TestLoad_100ConcurrentStreams(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in short mode")
	}

	const numStreams = 100
	const eventsPerStream = 1000

	m := NewStreamMetrics()
	r := NewStreamRegistry(m, WithMaxPerUser(numStreams+1))

	start := time.Now()

	var wg sync.WaitGroup
	wg.Add(numStreams)

	for i := 0; i < numStreams; i++ {
		go func(idx int) {
			defer wg.Done()

			id := fmt.Sprintf("load-stream-%d", idx)
			rec := httptest.NewRecorder()
			sw, err := NewSSEWriter(rec)
			if err != nil {
				t.Errorf("NewSSEWriter: %v", err)
				return
			}

			_, cancel := context.WithCancel(context.Background())
			_, err = r.Register(id, "load-user", sw, cancel)
			if err != nil {
				t.Errorf("Register stream %d: %v", idx, err)
				return
			}

			for j := 0; j < eventsPerStream; j++ {
				if err := sw.WriteEvent(EventContentDelta, map[string]int{"i": j}); err != nil {
					t.Errorf("WriteEvent stream %d event %d: %v", idx, j, err)
					r.MarkError(id)
					return
				}
			}

			r.MarkComplete(id)
		}(i)
	}

	wg.Wait()
	elapsed := time.Since(start)

	totalEvents := int64(numStreams * eventsPerStream)
	eventsPerSecond := float64(totalEvents) / elapsed.Seconds()

	t.Logf("Load test completed: %d streams x %d events = %d total events in %v (%.0f events/sec)",
		numStreams, eventsPerStream, totalEvents, elapsed, eventsPerSecond)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0", r.ActiveCount())
	}

	snap := m.Snapshot()
	if snap.TotalStreams != numStreams {
		t.Errorf("TotalStreams = %d, want %d", snap.TotalStreams, numStreams)
	}
}

// TestLoad_BufferThroughput tests a single buffer under heavy concurrent writes.
func TestLoad_BufferThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in short mode")
	}

	const goroutines = 100
	const eventsPerGoroutine = 10000
	buf := NewEventBuffer(1000)

	start := time.Now()

	var wg sync.WaitGroup
	wg.Add(goroutines)

	var eventCounter atomic.Uint64

	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			for i := 0; i < eventsPerGoroutine; i++ {
				id := eventCounter.Add(1)
				buf.Add(Event{
					ID:        id,
					EventType: EventContentDelta,
					Data:      []byte(`{"text":"load test token"}`),
					Timestamp: time.Now(),
				})
			}
		}()
	}

	wg.Wait()
	elapsed := time.Since(start)

	totalAdds := int64(goroutines * eventsPerGoroutine)
	throughput := float64(totalAdds) / elapsed.Seconds()

	t.Logf("Buffer throughput: %d adds in %v (%.0f adds/sec)", totalAdds, elapsed, throughput)

	// Buffer should still be functional.
	events := buf.After(0)
	if len(events) == 0 {
		t.Error("buffer returned no events after load test")
	}
	if buf.Len() > 1000 {
		t.Errorf("buffer length %d exceeds capacity 1000", buf.Len())
	}
}

// TestLoad_RegistryChurn rapidly registers and cancels streams.
func TestLoad_RegistryChurn(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in short mode")
	}

	const cycles = 1000
	m := NewStreamMetrics()
	r := NewStreamRegistry(m, WithMaxPerUser(cycles+1))

	start := time.Now()

	for i := 0; i < cycles; i++ {
		id := fmt.Sprintf("churn-%d", i)
		_, cancel := context.WithCancel(context.Background())
		_, err := r.Register(id, "churn-user", nil, cancel)
		if err != nil {
			t.Fatalf("Register cycle %d: %v", i, err)
		}
		_ = r.Cancel(id)
	}

	elapsed := time.Since(start)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after %d churn cycles", r.ActiveCount(), cycles)
	}

	snap := m.Snapshot()
	if snap.TotalStreams != cycles {
		t.Errorf("TotalStreams = %d, want %d", snap.TotalStreams, cycles)
	}
	if snap.TotalCancels != cycles {
		t.Errorf("TotalCancels = %d, want %d", snap.TotalCancels, cycles)
	}

	t.Logf("Registry churn: %d register/cancel cycles in %v (%.0f cycles/sec)",
		cycles, elapsed, float64(cycles)/elapsed.Seconds())
}

// TestLoad_BatcherThroughput measures token batching throughput with 100,000 tokens.
func TestLoad_BatcherThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in short mode")
	}

	const totalTokens = 100000
	var flushedTokens atomic.Int64

	b := NewTokenBatcher(time.Millisecond, func(content string) error {
		// Count individual tokens (each is "X").
		flushedTokens.Add(int64(len(content)))
		return nil
	})

	start := time.Now()

	for i := 0; i < totalTokens; i++ {
		b.Add("X")
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	elapsed := time.Since(start)

	flushed := flushedTokens.Load()
	if flushed != totalTokens {
		t.Errorf("flushed tokens = %d, want %d", flushed, totalTokens)
	}

	tokensPerSecond := float64(totalTokens) / elapsed.Seconds()
	t.Logf("Batcher throughput: %d tokens in %v (%.0f tokens/sec)",
		totalTokens, elapsed, tokensPerSecond)
}
