// Package mesh — peer-edge topology graph (B2) + Menger-provable connectivity (B3).
//
// v1 of the convergence layer reported k as the live-peer count (degree-based
// lower bound). That is honest but coarse: a pure star (every peer attached
// only to this node) has degree N yet vertex-connectivity 1 — one node failure
// (the hub) partitions it. This file computes the TRUE number.
//
//   PeerGraph        — an undirected node-adjacency graph of the mesh.
//   VertexConnectivity(s,t) — the exact count of internally vertex-disjoint
//                      s->t paths, which by Menger's theorem equals the minimum
//                      number of intermediate nodes whose removal disconnects
//                      s from t. Computed via max-flow on the vertex-split graph
//                      (each node v -> v_in -> v_out, capacity 1), so a unit of
//                      flow corresponds to a vertex-disjoint path.
//
// This gives the k that the connectivity floor (B4) enforces and that the
// reconvergence bound (B5) depends on, replacing the degree approximation.

package mesh

import (
	"sort"
	"strings"
)

// PeerGraph is an undirected graph over node IDs. Edges are symmetric.
type PeerGraph struct {
	adj map[string]map[string]struct{}
}

// NewPeerGraph returns an empty graph.
func NewPeerGraph() *PeerGraph {
	return &PeerGraph{adj: make(map[string]map[string]struct{})}
}

// AddNode ensures a node exists in the graph (no-op if present).
func (g *PeerGraph) AddNode(id string) {
	if _, ok := g.adj[id]; !ok {
		g.adj[id] = make(map[string]struct{})
	}
}

// AddEdge adds an undirected edge u<->v (and both endpoints).
func (g *PeerGraph) AddEdge(u, v string) {
	if u == v {
		return
	}
	g.AddNode(u)
	g.AddNode(v)
	g.adj[u][v] = struct{}{}
	g.adj[v][u] = struct{}{}
}

// Nodes returns a sorted list of node IDs (stable for tests/snapshots).
func (g *PeerGraph) Nodes() []string {
	out := make([]string, 0, len(g.adj))
	for n := range g.adj {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Neighbors returns the sorted neighbor IDs of n.
func (g *PeerGraph) Neighbors(n string) []string {
	out := make([]string, 0, len(g.adj[n]))
	for m := range g.adj[n] {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// Degree returns the neighbor count of n.
func (g *PeerGraph) Degree(n string) int { return len(g.adj[n]) }

// StarGraph builds the topology this node currently *knows* it has when it only
// tracks its own direct sessions: self linked to each peer, peers not linked to
// each other. Used as the honest fallback when no richer peer-reported
// adjacency is available — and it correctly yields vertex-connectivity 1
// between any two peers (through the hub), exposing the single point of failure.
func StarGraph(self string, peers []string) *PeerGraph {
	g := NewPeerGraph()
	g.AddNode(self)
	for _, p := range peers {
		g.AddEdge(self, p)
	}
	return g
}

// VertexConnectivity returns the number of internally vertex-disjoint s->t
// paths (the operational survivability number: a path set of size k survives
// k-1 node failures). It is defined uniformly for ALL pairs as the count of
// vertex-disjoint paths returned by DisjointPaths — for a non-adjacent pair this
// is the Menger min vertex cut; for an ADJACENT pair it is 1 (the direct edge)
// plus the disjoint paths through other vertices.
//
// This deliberately does NOT use the old "adjacent => len(nodes) sentinel".
// That sentinel inflated k to the whole node count whenever s was directly
// linked to t, which is the NORMAL topology (a node opens direct sessions to its
// peers) — so MinConnectivityToSet reported k = mesh-size and FloorSatisfied was
// trivially true, silently re-creating the very "star looks healthy" failure the
// connectivity floor exists to catch. The honest count (1 + disjoint others)
// correctly reports k=1 for a single direct link with no backup path.
//
// Returns 0 if s or t is absent, s==t, or no path exists.
func (g *PeerGraph) VertexConnectivity(s, t string) int {
	if s == t {
		return 0
	}
	if _, ok := g.adj[s]; !ok {
		return 0
	}
	if _, ok := g.adj[t]; !ok {
		return 0
	}
	return len(g.DisjointPaths(s, t))
}

// MinConnectivityToSet returns the minimum vertex-connectivity from s to any
// member of targets — i.e. the worst-case number of disjoint paths from this
// node to the resources it depends on. This is the k the floor checks.
func (g *PeerGraph) MinConnectivityToSet(s string, targets []string) int {
	min := -1
	for _, t := range targets {
		if t == s {
			continue
		}
		k := g.VertexConnectivity(s, t)
		if min < 0 || k < min {
			min = k
		}
	}
	if min < 0 {
		return 0
	}
	return min
}

// ---- max-flow on the vertex-split graph (Edmonds–Karp, unit capacities) ----
//
// Split every node v into v_in -> v_out with capacity 1 (so each intermediate
// node carries at most one path). Source = s_out, sink = t_in. Edge u<->w
// becomes u_out -> w_in and w_out -> u_in with capacity 1. Max flow = number of
// internally vertex-disjoint s->t paths = vertex connectivity (Menger).

type flowNet struct {
	cap  map[int]map[int]int
	n    int
	idOf map[string]int
}

func (g *PeerGraph) buildVertexSplit(s, t string) (*flowNet, int, int) {
	idx := map[string]int{}
	id := func(name string) int {
		if v, ok := idx[name]; ok {
			return v
		}
		v := len(idx)
		idx[name] = v
		return v
	}
	fn := &flowNet{cap: map[int]map[int]int{}, idOf: idx}
	addCap := func(a, b, c int) {
		if fn.cap[a] == nil {
			fn.cap[a] = map[int]int{}
		}
		if fn.cap[b] == nil {
			fn.cap[b] = map[int]int{}
		}
		fn.cap[a][b] += c
		if _, ok := fn.cap[b][a]; !ok {
			fn.cap[b][a] = 0
		}
	}
	for _, v := range g.Nodes() {
		vin, vout := id(v+"#in"), id(v+"#out")
		// Source and sink get infinite internal capacity so they don't cap flow.
		c := 1
		if v == s || v == t {
			c = 1 << 30
		}
		addCap(vin, vout, c)
	}
	for _, u := range g.Nodes() {
		for _, w := range g.Neighbors(u) {
			addCap(id(u+"#out"), id(w+"#in"), 1)
		}
	}
	fn.n = len(idx)
	return fn, id(s+"#out"), id(t+"#in")
}

// DisjointPaths returns the actual internally vertex-disjoint paths from s to t,
// each as a node-name sequence including s and t. The number of paths equals the
// vertex connectivity (Menger). Unlike VertexConnectivity it does NOT use the
// adjacent-pair sentinel: a direct edge s-t is returned as the path [s, t], so
// the planner sees real routes. Used by the reach-back planner (B5) to choose
// which peers to open disjoint mTLS sessions to — the structural replacement for
// the single SSH reach-back tunnel (one node failure = total loss).
func (g *PeerGraph) DisjointPaths(s, t string) [][]string {
	if s == t {
		return nil
	}
	if _, ok := g.adj[s]; !ok {
		return nil
	}
	if _, ok := g.adj[t]; !ok {
		return nil
	}

	fn, src, sink := g.buildVertexSplit(s, t)

	// Snapshot original capacities so we can recover the net flow per edge after
	// the max-flow saturates (flow(u,v) = orig − residual).
	orig := make(map[int]map[int]int, len(fn.cap))
	for u, m := range fn.cap {
		orig[u] = make(map[int]int, len(m))
		for v, c := range m {
			orig[u][v] = c
		}
	}

	// Edmonds–Karp to max flow (same augmentation as maxVertexDisjointPaths).
	for {
		parent := map[int]int{src: src}
		queue := []int{src}
		found := false
		for len(queue) > 0 && !found {
			u := queue[0]
			queue = queue[1:]
			for _, v := range sortedKeys(fn.cap[u]) {
				if _, seen := parent[v]; !seen && fn.cap[u][v] > 0 {
					parent[v] = u
					if v == sink {
						found = true
						break
					}
					queue = append(queue, v)
				}
			}
		}
		if !found {
			break
		}
		v := sink
		for v != src {
			u := parent[v]
			fn.cap[u][v]--
			fn.cap[v][u]++
			v = u
		}
	}

	// Decompose the net forward flow into source→sink paths.
	used := make(map[int]map[int]int, len(orig))
	for u, m := range orig {
		for v, c := range m {
			if f := c - fn.cap[u][v]; f > 0 {
				if used[u] == nil {
					used[u] = make(map[int]int)
				}
				used[u][v] = f
			}
		}
	}
	name := make(map[int]string, len(fn.idOf))
	for nm, id := range fn.idOf {
		name[id] = nm
	}

	var paths [][]string
	for {
		path := []int{src}
		cur := src
		complete := false
		for {
			next := -1
			for _, v := range sortedKeys(used[cur]) {
				if used[cur][v] > 0 {
					next = v
					break
				}
			}
			if next == -1 {
				break
			}
			used[cur][next]--
			path = append(path, next)
			cur = next
			if cur == sink {
				complete = true
				break
			}
		}
		if !complete {
			break
		}
		// Map vertex-split ids back to base node names, collapsing v#in/v#out.
		var names []string
		for _, id := range path {
			base := strings.TrimSuffix(strings.TrimSuffix(name[id], "#in"), "#out")
			if len(names) == 0 || names[len(names)-1] != base {
				names = append(names, base)
			}
		}
		paths = append(paths, names)
	}
	return paths
}

// sortedKeys returns the integer keys of m in ascending order (deterministic
// traversal for reproducible path extraction).
func sortedKeys(m map[int]int) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func (g *PeerGraph) maxVertexDisjointPaths(s, t string) int {
	fn, src, sink := g.buildVertexSplit(s, t)
	flow := 0
	for {
		// BFS for an augmenting path in the residual graph.
		parent := make(map[int]int, fn.n)
		for k := range parent {
			delete(parent, k)
		}
		parent[src] = src
		queue := []int{src}
		found := false
		for len(queue) > 0 && !found {
			u := queue[0]
			queue = queue[1:]
			// deterministic neighbor order
			nbrs := make([]int, 0, len(fn.cap[u]))
			for v := range fn.cap[u] {
				nbrs = append(nbrs, v)
			}
			sort.Ints(nbrs)
			for _, v := range nbrs {
				if _, seen := parent[v]; !seen && fn.cap[u][v] > 0 {
					parent[v] = u
					if v == sink {
						found = true
						break
					}
					queue = append(queue, v)
				}
			}
		}
		if !found {
			break
		}
		// Augment by 1 (unit capacities).
		v := sink
		for v != src {
			u := parent[v]
			fn.cap[u][v]--
			fn.cap[v][u]++
			v = u
		}
		flow++
	}
	return flow
}
