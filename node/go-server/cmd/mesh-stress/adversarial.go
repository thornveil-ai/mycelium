package main

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"os"
	"text/tabwriter"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
)

// adversarial probes the convergence layer with hostile inputs and reports
// where the honesty flags HOLD and where they can be FOOLED. This is the
// section that answers "exactly where does it fail." Each scenario prints a
// verdict: HOLDS (the layer detects/refuses the attack) or GAP (the attack
// succeeds — a real limitation worth naming).
func adversarial() {
	fmt.Println("[6] Adversarial probes — where the honesty flags HOLD vs where there's a GAP")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  attack\tresult\tverdict")
	for _, r := range []advResult{
		advJamming(),
		advEnergyInflation(),
		advFalseConvergence(),
		advByzantineHolderLie(),
		advEclipseDisjointPaths(),
		advChurnSelfHeal(),
	} {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", r.attack, r.result, r.verdict)
	}
	tw.Flush()
	fmt.Println("    HOLDS = layer detected/refused the attack.  GAP = attack succeeded (named limitation).")
	fmt.Println()
}

type advResult struct{ attack, result, verdict string }

// 1) Jamming: peers stop answering health checks. Energy must stay high and the
//    floor/assumptions flags must flip to degraded — NOT silently report healthy.
func advJamming() advResult {
	peers := make([]*mesh.Peer, 6)
	for i := range peers {
		peers[i] = &mesh.Peer{NodeID: id(i), LastSeen: time.Now().Add(-5 * time.Minute), MissedChecks: 5}
	}
	snap := mesh.SnapshotFromPeers("self", peers, 90*time.Second, 30*time.Second, 3)
	if !snap.Converged && !snap.FloorSatisfied && !snap.AssumptionsOK {
		return advResult{"jamming (all peers dark)",
			fmt.Sprintf("E=%.0f k=%d floor_ok=%v assume_ok=%v", snap.DivergenceEnergy, snap.ConnectivityK, snap.FloorSatisfied, snap.AssumptionsOK),
			"HOLDS — degraded surfaced, not hidden"}
	}
	return advResult{"jamming (all peers dark)", "reported healthy under blackout", "GAP — hid the blackout"}
}

// 2) Energy inflation: a Byzantine peer reports a version vector far AHEAD of
//    ours. Direction matters: this should make us look MORE diverged (safe), not
//    falsely converged. We verify the energy moves the safe way.
func advEnergyInflation() advResult {
	self := mesh.NewCRDTStore("self")
	self.Put("o1", "v1") // self counter = 1
	// Honest peer that has merged our write: zero divergence.
	honest := []mesh.CRDTObject{{ID: "o1", Version: mesh.VersionVector{"self": 1}}}
	eHonest := self.ObjectDivergence(honest)
	// Byzantine peer claims a wildly inflated counter on a key it invented.
	liar := []mesh.CRDTObject{
		{ID: "o1", Version: mesh.VersionVector{"self": 1}},
		{ID: "ghost", Version: mesh.VersionVector{"attacker": 9999}},
	}
	eLiar := self.ObjectDivergence(liar)
	if eLiar > eHonest {
		return advResult{"energy inflation (peer claims +9999)",
			fmt.Sprintf("E honest=%.0f → liar=%.0f", eHonest, eLiar),
			"HOLDS — inflation raises E (fails safe, never fakes converged)"}
	}
	return advResult{"energy inflation", "inflation lowered or hid E", "GAP — wrong direction"}
}

// 3) False convergence: a Byzantine peer ECHOES our exact version vector to
//    claim agreement while shipping a DIFFERENT payload. CLOSED by content
//    hashing: DetectForgeries flags it and VerifiedConverged refuses to report
//    converged. (The bare version-vector metric still reads E=0 — that's why the
//    honest convergence predicate is VerifiedConverged, not E==0.)
func advFalseConvergence() advResult {
	self := mesh.NewCRDTStore("self")
	self.Put("o1", "real-value") // self:1
	forged := []mesh.CRDTObject{{ID: "o1", Value: "ATTACKER-PAYLOAD", Version: mesh.VersionVector{"self": 1}}}
	ok, bad := self.VerifiedConverged(forged)
	if !ok && len(bad) == 1 {
		return advResult{"false convergence (forged vv echo)",
			fmt.Sprintf("content-hash detects forgery on %v", bad),
			"HOLDS — content hashing refuses forged converged"}
	}
	return advResult{"false convergence (forged vv echo)", "forgery not detected", "GAP — content hash missed it"}
}

// 4) Byzantine holder lie: a peer claims (via anti-entropy) to hold an object it
//    does not. CLOSED by verify-on-fetch: the resolver marks an unattested claim
//    Verified=false (advisory), and prefers a holder with a valid signed
//    attestation. A liar without a valid attestation is never returned Verified.
func advByzantineHolderLie() advResult {
	m := newDriverMesh("self")
	defer m.Stop()
	m.Registry().Register(&mesh.Peer{NodeID: "liar", Address: "liar:8787", LastSeen: time.Now()})
	store := mesh.NewCRDTStore("self")
	m.AttachConvergence(store, nil)
	m.AttachAttestation(mesh.NewTrustKeyring(), mesh.NewAttestationIndex())
	store.RecordPeerSnapshot("liar", []mesh.CRDTObject{{ID: "secret-intel"}})
	res := m.Resolve("secret-intel")
	if !res.Verified {
		return advResult{"byzantine holder lie",
			fmt.Sprintf("route to %q returned Verified=false (advisory only)", res.Holder),
			"HOLDS — verify-on-fetch; liar never marked verified"}
	}
	return advResult{"byzantine holder lie", "liar marked verified", "GAP — unverified claim trusted"}
}

// 5) Eclipse: k disjoint paths are structurally disjoint (Menger k=3) but every
//    relay is in one adversary trust domain. CLOSED by trust-diversity counting:
//    TrustDiverseK collapses to 1 and the reach-back plan flags degraded despite
//    structural k=3.
func advEclipseDisjointPaths() advResult {
	m := newDriverMesh("self")
	defer m.Stop()
	for _, r := range []string{"x", "y", "z"} {
		m.Registry().Register(&mesh.Peer{NodeID: r, Address: r + ":8787", LastSeen: time.Now()})
	}
	m.Registry().Register(&mesh.Peer{NodeID: "gemma", Address: "gemma:8787", LastSeen: time.Now()})
	g := mesh.NewPeerGraph()
	for _, r := range []string{"x", "y", "z"} {
		g.AddEdge("self", r)
		g.AddEdge("gemma", r)
	}
	m.AttachConvergence(nil, g)
	kr := mesh.NewTrustKeyring()
	for _, r := range []string{"x", "y", "z"} {
		pub, _, _ := ed25519.GenerateKey(nil)
		kr.Add(r, pub, "adversary") // all one hostile domain
	}
	m.AttachAttestation(kr, mesh.NewAttestationIndex())
	plan := m.PlanReachBack("gemma")
	if plan.K == 3 && plan.TrustDiverseK <= 1 && plan.Degraded {
		return advResult{"eclipse (all 3 relays one domain)",
			fmt.Sprintf("structural k=%d but trust-k=%d → degraded", plan.K, plan.TrustDiverseK),
			"HOLDS — trust-diversity defeats eclipse"}
	}
	return advResult{"eclipse", fmt.Sprintf("k=%d tdk=%d", plan.K, plan.TrustDiverseK), "GAP — eclipse not flagged"}
}

// 6) Churn self-heal: hammer the floor below 3, confirm EnforceFloor keeps
//    recommending disjoint sessions until the floor can be restored.
func advChurnSelfHeal() advResult {
	m := newDriverMesh("self")
	defer m.Stop()
	// Known live peers but self only linked to one ⇒ below floor.
	for _, p := range []string{"p1", "p2", "p3", "p4"} {
		m.Registry().Register(&mesh.Peer{NodeID: p, Address: p + ":8787", LastSeen: time.Now()})
	}
	g := mesh.NewPeerGraph()
	g.AddEdge("self", "p1")
	for _, p := range []string{"p2", "p3", "p4"} {
		g.AddNode(p)
	}
	m.AttachConvergence(nil, g)
	rec := m.EnforceFloor()
	if len(rec) > 0 {
		return advResult{"churn below floor",
			fmt.Sprintf("self-heal recommends %v", rec),
			"HOLDS — keeps healing toward floor"}
	}
	return advResult{"churn below floor", "no remediation offered", "GAP — failed to self-heal"}
}

// newDriverMesh builds a real Mesh with discovery disabled, for adversarial
// scenarios that exercise the live resolver / reach-back / floor code paths.
func newDriverMesh(nodeID string) *mesh.Mesh {
	cfg := mesh.DefaultConfig(nodeID)
	cfg.DisableMDNS = true
	cfg.DisableDHT = true
	cfg.DisableNAT = true
	m, err := mesh.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io_discard{}, nil)))
	if err != nil {
		panic(err)
	}
	return m
}

// io_discard is a tiny io.Writer that drops mesh log noise during the harness.
type io_discard struct{}

func (io_discard) Write(p []byte) (int, error) { return len(p), nil }
