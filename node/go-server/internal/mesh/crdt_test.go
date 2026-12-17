package mesh

import "testing"

func TestVersionVector_MergeSemilatticeLaws(t *testing.T) {
	a := VersionVector{"n1": 3, "n2": 1}
	b := VersionVector{"n1": 1, "n2": 4, "n3": 2}
	c := VersionVector{"n2": 5}

	// commutative: a⊔b == b⊔a
	if !a.Merge(b).Equal(b.Merge(a)) {
		t.Fatal("merge not commutative")
	}
	// associative: (a⊔b)⊔c == a⊔(b⊔c)
	if !a.Merge(b).Merge(c).Equal(a.Merge(b.Merge(c))) {
		t.Fatal("merge not associative")
	}
	// idempotent: a⊔a == a
	if !a.Merge(a).Equal(a) {
		t.Fatal("merge not idempotent")
	}
	// join is component-wise max
	got := a.Merge(b)
	want := VersionVector{"n1": 3, "n2": 4, "n3": 2}
	if !got.Equal(want) {
		t.Fatalf("join = %v, want %v", got, want)
	}
}

func TestVersionVector_L1(t *testing.T) {
	a := VersionVector{"n1": 5, "n2": 2}
	b := VersionVector{"n1": 1, "n2": 2, "n3": 3}
	// |5-1| + |2-2| + |0-3| = 4 + 0 + 3 = 7
	if d := a.L1(b); d != 7 {
		t.Fatalf("L1 = %v, want 7", d)
	}
	if d := a.L1(a); d != 0 {
		t.Fatalf("self L1 must be 0, got %v", d)
	}
}

func TestCRDTObject_MergeConvergesRegardlessOfOrder(t *testing.T) {
	// Two replicas update the same object concurrently, then exchange.
	// After merge both sides must hold identical state (CRDT convergence).
	x := CRDTObject{ID: "o", Value: "alpha", Version: VersionVector{"A": 1}}
	y := CRDTObject{ID: "o", Value: "bravo", Version: VersionVector{"B": 1}}

	xy := x.Merge(y)
	yx := y.Merge(x)
	if !xy.Version.Equal(yx.Version) || xy.Value != yx.Value {
		t.Fatalf("merge order-dependent: xy=%+v yx=%+v", xy, yx)
	}
	// dominant write wins
	z := CRDTObject{ID: "o", Value: "charlie", Version: VersionVector{"A": 2, "B": 1}}
	m := xy.Merge(z)
	if m.Value != "charlie" {
		t.Fatalf("dominant value should win, got %q", m.Value)
	}
}

func TestCRDTStore_PutBumpsLocalReplica(t *testing.T) {
	s := NewCRDTStore("nodeA")
	s.Put("obj1", "v1")
	o, ok := s.Get("obj1")
	if !ok || o.Version["nodeA"] != 1 {
		t.Fatalf("first put should set nodeA=1, got %+v", o)
	}
	s.Put("obj1", "v2")
	o, _ = s.Get("obj1")
	if o.Version["nodeA"] != 2 || o.Value != "v2" {
		t.Fatalf("second put should set nodeA=2 v2, got %+v", o)
	}
}

func TestCRDTStore_ObjectDivergence_DrainsOnMerge(t *testing.T) {
	// Node A writes; node B is behind. Divergence > 0. After B merges A's
	// snapshot, divergence returns to 0 — the metric the gauge shows.
	a := NewCRDTStore("A")
	b := NewCRDTStore("B")
	a.Put("o1", "x")
	a.Put("o2", "y")

	d0 := b.ObjectDivergence(a.Snapshot())
	if d0 <= 0 {
		t.Fatalf("behind replica should have positive divergence, got %v", d0)
	}

	for _, o := range a.Snapshot() {
		b.MergeRemote(o)
	}
	d1 := b.ObjectDivergence(a.Snapshot())
	if d1 != 0 {
		t.Fatalf("after merge divergence must be 0, got %v", d1)
	}
}

func TestCRDTStore_DivergenceMonotoneUnderConvergence(t *testing.T) {
	a := NewCRDTStore("A")
	for i := 0; i < 5; i++ {
		a.Put("o", "val")
	} // a: {A:5}
	b := NewCRDTStore("B")

	prev := b.ObjectDivergence(a.Snapshot()) // = 5 (|5-0|)
	if prev != 5 {
		t.Fatalf("expected initial divergence 5, got %v", prev)
	}
	// Merge incrementally; divergence must never increase.
	snap := a.Snapshot()[0]
	for step := uint64(1); step <= 5; step++ {
		b.MergeRemote(CRDTObject{ID: "o", Value: "val", Version: VersionVector{"A": step}})
		d := b.ObjectDivergence(a.Snapshot())
		if d > prev {
			t.Fatalf("divergence increased during convergence: %v -> %v", prev, d)
		}
		prev = d
	}
	_ = snap
	if prev != 0 {
		t.Fatalf("fully merged divergence must be 0, got %v", prev)
	}
}
