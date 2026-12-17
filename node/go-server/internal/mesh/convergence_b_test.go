package mesh

import (
	"log/slog"
	"testing"
	"time"
)

// buildMeshForTest spins a minimal Mesh with a registry we can populate, using
// DefaultConfig so validation passes. Discovery/health background loops are
// harmless for these synchronous snapshot tests.
func buildMeshForTest(t *testing.T, nodeID string) *Mesh {
	t.Helper()
	cfg := DefaultConfig(nodeID)
	cfg.DisableMDNS = true
	cfg.DisableDHT = true
	cfg.DisableNAT = true
	m, err := New(t.Context(), cfg, slog.Default())
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	t.Cleanup(m.Stop)
	return m
}

func addLivePeer(m *Mesh, id string) {
	m.registry.Register(&Peer{NodeID: id, Address: id + ":8787", LastSeen: time.Now()})
}

func TestSnapshot_MengerKReplacesDegree(t *testing.T) {
	m := buildMeshForTest(t, "self")
	// Three live peers.
	addLivePeer(m, "p1")
	addLivePeer(m, "p2")
	addLivePeer(m, "p3")

	// Without a graph: degree-based k == live peers (3).
	base := m.ConvergenceSnapshot()
	if base.ConnectivityK != 3 || base.Metric != "membership-health" {
		t.Fatalf("v1 expected k=3 membership-health, got k=%d metric=%s", base.ConnectivityK, base.Metric)
	}

	// Attach a STAR graph (self hub to each peer). Peers are mutually
	// non-adjacent, so worst-case vertex connectivity self->peer is... self is
	// adjacent to each peer (sentinel uncuttable). The honest worst case is to
	// a peer reachable only via others — here all are direct, so k stays high.
	// Build instead a graph where one peer sits behind a single bridge to prove
	// Menger k drops below degree.
	g := NewPeerGraph()
	g.AddEdge("self", "p1")
	g.AddEdge("self", "p2")
	g.AddEdge("self", "bridge")
	g.AddEdge("bridge", "p3") // p3 reachable only through one node
	m.AttachConvergence(nil, g)

	snap := m.ConvergenceSnapshot()
	if snap.Metric != "menger-connectivity" {
		t.Fatalf("expected menger-connectivity metric, got %s", snap.Metric)
	}
	// self->p3 must traverse 'bridge' (non-adjacent) => connectivity 1 => worst-case k=1.
	if snap.ConnectivityK != 1 {
		t.Fatalf("Menger worst-case k should be 1 (p3 behind a bridge), got %d", snap.ConnectivityK)
	}
	if snap.FloorSatisfied {
		t.Fatalf("k=1 < floor 3 must report floor NOT satisfied")
	}
}

func TestSnapshot_CRDTEnergyDrains(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "p1")

	store := NewCRDTStore("self")
	m.AttachConvergence(store, nil)

	// No objects yet => converged.
	if s := m.ConvergenceSnapshot(); !s.Converged || s.DivergenceEnergy != 0 {
		t.Fatalf("empty store should be converged E=0, got E=%v conv=%v", s.DivergenceEnergy, s.Converged)
	}

	// Local write => divergence rises (peer p1 has not seen it).
	store.Put("o1", "v1")
	store.Put("o1", "v2") // self counter = 2
	s1 := m.ConvergenceSnapshot()
	if s1.Converged || s1.DivergenceEnergy <= 0 {
		t.Fatalf("after local writes energy should be > 0, got %v", s1.DivergenceEnergy)
	}
	if s1.Metric != "crdt-version-vector" {
		t.Fatalf("expected crdt-version-vector metric, got %s", s1.Metric)
	}
}

func TestEnforceFloor_RecommendsDisjointPeers(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "p1")
	addLivePeer(m, "p2")
	addLivePeer(m, "p3")

	// Star: self only directly linked to p1; p2,p3 known but not linked =>
	// worst-case k=0/1 below floor => should recommend linking p2,p3.
	g := NewPeerGraph()
	g.AddEdge("self", "p1")
	g.AddNode("p2")
	g.AddNode("p3")
	m.AttachConvergence(nil, g)

	rec := m.EnforceFloor()
	if len(rec) == 0 {
		t.Fatal("below-floor mesh should recommend opening disjoint sessions")
	}
	// Recommendations must be among the known live peers we are not linked to.
	for _, r := range rec {
		if r == "p1" {
			t.Fatalf("should not recommend already-linked p1; got %v", rec)
		}
	}
}

func TestEnforceFloor_NoOpWhenSatisfied(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "x")
	addLivePeer(m, "y")
	addLivePeer(m, "z")
	// s<->x,y,z and each of x,y,z mutually linked (>=3 disjoint paths to each).
	g := NewPeerGraph()
	for _, a := range []string{"x", "y", "z"} {
		g.AddEdge("self", a)
	}
	g.AddEdge("x", "y")
	g.AddEdge("y", "z")
	g.AddEdge("x", "z")
	m.AttachConvergence(nil, g)
	if rec := m.EnforceFloor(); rec != nil {
		t.Fatalf("satisfied floor should recommend nothing, got %v", rec)
	}
}
