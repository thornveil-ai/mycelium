// Package mesh — spectral convergence indicator (B5).
//
// B1–B4 gave us true CRDT divergence energy, a real peer-edge topology graph,
// Menger vertex connectivity k, and floor self-healing. This file measures the
// graph's spectral gap (algebraic connectivity λ₂) — the quantity that governs
// how fast gossip/anti-entropy mixes — and turns it into a reconvergence-time
// indicator and an honest "is this topology actually an expander" flag.
//
// THE BOUND:
//   Randomized gossip / distributed averaging on a graph mixes at a rate set by
//   the spectral gap. Boyd, Ghosh, Prabhakar & Shah (2006) show mixing time
//   scales as Θ(1/λ₂); to drain residual divergence from level d to tolerance ε
//   takes ≈ ln(d/ε)/λ₂ rounds. This is a derived BOUND, not a measurement — the
//   measured round counts come from cmd/mesh-converge.
//
//   λ₂ is NOT derived from the connectivity number k. Fiedler (1973):
//   λ₂(G) ≤ κ(G) ≤ δ(G) — vertex connectivity is an UPPER bound on λ₂, not a
//   lower one. A k-connected graph can still mix slowly (a thickened chain is
//   3-connected yet λ₂ ~ Θ(1/N²)). Survivability (Menger/k) and convergence-rate
//   (λ₂) are DECOUPLED. The size-independent floor on λ₂ comes from EXPANSION:
//   for a random k-regular graph, Friedman's theorem gives the near-Ramanujan
//   adjacency bound μ₂ ≤ 2√(k−1)+o(1), hence the Laplacian gap
//   λ₂ ≥ k − 2√(k−1) − o(1), a constant independent of N.
//
// UNITS DISCIPLINE (the correctness fix):
//   We measure the COMBINATORIAL-Laplacian λ₂ (L = D − A). The Friedman floor
//   k − 2√(k−1) is the Laplacian gap of a k-REGULAR graph, derived via the exact
//   identity λ₂(L) = k − μ₂(A) which holds ONLY when every degree equals k. So
//   the expander-floor comparison is performed ONLY for regular graphs, using the
//   integer degree k — never a float "average degree" of an arbitrary graph (that
//   was the apples-to-oranges error a spectral reviewer catches instantly). For
//   irregular graphs we still report the measured λ₂ but set ExpanderAssessable
//   false: the combinatorial gap is reported, the expander CLAIM is withheld.

package mesh

import "math"

// SpectralReport is the spectral-gap analysis of a topology snapshot.
type SpectralReport struct {
	// Lambda2 is the measured algebraic connectivity (Fiedler value) of the
	// COMBINATORIAL Laplacian L = D − A. 0 iff the graph is disconnected.
	Lambda2 float64
	// Connected is the ground-truth connectivity from a BFS — used to decide
	// whether λ₂==0 means "disconnected" vs "connected but numerically tiny".
	Connected bool
	// Residual is the power-iteration convergence residual (‖Bx − μx‖, smaller =
	// more converged). A large residual means Lambda2 is not trustworthy (e.g.
	// clustered spectra at the iteration cap) — surfaced rather than hidden.
	Residual float64
	// Converged is true when the power iteration met its tolerance (Residual is
	// small). False ⇒ treat Lambda2 as a rough estimate.
	Converged bool

	// Regular is true when every node has the same degree (minDeg==maxDeg). The
	// Friedman expander floor is only valid in this case.
	Regular bool
	// Degree is the common integer degree when Regular; -1 otherwise.
	Degree int
	// MinDegree/MaxDegree bound the degree sequence (diagnostics + near-regular).
	MinDegree int
	MaxDegree int

	// ExpanderAssessable is true only for regular graphs, where comparing the
	// measured Laplacian λ₂ to the Friedman floor is units-correct.
	ExpanderAssessable bool
	// ExpanderFloor is the Friedman near-Ramanujan Laplacian-gap target
	// k − 2√(k−1) for the regular degree k. Meaningful only when ExpanderAssessable.
	ExpanderFloor float64
	// IsExpanderLike is true when ExpanderAssessable and the measured λ₂ reaches a
	// meaningful fraction of ExpanderFloor — i.e. bounded-time convergence holds.
	// Always false (with ExpanderAssessable false) for irregular graphs: the
	// claim is withheld, not asserted.
	IsExpanderLike bool

	// RelaxationRounds = 1/λ₂, characteristic gossip rounds for the slowest mode
	// to decay by 1/e. -1 when not estimable (disconnected).
	RelaxationRounds float64
}

// expanderFloorFraction: a measured λ₂ at or above this fraction of the Friedman
// floor counts as expander-like. Finite random k-regular graphs sit at/near the
// asymptotic floor; chains fall orders of magnitude below it. 0.5 is generous
// and defensible for the regular case (the only case we assess).
const expanderFloorFraction = 0.5

// FriedmanExpanderFloor returns the size-independent Laplacian-gap target a
// random k-regular graph achieves by Friedman's theorem: k − 2√(k−1). Defined
// for integer regular degree k≥2; k<2 has no expander guarantee.
func FriedmanExpanderFloor(k float64) float64 {
	if k < 2 {
		return math.Max(0, k)
	}
	return k - 2*math.Sqrt(k-1)
}

// SpectralAnalysis measures λ₂ of the graph and, ONLY for regular graphs,
// compares it to the units-matched Friedman expander floor. Pure function.
func (g *PeerGraph) SpectralAnalysis() SpectralReport {
	nodes := g.Nodes()
	n := len(nodes)
	rep := SpectralReport{RelaxationRounds: -1, Degree: -1}
	if n < 2 {
		rep.Connected = n == 1
		return rep // a single node is trivially converged; no gap to speak of.
	}

	// Degree sequence → regularity.
	minDeg, maxDeg, total := 1<<30, 0, 0
	for _, v := range nodes {
		d := g.Degree(v)
		total += d
		if d < minDeg {
			minDeg = d
		}
		if d > maxDeg {
			maxDeg = d
		}
	}
	rep.MinDegree, rep.MaxDegree = minDeg, maxDeg
	rep.Regular = minDeg == maxDeg
	if rep.Regular {
		rep.Degree = minDeg
	}

	rep.Connected = g.isConnected(nodes)
	lambda2, residual, conv := g.algebraicConnectivity(nodes)
	if !rep.Connected {
		lambda2 = 0 // ground truth: disconnected graphs have λ₂ = 0.
	} else if lambda2 < 0 {
		lambda2 = 0 // numerical dust on a connected graph; never below 0.
	}
	rep.Lambda2 = lambda2
	rep.Residual = residual
	rep.Converged = conv
	if lambda2 > 0 {
		rep.RelaxationRounds = 1.0 / lambda2
	}

	// Expander assessment ONLY for regular graphs (units-correct identity
	// λ₂(L)=k−μ₂(A)). Irregular graphs report λ₂ but withhold the expander claim.
	if rep.Regular && rep.Degree >= 2 {
		rep.ExpanderAssessable = true
		rep.ExpanderFloor = FriedmanExpanderFloor(float64(rep.Degree))
		if rep.ExpanderFloor > 0 {
			rep.IsExpanderLike = lambda2 >= expanderFloorFraction*rep.ExpanderFloor
		}
	}
	return rep
}

// isConnected returns whether the graph (over the given node set) is connected,
// via BFS from the first node. This is the principled replacement for the old
// 1e-7 "dust floor" that could mislabel a connected-but-slow-mixing graph as
// disconnected.
func (g *PeerGraph) isConnected(nodes []string) bool {
	if len(nodes) == 0 {
		return false
	}
	seen := make(map[string]struct{}, len(nodes))
	queue := []string{nodes[0]}
	seen[nodes[0]] = struct{}{}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		for _, w := range g.Neighbors(v) {
			if _, ok := seen[w]; !ok {
				seen[w] = struct{}{}
				queue = append(queue, w)
			}
		}
	}
	return len(seen) == len(nodes)
}

// algebraicConnectivity computes λ₂ of the combinatorial Laplacian L = D − A via
// power iteration on B = σI − L, deflating the all-ones eigenvector. Returns
// (lambda2, residual, converged). residual is ‖Bx − μx‖ at the final iterate;
// converged reports whether the Rayleigh quotient met tol before the cap. A
// large residual (e.g. clustered λ₂≈λ₃) means lambda2 is a rough estimate, and
// the caller is told rather than silently trusting it.
//
// σ = 2·maxDeg + 1 ≥ λ_max (Anderson–Morley) makes B PSD with eigenvalues σ−λ_i;
// the all-ones vector is B's top mode (eigenvalue σ), so projecting it out and
// iterating converges to σ−λ₂.
func (g *PeerGraph) algebraicConnectivity(nodes []string) (lambda2, residual float64, converged bool) {
	n := len(nodes)
	idx := make(map[string]int, n)
	for i, v := range nodes {
		idx[v] = i
	}
	deg := make([]float64, n)
	maxDeg := 0
	for i, v := range nodes {
		d := g.Degree(v)
		deg[i] = float64(d)
		if d > maxDeg {
			maxDeg = d
		}
	}
	sigma := 2*float64(maxDeg) + 1

	applyB := func(x []float64) []float64 {
		y := make([]float64, n)
		for i, v := range nodes {
			y[i] = (sigma - deg[i]) * x[i]
			for _, w := range g.Neighbors(v) {
				y[i] += x[idx[w]]
			}
		}
		return y
	}
	projectOutOnes := func(v []float64) {
		var mean float64
		for _, e := range v {
			mean += e
		}
		mean /= float64(n)
		for i := range v {
			v[i] -= mean
		}
	}
	normalize := func(v []float64) float64 {
		var s float64
		for _, e := range v {
			s += e * e
		}
		nrm := math.Sqrt(s)
		if nrm == 0 {
			return 0
		}
		for i := range v {
			v[i] /= nrm
		}
		return nrm
	}

	// Deterministic golden-ratio init (broad spectral content; avoids coinciding
	// with a single eigenmode like the ±1 vector on a cycle). Reproducible.
	x := make([]float64, n)
	const phi = 0.6180339887498949
	for i := range x {
		x[i] = math.Mod(float64(i+1)*phi, 1.0) - 0.5
	}
	projectOutOnes(x)
	if normalize(x) == 0 {
		for i := range x {
			x[i] = 0
		}
		x[0] = 1
		projectOutOnes(x)
		normalize(x)
	}

	const maxIters = 2000
	const tol = 1e-10
	var topEig float64
	for iter := 0; iter < maxIters; iter++ {
		y := applyB(x)
		projectOutOnes(y)
		var num float64
		for i := range y {
			num += x[i] * y[i] // Rayleigh quotient (x is unit-norm) = σ − λ₂
		}
		prev := topEig
		topEig = num
		if normalize(y) == 0 {
			break
		}
		copy(x, y)
		if iter > 0 && math.Abs(topEig-prev) < tol {
			converged = true
			break
		}
	}

	// Residual ‖Bx − μx‖ at the final unit iterate: how well x is an eigenvector.
	bx := applyB(x)
	projectOutOnes(bx)
	var res float64
	for i := range bx {
		d := bx[i] - topEig*x[i]
		res += d * d
	}
	residual = math.Sqrt(res)

	return sigma - topEig, residual, converged
}

// SpectralETAms derives a reconvergence-time BOUND in ms from the spectral gap
// (Boyd et al. O(1/λ₂) mixing). Drains normalized divergence energyNorm (0..1)
// to tolerance ε: rounds ≈ ln(energyNorm/ε)/λ₂; eta = rounds × roundMs.
//
// This is an analytical bound, NOT a measurement — measured round counts come
// from cmd/mesh-converge. Returns -1 when not estimable (disconnected λ₂==0 →
// unbounded; or unknown round cadence) and 0 when already converged.
func SpectralETAms(lambda2, energyNorm float64, roundMs int64) int64 {
	const eps = 1e-3
	if energyNorm <= eps {
		return 0
	}
	if lambda2 <= 0 || roundMs <= 0 {
		return -1
	}
	rounds := math.Log(energyNorm/eps) / lambda2
	if rounds < 1 {
		rounds = 1
	}
	eta := rounds * float64(roundMs)
	if eta > math.MaxInt64/2 {
		return -1
	}
	return int64(math.Ceil(eta))
}
