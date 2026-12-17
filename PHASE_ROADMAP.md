# Mycelium — Phase Roadmap (consolidated 2026-04-25)

This is the canonical phase roadmap. Each phase has acceptance criteria, deliverable, status, and next step.

## Phase 0 — Audit + baseline ✅ DONE 2026-04-22

**Acceptance**: codebase tested, stub-free, builds clean, raw-model baseline captured.
**Evidence**: `AUDIT.md` (40/40 packages pass, 0 stubs in 19 mesh files, mycelium-node binary builds in 24 MB).
**Baseline benches captured**: `mmlu-pro-prod-chain.json`, `humaneval-prod-chain.json`, `gsm8k-prod-chain.json`.

## Phase 1 — Single-node production sidecar ✅ DONE 2026-04-22

**Acceptance**: mycelium-node running in production, quality parity proven vs raw vLLM.
**Evidence**:
- `mycelium-node.service` running 2+ days at port 8091
- `runs/phase1-baseline.json`: parity verified (raw 0.633 = mycelium 0.633 MMLU-Pro)
- Tailnet endpoint live: `https://sn4622129582.tail5bcfa2.ts.net:8091/`
**Re-baselined under Gemma 4 era 2026-04-23**:
- MMLU-Pro CoT n=140: raw 75.71% → prod-chain 77.14% (+1.43pp)
- HumanEval n=50: raw 86% → prod-chain 92% (+6pp)
- GSM8K n=100: raw 96%

## Phase 2 — Two-node mesh (RigRun + pc-jeranaias) 🟢 IN PROGRESS 2026-04-25

**Acceptance**: bidirectional peer registration, cross-node inference call returns through both engines, classification gate respected, graceful degradation when one node killed.
**Status — execution log this session**:
- ✅ pc-jeranaias hardware confirmed: AMD RX 9070 XT 16 GB + 125 GB RAM
- ✅ Vulkan SDK 1.4.321 verified
- ✅ llama.cpp Vulkan b8931 installed at `C:\Users\jesse\llamacpp-vulkan\`
- ✅ Gemma 4 26B Q4_K_M GGUF + mmproj F16 in place at `C:\Users\jesse\gguf\`
- ✅ llama-server running with `-ot "ffn_.*_exps\.weight=CPU"` offload — **4.6 GB GPU dedicated, 29 tok/s**
- ✅ Gemma 4 inference verified end-to-end on pc-jeranaias
- ✅ mesh-node.exe deployed to `C:\Users\jesse\mycelium\mesh-node.exe`
- ✅ Scheduled task `MeshNode` running mesh-node.exe on port 8092
- ✅ RigRun mesh-node systemd service `mesh-node.service` on port 8092
- ✅ Tailscale Serve TCP-over-TLS forwarding for ports 8080+8092 (host firewall workaround)
- ✅ Cross-Tailscale inference call from RigRun → pc-jeranaias :8080 returned `PEER_REACHABLE`
- 🟡 Peer handshake completing (initial pending → standard-pcjeranaias)
**Remaining for Phase 2 GREEN**:
- [ ] Verify full peer info populated (model=gemma4-26b, classification=UNCLASS, tps=29, context=4096)
- [ ] **Routing test 1**: simple query lands on pc-jeranaias locally
- [ ] **Routing test 2**: complex query escalates to RigRun
- [ ] **Classification spillage test**: SECRET-tagged query refuses on pc-jeranaias
- [ ] **Graceful degradation**: kill RigRun → pc-jeranaias serves local-only
- [ ] **Reverse degradation**: kill pc-jeranaias llama-server → RigRun serves all

## Phase 3 — Adapter Gossip Protocol ⏸ NOT STARTED

**Acceptance**: Layer 4 federated learning visible — RigRun broadcasts a LoRA adapter, pc-jeranaias receives + evaluates + decides accept/reject.
**Plan**:
1. Identify which RigRun overnight LoRA adapter is the gossip-broadcast candidate
2. Implement `gossip.go` Adapter Gossip Protocol broadcaster on RigRun mesh-node
3. Implement receiver on pc-jeranaias mesh-node with policy engine (accept if local eval improves, reject otherwise)
4. **Cross-family limitation note** — Maverick LoRA can't apply to Gemma 4 (different architecture). Demo same-family only; document architectural reality.
**Estimated effort**: 1-2 days
**Stretch**: cross-family adapter translation (future work)

## Phase 4 — Governance bindings (SEC3-7) ✅ DONE 2026-04-23

**Acceptance**: 5 governance bindings live in production, validated by red-team suite.
**Evidence**:
- SEC3 Owner Resolution Middleware (X-Commit-Owner / X-Agent-Id / X-Policy-Name)
- SEC4 Sandbox preview gate (HIGH/DESTRUCTIVE tools require X-Tool-Preview-Confirmed)
- SEC5 Three-step commit coordinator (`/opt/rigrun/lib/commit_coordinator.py`)
- SEC6 Audit-coverage lint (`/opt/rigrun/bin/check_audit_coverage.py`, PASS verified 2026-04-25)
- SEC7 Red-team adversarial suite (`/opt/rigrun/bin/redteam_suite.py`, 49/51 = 96% pass)

## Phase 5 — Mobile/Edge tier ⏸ NOT STARTED

**Acceptance**: 3-tier mesh with phone (or laptop fallback) routing classification-aware queries.
**Plan**:
1. **Primary path — Samsung SM-S936U** (12 GB unified RAM, on Tailscale 100.120.6.9): MLC Chat or PocketPal with Gemma 3 Nano 3B, wrap with shim that exposes Mycelium-compatible API + announces mesh-node-style capabilities to peers
2. **Fallback path — BOOK-QKTI9H07U5**: laptop with Gemma 4 12B Q4 (smaller), if phone deployment fails
3. Add to mesh as Micro (phone) or Edge (laptop) tier
4. **Mesh-wide tests**:
   - UNCLASS query: any node can answer
   - SECRET query to phone: refuses, escalates to RigRun
   - Three-node degradation: kill RigRun → phone+laptop continue at reduced capability
**Estimated effort**: 2-3 days
**Hardware ready**: Samsung phone on Tailscale, laptop fallback available

## Phase 6 — Proof-of-Inference (PoI) verified end-to-end ⏸ GATED

**Pre-flight gate**: do NOT publicly disclose the method (convergence metric, connectivity computation, recovery bound, growth rule, expert-dispatch mechanism). Public disclosure destroys trade-secret protection. Demos to named recipients under NDA only.

**Acceptance**: PoI working with documented adversarial detection.
**Plan**:
1. Activate behavioral fingerprinter probe queries on health-check loop
2. Activate Merkle execution trace logging on inference path (challenge_fn implementation already shipped 2026-04-25)
3. Reputation table maintenance + gossip
4. **Adversarial test**: Replace pc-jeranaias's Gemma 4 with a 1B model while still claiming "Gemma 4 26B" → other nodes detect via behavioral drift within N probes
5. **Audit log validation**: HMAC-chained PoI events tamper-detectable
**Estimated effort**: 3-5 days

## Phase 7 — Distributed MoE (stretch) ⏸ NOT STARTED

**Acceptance**: Gemma 4 (or other MoE model) experts split across RigRun + pc-jeranaias with prefetching.
**Plan**: Productionize `expert_server.py` (already prototype-hardened with `--gpu` flag 2026-04-25)
**Estimated effort**: 2 weeks
**Defer until Phases 0-6 solid**

---

## Risk register

| Risk | Mitigation | Status |
|---|---|---|
| Stub code in 19 mesh files | Phase 0 audit | ✅ 0 found |
| pc-jeranaias SSH key | install confirmed working | ✅ Done |
| CGO breaks Windows cross-compile | mesh-node.exe built clean | ✅ Done |
| mDNS won't cross Tailscale subnets | Manual peer config via POST /mesh/peers | ✅ In use |
| Windows host firewall blocks mesh-node port | Tailscale Serve TCP-over-TLS workaround | ✅ Resolved |
| Phone deployment fails | BOOK-QKTI9H07U5 laptop fallback | Ready |
| Quality regression through mesh proxy | Phase 1 baseline + Gemma 4 era re-baseline | ✅ Verified parity (+1.4pp gain through Pyros chain) |
| Trade-secret disclosure on PoI demo | No public disclosure of the method; NDA-only demos | Ongoing |
| Adapter Gossip cross-model-family failure | Document, demo same-family only | Planned |

## Bottom line

**Phases 0, 1, 4 done.** Phase 2 in flight (~30 min from GREEN). Phases 3, 5, 6, 7 well-designed and unblocked. Phase 6 demos are NDA-only to preserve trade-secret protection.

For the public-demo forum: **Phase 1 + Phase 2** is the marketable two-node story ("real two physical machines, one workstation + one consumer GPU, mesh routing live"). Phase 5 (phone tier) would be the killer demo if added.
