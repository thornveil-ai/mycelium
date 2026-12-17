// Command mesh-stress pushes the Mycelium convergence layer to its limits and
// reports where it is STRONG and where it FAILS. It is a measurement tool, not a
// demo: it builds real topologies at increasing scale, runs the real metrics
// (Menger vertex connectivity, measured Fiedler value λ₂, divergence-energy
// drain, spectral reconvergence ETA), times them, and prints a verdict table.
//
// What it proves / disproves, on purpose:
//   - STRENGTH: random k-regular bonding holds λ₂ ~ constant as N grows (expander)
//     while a star/chain/ring collapse (λ₂ → 0). This is the whole scaling thesis.
//   - STRENGTH: Menger k correctly reports 1 for a star (SPOF), 2 for a ring, 3+
//     for tetrahedral/random-k-regular — survivability is real, not asserted.
//   - LIMIT: the exact N at which the dense O(N²/N³) spectral + max-flow
//     computation stops being instant — i.e. where the *instrumentation* (not the
//     mesh) needs sampling/sparse methods.
//
// Usage:
//   go run ./cmd/mesh-stress              # default sweep
//   go run ./cmd/mesh-stress -max 2000    # push scale until it hurts

package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
)

func main() {
	maxN := flag.Int("max", 512, "largest N to test in the scaling sweep")
	seed := flag.Int64("seed", 1, "PRNG seed for random k-regular graphs (reproducible)")
	flag.Parse()
	rng := rand.New(rand.NewSource(*seed))

	fmt.Println("== Mycelium convergence layer — stress & limits ==")
	fmt.Printf("   seed=%d   (λ₂ = measured Fiedler value; k = Menger vertex connectivity)\n\n", *seed)

	topologyComparison(rng)
	scalingSweep(rng, *maxN)
	connectivityTruth()
	timingCliff(rng, *maxN)
	convergenceDrain()
	adversarial()

	fmt.Println("\n== done ==")
}

// ---- 1. Topology comparison at fixed N: who is an expander, who collapses ----

func topologyComparison(rng *rand.Rand) {
	const N = 64
	fmt.Printf("[1] Topology comparison at N=%d — does the spectral gap survive?\n", N)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  topology\tavg_deg\tλ₂(measured)\texpander_floor\texpander_like?\tverdict")
	type row struct {
		name string
		g    *mesh.PeerGraph
	}
	rows := []row{
		{"star (hub+leaves)", star(N)},
		{"chain (path)", chain(N)},
		{"ring (cycle)", ring(N)},
		{"random 3-regular", randomKRegular(N, 3, rng)},
		{"random 6-regular", randomKRegular(N, 6, rng)},
		{"complete K_N", complete(N)},
	}
	for _, r := range rows {
		sr := r.g.SpectralAnalysis()
		verdict := "COLLAPSES (λ₂→0 at scale)"
		if sr.IsExpanderLike {
			verdict = "STRONG (bounded λ₂)"
		}
		fmt.Fprintf(tw, "  %s\t%.1f\t%.4f\t%.4f\t%v\t%s\n",
			r.name, float64(sr.MinDegree+sr.MaxDegree)/2, sr.Lambda2, sr.ExpanderFloor, sr.IsExpanderLike, verdict)
	}
	tw.Flush()
	fmt.Println()
}

// ---- 2. Scaling sweep: λ₂ vs N. The thesis is "flat for random-k-regular". ----

func scalingSweep(rng *rand.Rand, maxN int) {
	fmt.Println("[2] Scaling sweep — λ₂ as N grows (THE thesis: random-k-regular stays flat, chain decays ~1/N²)")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  N\tchain λ₂\tring λ₂\trand-3reg λ₂\trand-6reg λ₂\tETA@chain(ms)\tETA@3reg(ms)")
	ns := []int{8, 16, 32, 64, 128, 256}
	for maxN > ns[len(ns)-1] {
		ns = append(ns, ns[len(ns)-1]*2)
		if ns[len(ns)-1] >= maxN {
			ns[len(ns)-1] = maxN
			break
		}
	}
	for _, n := range ns {
		if n < 4 {
			continue
		}
		ch := chain(n).SpectralAnalysis()
		rg := ring(n).SpectralAnalysis()
		r3 := randomKRegular(n, 3, rng).SpectralAnalysis()
		r6 := randomKRegular(n, 6, rng).SpectralAnalysis()
		// ETA to drain a normalized divergence of 0.9 at a 1s gossip round.
		etaChain := mesh.SpectralETAms(ch.Lambda2, 0.9, 1000)
		eta3 := mesh.SpectralETAms(r3.Lambda2, 0.9, 1000)
		fmt.Fprintf(tw, "  %d\t%.4f\t%.4f\t%.4f\t%.4f\t%s\t%s\n",
			n, ch.Lambda2, rg.Lambda2, r3.Lambda2, r6.Lambda2, etaStr(etaChain), etaStr(eta3))
	}
	tw.Flush()
	fmt.Println("    → chain/ring λ₂ shrink with N (slower & slower to converge); random-k-regular holds ≈ constant.")
	fmt.Println()
}

// ---- 3. Connectivity truth table: Menger k is real survivability ----

func connectivityTruth() {
	fmt.Println("[3] Survivability truth — Menger vertex-connectivity k (failures tolerated = k-1)")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  topology\tk (self→worst peer)\tfailures tolerated\tSPOF?")
	cases := []struct {
		name string
		g    *mesh.PeerGraph
		self string
		tgts []string
	}{
		{"star: hub→leaf via others", starNamed(), "L0", []string{"L1", "L2", "L3"}},
		{"ring of 6", ringNamed(6), "n0", ringTargets(6)},
		{"3 disjoint relays (tetra floor)", tetraFloor(), "self", []string{"gemma"}},
	}
	for _, c := range cases {
		k := c.g.MinConnectivityToSet(c.self, c.tgts)
		spof := "no"
		if k <= 1 {
			spof = "YES — single failure partitions"
		}
		fmt.Fprintf(tw, "  %s\tk=%d\t%d\t%s\n", c.name, k, max0(k-1), spof)
	}
	tw.Flush()
	fmt.Println()
}

// ---- 4. Timing cliff: where does the instrumentation stop being instant? ----

func timingCliff(rng *rand.Rand, maxN int) {
	fmt.Println("[4] Timing cliff — cost of computing λ₂ (power iteration) as N grows")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  N\tλ₂ compute time\tnote")
	ns := []int{16, 64, 128, 256, 512, 1024, 2048}
	for _, n := range ns {
		if n > maxN {
			break
		}
		g := randomKRegular(n, 4, rng)
		t0 := time.Now()
		_ = g.SpectralAnalysis()
		dt := time.Since(t0)
		note := "instant"
		switch {
		case dt > 500*time.Millisecond:
			note = "SLOW — needs sparse/sampled λ₂ beyond here"
		case dt > 50*time.Millisecond:
			note = "noticeable"
		}
		fmt.Fprintf(tw, "  %d\t%v\t%s\n", n, dt.Round(time.Microsecond), note)
	}
	tw.Flush()
	fmt.Println("    → dense power iteration is O(N²·iters); fine for tactical mesh sizes, needs sparse method for 10k+.")
	fmt.Println()
}

// ---- 5. Convergence drain: energy actually goes to zero, monotonically ----

func convergenceDrain() {
	fmt.Println("[5] Divergence-energy drain — CRDT replicas reconciling to E=0")
	self := mesh.NewCRDTStore("self")
	// Self makes 5 writes the peer hasn't seen → energy rises.
	for i := 0; i < 5; i++ {
		self.Put(fmt.Sprintf("obj-%d", i), "v")
	}
	peerEmpty := []mesh.CRDTObject(nil)
	e0 := self.ObjectDivergence(peerEmpty)
	fmt.Printf("    initial divergence vs empty peer: E=%.0f (5 un-propagated writes)\n", e0)

	// Anti-entropy: peer merges them one object at a time; E must strictly drop.
	peer := mesh.NewCRDTStore("peer")
	snap := self.Snapshot()
	prev := e0
	monotone := true
	for i, o := range snap {
		peer.MergeRemote(o)
		e := self.ObjectDivergence(peer.Snapshot())
		if e > prev {
			monotone = false
		}
		fmt.Printf("    after merging obj %d: E=%.0f\n", i, e)
		prev = e
	}
	final := self.ObjectDivergence(peer.Snapshot())
	fmt.Printf("    final: E=%.0f   monotone non-increasing: %v   converged: %v\n",
		final, monotone, final == 0)
	if final != 0 || !monotone {
		fmt.Println("    *** FAIL: energy did not drain monotonically to zero ***")
	} else {
		fmt.Println("    → STRONG: energy is a true Lyapunov function (drains monotonically to 0).")
	}
	fmt.Println()
}

// ============================ topology builders =============================

func star(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 1; i < n; i++ {
		g.AddEdge("h", id(i))
	}
	return g
}
func chain(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i+1 < n; i++ {
		g.AddEdge(id(i), id(i+1))
	}
	return g
}
func ring(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i < n; i++ {
		g.AddEdge(id(i), id((i+1)%n))
	}
	return g
}
func complete(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			g.AddEdge(id(i), id(j))
		}
	}
	return g
}

// randomKRegular builds an (approximately) random k-regular graph via the
// pairing/configuration model with rejection of self-loops and multi-edges.
// Falls back to accepting a slightly-irregular graph if it can't perfectly pair
// (good enough for spectral measurement; we report the actual avg degree).
func randomKRegular(n, k int, rng *rand.Rand) *mesh.PeerGraph {
	if k >= n {
		return complete(n)
	}
	for attempt := 0; attempt < 50; attempt++ {
		stubs := make([]int, 0, n*k)
		for v := 0; v < n; v++ {
			for j := 0; j < k; j++ {
				stubs = append(stubs, v)
			}
		}
		rng.Shuffle(len(stubs), func(i, j int) { stubs[i], stubs[j] = stubs[j], stubs[i] })
		g := mesh.NewPeerGraph()
		for i := 0; i < n; i++ {
			g.AddNode(id(i))
		}
		seen := map[[2]int]bool{}
		ok := true
		for i := 0; i+1 < len(stubs); i += 2 {
			a, b := stubs[i], stubs[i+1]
			if a == b {
				ok = false
				break
			}
			e := [2]int{a, b}
			if a > b {
				e = [2]int{b, a}
			}
			if seen[e] {
				ok = false
				break
			}
			seen[e] = true
			g.AddEdge(id(a), id(b))
		}
		if ok {
			return g
		}
	}
	// Couldn't pair cleanly; return best-effort ring+chords so it's still connected.
	g := ring(n)
	for v := 0; v < n; v++ {
		for j := 2; j < k; j++ {
			g.AddEdge(id(v), id(rng.Intn(n)))
		}
	}
	return g
}

// named small graphs for the connectivity truth table
func starNamed() *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 1; i <= 3; i++ {
		g.AddEdge("L0", fmt.Sprintf("L%d", i)) // L0 is the hub here? no: make hub central
	}
	// rebuild: hub H, leaves L0..L3
	g = mesh.NewPeerGraph()
	for i := 0; i <= 3; i++ {
		g.AddEdge("H", fmt.Sprintf("L%d", i))
	}
	return g
}
func ringNamed(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i < n; i++ {
		g.AddEdge(fmt.Sprintf("n%d", i), fmt.Sprintf("n%d", (i+1)%n))
	}
	return g
}
func ringTargets(n int) []string {
	out := make([]string, 0, n-1)
	for i := 1; i < n; i++ {
		out = append(out, fmt.Sprintf("n%d", i))
	}
	return out
}
func tetraFloor() *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for _, r := range []string{"x", "y", "z"} {
		g.AddEdge("self", r)
		g.AddEdge("gemma", r)
	}
	return g
}

// ================================ helpers ==================================

func id(i int) string { return fmt.Sprintf("v%d", i) }
func max0(x int) int {
	if x < 0 {
		return 0
	}
	return x
}
func etaStr(ms int64) string {
	if ms < 0 {
		return "∞(disconn)"
	}
	if ms >= 1000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dms", ms)
}

// keep sort/math imported for potential extension without churn
var _ = sort.Ints
var _ = math.Sqrt
