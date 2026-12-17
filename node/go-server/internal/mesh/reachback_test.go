package mesh

import (
	"sort"
	"testing"
)

func TestDisjointPaths_ThreeDisjointRoutes(t *testing.T) {
	// self->target via three internally-disjoint relays x,y,z (the k=3 floor).
	g := NewPeerGraph()
	for _, m := range []string{"x", "y", "z"} {
		g.AddEdge("self", m)
		g.AddEdge("target", m)
	}
	paths := g.DisjointPaths("self", "target")
	if len(paths) != 3 {
		t.Fatalf("expected 3 disjoint paths, got %d: %v", len(paths), paths)
	}
	// Each path must be self -> relay -> target, and relays must be distinct.
	relays := map[string]int{}
	for _, p := range paths {
		if len(p) != 3 || p[0] != "self" || p[2] != "target" {
			t.Fatalf("malformed path %v", p)
		}
		relays[p[1]]++
	}
	if len(relays) != 3 {
		t.Fatalf("relays must be vertex-disjoint, got %v", relays)
	}
}

func TestDisjointPaths_DirectEdgeIsAPath(t *testing.T) {
	// self directly linked to target, plus one indirect route via r.
	g := NewPeerGraph()
	g.AddEdge("self", "target")
	g.AddEdge("self", "r")
	g.AddEdge("r", "target")
	paths := g.DisjointPaths("self", "target")
	if len(paths) != 2 {
		t.Fatalf("expected 2 disjoint paths (direct + via r), got %d: %v", len(paths), paths)
	}
	// One path must be the direct edge [self, target].
	foundDirect := false
	for _, p := range paths {
		if len(p) == 2 && p[0] == "self" && p[1] == "target" {
			foundDirect = true
		}
	}
	if !foundDirect {
		t.Fatalf("direct edge must appear as a path: %v", paths)
	}
}

func TestPlanReachBack_SurvivableAtFloor(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "x")
	addLivePeer(m, "y")
	addLivePeer(m, "z")
	addLivePeer(m, "gemma")
	g := NewPeerGraph()
	for _, relay := range []string{"x", "y", "z"} {
		g.AddEdge("self", relay)
		g.AddEdge("gemma", relay)
	}
	m.AttachConvergence(nil, g)

	plan := m.PlanReachBack("gemma")
	if plan.K != 3 || !plan.FloorSatisfied || plan.Degraded {
		t.Fatalf("expected survivable k=3 plan, got k=%d satisfied=%v degraded=%v",
			plan.K, plan.FloorSatisfied, plan.Degraded)
	}
	sort.Strings(plan.FirstHops)
	if len(plan.FirstHops) != 3 {
		t.Fatalf("expected 3 distinct first-hops (the disjoint mTLS sessions), got %v", plan.FirstHops)
	}
}

func TestPlanReachBack_DegradedBelowFloorRecommends(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "x")
	addLivePeer(m, "gemma")
	addLivePeer(m, "spare1")
	addLivePeer(m, "spare2")
	// Only a single route self->x->gemma => k=1, the SSH-tunnel-equivalent SPOF.
	g := NewPeerGraph()
	g.AddEdge("self", "x")
	g.AddEdge("x", "gemma")
	g.AddNode("spare1")
	g.AddNode("spare2")
	m.AttachConvergence(nil, g)

	plan := m.PlanReachBack("gemma")
	if plan.K != 1 || plan.FloorSatisfied || !plan.Degraded {
		t.Fatalf("single route must be degraded k=1, got k=%d satisfied=%v degraded=%v",
			plan.K, plan.FloorSatisfied, plan.Degraded)
	}
	if len(plan.Recommend) == 0 {
		t.Fatalf("degraded reach-back must recommend additional disjoint sessions")
	}
}

func TestPlanReachBack_NoGraphIsDegraded(t *testing.T) {
	m := buildMeshForTest(t, "self")
	addLivePeer(m, "gemma")
	plan := m.PlanReachBack("gemma")
	if !plan.Degraded || plan.K != 0 {
		t.Fatalf("no topology => cannot prove survivability => degraded k=0, got k=%d degraded=%v",
			plan.K, plan.Degraded)
	}
}
