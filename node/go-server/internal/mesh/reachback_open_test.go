package mesh

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// OpenReachBack must actually probe the planned first-hops and count only the
// ones that answer — turning the plan into a VERIFIED live-tunnel count.
func TestOpenReachBack_VerifiesLiveHops(t *testing.T) {
	m := buildMeshForTest(t, "self")

	// Two real local HTTP servers answer /health (live relays); a third address
	// points nowhere (dead relay).
	live1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer live1.Close()
	live2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer live2.Close()

	addr := func(s string) string { return s[len("http://"):] } // strip scheme; peerScheme re-adds

	m.registry.Register(&Peer{NodeID: "r1", Address: addr(live1.URL), LastSeen: time.Now()})
	m.registry.Register(&Peer{NodeID: "r2", Address: addr(live2.URL), LastSeen: time.Now()})
	m.registry.Register(&Peer{NodeID: "rDead", Address: "127.0.0.1:1", LastSeen: time.Now()}) // nothing listens
	m.registry.Register(&Peer{NodeID: "gemma", Address: "gemma:9", LastSeen: time.Now()})

	// Topology: self reaches gemma via all three relays (3 disjoint first-hops).
	g := NewPeerGraph()
	for _, r := range []string{"r1", "r2", "rDead"} {
		g.AddEdge("self", r)
		g.AddEdge("gemma", r)
	}
	m.AttachConvergence(nil, g)

	st := m.OpenReachBack(context.Background(), "gemma")
	if st.Plan.K != 3 {
		t.Fatalf("plan should see 3 structural disjoint paths, got k=%d", st.Plan.K)
	}
	// Only the two live relays should verify; the dead one must not.
	if st.VerifiedK != 2 {
		t.Fatalf("verified-k must count only reachable hops (2), got %d (live=%v)", st.VerifiedK, st.LiveFirstHops)
	}
	// floor is 3, only 2 live → not survivable right now (honest).
	if st.Survivable {
		t.Fatal("with only 2 of 3 first-hops live, reach-back must NOT report survivable")
	}
}

// No target / no plan → empty status, not a crash.
func TestOpenReachBack_NoPlan(t *testing.T) {
	m := buildMeshForTest(t, "self")
	m.AttachConvergence(nil, NewPeerGraph())
	st := m.OpenReachBack(context.Background(), "nonexistent")
	if st.VerifiedK != 0 || st.Survivable {
		t.Fatalf("no reachable plan must be empty + not survivable, got vk=%d surv=%v", st.VerifiedK, st.Survivable)
	}
}
