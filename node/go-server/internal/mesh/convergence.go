// Package mesh — convergence observability layer.
//
// This file implements the "observable convergence" instrument described in the
// Tetrahedral Connectivity / Observable Convergence design note: a single scalar
// (divergence energy E) computed independently at every node, that drains to zero
// as the mesh settles, plus the current connectivity number k.
//
// SCOPE OF THIS VERSION (v1, honest):
//   E here is MEMBERSHIP / HEALTH divergence energy, computed purely from the peer
//   registry — the quantities this node can actually observe today:
//     * consecutive missed health checks per peer (unsettledness), and
//     * peers that are known but not currently reachable.
//   E = 0  iff  every known peer is online with zero missed checks (settled mesh).
//   E is monotone non-increasing in the absence of new disruptions: each successful
//   health check resets a peer's MissedChecks toward 0, and returning/expiring peers
//   remove the unreachable term. A partition raises E; healing drains it to 0.
//
//   k here is the DEGREE-BASED connectivity lower bound (count of online peers) —
//   an honest lower bound on redundancy, NOT yet the Menger vertex-disjoint-path
//   count. It is labelled k_degree in the API to avoid overclaiming.
//
// PLANNED v2 (Option B) replaces:
//   * E with true CRDT version-vector divergence energy (per replicated object), and
//   * k with the real vertex-disjoint path count via Suurballe over a peer-edge graph.
// The API schema below is stable across v1->v2; only the data sources sharpen.

package mesh

import (
	"math"
	"time"
)

// ConvergenceSnapshot is the point-in-time observability sample returned by
// GET /mesh/convergence and streamed by /mesh/convergence/stream.
type ConvergenceSnapshot struct {
	NodeID string    `json:"node_id"`
	TS     time.Time `json:"ts"`

	// DivergenceEnergy is the raw scalar E >= 0. E == 0 means "settled".
	DivergenceEnergy float64 `json:"divergence_energy"`
	// EnergyNorm is E normalized to 0..1 against a sliding-window peak, for a
	// stable operator gauge dial. 1.0 ~= most-diverged seen recently, 0 = settled.
	EnergyNorm float64 `json:"energy_norm"`
	// Converged is true when E <= ConvergedThreshold.
	Converged bool `json:"converged"`

	PeersTotal int `json:"peers_total"`
	PeersLive  int `json:"peers_live"`

	// ConnectivityK is the current connectivity number. In v1 this is the
	// degree-based lower bound (live peer count); see Metric field.
	ConnectivityK     int  `json:"connectivity_k"`
	ConnectivityFloor int  `json:"connectivity_floor"`
	FloorSatisfied    bool `json:"floor_satisfied"`

	// ConvergenceETAms is the estimated time for the mesh to resettle. In v1 it
	// is a coarse membership/health resettle estimate; when a peer-edge graph is
	// attached (B5) it is the spectral bound: ln(energy/eps)/lambda_2 gossip
	// rounds x round duration (Boyd et al. O(1/lambda_2) mixing). -1 means not
	// estimable (disconnected topology => no bounded-time guarantee).
	ConvergenceETAms int64 `json:"convergence_eta_ms"`

	// Lambda2 is the measured algebraic connectivity (Fiedler value) of the live
	// topology's Laplacian — the REAL spectral gap, not derived from k. 0 when
	// disconnected. Present only when a peer-edge graph is attached. (B5)
	Lambda2 float64 `json:"lambda2"`
	// ExpanderFloor is the Friedman near-Ramanujan Laplacian-gap target
	// k-2*sqrt(k-1) for a REGULAR mesh of integer degree k. Meaningful only when
	// ExpanderAssessable; the identity λ₂(L)=k-μ₂ holds only for regular graphs. (B5)
	ExpanderFloor float64 `json:"expander_floor"`
	// ExpanderAssessable is true only for regular graphs, where comparing measured
	// Laplacian λ₂ to the Friedman floor is units-correct. For irregular graphs the
	// expander verdict is WITHHELD (ExpanderLike stays false) rather than asserted
	// from a units-mismatched comparison. (B5)
	ExpanderAssessable bool `json:"expander_assessable"`
	// ExpanderLike is true when ExpanderAssessable AND measured λ₂ reaches a
	// meaningful fraction of the expander floor — bounded-time convergence holds.
	// Survivability (Menger k) and convergence-rate (spectral gap) are decoupled.
	ExpanderLike bool `json:"expander_like"`
	// SpectralResidual is the power-iteration convergence residual; a large value
	// (clustered spectrum hit the iteration cap) means Lambda2 is a rough estimate,
	// surfaced rather than silently trusted. (B5)
	SpectralResidual float64 `json:"spectral_residual"`

	// AssumptionsOK is false when the connectivity floor is violated, in which
	// case the convergence bound is no longer guaranteed (probabilistic only).
	// This is the honesty flag: the gauge shows degradation rather than hiding it.
	AssumptionsOK bool `json:"assumptions_ok"`

	// Metric names what E currently measures so the API never overclaims.
	// v1: "membership-health"; v2: "crdt-version-vector".
	Metric string `json:"metric"`
}

// Convergence tuning. Defaults chosen for the v1 membership/health metric.
const (
	// convergedThreshold: E at or below this counts as operationally converged.
	convergedThreshold = 0.0
	// defaultConnectivityFloor: tetrahedral floor (k=3) per the design note.
	defaultConnectivityFloor = 3
	// unreachableWeight: penalty per known-but-offline peer in E.
	unreachableWeight = 1.0
	// missedWeight: penalty per consecutive missed health check in E.
	missedWeight = 1.0
)

// normalizeEnergy maps E in [0, inf) to a stable gauge value in [0,1) with a
// smooth, monotone, stateless transform: norm = E / (E + scale).
// E=0 -> 0 (settled); larger E -> closer to 1. Stateless so it needs no field
// on Mesh and is deterministic for testing. `scale` sets the midpoint (norm=0.5
// when E == scale).
func normalizeEnergy(e, scale float64) float64 {
	if e <= 0 || scale <= 0 {
		return 0
	}
	return e / (e + scale)
}

// computeDivergenceEnergy returns the v1 membership/health divergence energy
// over the given peer set, plus live/total counts. Pure function of inputs.
//
//	E = sum_p ( missedWeight * MissedChecks_p ) + unreachableWeight * (known - live)
//
// E == 0 iff every known peer is online and has zero missed checks.
func computeDivergenceEnergy(peers []*Peer, timeout time.Duration) (e float64, live int, total int) {
	total = len(peers)
	for _, p := range peers {
		if p.IsOnline(timeout) {
			live++
		}
		if p.MissedChecks > 0 {
			e += missedWeight * float64(p.MissedChecks)
		}
	}
	unreachable := total - live
	if unreachable > 0 {
		e += unreachableWeight * float64(unreachable)
	}
	return e, live, total
}

// estimateResettleMs gives a coarse, honest ETA for membership/health to
// resettle: the largest remaining missed-check deficit across live-but-flagged
// peers times the health-check interval. Returns -1 when nothing to resettle.
func estimateResettleMs(peers []*Peer, healthInterval time.Duration) int64 {
	maxMissed := 0
	for _, p := range peers {
		if p.MissedChecks > maxMissed {
			maxMissed = p.MissedChecks
		}
	}
	if maxMissed == 0 || healthInterval <= 0 {
		return -1
	}
	return int64(maxMissed) * healthInterval.Milliseconds()
}

// ConvergenceSnapshot computes the current observability sample. When the
// B-phase substrate is attached (AttachConvergence), it reports TRUE CRDT
// version-vector divergence energy and Menger-provable vertex connectivity;
// otherwise it falls back to the v1 membership/health approximation.
func (m *Mesh) ConvergenceSnapshot() ConvergenceSnapshot {
	floor := defaultConnectivityFloor

	// v1 baseline from membership/health (always available).
	snap := SnapshotFromPeers(
		m.config.NodeID,
		m.registry.List(),
		m.config.PeerTimeout,
		m.config.HealthCheckInterval,
		floor,
	)

	// Capture the topology graph pointer once: the sync loop swaps it wholesale,
	// so this captured graph never mutates underneath the rest of this snapshot.
	graph := m.currentGraph()

	// B3: replace degree-k with Menger vertex connectivity when a peer-edge
	// graph is attached. k = min vertex-disjoint paths from this node to any
	// other live node (worst-case redundancy to the rest of the mesh).
	if graph != nil {
		peers := m.registry.List()
		targets := make([]string, 0, len(peers))
		for _, p := range peers {
			if p.IsOnline(m.config.PeerTimeout) {
				targets = append(targets, p.NodeID)
			}
		}
		if len(targets) > 0 {
			k := graph.MinConnectivityToSet(m.config.NodeID, targets)
			snap.ConnectivityK = k
			snap.FloorSatisfied = k >= snap.ConnectivityFloor
			snap.AssumptionsOK = snap.FloorSatisfied
			snap.Metric = "menger-connectivity"
		}

		// B5: real spectral gap of the live topology. λ₂ is MEASURED from the
		// combinatorial Laplacian (not derived from k). The expander-floor
		// comparison is units-correct only for REGULAR graphs, so we only flag
		// degraded-mixing when assessable AND below floor; for irregular graphs we
		// report λ₂ but WITHHOLD the expander verdict. The reconvergence ETA is the
		// Boyd O(1/λ₂) mixing BOUND (analytical, not a measurement).
		sr := graph.SpectralAnalysis()
		snap.Lambda2 = round3(sr.Lambda2)
		snap.ExpanderFloor = round3(sr.ExpanderFloor)
		snap.ExpanderAssessable = sr.ExpanderAssessable
		snap.ExpanderLike = sr.IsExpanderLike
		snap.SpectralResidual = round3(sr.Residual)
		// Honest degradation: disconnected (no guarantee) or a connected, regular,
		// assessed-non-expander topology (no size-independent guarantee). Do NOT
		// penalize irregular graphs we cannot assess.
		if !sr.Connected || (sr.ExpanderAssessable && !sr.IsExpanderLike) {
			snap.AssumptionsOK = false
		}
		// ETA computed at the end, after EnergyNorm is finalized by the CRDT block.
	}

	// B1: replace membership energy with true CRDT version-vector divergence
	// when a CRDT store is attached. Energy = total L1 version-vector distance
	// from this node to every live peer's last-known replica snapshot.
	if m.crdt != nil {
		e := m.crdtDivergenceEnergy()
		snap.DivergenceEnergy = round2(e)
		snap.EnergyNorm = round3(normalizeEnergy(e, float64(snap.ConnectivityFloor)))
		snap.Converged = e <= convergedThreshold
		if graph == nil {
			snap.Metric = "crdt-version-vector"
		} else {
			snap.Metric = "crdt+menger"
		}
	}

	// B5: spectral reconvergence ETA from the (now-finalized) energy norm and the
	// measured spectral gap. Only when a topology graph is attached; otherwise the
	// v1 membership resettle estimate from SnapshotFromPeers stands.
	if graph != nil {
		snap.ConvergenceETAms = SpectralETAms(snap.Lambda2, snap.EnergyNorm, m.config.HealthCheckInterval.Milliseconds())
	}

	return snap
}

// crdtDivergenceEnergy sums L1 version-vector distance between this node's CRDT
// store and each peer's last-reported replica snapshot. Peers that have not yet
// reported a snapshot contribute the full magnitude of the local store (their
// replica is, as far as we can prove, empty) — so un-propagated writes register
// as energy until anti-entropy reaches every peer.
func (m *Mesh) crdtDivergenceEnergy() float64 {
	local := m.crdt.Snapshot()
	if len(local) == 0 {
		return 0 // genuinely nothing to replicate — vacuously converged.
	}
	peers := m.registry.List()
	live := make([]string, 0, len(peers))
	for _, p := range peers {
		if p.IsOnline(m.config.PeerTimeout) {
			live = append(live, p.NodeID)
		}
	}
	if len(live) == 0 {
		// ISOLATED node holding un-replicated state: it cannot prove any peer
		// holds its data, so it is NOT converged. Report the full magnitude of
		// the local store as divergence (the honest "nobody has my state" energy).
		// This replaces the old bug where an isolated, fully-diverged node
		// reported E=0 ("converged green").
		return m.crdt.ObjectDivergence(nil)
	}
	// Real per-peer divergence: against each live peer's LAST-REPORTED replica
	// (or full magnitude if a peer hasn't reported yet). Drains to 0 only when
	// every live peer has reported a version-identical replica — i.e. real,
	// observed convergence, not an assumption.
	var e float64
	for _, peerID := range live {
		e += m.crdt.PeerDivergence(peerID)
	}
	return e
}

// EnforceFloor checks the current connectivity against the policy floor and,
// when below, returns the set of additional disjoint peers this node should
// open sessions to in order to restore the tetrahedral floor (B4 self-heal).
// It is a pure recommendation function — the caller (host) performs the dials,
// keeping this package side-effect-free and testable. Returns nil when the
// floor is already satisfied or no graph is attached.
func (m *Mesh) EnforceFloor() []string {
	graph := m.currentGraph()
	if graph == nil {
		return nil
	}
	floor := defaultConnectivityFloor
	peers := m.registry.List()
	self := m.config.NodeID

	// Current worst-case connectivity to live peers.
	live := make([]string, 0, len(peers))
	for _, p := range peers {
		if p.IsOnline(m.config.PeerTimeout) {
			live = append(live, p.NodeID)
		}
	}
	if len(live) == 0 {
		return nil
	}
	k := graph.MinConnectivityToSet(self, live)
	if k >= floor {
		return nil // floor satisfied, nothing to do
	}

	// Recommend opening sessions to currently-known peers we are NOT directly
	// linked to, which adds vertex-disjoint paths and raises k. Deterministic
	// order for testability.
	directly := map[string]struct{}{}
	for _, n := range graph.Neighbors(self) {
		directly[n] = struct{}{}
	}
	var recommend []string
	for _, p := range live {
		if _, linked := directly[p]; !linked {
			recommend = append(recommend, p)
		}
		if len(directly)+len(recommend) >= floor {
			break
		}
	}
	return recommend
}

// SnapshotFromPeers computes a convergence snapshot from an arbitrary peer set.
// Exported so demo/simulation harnesses (and future callers) can drive the exact
// same metric the live mesh uses, without standing up a full Mesh. Pure function
// of its inputs.
func SnapshotFromPeers(nodeID string, peers []*Peer, peerTimeout, healthInterval time.Duration, floor int) ConvergenceSnapshot {
	if floor <= 0 {
		floor = defaultConnectivityFloor
	}

	e, live, total := computeDivergenceEnergy(peers, peerTimeout)

	// v1 connectivity number = degree-based lower bound (live peers).
	k := live
	floorSatisfied := k >= floor

	eta := estimateResettleMs(peers, healthInterval)

	// Stateless gauge normalization; midpoint at one full connectivity floor of
	// divergence so the dial is meaningful relative to mesh size.
	norm := normalizeEnergy(e, float64(floor))

	return ConvergenceSnapshot{
		NodeID:            nodeID,
		TS:                time.Now().UTC(),
		DivergenceEnergy:  round2(e),
		EnergyNorm:        round3(norm),
		Converged:         e <= convergedThreshold,
		PeersTotal:        total,
		PeersLive:         live,
		ConnectivityK:     k,
		ConnectivityFloor: floor,
		FloorSatisfied:    floorSatisfied,
		ConvergenceETAms:  eta,
		AssumptionsOK:     floorSatisfied,
		Metric:            "membership-health",
	}
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
func round3(f float64) float64 { return math.Round(f*1000) / 1000 }
