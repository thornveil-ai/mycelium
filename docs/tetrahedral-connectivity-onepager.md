# Tetrahedral Connectivity & Geometric Routing for Resilient Mesh
### Translating the "54-54-54 triangle" into provable, buildable systems engineering

**Status:** working draft. Prior art below was confirmed by live web search on 2026-05-31;
URLs are inline. Core results (Menger, k-connectivity, Suurballe, hyperbolic greedy routing,
CRDTs) are textbook-stable and citable. Mycelium-specific design in §5 is proposed, not yet built.

---

## 0. BLUF

The "impossible 54-54-54 triangle" is a **regular tetrahedron projected to 2D**, not a flat
or hyperbolic triangle. The tetrahedron as a graph is **K4** — the smallest structure whose
"no single point of failure" property is **provable, not asserted**. The "1:3 / 1:4 / 1:5"
tiers are **connectivity levels**: a k-connected mesh survives **k−1** simultaneous
node/link losses (Menger's theorem; the fault-tolerance framing is Cornejo & Lynch).

Every primitive here is already published and citable. The novelty is **not** inventing any
of them — it is **enforcing a tetrahedral (k≥3) connectivity floor as a zero-trust mesh
membership invariant, bound to workload identity, with policy-carrying CRDT state converging
over the disjoint paths**. The live search found the primitives in isolation and **no direct
prior product** combining them as an enforced guarantee. That integration is the white space.

The Collatz / "zero-entropy" / Pascal-number framing is unrelated and should be dropped
before any technical audience.

---

## 1. Which "54" is it? (resolving the confusion)

Two different angles were conflated:

| Angle | Triangle sum | Lives in | What it actually is |
|---|---|---|---|
| **54.00°** | 162° | Hyperbolic (saddle) surface | angle-deficient triangle; **does not tile** (360/54 = 6.67 doesn't close) — why it "feels impossible" |
| **54.7356°** = arccos(1/√3) = arctan(√2) | — | Flat **3-D** | the **magic angle**: cube body-diagonal-to-face; half-angle of a regular **tetrahedron** |

The author kept saying *tetrahedral, tetra-helix, tetrahedron-in-a-cube, "removed the middle
of the triangle."* That is the **54.74° tetrahedral** reading. The flat 54-54-54 triangle is
simply **a regular tetrahedron's face flattened onto the page** — flat 3-D geometry, not
hyperbolic. (The hyperbolic 54.0° reading points at a *different, also-real* idea — geometric
routing — covered separately in §4. The mistake was fusing two distinct ideas onto one figure.)

---

## 2. The real nugget: tetrahedron = K4 = minimal *provable* no-SPOF

A regular tetrahedron as a graph is **K4**: 4 nodes, every node joined to every other, **no
center**. Textbook properties:

- **Vertex connectivity κ(K4) = 3** — must remove 3 nodes to disconnect it.
- **3-regular, 3-edge-connected, planar, vertex-transitive.**
- **Menger's theorem (1927):** between any two nodes there exist **κ vertex-disjoint paths**
  ⇒ K4 gives **3 independent paths between every pair**.

Stated as a guarantee you can be held to:

> **A K4 (tetrahedral) connectivity floor survives the loss of any 2 nodes or links with zero
> loss of reachability — provably, by Menger's theorem.**

"Removed the middle → more capability, faster" = K4 has **no hub**, so there is no
betweenness-centrality chokepoint to attack (directly satisfies the CJADC2 "no required node
above a betweenness threshold" constraint).

### The canonical citation for the fault-tolerance claim
Cornejo & Lynch, **"Fault-Tolerance Through k-Connectivity"** (ICRA 2010 NetSS workshop) —
*"A network is k-connected if it remains connected after failures in k−1 arbitrary nodes,"*
plus **distributed, local algorithms to detect/maintain k-connectivity** while nodes do other
work. This is the name to cite; it's exactly the tier model.
- https://groups.csail.mit.edu/tds/papers/Cornejo/NETSS-ICRA10-paper11.pdf
- Companion: "Reliably Detecting Connectivity Using Local Graph Traits" (OPODIS 2010) —
  https://groups.csail.mit.edu/tds/papers/Cornejo/OPODIS10.pdf
- Arbitrary-k maintenance on mobile/churning nets: "A Coverage-Aware Distributed
  k-Connectivity Maintenance Algorithm for Arbitrarily Large k in Mobile Sensor Networks" —
  https://arxiv.org/pdf/2104.02783
- Distributed k-connectivity estimation (KEIP) —
  https://link.springer.com/article/10.1007/s11276-018-1739-7

### The 1:3 / 1:4 / 1:5 tiers, demystified
Read as connectivity/replication tiers, each tolerating `k−1` failures:

| Tier | Property | Disjoint paths | Survives | Use |
|---|---|---|---|---|
| **1:3** | 3-connected (tetrahedral floor) | 3 | any **2** losses | default tactical |
| **1:4** | 4-connected | 4 | any **3** losses | hardened |
| **1:5** | 5-connected | 5 | any **4** losses | strategic / key material |

This is the same idea as telecom 1:N protection and k-disjoint multipath — mature fields. The
contribution is enforcing the floor **as a membership invariant** (a node isn't "converged"
until it holds ≥k disjoint paths).

### Scaling without a center: the tetra-helix
Stacking tetrahedra face-to-face yields the **Boerdijk–Coxeter helix** ("tetra-helix") — each
new node bonds to **3** existing ones, preserving local 3-connectivity as the mesh grows
**with no central axis, ever**. That is exactly the author's "tetra-helix," and it gives
Mycelium a clean growth rule: **every joining node must bond to ≥3 existing members.**

---

## 3. Finding the disjoint paths is a solved algorithm (don't reinvent it)

**Suurballe's algorithm (1974)** and **Suurballe–Tarjan (1984)** compute k disjoint
shortest paths efficiently; vertex-disjoint via standard node-splitting; complexity
≈ k × Dijkstra. Multiple production implementations exist — use one, don't hand-roll:
- Wikipedia overview — https://en.wikipedia.org/wiki/Suurballe%27s_algorithm
- JGraphT `SuurballeKDisjointShortestPaths` —
  https://jgrapht.org/javadoc-1.4.0/org/jgrapht/alg/shortestpath/SuurballeKDisjointShortestPaths.html
- LEMON C++ `Suurballe` — http://lemon.cs.elte.hu/pub/doc/latest-svn/a00531.html
- Reference impls — https://github.com/nildo/suurballe , https://github.com/tciolkowski/Suurballe

**Building the candidate overlay** so k disjoint paths exist at all: the k-MST / "mesh of k
trees" approach explicitly constructs a minimal overlay guaranteeing k edge-disjoint paths,
weighting edges by latency/bandwidth/loss:
- UW "Overlay Mesh Construction" — https://homes.cs.washington.edu/~arvind/overlay.htm
- "Notions of Connectivity in Overlay Networks" — https://arxiv.org/pdf/1601.01104
- "Increasing Network Resilience Through Dynamic Routing with Disjoint Paths" (IEEE 2024) —
  https://ieeexplore.ieee.org/document/10619871/

---

## 4. The *other* real idea (keep separate): hyperbolic greedy routing

The 54.0°/hyperbolic reading points at a distinct, legitimate technique — the **addressing**
layer, complementary to the **connectivity** layer above:

- Give each node a coordinate in hyperbolic space; forward to the neighbor whose coordinate
  is closest to the destination — **table-free**, self-healing on link loss.
- Near-optimal in practice on scale-free graphs; an active field with current failure-mode
  analysis (IFIP CNSM **2025**, "Structural Vulnerability of Greedy Routing in Hyperbolic
  Embedded Networks" — https://dl.ifip.org/db/conf/cnsm/cnsm2025/1571195911.pdf).
- **Directly relevant to contested ops:** Ricci-flow hyperbolic embeddings give greedy
  routing **resilient to local link dynamics AND large-scale jamming**, with guaranteed
  delivery around "holes":
  - Zeng/Sarkar/Gao et al., "Resilient Routing for Sensor Networks Using Hyperbolic
    Embedding of Universal Covering Space" (INFOCOM 2010) —
    https://homepages.inf.ed.ac.uk/rsarkar/papers/hyperbolic.pdf
  - "Greedy routing optimisation in hyperbolic networks" (2023) — https://arxiv.org/pdf/2303.11456
- **Open problem (the author's "AP" was right):** maintaining the embedding under
  mobility/churn — coordinates must be recomputed as the graph moves. Real, unsolved-in-general.

**Two layers, two ideas — do not merge them on one triangle:**
- **Connectivity layer** = tetrahedral / K4 / Menger ⇒ *survivability* (how many failures we
  eat). **Buildable now.**
- **Addressing layer** = hyperbolic greedy routing ⇒ *table-free routing* (how we find a
  path). **Prototype / research.**

---

## 5. How it rides on top of mTLS (the integration — proposed)

Mycelium already has **mTLS mesh transport** (forwarder + discovery + DHT). The tetrahedral
floor sits on top as a **membership + health invariant**. mTLS = *identity*; tetrahedral
floor = *survivable structure*; CRDTs = *convergent state*.

The identity layer maps cleanly to the **SPIFFE/SPIRE** pattern (short-lived X.509-SVIDs,
trust-domain federation) that is now the de-facto zero-trust workload-identity standard —
worth aligning to for interop:
- https://www.haproxy.com/blog/zero-trust-mtls-automation-with-haproxy-and-spiffe-spire
- SPIFFE federation across independent trust domains (coalition/partner fit).

**Design:**
1. **Identity = mTLS/SVID peer cert.** Disjoint paths are **disjoint by peer identity, not by
   IP** — so two paths sharing a physical link but terminating at distinct authenticated peers
   still count as the honest survivability unit (this is also the thread's "semantic identity,
   not IP destination").
2. **Join rule (tetra-helix growth):** a node is not admitted to "converged" status until it
   holds **≥3 mutually-authenticated, node-disjoint mTLS sessions** to existing members.
   Enforced at the mesh registry.
3. **Connectivity monitor:** each node continuously verifies **≥k disjoint mTLS paths** to
   (a) the mesh and (b) any resource it depends on (e.g. the GPU it borrows), computing them
   with **Suurballe** over the authenticated peer graph. Drop below k ⇒ health event + open
   new sessions to self-heal (the Cornejo–Lynch maintenance pattern).
4. **Tier as policy:** `connectivity_floor: 3|4|5` per-mission; 1:3 default, 1:5 for key
   material / strategic objects.
5. **Policy-carrying CRDT convergence over the k paths** — the strongest cross-find: a **2025**
   paper, **"Policy-CRDT: Conflict-Free Replicated Data Type with Remove-Wins Strategy for
   Convergent Access Control in Asynchronous Environments"**
   (https://www.preprints.org/manuscript/202512.1467) is exactly the thread's "policy bound to
   the data object, not a clustered policy server." Combine with **delta-state CRDTs**
   (https://arxiv.org/pdf/1603.01529) for small messages over unreliable/DDIL links. Each
   mission object carries its own convergent access policy and merges across the k disjoint
   paths ⇒ "1:k = k authorized receivers converge on the same operational truth," now provable
   because the paths are provably disjoint.
6. **Centrality guard:** periodically compute betweenness over the peer graph; if any node
   exceeds threshold, force new disjoint sessions to route around it (satisfies the "no
   high-betweenness required node" constraint).

### The honest fix it solves *today*
Our current reach-back to the RTX 6000 box rides **one SSH tunnel** = **1-connected** = the
exact single point of failure this model condemns (it already died once and took chat down).
**Replacing that tunnel with k≥3 disjoint mTLS mesh paths is the tetrahedral floor applied to
our own stack** — security fix and resilience fix in one, using tech already built.

---

## 6. Claim vs. drop

**Claim (provable, survives a hostile expert):**
- "Mycelium enforces a **tetrahedral connectivity floor**: every node holds ≥3 node-disjoint,
  mutually-authenticated paths; any 2 nodes/links can fail with zero reachability loss
  (Menger; Cornejo–Lynch). Tier to 4/5 for higher survivability."
- "Survivability and addressing are separated — K4/Menger for *survival*, optional hyperbolic
  greedy routing for *table-free addressing*."
- "Access policy travels with the object (Policy-CRDT), converging over the disjoint paths."

**Drop (credibility landmines):**
- Collatz conjecture (unrelated, unsolved — never attach a product to it).
- "Zero-entropy state," "250 triangles," "450k networks," "23 AIs / 6 quantum computers."
- Pascal-triangle numbers (had arithmetic errors; corrected apex = 216 = 6³, a coincidence of
  the chosen inputs, not a result).
- The literal 54.0° hyperbolic *tile* (doesn't tile) — say 54.74° tetrahedral, or just "K4."

---

## 7. Next actions
- [ ] Deeper live pass: any shipped product enforcing a k-connectivity floor as an SLA
      (none found 2026-05-31); current cjdns/Yggdrasil routing specifics.
- [ ] Spec the **tetrahedral connectivity floor** as a Mycelium invariant (join rule +
      Suurballe disjoint-path monitor + tier policy) on the existing mTLS forwarder.
- [ ] Replace the single SSH reach-back tunnel with k≥3 disjoint mTLS paths (the floor
      applied to our own deployment).
- [ ] Evaluate Policy-CRDT remove-wins + delta-state CRDT for object-bound access policy.

## Sources (live, 2026-05-31)
- Cornejo & Lynch, Fault-Tolerance Through k-Connectivity — https://groups.csail.mit.edu/tds/papers/Cornejo/NETSS-ICRA10-paper11.pdf
- Cornejo & Lynch, Reliably Detecting Connectivity (OPODIS 2010) — https://groups.csail.mit.edu/tds/papers/Cornejo/OPODIS10.pdf
- Coverage-Aware Distributed k-Connectivity, arbitrary k — https://arxiv.org/pdf/2104.02783
- KEIP distributed k-connectivity estimation — https://link.springer.com/article/10.1007/s11276-018-1739-7
- Suurballe's algorithm — https://en.wikipedia.org/wiki/Suurballe%27s_algorithm
- JGraphT Suurballe k-disjoint — https://jgrapht.org/javadoc-1.4.0/org/jgrapht/alg/shortestpath/SuurballeKDisjointShortestPaths.html
- Overlay Mesh Construction (k-MST) — https://homes.cs.washington.edu/~arvind/overlay.htm
- Notions of Connectivity in Overlay Networks — https://arxiv.org/pdf/1601.01104
- Network Resilience via Dynamic Disjoint-Path Routing (IEEE 2024) — https://ieeexplore.ieee.org/document/10619871/
- Resilient hyperbolic routing (universal covering space, INFOCOM 2010) — https://homepages.inf.ed.ac.uk/rsarkar/papers/hyperbolic.pdf
- Greedy routing optimisation in hyperbolic networks (2023) — https://arxiv.org/pdf/2303.11456
- Structural Vulnerability of Greedy Routing in Hyperbolic Embedded Networks (CNSM 2025) — https://dl.ifip.org/db/conf/cnsm/cnsm2025/1571195911.pdf
- Policy-CRDT, remove-wins convergent access control (2025) — https://www.preprints.org/manuscript/202512.1467
- Delta-State CRDTs — https://arxiv.org/pdf/1603.01529
- Zero-trust mTLS + SPIFFE/SPIRE — https://www.haproxy.com/blog/zero-trust-mtls-automation-with-haproxy-and-spiffe-spire
