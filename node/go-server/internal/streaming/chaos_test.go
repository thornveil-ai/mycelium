// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package streaming

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// failingResponseWriter is a mock http.ResponseWriter that returns write errors
// after a configurable number of successful writes.
type failingResponseWriter struct {
	mu           sync.Mutex
	writeCount   int
	failAfter    int
	headerMap    http.Header
	writtenBytes []byte
}

func newFailingResponseWriter(failAfter int) *failingResponseWriter {
	return &failingResponseWriter{
		failAfter: failAfter,
		headerMap: make(http.Header),
	}
}

func (f *failingResponseWriter) Header() http.Header {
	return f.headerMap
}

func (f *failingResponseWriter) Write(data []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeCount++
	if f.writeCount > f.failAfter {
		return 0, errors.New("simulated connection drop")
	}
	f.writtenBytes = append(f.writtenBytes, data...)
	return len(data), nil
}

func (f *failingResponseWriter) WriteHeader(statusCode int) {}

func (f *failingResponseWriter) Flush() {}

// TestChaos_WriterConnectionDrop verifies that SSEWriter handles write errors
// gracefully without panicking when the underlying connection drops.
func TestChaos_WriterConnectionDrop(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	fw := newFailingResponseWriter(3) // fail after 3 writes
	sw, err := NewSSEWriter(fw)
	if err != nil {
		t.Fatal(err)
	}

	var writeErrors int
	for i := 0; i < 20; i++ {
		err := sw.WriteEvent(EventContentDelta, map[string]int{"i": i})
		if err != nil {
			writeErrors++
		}
	}

	if writeErrors == 0 {
		t.Error("expected at least one write error after connection drop")
	}

	// Heartbeat should also return error after connection drop.
	if err := sw.WriteHeartbeat(); err == nil {
		t.Error("expected heartbeat to fail after connection drop")
	}
}

// TestChaos_RegistryConcurrentCancelDuringStream registers 10 streams concurrently
// and cancels random ones from another goroutine, verifying no race conditions.
func TestChaos_RegistryConcurrentCancelDuringStream(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	r, m := newTestRegistry(WithMaxPerUser(100))

	const numStreams = 10
	var wg sync.WaitGroup
	streamIDs := make([]string, numStreams)
	cancels := make([]context.CancelFunc, numStreams)

	// Register all streams.
	for i := 0; i < numStreams; i++ {
		streamIDs[i] = fmt.Sprintf("chaos-stream-%d", i)
		ctx, cancel := context.WithCancel(context.Background())
		_ = ctx
		cancels[i] = cancel
		_, err := r.Register(streamIDs[i], "chaos-user", nil, cancel)
		if err != nil {
			t.Fatalf("Register stream %d: %v", i, err)
		}
	}

	// Concurrently cancel random streams while also touching others.
	wg.Add(2)

	// Goroutine 1: cancel even-numbered streams.
	go func() {
		defer wg.Done()
		for i := 0; i < numStreams; i += 2 {
			_ = r.Cancel(streamIDs[i])
		}
	}()

	// Goroutine 2: touch and get odd-numbered streams.
	go func() {
		defer wg.Done()
		for i := 1; i < numStreams; i += 2 {
			r.Touch(streamIDs[i])
			_, _ = r.Get(streamIDs[i])
		}
	}()

	wg.Wait()

	// Clean up remaining streams.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.Shutdown(ctx)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after shutdown", r.ActiveCount())
	}

	snap := m.Snapshot()
	if snap.TotalStreams != numStreams {
		t.Errorf("TotalStreams = %d, want %d", snap.TotalStreams, numStreams)
	}
}

// TestChaos_BatcherRapidCloseReopen creates and destroys batchers rapidly,
// verifying no goroutine leaks.
func TestChaos_BatcherRapidCloseReopen(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	// Let GC and timers settle.
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	goroutinesBefore := runtime.NumGoroutine()

	const cycles = 100
	for i := 0; i < cycles; i++ {
		var count atomic.Int64
		b := NewTokenBatcher(time.Millisecond, func(content string) error {
			count.Add(int64(len(content)))
			return nil
		})

		// Add tokens rapidly.
		for j := 0; j < 50; j++ {
			b.Add("tok")
		}

		if err := b.Close(); err != nil {
			t.Fatalf("Close on cycle %d: %v", i, err)
		}
	}

	// Give timers a chance to fire and clean up.
	runtime.GC()
	time.Sleep(200 * time.Millisecond)

	goroutinesAfter := runtime.NumGoroutine()

	// Allow a margin of 5 goroutines for runtime variance.
	if goroutinesAfter > goroutinesBefore+5 {
		t.Errorf("goroutine leak: before=%d after=%d (delta=%d)",
			goroutinesBefore, goroutinesAfter, goroutinesAfter-goroutinesBefore)
	}
}

// TestChaos_BufferOverflowDuringReplay fills an EventBuffer and simultaneously
// replays and adds events, verifying no data races.
func TestChaos_BufferOverflowDuringReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	buf := NewEventBuffer(50)

	// Pre-fill the buffer to capacity.
	for i := uint64(1); i <= 50; i++ {
		buf.Add(Event{
			ID:        i,
			EventType: EventContentDelta,
			Data:      []byte(fmt.Sprintf(`{"seq":%d}`, i)),
			Timestamp: time.Now(),
		})
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine 1: continuously add new events (overflow).
	go func() {
		defer wg.Done()
		for i := uint64(51); i <= 200; i++ {
			buf.Add(Event{
				ID:        i,
				EventType: EventContentDelta,
				Data:      []byte(fmt.Sprintf(`{"seq":%d}`, i)),
				Timestamp: time.Now(),
			})
			time.Sleep(100 * time.Microsecond)
		}
	}()

	// Goroutine 2: replay from writer.
	var replayErr error
	go func() {
		defer wg.Done()
		fw := newFailingResponseWriter(10000) // high limit, won't fail
		sw, err := NewSSEWriter(fw)
		if err != nil {
			replayErr = err
			return
		}
		replayErr = sw.ReplayFrom(buf, 25)
	}()

	wg.Wait()

	if replayErr != nil {
		t.Errorf("ReplayFrom error: %v", replayErr)
	}
}

// TestChaos_RegistryCleanupRace starts a cleanup goroutine with a very short
// interval while simultaneously registering and completing streams.
func TestChaos_RegistryCleanupRace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	r, _ := newTestRegistry(
		WithMaxPerUser(10000),
		WithMaxDuration(50*time.Millisecond),
		WithIdleTimeout(50*time.Millisecond),
	)
	r.cleanupInterval = 10 * time.Millisecond

	ctx, stop := context.WithCancel(context.Background())
	r.StartCleanup(ctx)

	var wg sync.WaitGroup
	const goroutines = 10
	wg.Add(goroutines)

	deadline := time.After(2 * time.Second)
	done := make(chan struct{})

	for g := 0; g < goroutines; g++ {
		go func(gid int) {
			defer wg.Done()
			i := 0
			for {
				select {
				case <-done:
					return
				default:
				}
				id := fmt.Sprintf("cleanup-race-%d-%d", gid, i)
				_, cancel := context.WithCancel(context.Background())
				_, err := r.Register(id, fmt.Sprintf("user-%d", gid), nil, cancel)
				if err != nil {
					// Per-user limit or other expected error; skip.
					i++
					continue
				}

				// Randomly complete or cancel.
				if i%2 == 0 {
					r.MarkComplete(id)
				} else {
					_ = r.Cancel(id)
				}
				i++
			}
		}(g)
	}

	<-deadline
	close(done)
	wg.Wait()
	stop()

	// Clean up.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	_ = r.Shutdown(shutdownCtx)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after cleanup race test", r.ActiveCount())
	}
}

// TestChaos_HeartbeatTimerLeak creates many heartbeat timer patterns and cancels
// them all, verifying no goroutine or timer leaks.
func TestChaos_HeartbeatTimerLeak(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	goroutinesBefore := runtime.NumGoroutine()

	const numTimers = 100
	var fired atomic.Int64
	cancels := make([]context.CancelFunc, numTimers)

	for i := 0; i < numTimers; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel

		go func(ctx context.Context) {
			ticker := time.NewTicker(DefaultHeartbeatInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					fired.Add(1)
				}
			}
		}(ctx)
	}

	// Immediately cancel all.
	for _, cancel := range cancels {
		cancel()
	}

	// Wait to ensure no timers fire after cancellation.
	time.Sleep(500 * time.Millisecond)

	if fired.Load() != 0 {
		t.Errorf("heartbeat timers fired %d times after cancellation", fired.Load())
	}

	runtime.GC()
	time.Sleep(100 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	if goroutinesAfter > goroutinesBefore+5 {
		t.Errorf("goroutine leak: before=%d after=%d (delta=%d)",
			goroutinesBefore, goroutinesAfter, goroutinesAfter-goroutinesBefore)
	}
}

// TestChaos_SimultaneousShutdownAndRegister starts 50 goroutines trying to register
// streams while simultaneously calling Shutdown from another goroutine.
func TestChaos_SimultaneousShutdownAndRegister(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping chaos test in short mode")
	}

	r, _ := newTestRegistry(WithMaxPerUser(10000))

	const numRegisterers = 50
	var wg sync.WaitGroup
	wg.Add(numRegisterers + 1)

	// Start signal so all goroutines begin roughly simultaneously.
	start := make(chan struct{})

	// 50 goroutines trying to register streams.
	for i := 0; i < numRegisterers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			for j := 0; j < 10; j++ {
				id := fmt.Sprintf("shutdown-race-%d-%d", idx, j)
				_, cancel := context.WithCancel(context.Background())
				_, _ = r.Register(id, "shutdown-user", nil, cancel)
			}
		}(i)
	}

	// One goroutine calling Shutdown.
	go func() {
		defer wg.Done()
		<-start
		time.Sleep(time.Millisecond) // slight delay to let some registrations happen
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()

	close(start)
	wg.Wait()

	// A second shutdown to clean any stragglers.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.Shutdown(ctx)

	if r.ActiveCount() != 0 {
		t.Errorf("ActiveCount = %d, want 0 after simultaneous shutdown test", r.ActiveCount())
	}
}
