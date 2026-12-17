# Mycelium v1.0 — POC Walkthrough

**Audience:** prospective deployment customer (J3/J6 equivalent +
Team Sergeant equivalent)
**Read time:** 5 minutes
**Demo time:** 12 minutes (live), 4 minutes (asciinema replay)
**Date:** 2026-05-08
**Status:** v1.0.0 tagged. No formal customer engagement signed at
this date — this document is a pitch package, not a deliverable
under contract.

---

## The one-paragraph pitch

Mycelium is a tactical AI mesh. The vision: install it on every
Toughbook on a SOF team's kit; the team's devices pool their
compute and their AI models into a single collective brain. When
the team is together, run **Gemma-4-26B distributed across six
devices** (a 26-billion-parameter model that no single device on
the team can host alone). When a device dies, the AI keeps producing
— degraded but functional — through the proprietary substitute-
on-failure mechanism (Thornveil LLC trade secret). When a
teammate is alone outside mesh range, their device falls back to
**Gemma-3-Nano-3B** running locally so the operator still has AI
support. Every chat is HMAC-chained for cryptographic audit.
Install is one command.

**What's proven today (v1.0.0):** the core mechanism, end-to-end on
one workstation. **What's not yet proven:** physical-Toughbook
hardware validation, sustained-DDIL graceful-degradation tier
transitions, NIST FIPS 140-3 certification, customer-side IATT
sign-off. See the Roadmap section for what each of those takes.

---

## What Mycelium does (capabilities, with current evidence level)

| Capability | Current evidence (v1.0.0) | Roadmap target |
|---|---|---|
| Distributed Gemma-4-26B across 6 devices | Demonstrated on RTX PRO 6000 with 6 simulated processes (per-process VRAM caps) | Validated on 3 physical Toughbooks at a customer bench |
| Substitute-on-failure when a device dies | Live-recorded: chats keep producing tokens through 1, then 3 worker SIGKILLs; `substitutions` count in audit ledger scales 0 → 1240 → 7000 | Same proof on physical Toughbooks under sustained operation |
| Solo-operator fallback when alone | Coordinator switches to local small model (Gemma-3-Nano-3B class) below `--fallback-min-workers` threshold; smoke-tested 2026-04-29 | User-tested in the field with actual operators |
| HMAC-chained audit ledger | `/audit/verify` returns ok=true, total=N, broken_line=0; tamper detection demonstrated by changing one byte and re-verifying | External cryptographic review |
| mTLS on the worker channel | Live-tested in the Plasma containerized validation (cert SAN flow, restart, rotation) | External pentest |
| mDNS auto-discovery | Live-tested in Plasma containers + the three-node pilot | Multi-subnet deployment pattern |
| DDIL resilience | 60-s windows of 200 ms latency, 30% loss, 64 kbit cap each — mesh stays healthy throughout, TCP probes complete within 30-s timeout | Sustained-outage degradation tier transitions; tighter-timeout configurations for tactical posture |
| Tray + wizard + wallet card + panic key | All implemented; screenshots in `docs/BRIEF-VIDEOS-STORYBOARD.md` | Field UX session with actual operators |
| TAK / ATAK CoT bridge | Implemented in `internal/mesh/tak.go` | Live integration test against a real ATAK COP |
| One-command install | `scripts/install.sh` / `install.ps1` | Verified on a fresh non-Thornveil machine in <10 min |

This table replaces the kind of "Without Mycelium / With Mycelium"
comparison table that overpromises against straw competitors. The
honest framing: here's what we've built, here's what we still owe
the customer.

---

## The 12-minute live demo

All four scripts are in `scripts/` and require no operator input.

### Beat 1 — Mesh Resilience Demo (4 min)

`scripts/resilience-demo-bringup.sh` then
`scripts/resilience-demo-failure-inject.sh`

Six worker processes hosting Gemma-4-26B across 6 simulated devices.
Operator sends three chats. After chat #1, kill worker-3. After chat
#2, kill workers 4 and 5. Chat #3 produces text with HALF the mesh
dead. End with `/audit/verify` showing the HMAC chain held through
every casualty.

**What to point at on screen:**
- `substitutions: 0` → `substitutions: 1240` → `substitutions: 7000`
  in the audit ledger — the substitute-on-failure rate scaling with
  loss exactly as the core mechanism describes
- `mode: mesh` → `mode: degraded` — the coordinator's self-knowledge
  of the mesh's state being honest with the operator
- The fact that chat #3 was answered AT ALL — the core mechanism made
  flesh

### Beat 2 — Three-node pilot + DDIL (5 min)

`scripts/three-node-pilot.sh`

Three "Toughbooks" (loopback simulation) with mixed hardware tiers.
Manual peer-wire (in production, mDNS or invite-token does this).
Then 3 escalating DDIL phases against node-2: 200 ms latency → 30%
packet loss → 64 kbit bandwidth cap. Recover by lifting tc rules.

**What to point at on screen:**
- Each node sees the other 2 as peers within ~30 s (mesh formation
  is real)
- Mesh stays correlated through all three DDIL phases — no node
  disappears, audit chain stays intact
- TCP probes still complete under 64 kbit (the mesh transport is
  bandwidth-tolerant)

**Honest caveat to mention:** the recording shows the mesh stayed
*resilient* under DDIL for 60-s windows; it does NOT yet show the
explicit *graceful-degradation tier transition* fire (the
health-check timeout is generous enough that none of the DDIL
phases triggered a tier downgrade). That's a v1.1 item: tighter
timeouts + multi-minute outage tests.

### Beat 3 — Operator-side UX (2 min)

Walk through the real operator surfaces (no live demo needed; show
screenshots from `docs/`):

- Tray icon (red/amber/green) for at-a-glance mesh state
- 2-second-hold panic key for instant zeroize
- First-run wizard (replaces multi-command CLI install)
- Wallet card (laminated, pocket-carried)
- Mission knowledge base drag-and-drop RAG ingest
- TAK / ATAK CoT bridge — chat results post to the team's COP

**Honest caveat:** none of these surfaces have been user-tested by
actual operators. v1.1 gate: field UX session.

### Beat 4 — Compliance posture (1 min)

Show that the documents exist (don't read aloud):

- `docs/COMPLIANCE-NIST-800-53.md` — controls mapping (author's
  interpretation; not yet 3PAO-reviewed)
- `docs/THREAT-MODEL.md` — threat model with mitigations
- `docs/SECURITY-ARCHITECTURE-BRIEF.md` — for SCAR/security review
- `docs/SECURITY-STIG-LITE-CHECKLIST.md` — STIG-aligned hardening
  checklist
- `docs/VERIFY-RELEASE.md` — cosign signature verification flow
  (signed binaries produced when v1.0.0 tag is pushed; pipeline
  configured in `.github/workflows/release.yml`)

---

## What ships in v1.0.0

### Documentation bundle

- `docs/OPERATOR-RUNBOOK.md` — Team Sergeant's manual
- `docs/RESILIENCE-DEMO-DAY27.md` — resilience validation
- `docs/POC-WALKTHROUGH.md` — this document
- `docs/PANIC-KEY.md` — emergency procedures
- `docs/RUGGED-DEVICE-VALIDATION.md` — hardware compat list
- `docs/VERIFY-RELEASE.md` — verify the artifact you received
- `docs/RESILIENCE-DEMO-STORYBOARD.md` — production-quality MP4 storyboard
- `docs/THREAT-MODEL.md` — threat model
- `docs/COMPLIANCE-NIST-800-53.md` — controls mapping
- `docs/SECURITY-ARCHITECTURE-BRIEF.md` — SCAR-ready brief
- `docs/SECURITY-STIG-LITE-CHECKLIST.md` — STIG hardening
- `docs/HARDWARE-TIERS.md` — tier auto-assignment rules
- `docs/INSTALL.md` — install on any platform
- `docs/TROUBLESHOOTING.md` — fault-isolation tree
- `RELEASE-NOTES-v1.0.0.md` — complete release notes

### Binary + signed artifacts

- `mesh-node` (Linux + Windows + macOS amd64/arm64)
- `mycelium-node` (full-feature binary; init / start / status /
  share / join)
- `mycelium-tray` (system tray app)
- `mycelium-setup` (Windows installer .exe)
- `install.sh` / `install.ps1` (one-command install)
- Signing pipeline (cosign + reproducible build + SBOM) configured
  in `.github/workflows/release.yml`; signed v1.0.0 binaries
  produced when the tag is pushed

---

## Roadmap to v1.1

Each row is a v1.0.0 gap, the v1.1 target, and the work that closes it.

| v1.0.0 today | v1.1 target | What it takes |
|---|---|---|
| Demo on one RTX PRO 6000 (6 simulated processes) | 3 physical Toughbooks at a customer bench | Tactical-bench session; 1-2 weeks once kit + venue secured |
| DDIL resilience for 60-s windows | Explicit graceful-degradation tier transitions under sustained DDIL | Tighter health-check timeouts + multi-minute outage tests |
| FIPS-cipher-list build option | NIST FIPS 140-3 module validation certificate | ~$50K, ~6 months through a NIST-accredited lab; pursued only when a customer's contract requires it |
| NIST 800-53 controls *mapping* (Thornveil's interpretation) | External assessor sign-off (3PAO or customer security team) | SCAR / IATT review |
| Tray + wizard + wallet card implemented | User-tested with actual operators | Field UX session with SOF or comparable users |
| Adapter Gossip dormant in `internal/mesh/gossip.go` | Adapter Gossip activated for federated learning across mesh | v1.2 candidate |
| iOS / Android use Toughbook + radio | iOS / Android as full mesh peers | Phase E in the broader rollout plan |
| Single-machine Plasma adapter validated | Live deployment on a container orchestration cluster | Awaiting orchestrator cluster credentials |

---

## Handoff checklist (for when a customer engagement is signed)

This list is the "if you sign, here's what we'll execute." Do NOT
imply any of it is in progress until paperwork lands.

- [ ] Receive the v1.0.0 release artifact bundle (signed .tar.gz
      from the GitHub Releases pipeline)
- [ ] Verify cosign signatures: `bash docs/VERIFY-RELEASE.md`
- [ ] Run the three-node pilot on the customer bench:
      `scripts/three-node-pilot.sh`
- [ ] Run the resilience demo: `scripts/resilience-demo-bringup.sh && scripts/resilience-demo-failure-inject.sh`
- [ ] Read the operator runbook: `docs/OPERATOR-RUNBOOK.md`
- [ ] Schedule physical-Toughbook hardware-validation bench
      (date TBD with the customer's J3 equivalent)
- [ ] Schedule SCAR / IATT review with the customer's J6 equivalent
      (compliance docs in `docs/`)
- [ ] Open MOU/SOW for production deployment

---

## Intellectual Property

Proprietary methods held as **trade secrets** by Thornveil LLC — distributed mixture-of-experts
inference with substitute-on-failure dispatch. Filed by Thornveil LLC.
Validation evidence: `docs/RESILIENCE-DEMO-DAY27.md` + linked
artifacts. The mesh transport, identity, audit chain, and operator
UX are independently distinguishable from the core mechanism and ship
in v1.0.0 as engineering-complete.

---

## POC contact

**Jesse Morgan**, Founder, Thornveil LLC
jesse@thornveil.ai

---

*v1.0.0 is a tagged, demoable, evaluation-ready release. It is
deliberately not labeled "production-ready" — v1.1 is the
deployment milestone, and the Roadmap above lists every gap that
sits between today and that milestone.*
