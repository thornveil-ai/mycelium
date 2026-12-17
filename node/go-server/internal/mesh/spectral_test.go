package mesh

import (
	"math"
	"testing"
)

// pathGraph builds a linear chain v0-v1-...-v(n-1): the worst case for mixing.
// Its λ₂ = 2(1 - cos(π/n)) ~ Θ(1/n²) — small and shrinking with n. This is the
// "tetra-helix / thickened chain" failure mode the reviewer flagged.
func pathGraph(n int) *PeerGraph {
	g := NewPeerGraph()
	for i := 0; i+1 < n; i++ {
		g.AddEdge(nodeName(i), nodeName(i+1))
	}
	return g
}

// completeGraph K_n: λ₂ = n (maximal gap). The best case.
func completeGraph(n int) *PeerGraph {
	g := NewPeerGraph()
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			g.AddEdge(nodeName(i), nodeName(j))
		}
	}
	return g
}

func nodeName(i int) string { return "n" + string(rune('a'+i%26)) + string(rune('0'+i/26)) }

func approx(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// K_n has algebraic connectivity exactly n. Verifies the power-iteration core.
func TestSpectral_CompleteGraphLambda2EqualsN(t *testing.T) {
	for _, n := range []int{3, 4, 6} {
		g := completeGraph(n)
		sr := g.SpectralAnalysis()
		if !approx(sr.Lambda2, float64(n), 1e-4) {
			t.Fatalf("K_%d expected λ₂=%d, got %.6f", n, n, sr.Lambda2)
		}
	}
}

// A 4-cycle has λ₂ = 2 (eigenvalues 0,2,2,4). Checks a non-trivial known value.
func TestSpectral_CycleLambda2(t *testing.T) {
	g := NewPeerGraph()
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")
	g.AddEdge("c", "d")
	g.AddEdge("d", "a")
	sr := g.SpectralAnalysis()
	if !approx(sr.Lambda2, 2.0, 1e-4) {
		t.Fatalf("4-cycle expected λ₂=2, got %.6f", sr.Lambda2)
	}
}

// THE REVIEWER POINT, in code: a path/chain has λ₂ → 0 as it grows, and our
// analysis must flag it NOT expander-like even though it can be made k-connected.
func TestSpectral_ChainIsNotExpanderAndDecays(t *testing.T) {
	small := pathGraph(4).SpectralAnalysis()
	big := pathGraph(20).SpectralAnalysis()
	// λ₂ shrinks with length (Θ(1/n²)): the chain mixes ever more slowly.
	if big.Lambda2 >= small.Lambda2 {
		t.Fatalf("longer chain must have smaller λ₂: path4=%.6f path20=%.6f", small.Lambda2, big.Lambda2)
	}
	// Path graph is degree ~2; it must NOT clear the expander floor.
	if big.IsExpanderLike {
		t.Fatalf("a 20-node chain must NOT be flagged expander-like (λ₂=%.6f floor=%.6f)", big.Lambda2, big.ExpanderFloor)
	}
	// Sanity: matches the closed form λ₂ = 2(1-cos(π/n)) for n=20.
	want := 2 * (1 - math.Cos(math.Pi/20))
	if !approx(big.Lambda2, want, 1e-3) {
		t.Fatalf("path20 λ₂ expected %.6f (closed form), got %.6f", want, big.Lambda2)
	}
}

// A well-connected graph (complete = the extreme expander) clears the Friedman
// floor and is flagged expander-like — the bounded-time guarantee holds.
func TestSpectral_DenseGraphIsExpanderLike(t *testing.T) {
	sr := completeGraph(8).SpectralAnalysis()
	if !sr.IsExpanderLike {
		t.Fatalf("K_8 must be expander-like (λ₂=%.4f floor=%.4f)", sr.Lambda2, sr.ExpanderFloor)
	}
}

// Disconnected graph => λ₂ = 0 => no bounded convergence guarantee.
func TestSpectral_DisconnectedHasZeroGap(t *testing.T) {
	g := NewPeerGraph()
	g.AddEdge("a", "b")
	g.AddNode("island")
	sr := g.SpectralAnalysis()
	if sr.Lambda2 != 0 {
		t.Fatalf("disconnected graph must have λ₂=0, got %.6f", sr.Lambda2)
	}
	if sr.RelaxationRounds != -1 {
		t.Fatalf("disconnected graph relaxation must be -1 (unbounded), got %.3f", sr.RelaxationRounds)
	}
}

// Friedman floor: k - 2√(k-1). Spot-check known values.
func TestSpectral_FriedmanFloor(t *testing.T) {
	cases := map[float64]float64{
		3: 3 - 2*math.Sqrt(2),
		4: 4 - 2*math.Sqrt(3),
		10: 10 - 2*3,
	}
	for k, want := range cases {
		if got := FriedmanExpanderFloor(k); !approx(got, want, 1e-9) {
			t.Fatalf("FriedmanExpanderFloor(%.0f)=%.6f want %.6f", k, got, want)
		}
	}
	if FriedmanExpanderFloor(1) != 1 {
		t.Fatalf("degenerate k<2 floor should be k")
	}
}

// A long connected chain mixes slowly (tiny λ₂) but must NOT be mislabeled
// disconnected — this is the principled-BFS replacement for the old 1e-7 dust
// floor that would have cried "partition!" on a connected mesh.
func TestSpectral_ConnectedSlowChainNotDisconnected(t *testing.T) {
	sr := pathGraph(120).SpectralAnalysis()
	if !sr.Connected {
		t.Fatal("a 120-node chain is connected; must not be flagged disconnected")
	}
	if sr.Lambda2 <= 0 {
		t.Fatalf("connected chain must have λ₂ > 0 (tiny but positive), got %.8f", sr.Lambda2)
	}
	if sr.RelaxationRounds <= 0 {
		t.Fatalf("connected chain has a finite relaxation time, got %.3f", sr.RelaxationRounds)
	}
}

// Irregular graphs withhold the expander verdict (units-correct: λ₂(L)=k−μ₂ only
// holds for regular graphs). A chain is degree-irregular → not assessable.
func TestSpectral_IrregularWithholdsExpanderVerdict(t *testing.T) {
	sr := pathGraph(20).SpectralAnalysis()
	if sr.Regular {
		t.Fatal("a chain is not regular (endpoints degree 1, interior degree 2)")
	}
	if sr.ExpanderAssessable {
		t.Fatal("irregular graph must NOT be expander-assessable (avoids units mismatch)")
	}
	if sr.IsExpanderLike {
		t.Fatal("withheld verdict must default to not-expander-like, never asserted true")
	}
}

// A regular graph IS assessable, and the power iteration converges (small
// residual) on a well-separated spectrum like the complete graph.
func TestSpectral_RegularIsAssessableAndConverges(t *testing.T) {
	sr := completeGraph(8).SpectralAnalysis()
	if !sr.Regular || !sr.ExpanderAssessable || sr.Degree != 7 {
		t.Fatalf("K_8 is 7-regular + assessable, got regular=%v assessable=%v deg=%d",
			sr.Regular, sr.ExpanderAssessable, sr.Degree)
	}
	if !sr.Converged || sr.Residual > 1e-3 {
		t.Fatalf("power iteration should converge with small residual on K_8, got converged=%v residual=%.6f",
			sr.Converged, sr.Residual)
	}
}

// ETA: disconnected (λ₂=0) is not estimable; converged (norm≈0) is 0; a real gap
// with divergence yields a positive, finite ETA that grows as λ₂ shrinks.
func TestSpectral_ETA(t *testing.T) {
	if SpectralETAms(0, 0.9, 1000) != -1 {
		t.Fatal("λ₂=0 must yield -1 (no bounded guarantee)")
	}
	if SpectralETAms(1.0, 0.0, 1000) != 0 {
		t.Fatal("no divergence must yield 0 ETA")
	}
	fast := SpectralETAms(2.0, 0.9, 1000)
	slow := SpectralETAms(0.1, 0.9, 1000)
	if fast <= 0 || slow <= 0 {
		t.Fatalf("real gap + divergence must yield positive ETA: fast=%d slow=%d", fast, slow)
	}
	if slow <= fast {
		t.Fatalf("smaller λ₂ must mean larger ETA: fast=%d slow=%d", fast, slow)
	}
}
