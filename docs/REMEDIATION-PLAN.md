# Mycelium — Master Remediation Plan (post-adversarial review)

Internal/NDA only. Consolidates findings from four review agents (May 2026):
convergence/methodology nitpicker, security/attestation nitpicker, comparative
benchmark research, valuation research. Every finding maps to a tracked task.

## The one-paragraph truth

The **foundations are real** (CRDT semilattice, max-flow disjoint-paths core,
λ₂ power-iteration on clean graphs) — that's correct, well-tested engineering.
But the **headline "results" are theater** (convergence "measured" is a formula
evaluated on a constructed graph; "energy drains to 0" is a single-process map
copy; "6/6 attacks hold" are unit tests with the attack pre-baked), the **live
metric is broken** (a fully-partitioned node falsely reads "converged"), the
**security layer is dead code** (attestation + PoI never called in the running
binary), and the genuinely-correct properties we measured are **20-year-old
expander table-stakes**, not breakthroughs. The single defensible novelty (three
agents independently agree) is **live observability** — measuring/certifying
convergence on a running mesh — NOT the convergence itself. Nothing external
(teaser, paper, numbers) ships until the theater is purged and real numbers exist.

## Severity ladder → tasks

### CRITICAL — the "theater → real" conversions (block everything downstream)
| Task | Finding | Done = |
|---|---|---|
| #285 | live energy measures vs imaginary empty peer; partitioned node reads converged | anti-entropy exchanges real peer snapshots; no-peer node NOT converged |
| #286 | "flat ~30s 64→1024" is circular arithmetic, not measured | N real Mesh instances, real gossip over channels, measured rounds + wall-clock |
| #287 | Laplacian λ₂ compared to adjacency Ramanujan bound (units error); both agents | one convention, regular-graph-gated, normalized Laplacian for Boyd bound |
| #288 | adjacent-pair sentinel re-creates "star looks healthy" on normal topology | VertexConnectivity = len(DisjointPaths) for all pairs; delete sentinel |
| #289 | "6/6 attacks" are assertion unit tests, no adversary executes | real adversary goroutines over live gossip/resolver; positive+negative cases |
| #300 | attestation + PoI are DEAD CODE (only called in tests) | production startup wires keyring+index; resolve/forward consult it |
| #301 | equivocation defeats forged-convergence (no hash-DAG) — split-brain | signed CRDT objects + predecessor-hash chain (Blocklace); equivocation detected |
| #302 | "verify-on-fetch" verifies nothing on fetch (expectHash="") | forwarder recomputes ContentHash on payload, compares before trust |
| #303 | nonce never checked → infinite replay, no expiry | signed issued_at/expires_at enforced; seen-nonce TTL set; re-attestation |
| #304 | one captured node → mesh-wide Sybil (shared HMAC admission secret) | asymmetric enrollment CA / non-transferable creds; split join vs authorize-join |

### MAJOR
| Task | Finding | Done = |
|---|---|---|
| #290 | TrustDiversity counts strings, no crypto binding | domains certified by authority outside adversary control, or downgrade claim |
| #291 | λ₂ dust-floor mislabels connected-slow as disconnected; no residual on 1000-iter cap | tolerance-tied floor + separate flag; residual/confidence returned; barbell test |
| #292 | "Lyapunov" false under live writes; membership vs CRDT energy silently swapped; EnergyNorm/floor mixing; "E=0 iff peers online" false | honest per-metric labels; real norm scale; fix comments |
| #293 | reach-back only RECOMMENDS; SPOF not actually removed | open + verify k disjoint mTLS tunnels, or downgrade claim to "plan" |
| #305 | no key revocation; Sprintf delimiter collision in attestation message | keyring revocation + signed propagation + TTL; length-prefixed canonical encoding |
| #306 | PoI dead + gameable fingerprint + format-only Merkle | randomized secret-output challenges; proof for every index; crypto/rand; or replace w/ TEE attestation; or remove |

### MINOR
| Task | Finding | Done = |
|---|---|---|
| #282 | (superseded by #291) λ₂ low-gap precision | — |
| #283 | dense λ₂/Menger timing cliff > ~1000 nodes | sparse Lanczos / sampled targets |
| #307 | placeholder mnemonic wordlist; 50-bit fingerprint | curated phonetic wordlist; widened fingerprint |
| #314 | math/rand for spot-check (in #306) | crypto/rand |

### HONESTY GATES (must close before anything external)
| Task | Purpose |
|---|---|
| #294 | strip ALL theater/overclaim language from code+docs (both nitpickers) |
| #298 | cite prior art (Boyd/Karp/Friedman); claim ONLY observability as novel; fix λ₂ convention; drop "k=3 Byzantine" |

### SHIP (all gated on the above)
| Task | Gate |
|---|---|
| #295 | Fly deploy (capability-only — safe now; not gated) |
| #296 | RigRun unified frontend — gated on real numbers (#285/#286) |
| #297 | Teaser v2 — gated on #294 + #298 + real numbers |

## Dependency-ordered build sequence (the critical path)

```
#285 anti-entropy gossip ─┬─> #286 measured harness ──> REAL NUMBERS ─┬─> #294 purge ─┬─> #297 teaser
                          │                                            │   #298 prior-art ┘
#287 units fix ───────────┤                                            │
#288 kill sentinel ───────┘                                            └─> #296 RigRun real-mesh frontend

#300 wire attestation live ─> #301 hash-DAG/equivocation ─> #302 verify-on-fetch ─> #303 nonce/expiry
#304 asymmetric admission ──> (unblocks real trust-diversity #290)
#305 revocation/encoding · #306 PoI decision · #307 mnemonic  (parallel, lower urgency)
```

**Keystone: #285.** Everything convergence-related routes through having one real
measured number. **Security keystone: #300** (wire it in) then **#301** (the
Blocklace hash-DAG — the SOTA brief's #1 highest-leverage item).

## What we may claim vs. never claim (until fixed)

**MAY claim now:** correct CRDT/semilattice implementation; max-flow disjoint-path
computation; a working observability gauge + live failure→heal demo (clearly
labeled synthetic peer state); the *integration concept* and *AI-inference
application* of expander-gossip; honest prior-art citations.

**NEVER claim (until the mapped task closes):** "measured convergence time" (#286);
"novel flat convergence" (#298 — it's table-stakes); "Byzantine / nation-state
hard" (#301/#304); "closes 3 gaps" / "6/6 attacks hold" (#289/#300); "verify-on-
fetch" (#302); "proof-of-inference" (#306); "k=3 Byzantine survivability" (#298 —
k=3 is crash survivability, f=1 Byz max per Dolev 2f+1).

**The honest pitch (safe today):** "Observable, instrumented convergence for a
decentralized AI-inference mesh — watch survivability and agreement live. Built on
well-established expander/CRDT theory (Boyd, Friedman, Karp, Shapiro); our
contribution is the live instrument and the integrated system, not the underlying
properties. Hardening primitives are implemented and unit-tested; Byzantine
integration is in progress."
