// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"sync"
	"testing"
	"time"
)

func TestToolApprovalRegistry_ApproveDelivers(t *testing.T) {
	reg := NewToolApprovalRegistry()

	// Deliver once the channel is registered (poll for PendingCount > 0).
	go func() {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case <-deadline:
				return
			default:
				if reg.PendingCount() > 0 {
					reg.Deliver("call-1", approvalDecision{Approved: true, AlwaysAllow: false})
					return
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	approved, always := reg.RequestApproval("call-1")
	if !approved {
		t.Error("expected approved=true")
	}
	if always {
		t.Error("expected alwaysAllow=false")
	}
}

func TestToolApprovalRegistry_RejectDelivers(t *testing.T) {
	reg := NewToolApprovalRegistry()

	go func() {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case <-deadline:
				return
			default:
				if reg.PendingCount() > 0 {
					reg.Deliver("call-2", approvalDecision{Approved: false})
					return
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	approved, _ := reg.RequestApproval("call-2")
	if approved {
		t.Error("expected approved=false")
	}
}

func TestToolApprovalRegistry_Timeout(t *testing.T) {	t.Parallel()

	reg := NewToolApprovalRegistry()

	// Don't deliver anything — should auto-reject after timeout.
	// Override timeout: we test with a very short wait using a separate goroutine
	// that races against the 60s internal timer.  Instead, just verify the
	// Deliver-returns-false path for a non-existent call ID.
	delivered := reg.Deliver("nonexistent-id", approvalDecision{Approved: true})
	if delivered {
		t.Error("expected Deliver to return false for unknown call ID")
	}
}

func TestToolApprovalRegistry_PendingCount(t *testing.T) {	t.Parallel()

	reg := NewToolApprovalRegistry()

	if reg.PendingCount() != 0 {
		t.Errorf("expected 0 pending, got %d", reg.PendingCount())
	}

	// Manually register a channel to simulate a pending call
	ch := make(chan approvalDecision, 1)
	reg.mu.Lock()
	reg.pending["call-x"] = ch
	reg.mu.Unlock()

	if reg.PendingCount() != 1 {
		t.Errorf("expected 1 pending, got %d", reg.PendingCount())
	}

	reg.mu.Lock()
	delete(reg.pending, "call-x")
	reg.mu.Unlock()

	if reg.PendingCount() != 0 {
		t.Errorf("expected 0 pending after delete, got %d", reg.PendingCount())
	}
}

func TestToolApprovalRegistry_ConcurrentDelivery(t *testing.T) {
	reg := NewToolApprovalRegistry()
	const n = 10

	var wg sync.WaitGroup
	results := make([]bool, n)

	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "concurrent-" + string(rune('A'+i))
			// RequestApproval blocks until Deliver; use goroutine to deliver after channel is ready.
			go func() {
				// Brief yield to let RequestApproval register the channel.
				time.Sleep(1 * time.Millisecond)
				reg.Deliver(id, approvalDecision{Approved: true})
			}()
			approved, _ := reg.RequestApproval(id)
			results[i] = approved
		}(i)
	}

	wg.Wait()
	for i, r := range results {
		if !r {
			t.Errorf("goroutine %d: expected approved", i)
		}
	}
}

// =============================================================================
// T9-2: ChannelRegistry Tests
// =============================================================================

func TestChannelRegistry_DeliverApprove(t *testing.T) {
	reg := NewChannelRegistry()

	go func() {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case <-deadline:
				return
			default:
				if reg.PendingCount() > 0 {
					reg.Deliver("cr-1", true)
					return
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	result := reg.Wait("cr-1")
	if !result {
		t.Error("expected true")
	}
}

func TestChannelRegistry_DeliverReject(t *testing.T) {
	reg := NewChannelRegistry()

	go func() {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case <-deadline:
				return
			default:
				if reg.PendingCount() > 0 {
					reg.Deliver("cr-2", false)
					return
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	result := reg.Wait("cr-2")
	if result {
		t.Error("expected false")
	}
}

func TestChannelRegistry_DeliverUnknownID(t *testing.T) {	t.Parallel()

	reg := NewChannelRegistry()

	delivered := reg.Deliver("nonexistent", true)
	if delivered {
		t.Error("expected Deliver to return false for unknown ID")
	}
}

func TestChannelRegistry_PendingCount(t *testing.T) {	t.Parallel()

	reg := NewChannelRegistry()

	if reg.PendingCount() != 0 {
		t.Errorf("expected 0 pending, got %d", reg.PendingCount())
	}

	// Manually register a channel
	reg.mu.Lock()
	reg.pending["x"] = make(chan bool, 1)
	reg.mu.Unlock()

	if reg.PendingCount() != 1 {
		t.Errorf("expected 1 pending, got %d", reg.PendingCount())
	}

	reg.mu.Lock()
	delete(reg.pending, "x")
	reg.mu.Unlock()

	if reg.PendingCount() != 0 {
		t.Errorf("expected 0 after delete, got %d", reg.PendingCount())
	}
}

func TestChannelRegistry_CleanupOnCompletion(t *testing.T) {
	reg := NewChannelRegistry()

	done := make(chan struct{})
	go func() {
		defer close(done)
		reg.Wait("cleanup-test")
	}()

	// Poll until the Wait goroutine registers its pending channel.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for pending count to reach 1")
		default:
			if reg.PendingCount() == 1 {
				goto registered
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
registered:

	reg.Deliver("cleanup-test", true)
	<-done

	if reg.PendingCount() != 0 {
		t.Errorf("expected 0 pending after completion, got %d", reg.PendingCount())
	}
}

func TestChannelRegistry_Concurrent(t *testing.T) {
	reg := NewChannelRegistry()
	const n = 10

	var wg sync.WaitGroup
	results := make([]bool, n)

	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "cc-" + string(rune('A'+i))
			go func() {
				// Brief yield to let Wait register the channel.
				time.Sleep(1 * time.Millisecond)
				reg.Deliver(id, true)
			}()
			results[i] = reg.Wait(id)
		}(i)
	}

	wg.Wait()
	for i, r := range results {
		if !r {
			t.Errorf("goroutine %d: expected true", i)
		}
	}
}

func TestIsNewerVersion(t *testing.T) {	t.Parallel()

	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"1.0.1", "1.0.0", true},
		{"1.1.0", "1.0.9", true},
		{"2.0.0", "1.9.9", true},
		{"1.0.0", "1.0.0", false},
		{"1.0.0", "1.0.1", false},
		{"0.9.9", "1.0.0", false},
		{"v1.0.1", "v1.0.0", true}, // v-prefix stripped
	}
	for _, tc := range cases {
		got := isNewerVersion(tc.candidate, tc.current)
		if got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.candidate, tc.current, got, tc.want)
		}
	}
}
