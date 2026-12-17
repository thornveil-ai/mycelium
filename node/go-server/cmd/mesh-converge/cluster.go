package main

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"

	"github.com/jeranaias/mycelium/internal/mesh"
)

// node is one in-process mesh participant.
type node struct {
	id    string
	mesh  *mesh.Mesh
	store *mesh.CRDTStore
}

// cluster is a set of in-process meshes wired to gossip over an in-process
// transport that respects the attached topology graph.
type cluster struct {
	nodes []*node
	byID  map[string]*node
	tr    *inProcTransport
	graph *mesh.PeerGraph
}

func newCluster(ctx context.Context, n int) *cluster {
	c := &cluster{byID: make(map[string]*node)}
	c.tr = &inProcTransport{byID: c.byID}
	for i := 0; i < n; i++ {
		id := nodeID(i)
		cfg := mesh.DefaultConfig(id)
		cfg.DisableMDNS = true
		cfg.DisableDHT = true
		cfg.DisableNAT = true
		m, err := mesh.New(ctx, cfg, quietLogger())
		if err != nil {
			panic(err)
		}
		store := mesh.NewCRDTStore(id)
		nd := &node{id: id, mesh: m, store: store}
		c.nodes = append(c.nodes, nd)
		c.byID[id] = nd
	}
	return c
}

// attach wires each node's CRDT store + the shared topology graph so the
// convergence metric and anti-entropy neighbor selection are topology-aware.
func (c *cluster) attach(g *mesh.PeerGraph) {
	c.graph = g
	for _, nd := range c.nodes {
		nd.mesh.AttachConvergence(nd.store, g)
	}
}

// linkRegistry registers, in each node's peer registry, exactly that node's live
// topology neighbors (address = node id, used by the in-proc transport to route).
func (c *cluster) linkRegistry(g *mesh.PeerGraph) {
	for _, nd := range c.nodes {
		for _, nb := range g.Neighbors(nd.id) {
			nd.mesh.Registry().Register(&mesh.Peer{NodeID: nb, Address: nb})
		}
	}
}

// partition removes registry links that cross the [0,half) | [half,N) boundary,
// so the two halves cannot gossip (a clean split-brain).
func (c *cluster) partition(half int) {
	for i, nd := range c.nodes {
		for _, nb := range c.graph.Neighbors(nd.id) {
			j := indexOf(nb)
			leftI, leftJ := i < half, j < half
			if leftI != leftJ {
				nd.mesh.Registry().Remove(nb)
			}
		}
	}
}

// oneRound runs a single synchronous anti-entropy round on every node.
func (c *cluster) oneRound(ctx context.Context) {
	for _, nd := range c.nodes {
		nd.mesh.RunAntiEntropyRound(ctx, c.tr)
	}
}

// allConverged reports whether every node's CRDT divergence energy is 0.
func (c *cluster) allConverged() bool {
	for _, nd := range c.nodes {
		if !nd.mesh.ConvergenceSnapshot().Converged {
			return false
		}
	}
	return true
}

func (c *cluster) runUntilConverged(ctx context.Context, maxRounds int) int {
	for r := 1; r <= maxRounds; r++ {
		c.oneRound(ctx)
		if c.allConverged() {
			return r
		}
	}
	return -1
}

func (c *cluster) stop() {
	for _, nd := range c.nodes {
		nd.mesh.Stop()
	}
}

// inProcTransport implements the mesh anti-entropy transport over direct calls:
// node A's round invokes node B's ReceiveSnapshot and B returns its snapshot,
// exactly mirroring the HTTP push-pull but without sockets.
type inProcTransport struct {
	byID map[string]*node
}

func (t *inProcTransport) Exchange(ctx context.Context, peer *mesh.Peer, fromNodeID string, local []mesh.CRDTObject) ([]mesh.CRDTObject, error) {
	dst, ok := t.byID[peer.NodeID]
	if !ok {
		return nil, fmt.Errorf("no such peer %s", peer.NodeID)
	}
	dst.mesh.ReceiveSnapshot(fromNodeID, local)
	return dst.store.Snapshot(), nil
}

func nodeID(i int) string { return fmt.Sprintf("n%d", i) }

func indexOf(id string) int {
	var i int
	fmt.Sscanf(id, "n%d", &i)
	return i
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// ---- topology builders ----

func buildTopology(topo string, n, k int, rng *rand.Rand) *mesh.PeerGraph {
	switch topo {
	case "ring":
		return ring(n)
	case "chain":
		return chain(n)
	case "complete":
		return complete(n)
	default:
		return randomKRegular(n, k, rng)
	}
}

func ring(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i < n; i++ {
		g.AddEdge(nodeID(i), nodeID((i+1)%n))
	}
	return g
}

func chain(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i+1 < n; i++ {
		g.AddEdge(nodeID(i), nodeID(i+1))
	}
	return g
}

func complete(n int) *mesh.PeerGraph {
	g := mesh.NewPeerGraph()
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			g.AddEdge(nodeID(i), nodeID(j))
		}
	}
	return g
}

// randomKRegular builds an approximately random k-regular graph via the pairing
// model with rejection; falls back to ring+chords if pairing fails.
func randomKRegular(n, k int, rng *rand.Rand) *mesh.PeerGraph {
	if k >= n {
		return complete(n)
	}
	for attempt := 0; attempt < 80; attempt++ {
		stubs := make([]int, 0, n*k)
		for v := 0; v < n; v++ {
			for j := 0; j < k; j++ {
				stubs = append(stubs, v)
			}
		}
		rng.Shuffle(len(stubs), func(i, j int) { stubs[i], stubs[j] = stubs[j], stubs[i] })
		g := mesh.NewPeerGraph()
		for i := 0; i < n; i++ {
			g.AddNode(nodeID(i))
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
			g.AddEdge(nodeID(a), nodeID(b))
		}
		if ok {
			return g
		}
	}
	g := ring(n)
	for v := 0; v < n; v++ {
		for j := 2; j < k; j++ {
			g.AddEdge(nodeID(v), nodeID(rng.Intn(n)))
		}
	}
	return g
}
