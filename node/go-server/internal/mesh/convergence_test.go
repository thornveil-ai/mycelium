package mesh

import (
	"testing"
	"time"
)

// helper: a peer with a given missed-check count and last-seen recency.
func mkPeer(id string, missed int, lastSeenAgo time.Duration) *Peer {
	return &Peer{
		NodeID:       id,
		Address:      id + ":8787",
		MissedChecks: missed,
		LastSeen:     time.Now().Add(-lastSeenAgo),
	}
}

const tTimeout = 30 * time.Second

func TestDivergenceEnergy_ZeroWhenSettled(t *testing.T) {
	// All peers online, zero missed checks => E == 0 (converged).
	peers := []*Peer{
		mkPeer("a", 0, time.Second),
		mkPeer("b", 0, time.Second),
		mkPeer("c", 0, time.Second),
	}
	e, live, total := computeDivergenceEnergy(peers, tTimeout)
	if e != 0 {
		t.Fatalf("settled mesh should have E=0, got %v", e)
	}
	if live != 3 || total != 3 {
		t.Fatalf("want live=3 total=3, got live=%d total=%d", live, total)
	}
}

func TestDivergenceEnergy_RisesWithMissedChecks(t *testing.T) {
	settled := []*Peer{mkPeer("a", 0, time.Second), mkPeer("b", 0, time.Second)}
	disrupted := []*Peer{mkPeer("a", 0, time.Second), mkPeer("b", 2, time.Second)}
	e0, _, _ := computeDivergenceEnergy(settled, tTimeout)
	e1, _, _ := computeDivergenceEnergy(disrupted, tTimeout)
	if !(e1 > e0) {
		t.Fatalf("E should rise with missed checks: e0=%v e1=%v", e0, e1)
	}
}

func TestDivergenceEnergy_CountsUnreachable(t *testing.T) {
	// One peer stale beyond timeout => offline => contributes unreachable term.
	peers := []*Peer{
		mkPeer("a", 0, time.Second),
		mkPeer("b", 0, 5*time.Minute), // stale -> offline
	}
	e, live, total := computeDivergenceEnergy(peers, tTimeout)
	if live != 1 || total != 2 {
		t.Fatalf("want live=1 total=2, got live=%d total=%d", live, total)
	}
	if e < unreachableWeight {
		t.Fatalf("unreachable peer should add >= %v to E, got %v", unreachableWeight, e)
	}
}

// Monotonicity: as missed checks reset toward 0 (healing), E is non-increasing.
func TestDivergenceEnergy_DrainsOnHeal(t *testing.T) {
	stages := [][]*Peer{
		{mkPeer("a", 3, time.Second), mkPeer("b", 3, time.Second)}, // disrupted
		{mkPeer("a", 1, time.Second), mkPeer("b", 2, time.Second)}, // healing
		{mkPeer("a", 0, time.Second), mkPeer("b", 0, time.Second)}, // settled
	}
	prev := -1.0
	for i, st := range stages {
		e, _, _ := computeDivergenceEnergy(st, tTimeout)
		if prev >= 0 && e > prev {
			t.Fatalf("E must not increase while healing: stage %d e=%v prev=%v", i, e, prev)
		}
		prev = e
	}
	if prev != 0 {
		t.Fatalf("fully healed mesh should reach E=0, got %v", prev)
	}
}

func TestNormalizeEnergy_MonotoneBounded(t *testing.T) {
	if n := normalizeEnergy(0, 3); n != 0 {
		t.Fatalf("E=0 should normalize to 0, got %v", n)
	}
	a := normalizeEnergy(1, 3)
	b := normalizeEnergy(5, 3)
	c := normalizeEnergy(50, 3)
	if !(a < b && b < c) {
		t.Fatalf("normalization must be monotone increasing: %v %v %v", a, b, c)
	}
	if c >= 1.0 {
		t.Fatalf("normalization must stay < 1, got %v", c)
	}
	if mid := normalizeEnergy(3, 3); mid < 0.49 || mid > 0.51 {
		t.Fatalf("E==scale should give ~0.5, got %v", mid)
	}
}

func TestEstimateResettleMs(t *testing.T) {
	peers := []*Peer{mkPeer("a", 0, time.Second), mkPeer("b", 2, time.Second)}
	if got := estimateResettleMs(peers, time.Second); got != 2000 {
		t.Fatalf("want 2000ms (2 missed * 1s), got %d", got)
	}
	settled := []*Peer{mkPeer("a", 0, time.Second)}
	if got := estimateResettleMs(settled, time.Second); got != -1 {
		t.Fatalf("settled mesh should return -1 (nothing to resettle), got %d", got)
	}
}
