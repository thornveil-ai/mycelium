package mesh

import "testing"

// VertexConnectivity now counts disjoint paths uniformly for all pairs (no
// adjacent-pair sentinel): non-adjacent = Menger min cut, adjacent = 1 (direct
// edge) + disjoint paths through others. The meaningful survivability tests are
// on the NON-adjacent pairs below; an adjacent-pair test guards the sentinel fix.
func TestPeerGraph_StarIsSinglePointOfFailure(t *testing.T) {
	// Star: hub linked to 3 leaves; leaves not linked to each other.
	g := StarGraph("hub", []string{"a", "b", "c"})
	// Two leaves are NOT adjacent; every path between them must go through the
	// hub => vertex-connectivity 1 => one node failure partitions them.
	if k := g.VertexConnectivity("a", "b"); k != 1 {
		t.Fatalf("star leaf-to-leaf connectivity must be 1 (the hub is a SPOF), got %d", k)
	}
}

func TestPeerGraph_RingSurvivesOneLoss(t *testing.T) {
	// 4-cycle a-b-c-d-a. Opposite nodes a,c are non-adjacent with exactly two
	// vertex-disjoint paths (a-b-c and a-d-c) => connectivity 2 => survives 1.
	g := NewPeerGraph()
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")
	g.AddEdge("c", "d")
	g.AddEdge("d", "a")
	if k := g.VertexConnectivity("a", "c"); k != 2 {
		t.Fatalf("4-cycle opposite connectivity must be 2, got %d", k)
	}
}

func TestPeerGraph_TetrahelixGivesThreeDisjointPaths(t *testing.T) {
	// Octahedron-like: build a graph where a non-adjacent pair has exactly 3
	// vertex-disjoint paths (the tetrahedral floor in action). Use the
	// 3-prism + cross: s connected to x,y,z ; t connected to x,y,z ; s,t not
	// adjacent. Three internally-disjoint paths s-x-t, s-y-t, s-z-t => k=3.
	g := NewPeerGraph()
	for _, m := range []string{"x", "y", "z"} {
		g.AddEdge("s", m)
		g.AddEdge("t", m)
	}
	if k := g.VertexConnectivity("s", "t"); k != 3 {
		t.Fatalf("three internally-disjoint paths expected (k=3), got %d", k)
	}
}

func TestPeerGraph_MinConnectivityToSet(t *testing.T) {
	// s reaches resource r1 through 3 disjoint paths but r2 through only 1.
	// MinConnectivityToSet must report the worst case (1).
	g := NewPeerGraph()
	for _, m := range []string{"x", "y", "z"} {
		g.AddEdge("s", m)
		g.AddEdge("r1", m)
	}
	g.AddEdge("s", "bridge")
	g.AddEdge("bridge", "r2") // single chokepoint to r2
	if k := g.MinConnectivityToSet("s", []string{"r1", "r2"}); k != 1 {
		t.Fatalf("min connectivity to {r1,r2} must be 1 (r2 chokepoint), got %d", k)
	}
}

func TestPeerGraph_DisconnectedIsZero(t *testing.T) {
	g := NewPeerGraph()
	g.AddEdge("a", "b")
	g.AddNode("island")
	if k := g.VertexConnectivity("a", "island"); k != 0 {
		t.Fatalf("disconnected pair must be 0, got %d", k)
	}
}

// Sentinel-fix guard: a node directly linked to a target with NO backup path
// must report k=1 (one link failure cuts it off) — NOT the old len(nodes)
// sentinel that made FloorSatisfied trivially true on the normal topology.
func TestPeerGraph_AdjacentSingleLinkIsK1(t *testing.T) {
	g := NewPeerGraph()
	g.AddEdge("self", "gemma") // only a direct edge, no other path
	g.AddNode("bystander")     // present but unconnected to the pair
	if k := g.VertexConnectivity("self", "gemma"); k != 1 {
		t.Fatalf("a lone direct link must be k=1 (cuttable by one failure), got %d", k)
	}
}

// Adjacent pair WITH a backup path: direct edge + one disjoint relay => k=2.
func TestPeerGraph_AdjacentWithBackupIsK2(t *testing.T) {
	g := NewPeerGraph()
	g.AddEdge("self", "gemma")  // direct
	g.AddEdge("self", "relay")  // self->relay->gemma is a second disjoint path
	g.AddEdge("relay", "gemma")
	if k := g.VertexConnectivity("self", "gemma"); k != 2 {
		t.Fatalf("direct + one disjoint relay must be k=2, got %d", k)
	}
}
