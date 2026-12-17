# Mycelium Convergence Layer — Technical Spec
### The observability keystone: a live, bounded, provable "agreement-on-truth" metric

**Status:** spec for review. Targets the real `node/go-server/internal/mesh/` package
(module `github.com/jeranaias/mycelium`). Build follows approval of this doc.

---

## 0. Why this layer exists (the win, restated precisely)

The mesh already gives **survivability** (k-connectivity, CRDT safety, quorum replication)
and **routing** (mTLS forwarder, DHT). What it does **not** yet expose is the half the entire
CJADC2 problem statement asks for — *observability, explainability, operational
predictability* of a decentralized system:

> Is the mesh actually converging on one operational truth right now, how far is it, and
> when will it get there?

CRDTs guarantee **safety** ("if replicas see the same updates they converge") but say nothing
about **liveness/rate** ("they *will* converge, within time T, under churn/jamming"). This
layer adds the missing liveness *instrument*: a single scalar **divergence energy** every node
computes and exposes, that monotonically drains to zero as the mesh agrees — plus a
**bounded-time guarantee** derived from the connectivity floor.

**Honest novelty claim** (defensible to an expert): not new math — every primitive below is
published. The contribution is **composing** k-connectivity → spectral gap → gossip mixing
time → CRDT reconvergence into **one enforced, observable invariant exposed as an SLA**, bound
to mTLS identity. No shipped product found doing this (live search 2026-05-31).

---

## 1. The metric: Divergence Energy `E`

Each node computes a scalar `E ≥ 0`, where `E = 0` means "every replica I can account for
holds identical converged state." `E` strictly decreases as deltas merge.

### 1.1 Inputs (all from existing mesh state — see §4 for exact sources)
- `P` = set of known peers from the registry (`internal/mesh/registry.go`).
- For each replicated object `o` (chat/conversation/memory/mission CRDT), a **version
  vector** `vv_o[peer] → counter` already implied by CRDT merge.
- `pending_o` = count of deltas this node has generated/received but not yet confirmed merged
  by each peer (from the gossip/anti-entropy layer, `internal/mesh/gossip.go`).

### 1.2 Definition (v1 — simple, honest, computable today)
```
E_node = Σ_o  Σ_peer∈P   skew(o, peer)
skew(o, peer) = || vv_o[self] − vv_o[peer] ||_1     # L1 distance of version vectors
```
`E` is the total un-reconciled version-vector distance between this node and every peer,
summed over all objects. Properties:
- **E ≥ 0**, and **E = 0 ⇔ all tracked replicas are version-identical** (converged).
- **Monotone non-increasing** in the absence of new writes (every merge reduces an L1 term;
  this is exactly the CRDT semilattice descending toward the join). New writes bump it back
  up — that's correct and desirable (it shows live activity).
- Cheap: O(|P| × |objects|) integer math per sample.

### 1.3 Normalized form for the gauge (0..1)
```
E_norm = E / (E_peak_window + ε)      # E_peak over a sliding window, for a stable 0..1 dial
converged = (E == 0)                  # or E ≤ τ for "operationally converged"
```

### 1.4 v2 (later, optional): entropy form
Replace the L1 sum with Shannon entropy of the state-hash distribution across replicas
(H = 0 ⇔ all replicas hold the same state hash). Same zero-point, smoother under partial
replication. Not required for v1 or the demo.

---

## 2. The bounded-time guarantee (why the gauge is *predictable*, not just pretty)

This is the theorem chain that ties survivability to convergence speed. **Cite, don't claim
as original:**

1. **k-connectivity ⇒ algebraic-connectivity (Fiedler value) floor.** A k-vertex-connected
   graph has λ₂(L) bounded below (λ₂ ≤ κ; and structural floors hold for regular expanders
   like the tetra-helix). [Fiedler 1973; standard spectral graph theory]
2. **λ₂ ⇒ gossip/averaging mixing time.** Randomized gossip converges in O(1/λ₂) rounds.
   [Boyd, Ghosh, Prabhakar, Shah, "Randomized Gossip Algorithms," IEEE Trans. IT 2006]
3. **Mixing time ⇒ CRDT anti-entropy reconvergence time.** Epidemic/anti-entropy
   dissemination over the same graph inherits the mixing bound ⇒ `E → 0` in
   **O((1/λ₂)·log N)** rounds after the last write, given the connectivity floor holds.
4. **Therefore:** enforcing the **tetrahedral floor (k ≥ 3)** simultaneously buys
   *survivability* (Menger: survive k−1 losses; Cornejo–Lynch maintenance) **and** a
   *convergence-rate ceiling*. One invariant, two guarantees.

### 2.1 The honesty clause (must ship with the claim)
The bound is **conditional**: it holds *while* (a) the connectivity floor k actually holds,
(b) per-link loss is bounded, (c) clock/skew assumptions hold. Under active jamming these can
break → the guarantee degrades from **hard** to **probabilistic**. The metric's strongest
feature is that **it shows you when the assumptions break**: if `E` stops draining or `k`
drops below floor, the gauge flags it. Claim = *"observable convergence with bounded-time
guarantees under stated connectivity assumptions, and a live indicator of when they're
violated."*

---

## 3. Connectivity floor `k` (the survivability number, co-displayed)

- `k_current` = current minimum number of node-disjoint mTLS paths between this node and the
  mesh core (or a named resource, e.g. the GPU it borrows).
- **v1 computation (approx, honest):** vertex-connectivity lower bound via min peer degree
  over the authenticated peer graph + a Suurballe pass for the critical pair (self → resource).
  Label it `k_lower` so we never overclaim.
- **v2:** full Menger/Suurballe vertex-disjoint count across all critical pairs.
- **Policy:** `connectivity_floor: 3|4|5` (default 3). If `k_current < floor` → health event +
  open new disjoint mTLS sessions to self-heal (the Cornejo–Lynch maintenance loop).

---

## 4. Exact data sources in the existing code (so the build is real, not invented)

| Need | Source file | Symbol (to confirm at build) |
|---|---|---|
| Peer set `P`, status, last-seen | `internal/mesh/registry.go` | registry peer map / `Peers()` |
| Per-object version vectors / deltas | `internal/mesh/gossip.go` | anti-entropy state, pending deltas |
| Quality tiers / degradation state | `internal/mesh/degradation.go` | `QualityTier` (Solo/Minimal/Degraded/Full) |
| Path/peer scoring, circuit breakers | `internal/mesh/loadbalancer.go` | per-peer score, disjointness hints |
| mTLS peer identity | `internal/mesh/tls.go` | peer cert / SVID id |
| Route mounting for the new endpoint | `internal/mesh/api.go` | existing `/mesh/*` handler registration |

**Build note:** if `gossip.go` does not yet expose per-object version vectors as a clean
accessor, v1 falls back to **delta-backlog count** (pending anti-entropy items per peer) as
the `skew` proxy — still a true, monotone divergence signal — and we add the precise
version-vector accessor in v2. This keeps v1 honest and shippable.

---

## 5. The endpoint: `GET /mesh/convergence`

Mounts alongside existing `/mesh/*` routes (`internal/mesh/api.go`). JSON:

```json
{
  "node_id": "spiffe://mycelium/node/abc123",
  "ts": "2026-05-31T06:00:00Z",
  "divergence_energy": 12.0,         // raw E
  "energy_norm": 0.18,               // 0..1 for the gauge
  "converged": false,                // E <= tau
  "peers_total": 4,
  "peers_live": 3,
  "connectivity_k": 3,               // k_lower (v1)
  "connectivity_floor": 3,
  "floor_satisfied": true,
  "convergence_eta_ms": 420,         // (1/lambda2)*log(N) * round_ms estimate; null if floor broken
  "assumptions_ok": true,            // false => guarantee is probabilistic, gauge flags it
  "quality_tier": "Full"            // from degradation.go
}
```
- Streaming variant `GET /mesh/convergence/stream` (SSE) emits a sample every ~500 ms for the
  live gauge — reuses the SSE pattern already in the codebase.
- Read-only, no auth change required for localhost; behind mTLS when exposed.

---

## 6. Desktop gauge — data contract (RigRun frontend)

A new panel in the RigRun desktop "Mycelium" tab consumes `/mesh/convergence/stream`:
- **Primary dial:** `energy_norm` (1.0 = fully diverged, 0 = converged) with a draining
  animation; flips to a green "CONVERGED" state at `converged: true`.
- **Survivability chip:** `k=3 / floor 3 ✓` (red if `floor_satisfied=false`).
- **ETA readout:** `convergence_eta_ms` ("agreeing in ~0.4s"); greyed when `assumptions_ok=false`
  with a "degraded — bound not guaranteed" caption (the honesty clause, surfaced in UI).
- **Peers:** `peers_live / peers_total`.
- No backend coupling beyond the JSON above — the desktop already speaks to the local server;
  this is one more SSE subscription.

---

## 7. The live demo script (this is the pitch)

1. Start ≥4 Mycelium nodes (tetra-helix; locally = 4 containers, or RigRun box + laptops).
   Gauge shows `E≈0`, `converged: true`, `k=3 ✓`.
2. Push a burst of writes (chat/mission updates) on one node → **gauge spikes** (`E` jumps,
   `converged:false`) → **visibly drains to 0** in the predicted ETA. "Watch it agree."
3. **Inject a partition** (kill a node / sever a link). `k` drops toward floor; if still ≥
   floor, `E` still drains (slower) — *survivability + convergence both visible*. If `k <
   floor`, gauge flags `assumptions_ok:false` and the ETA greys — *honest degradation*.
4. **Heal** (node rejoins). `k` recovers to ≥ floor, ETA returns, `E` drains to 0.
   "No single point of failure, and you can watch it agree."

Run alongside: RigRun desktop + **research mode hunting the live web** + the **abliterated
Gemma** answering — i.e. a real, unfettered, self-healing, observable C2 chat node.

---

## 8. Build plan (after this spec is approved)
- [ ] `internal/mesh/convergence.go` — `DivergenceEnergy()`, `ConnectivityK()`,
      `ConvergenceSnapshot()`; pure functions over registry+gossip state.
- [ ] `internal/mesh/convergence_test.go` — monotonicity (E non-increasing w/o writes),
      E=0 ⇔ identical vectors, k floor detection, partition→flag.
- [ ] Mount `GET /mesh/convergence` + `/stream` in `api.go`.
- [ ] `go build ./...` + `go test ./internal/mesh/`.
- [ ] RigRun desktop: convergence gauge panel (SSE subscription).
- [ ] 4-container compose for the demo; record the partition→drain run.

## 9. Sources (live, 2026-05-31)
- Fault-tolerance via k-connectivity (Cornejo & Lynch) — https://groups.csail.mit.edu/tds/papers/Cornejo/NETSS-ICRA10-paper11.pdf
- Randomized Gossip Algorithms (λ₂ ↔ mixing time) — Boyd/Ghosh/Prabhakar/Shah, IEEE Trans. Inf. Theory 2006
- Suurballe k-disjoint paths — https://en.wikipedia.org/wiki/Suurballe%27s_algorithm ; impl https://jgrapht.org/javadoc-1.4.0/org/jgrapht/alg/shortestpath/SuurballeKDisjointShortestPaths.html
- Delta-state CRDTs (small messages over unreliable links) — https://arxiv.org/pdf/1603.01529
- Policy-CRDT, convergent access control (2025) — https://www.preprints.org/manuscript/202512.1467
- Resilient hyperbolic routing under jamming (Ricci flow, optional layer) — https://homepages.inf.ed.ac.uk/rsarkar/papers/hyperbolic.pdf
