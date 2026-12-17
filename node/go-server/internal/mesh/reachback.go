// Package mesh — survivable reach-back planning (B5, second half).
//
// THE PROBLEM B5 KILLS:
//   The desktop app reached its model backend over a SINGLE SSH reach-back
//   tunnel (localhost:8081 -> box). That tunnel is a textbook single point of
//   failure: the one process/host/link dies and the entire desktop->model path
//   is gone. It is exactly the SPOF the rest of the convergence layer exists to
//   make visible and eliminate.
//
// THE REPLACEMENT:
//   Route the desktop->model path over k>=3 internally VERTEX-DISJOINT mesh
//   paths. By Menger's theorem, k vertex-disjoint paths survive any k-1 node
//   failures — so with the tetrahedral floor k>=3 the reach-back survives 2
//   simultaneous node losses with no operator action. The mesh already carries
//   mTLS sessions between peers (SOCPAC mTLS transport); this planner decides
//   WHICH disjoint first-hop peers to open those sessions to, using the real
//   peer-edge topology and the same Menger machinery B3 uses for k.
//
// This file is the planner only — a pure, testable recommendation. The host
// (forwarder / desktop bridge) performs the actual mTLS dials over the returned
// first-hops, keeping policy here side-effect-free.

package mesh

import "net/http"

// handleReachBack serves the survivable reach-back plan to a target model node.
//
// GET /mesh/reachback?target=<node-id>
func (m *Mesh) handleReachBack(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.PlanReachBack(r.URL.Query().Get("target")))
}

// ReachBackPlan is how this node should reach a target service (the model-
// serving node) survivably: a set of vertex-disjoint routes and the distinct
// first-hop peers to open mTLS sessions to.
type ReachBackPlan struct {
	// Target is the node serving the model we are reaching back to.
	Target string `json:"target"`
	// Floor is the required number of disjoint paths (tetrahedral floor, 3).
	Floor int `json:"floor"`
	// K is the number of vertex-disjoint paths actually available (== survivable
	// simultaneous node failures + 1). This is STRUCTURAL disjointness (Menger).
	K int `json:"k"`
	// TrustDiverseK is the number of distinct TRUST DOMAINS spanned by the
	// first-hops, when a keyring is attached. It is the honest survivability
	// count against a coordinated adversary: three structurally-disjoint paths
	// whose relays are all one (or unknown) trust domain give TrustDiverseK <= 1,
	// closing the eclipse gap. -1 when no keyring is attached (not assessable).
	TrustDiverseK int `json:"trust_diverse_k"`
	// TrustFloorSatisfied is true when TrustDiverseK >= Floor: the reach-back is
	// survivable even against an adversary controlling whole trust domains.
	TrustFloorSatisfied bool `json:"trust_floor_satisfied"`
	// FloorSatisfied is true when K >= Floor: the reach-back is structurally
	// survivable (survives k-1 random node failures).
	FloorSatisfied bool `json:"floor_satisfied"`
	// Degraded is the honest inverse flag: K < Floor, the path is NOT yet
	// survivable to Floor-1 failures and the planner is recommending more links.
	Degraded bool `json:"degraded"`
	// Paths are the vertex-disjoint routes (each a node sequence self..target).
	Paths [][]string `json:"paths"`
	// FirstHops are the distinct immediate peers to open disjoint mTLS sessions
	// to — the concrete action that replaces the single SSH tunnel.
	FirstHops []string `json:"first_hops"`
	// Recommend, when Degraded, lists additional known live peers to link so the
	// reach-back can reach the floor (mirrors EnforceFloor's self-heal advice).
	Recommend []string `json:"recommend,omitempty"`
}

// PlanReachBack computes the survivable reach-back plan from this node to target
// over the current peer-edge topology. Requires an attached graph (B2);
// otherwise returns a degraded plan with no paths (the honest "cannot prove
// survivability without topology" state).
func (m *Mesh) PlanReachBack(target string) ReachBackPlan {
	floor := defaultConnectivityFloor
	self := m.config.NodeID
	plan := ReachBackPlan{Target: target, Floor: floor}

	plan.TrustDiverseK = -1 // not assessable until a keyring is attached
	graph := m.currentGraph()
	if graph == nil || target == "" || target == self {
		plan.Degraded = true
		return plan
	}

	paths := graph.DisjointPaths(self, target)
	plan.Paths = paths
	plan.K = len(paths)
	plan.FloorSatisfied = plan.K >= floor
	plan.Degraded = !plan.FloorSatisfied

	// Distinct first-hops (path[1]; path[0] is self). Deterministic order.
	seen := map[string]struct{}{}
	for _, p := range paths {
		if len(p) < 2 {
			continue
		}
		hop := p[1]
		if _, ok := seen[hop]; ok {
			continue
		}
		seen[hop] = struct{}{}
		plan.FirstHops = append(plan.FirstHops, hop)
	}

	// FIX 3: trust-diverse path count. Structural disjointness (Menger k) does
	// not protect against an adversary that controls every relay; count the
	// distinct trust domains spanned by the first-hops. Three hostile relays in
	// one domain give TrustDiverseK<=1 even at structural k=3.
	if m.keyring != nil {
		plan.TrustDiverseK = m.keyring.TrustDiversity(plan.FirstHops)
		plan.TrustFloorSatisfied = plan.TrustDiverseK >= floor
		// True survivability against a coordinated adversary requires BOTH the
		// structural floor and the trust floor.
		if !plan.TrustFloorSatisfied {
			plan.Degraded = true
		}
	}

	// When below floor (structural or trust), recommend additional disjoint
	// sessions (reuse the floor self-heal advice so reach-back and general
	// connectivity converge on the same remediation).
	if plan.Degraded {
		plan.Recommend = m.EnforceFloor()
	}
	return plan
}
