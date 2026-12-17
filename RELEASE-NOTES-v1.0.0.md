# Mycelium v1.0.0 — Release Notes

**Tag:** `v1.0.0`
**Branch:** `main`
**Tagged:** 2026-05-08
**Vendor:** Thornveil LLC (jesse@thornveil.ai)
**License:** Apache License 2.0
**License:** Apache-2.0

---

## What this release is

The first tagged release of Mycelium — engineering-complete and
demoable end-to-end on a single workstation. The resilience demo
(substitute-on-failure dispatch on distributed
Gemma-4-26B) and the three-node mesh + DDIL pilot both run
unattended with `asciinema` capture for evidence.

This is a pre-deployment, pre-fielded artifact: every claim below is
backed by something that runs in this repo, but no Mycelium instance
has yet been deployed in an operational environment. v1.1 is the
deployment milestone.

Designed with pluggable adapters for external container orchestration.

---

## What works today (with evidence in this tag)

### Distributed inference with substitute-on-failure (the core mechanism)

* Per-token, per-expert dispatch across N worker processes (default 6)
* Workers host non-overlapping expert layer slices of a Gemma-4 MoE
  checkpoint (FP8 → bf16 dequant on load)
* Coordinator runs the non-expert weights + tokenizer + router
* When a worker dies mid-stream, the coordinator substitutes a zero
  vector for every expert hosted on the dead node and continues the
  dispatch — the dense MLP path keeps producing coherent text
* Substitution rate scales with loss: `0` at 6/6 healthy → `1240`
  with worker-3 down → `7000` with workers 3+4+5 down (measured in
  the audit ledger)

**Evidence:** `docs/RESILIENCE-DEMO-DAY27.md` walkthrough,
`docs/resilience-demo-day27.cast` asciinema replay,
`docs/resilience-demo-day27-evidence/audit-chat.jsonl` HMAC-chained
ledger of every chat including the degraded ones.

### Mesh transport (implementation complete; live-tested on loopback)

* mTLS on the worker channel (live-tested: cert SAN flow,
  TLS handshake under restart)
* Invite-token security on `POST /mesh/peers` (gate is configurable;
  legacy/dev builds skip it)
* mDNS discovery (`_mycelium-mesh._tcp.local.`) — used in the Plasma
  containerized validation (different branch)
* Kademlia DHT — implemented in `internal/mesh/dht.go` (~1,190 LoC),
  not load-tested at WAN scale; v1.0 ships with mDNS-only discovery
* NAT traversal via UPnP + STUN — implemented; UPnP path observed
  working on RigRun; full WAN traversal not load-tested
* Bandwidth-aware degradation tier enum (Solo / Minimal / Degraded /
  Full) implemented in `internal/mesh/degradation.go`; tier
  transitions wired but require a longer-duration outage than the
  60-s DDIL window we recorded to actually fire

**Evidence:** Three-node pilot (`docs/three-node-pilot.cast`)
demonstrated mesh resilience under 200 ms latency, 30% packet loss,
and 64 kbit bandwidth caps for 60-s windows each. All three nodes
continued to report `peers=2/2 status=healthy` throughout — TCP
probes still completed within the 30-s health-check timeout. This
proves the mesh is *resilient* under the demonstrated DDIL
conditions; it does not yet prove the explicit *graceful-
degradation tier transition* fires (which requires a sustained
outage > timeout, or tighter timeouts; both planned for v1.1).

### Tamper-evident audit chain (implementation complete; live-tested)

* HMAC-SHA256 chain over canonical JSON of every chat completion
* Each record carries `prev_hmac` so any change breaks the chain at
  that record
* `/audit/verify` returns `{ok, total, broken_line}` for one-shot
  integrity check
* HMAC secret is per-deployment, rotation supported
* Chain survives container restarts (validated in Plasma branch)

**Evidence:** Day 27 demo's `/audit/verify` reported
`ok:true, total:5, broken_line:0` across all chats including the
degraded ones; `audit-chat.jsonl` is the cryptographic ledger.

### Tactical-mode operator UX (implementation complete; not yet user-tested)

* Tray icon: traffic-light status (red/amber/green) + 2-second-hold
  panic key for instant zeroize
* First-run wizard replaces the multi-command CLI install
* Visual mesh map with NVG-mode color scheme
* QR + Bluetooth teammate-add path
* Pre-flight script burned into tray
* Wallet-card HTML printable for laminated pocket reference
* Dead-man switch + config tamper detection
* Mission knowledge base (drag-folder RAG ingest)
* TAK / ATAK CoT bridge
* Multi-language tactical pool (Tagalog, Arabic, Mandarin per the
  language registry; quality varies by Gemma-4 baseline coverage)

**Evidence:** Code in `node/go-server/`; screenshots in
`docs/BRIEF-VIDEOS-STORYBOARD.md`. Field user-testing has not
occurred.

### Solo-operator fallback (implementation complete; smoke-tested)

* Per-device small-model loaded at startup (Gemma-3-Nano-3B class
  recommended; configurable via `--fallback-model`)
* Coordinator switches to local model when mesh-peer-count drops
  below `--fallback-min-workers` (default 1)

**Evidence:** Single-node fallback path verified 2026-04-29 (task
#257) when peer count drops to 1.

### Compliance scaffolding (documents shipped; not yet certified)

* NIST 800-53 controls *mapping* (`docs/COMPLIANCE-NIST-800-53.md`)
  — author's interpretation of how Mycelium meets each control;
  not yet reviewed by an external assessor
* Threat model + mitigations (`docs/THREAT-MODEL.md`)
* Security architecture brief (`docs/SECURITY-ARCHITECTURE-BRIEF.md`)
* STIG-lite checklist (`docs/SECURITY-STIG-LITE-CHECKLIST.md`)
  text uses placeholder language pending customer-specific approval)
* FIPS-cipher-list mode: build supports compiling with
  FIPS-validated OpenSSL and the cipher allow-list excludes non-FIPS
  suites. **NIST FIPS 140-3 module validation has NOT been pursued;**
  obtaining the certificate is a ~$50K, ~6-month process planned
  for v1.1 if a customer requires it.
* Capture-resistant key handling + zeroize CLI

### Release engineering (pipeline configured; v1.0.0 binaries not yet produced)

* GitHub Actions release pipeline (`.github/workflows/release.yml`)
  configured to:
  - Build binaries (Linux, Windows, macOS amd64+arm64)
  - Sign with cosign (Sigstore Rekor anchored)
  - Attempt reproducible build via `SOURCE_DATE_EPOCH`
  - Generate SBOM (SPDX-2.3 JSON)
* **Status for v1.0.0:** the pipeline runs automatically on tag
  push. Signed binaries for v1.0.0 will exist after the tag is
  pushed and the workflow completes; they have not been produced
  in advance of this tag.

---

## Components in this release

### Binaries (built by the release pipeline on tag push)

| Binary | Role |
|---|---|
| `mesh-node` | Stripped-down mesh management API for legacy / dev (port 8092 by default) |
| `mycelium-node` | Full-feature CLI (`init` / `start` / `status` / `share` / `join` / `zeroize`) |
| `mycelium-tray` | System tray app (Linux, Windows, macOS) |
| `mycelium-setup` | Windows installer (.exe) wrapping `mycelium-node` + tray + first-run wizard |

### Python services (run on each device with a GPU)

| Service | Role |
|---|---|
| `node/python/bin/expert_worker.py` | Hosts a slice of Gemma-4 expert layers, serves `/expert/compute_batch` over HTTPS |
| `node/python/bin/coordinator_serve.py` | OpenAI-compat `/v1/chat/completions` with MeshExperts dispatch + audit chain |
| `node/python/bin/coordinator_generate.py` | One-shot generation (no HTTP) for testing |

### Scripts

| Script | Purpose |
|---|---|
| `scripts/install.sh` / `install.ps1` | One-command install on Linux / macOS / Windows |
| `scripts/resilience-demo-bringup.sh` | Spawn the 6-worker resilience-demo mesh on a single GPU |
| `scripts/resilience-demo-failure-inject.sh` | Live failure injection + substitute-on-failure proof |
| `scripts/resilience-demo-teardown.sh` | Clean GPU reclaim |
| `scripts/three-node-pilot.sh` | Three-node mesh + DDIL injection pilot |
| `scripts/mycelium-mesh-setup.sh` | Single-machine mesh bringup helper |
| `scripts/mycelium-mesh-tls-setup.sh` | Generate CA + server + client certs for mTLS |

### Documentation bundle

15 documents in `docs/` — see `docs/POC-WALKTHROUGH.md` section
"Documentation bundle" for the full list.

---

## Verification (what an evaluator can run today)

```bash
# 1. Verify binary signature (after release pipeline produces v1.0.0 artifacts)
bash docs/VERIFY-RELEASE.md

# 2. Self-test
mycelium-node init       # auto-detect hardware, write config
mycelium-node status     # confirm tier + advertised model

# 3. Mesh smoke test (3-node loopback simulation)
scripts/three-node-pilot.sh

# 4. Resilience demo (requires GPU + Gemma-4 ckpt)
MODEL_PATH=/path/to/gemma-4-26b-fp8 scripts/resilience-demo-bringup.sh
scripts/resilience-demo-failure-inject.sh
scripts/resilience-demo-teardown.sh
```

---

## Roadmap to v1.1 (the deployment release)

The headline-quality claims that don't yet hold for v1.0.0 — and
the work that turns each into evidence by v1.1:

| Today (v1.0.0) | v1.1 target | What it takes |
|---|---|---|
| Demo runs on RTX PRO 6000 with 6 simulated processes | Validated on physical Toughbook hardware (3 devices) | Tactical-bench session with 3 Toughbooks at a customer range |
| Three-node pilot demonstrates DDIL resilience for 60-s windows | Three-node pilot demonstrates explicit graceful-degradation tier transitions under sustained DDIL | Tighter health-check timeouts + multi-minute DDIL test; tier transition observed in pilot recording |
| FIPS-cipher-list build option | NIST FIPS 140-3 module validation certificate | ~$50K, ~6 months through a NIST-accredited lab; pursued if a customer's contract requires it |
| Cosign / SBOM / reproducible-build pipeline configured | Signed v1.0.0 binaries verified end-to-end by an external party | Pipeline runs on tag push; verification flow documented in `docs/VERIFY-RELEASE.md` |
| NIST 800-53 controls mapping (author's interpretation) | External assessor sign-off | SCAR / IATT review with a 3PAO or customer security team |
| Tray + wizard + wallet card implemented | User-tested with actual operators | Field UX session with SOF or comparable users |
| Adapter Gossip dormant in `internal/mesh/gossip.go` | Adapter Gossip activated for federated learning across mesh | v1.2 candidate; design intact, integration TBD |
| iOS / Android use Toughbook + radio | iOS / Android as full mesh peers | Phase E in the broader rollout plan |

These are the gaps to be honest about with any prospect before
signing a SOW. The core mechanism itself (substitute-on-failure
dispatch) is fully proven; what's not yet proven is the surrounding
deployment posture.

---

## Upgrade path from prior tags

The previous `v1.0-standalone` tag (2026-04-25) was the pre-mesh
standalone reference. To upgrade:

```bash
git fetch
git checkout v1.0.0
# rebuild binaries (or pull signed release artifacts when the
# pipeline completes)
```

No data migration required. Existing `~/.mycelium/node-config.yaml`
and audit logs carry forward.

---

## Acknowledgments

* Trade-secret protection of the core mechanism (no public disclosure)
* Sigstore / Cosign / Rekor for the signing path
* The Gemma-4 model card team at Google DeepMind for the FP8 weights
* Stakeholders who provided informal early feedback on the
  deployment-shaped requirements; no formal engagement signed at
  v1.0.0

---

## Intellectual property

**Proprietary (trade secret, Thornveil LLC)** — Substitute-on-failure dispatch for distributed
mixture-of-experts inference across an authenticated mesh.

Validation: 2026-05-08 02:17 UTC, RigRun (RTX PRO 6000).
Witness: Jesse Morgan, Thornveil LLC. Evidence bundle:
`docs/RESILIENCE-DEMO-DAY27.md` + the linked recording and audit ledger.

---

*v1.0.0 is the first tagged release suitable for evaluation. It is
not yet deployed in any operational environment; v1.1 is the
deployment milestone.* Future tags follow semantic versioning.
Patch releases (v1.0.1+) ship security fixes and operator-UX polish;
minor releases (v1.1+) ship new capabilities (real-Toughbook
validation, mobile peers, federated learning, FIPS validation if
pursued); major releases (v2+) are reserved for incompatible
breaking changes.
