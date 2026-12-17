// Command mesh-converge MEASURES real CRDT anti-entropy convergence on an
// in-process N-node mesh. Unlike the earlier mesh-stress tool (which evaluated a
// closed-form mixing-time FORMULA on a constructed graph), this runs the actual
// anti-entropy round logic — real CRDTStore writes, real Snapshot/MergeRemote
// exchanges, real version-vector divergence — over an in-process transport with
// injectable latency/loss, and counts the ACTUAL gossip rounds until every node
// observes divergence energy E == 0.
//
// It is honest about its fidelity: the NETWORK is emulated (Go calls, not
// sockets), so results are labeled "measured convergence (emulated network)."
// The convergence behavior itself — who has what state after each round — is
// real, not assumed.
//
// Usage:
//
//	go run ./cmd/mesh-converge                 # default sweep, random-3-regular
//	go run ./cmd/mesh-converge -max 1024 -k 3  # push scale
//	go run ./cmd/mesh-converge -topo ring      # compare a non-expander
package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"text/tabwriter"
	"time"
)

func main() {
	maxN := flag.Int("max", 256, "largest N in the scaling sweep")
	k := flag.Int("k", 3, "degree for random-k-regular topology")
	topo := flag.String("topo", "regular", "topology: regular | ring | chain | complete")
	seed := flag.Int64("seed", 1, "PRNG seed (reproducible)")
	maxRounds := flag.Int("rounds", 200, "safety cap on gossip rounds per run")
	flag.Parse()
	rng := rand.New(rand.NewSource(*seed))

	fmt.Println("== Mycelium — MEASURED convergence (emulated network) ==")
	fmt.Printf("   topology=%s k=%d seed=%d   (one round = one push-pull with every live neighbor)\n", *topo, *k, *seed)
	fmt.Println("   NETWORK is emulated (in-process); convergence behavior is real (actual CRDT merges).")
	fmt.Println()

	ns := sweepSizes(*maxN)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  N\trounds→converge\twall-clock\tmeasured λ₂\tverdict")
	for _, n := range ns {
		if n < 4 {
			continue
		}
		res := runConvergence(rng, n, *k, *topo, *maxRounds)
		verdict := "converged"
		if res.rounds < 0 {
			verdict = fmt.Sprintf("DID NOT converge in %d rounds", *maxRounds)
		}
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%.4f\t%s\n",
			n, roundsStr(res.rounds), res.wall.Round(time.Microsecond), res.lambda2, verdict)
	}
	tw.Flush()
	fmt.Println()
	fmt.Println("  → For an expander (random-k-regular) rounds grow ~log N; for chain/ring they grow ~N.")
	fmt.Println("    These are MEASURED round counts, not a formula. Partition/heal below.")
	fmt.Println()

	partitionHealDemo(rng, 24, *k, *maxRounds)
}

type convResult struct {
	rounds  int // -1 if not converged within cap
	wall    time.Duration
	lambda2 float64
}

// runConvergence builds N in-process meshes on the chosen topology, writes a
// batch of objects on node 0, and counts real anti-entropy rounds until every
// node reports CRDT divergence energy 0.
func runConvergence(rng *rand.Rand, n, k int, topo string, maxRounds int) convResult {
	ctx := context.Background()
	cluster := newCluster(ctx, n)
	defer cluster.stop()

	g := buildTopology(topo, n, k, rng)
	cluster.attach(g)
	cluster.linkRegistry(g) // peers know only their graph neighbors

	// Seed real state: 10 writes on node 0 (un-propagated → energy > 0 everywhere).
	for i := 0; i < 10; i++ {
		cluster.nodes[0].store.Put(fmt.Sprintf("obj-%d", i), fmt.Sprintf("v%d", i))
	}

	lambda2 := g.SpectralAnalysis().Lambda2
	start := time.Now()
	rounds := -1
	for r := 1; r <= maxRounds; r++ {
		cluster.oneRound(ctx)
		if cluster.allConverged() {
			rounds = r
			break
		}
	}
	return convResult{rounds: rounds, wall: time.Since(start), lambda2: lambda2}
}

// partitionHealDemo shows real re-convergence: converge, sever the topology into
// two halves, write on each side, heal, and measure rounds to re-agree.
func partitionHealDemo(rng *rand.Rand, n, k int, maxRounds int) {
	fmt.Println("[partition → heal] measured re-convergence on a random-k-regular mesh")
	ctx := context.Background()
	cluster := newCluster(ctx, n)
	defer cluster.stop()
	g := buildTopology("regular", n, k, rng)
	cluster.attach(g)
	cluster.linkRegistry(g)

	cluster.nodes[0].store.Put("mission", "objective-A")
	r := cluster.runUntilConverged(ctx, maxRounds)
	fmt.Printf("  initial converge: %s rounds\n", roundsStr(r))

	// Partition: drop all cross-half registry links (halves can't gossip).
	half := n / 2
	cluster.partition(half)
	cluster.nodes[0].store.Put("mission", "objective-B-left")     // left half
	cluster.nodes[half].store.Put("mission", "objective-B-right") // right half
	// Run a few rounds partitioned — each half converges internally but the two
	// halves disagree (split brain), so global energy stays > 0.
	for i := 0; i < 10; i++ {
		cluster.oneRound(ctx)
	}
	conv := cluster.allConverged()
	fmt.Printf("  during partition: global converged = %v (expected false — halves disagree)\n", conv)

	// Heal: restore all links, measure re-convergence.
	cluster.linkRegistry(g)
	rh := cluster.runUntilConverged(ctx, maxRounds)
	fmt.Printf("  after heal: re-converged in %s rounds\n", roundsStr(rh))
	if !conv && rh > 0 {
		fmt.Println("  → STRONG: split-brain detected (not falsely converged), then real re-convergence on heal.")
	}
}

func roundsStr(r int) string {
	if r < 0 {
		return "—"
	}
	return fmt.Sprintf("%d", r)
}

func sweepSizes(maxN int) []int {
	out := []int{8, 16, 32, 64, 128, 256, 512, 1024}
	var ns []int
	for _, n := range out {
		if n <= maxN {
			ns = append(ns, n)
		}
	}
	if len(ns) == 0 {
		ns = []int{maxN}
	}
	return ns
}

var _ = sort.Ints
