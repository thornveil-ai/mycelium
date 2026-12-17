# Mycelium Mycelium v1.0 — Threat Model Addendum

**Scope:** SOF tactical deploys in INDOPACOM. Adversary = PRC near-peer
EW + cyber, plus the routine adversary surface every connected device
faces (criminal, opportunistic). Pairs with the generic STRIDE model in
`THREAT-MODEL.md`.

**Operational picture:** 6-12 operators in a small team. Pacific
archipelagic environment (Philippines, Indonesia, Marianas, etc.).
Hardware: Toughbook 55/40, Getac B360, ruggedized team server with
RTX A4000-class GPU, Samsung S24 Tactical Edition phones. Comms:
SATCOM (BGAN/IRIDIUM), LTE/5G NSA where available, line-of-sight radio
bridge in some configurations. Intermittent by design.

---

## Adversary capability tiers

### Tier 1 — Opportunistic (always on)
Compromised LAN access points (coffee shops, hotels in transit), local
criminal actors, ambient SIGINT collection. Goal: harvest data,
fingerprint devices.

### Tier 2 — Near-peer EW + cyber (mission-active)
PRC PLA Strategic Support Force-class. Goal: deny comms, deceive,
exfiltrate, attribute. Capabilities:

- SATCOM jamming (commercial Ka/Ku band)
- GPS spoofing
- LTE / 5G NSA jamming + downgrade
- Active SIGINT (direction-finding from EM emissions)
- Network supply chain (router firmware, ISP cooperation in-country)
- Capable cyber (zero-click exploits in widespread mobile/desktop OS
  stacks, supply-chain implants in commercial software)

### Tier 3 — Hardware capture
Operator's device falls into adversary hands (loss, casualty,
deliberate denial). Goal: extract authentication material to
impersonate the operator on the team mesh and/or extract collected
data.

---

## tactical-specific threats

Threats below augment the generic STRIDE model with adversary-tier
mappings + Mycelium-specific mitigations.

### T1. SATCOM jamming mid-mission

**Adversary:** Tier 2.
**Scenario:** PLA-SSF jams BGAN downlink as a SOF team approaches
denied-area target. Operator's LLM query to a CONUS-hosted backend
fails. Without local mesh capability, the team is degraded to
no-AI-support.

**Mycelium mitigation:** Tactical mesh + local backends. Inference
stays on team-pooled compute. SATCOM jam = no operational impact on
inference; only impacts exfil-of-results which can wait or use
alternative comms (HF, brevity codes).
**Residual risk:** Low. Documented in operator runbook.
**Verification:** Day 13 pilot includes "kill SATCOM uplink mid-call"
threat injection; request must continue completing on the team mesh.

### T2. Mesh peer EM emission attribution

**Adversary:** Tier 2.
**Scenario:** Adversary direction-finds the team's mesh by
fingerprinting mDNS multicast traffic on common Wi-Fi channels.
Even encrypted, predictable packet timing/size betrays presence.

**Mycelium mitigation:** Tactical mode disables mDNS by default.
Static peer manifest supplied at install; no broadcast announcement.
DHT bootstrap also disabled. Wired/Bluetooth/encrypted-LTE-only mesh
traffic.
**Residual risk:** Medium. mTLS encrypts content but not metadata
(peer addresses, packet counts). For long-stationary ops, recommend
operator-furnished VPN tunnel under the mesh transport.
**Verification:** Day 9 STIG-lite check 19: confirm `tcpdump -i any
'udp port 5353'` is silent in tactical mode.

### T3. Hardware capture with disk forensics

**Adversary:** Tier 3.
**Scenario:** Operator's Toughbook is captured. Adversary boots from
USB, mounts the disk, attempts to extract: TLS cert/key, mesh secret,
peer manifest, audit log (which would identify other team members).

**Mycelium mitigation:** Volatile-keys mode keeps TLS material in
process memory only. Mesh secret can be loaded from disk then wiped
(`EnsureSecretFromMemory(path, volatile=true)`). `mycelium-node
zeroize` removes everything from disk in <2 sec; called via panic
gesture before capture or by remote command if available.
**Residual risk:** Medium-Low. If captured powered-on, live RAM dump
extracts current keys. Mitigation: operator pulls power before
capture. v1.1 adds TPM-backed key storage so even live RAM dump
yields encrypted keys.
**Verification:** Day 7 zeroize test suite + Day 13 pilot threat
injection.

### T4. Captured device replay attack

**Adversary:** Tier 2 + Tier 3 chain.
**Scenario:** Adversary captures device, extracts cert + invite
token from RAM (operator failed to power off), uses them to
impersonate the captured operator and join the team mesh from a
hostile location.

**Mycelium mitigation:** Invite tokens are single-use (JTI tracked).
A captured token's JTI is already burned the moment the original
operator joined the mesh. Cert fingerprint pinning means a different
cert (even with same CN) is rejected. Operator can issue a fresh
mesh secret + re-distribute manifest to evict the captured peer.
**Residual risk:** Low. Single-use tokens + pinning + manual evict
process. v1.1 adds proactive key rotation on suspected compromise.
**Verification:** Day 3 invite replay test, Day 13 pilot threat
injection.

### T5. Coalition partner data leakage

**Adversary:** Allied-but-untrusted-for-this-OP partner (JSDF, ADF,
AFP).
**Scenario:** US-only intel exposed via mesh routing through a
coalition partner peer.

**Mycelium mitigation:** Per-request classification floor on peer
selection (`internal/mesh/router_hook.go`). A request marked SECRET
will not route to a peer whose classification ceiling is UNCLASS or
CUI even if the peer is otherwise capable. Per-mesh secret allows
US-only enclave separate from coalition mesh; coalition bridging is
opt-in.
**Residual risk:** Medium. Operator-error possible if classification
metadata is wrong on the request side. v1.1 adds machine-readable
classification labels on responses for end-to-end checking.
**Verification:** Existing `internal/mesh/registry.go` capability
filtering tests (TestRegistry_GetCapableClassification).

### T6. Supply-chain implant in installer

**Adversary:** Tier 2.
**Scenario:** Adversary intercepts the binary download (compromised
mirror, MITM at upstream ISP) and replaces it with a tampered
version that exfiltrates mesh secrets on first start.

**Mycelium mitigation:** cosign signature on every binary + SBOM.
Operator verify-card (`docs/VERIFY-RELEASE.md`) is the
gate-before-install. Sigstore transparency log makes ex-post-facto
detection of unauthorized re-signing visible.
**Residual risk:** Low if operator follows the verify-card.
Significant if they skip it. Make verification non-skippable in
v1.1 by bundling the verify into the install script itself.
**Verification:** Day 8 release pipeline + Day 9 STIG-lite check on
binary signature.

### T7. PLA cyber zero-click in upstream backend (LM Studio / vLLM)

**Adversary:** Tier 2.
**Scenario:** Mycelium proxies to a local backend (LM Studio,
llama-server, vLLM). The backend has its own attack surface; PLA
exploit lands an RCE on the backend, then pivots into Mycelium.

**Mycelium mitigation:** Process isolation. Mycelium runs as
unprivileged `mycelium` user (or LocalService on Windows).
SystemCallFilter blocks privileged syscalls. RCE in the backend
does NOT automatically yield mesh secret access (different process,
different user, OS keystore protected).
**Residual risk:** Medium. Operator-furnished backends are
out-of-tree; we cannot vouch for them. Documentation recommends
running backends in a separate user/container.
**Verification:** STIG-lite check 9 (service runs as LocalService).

### T8. DHT poisoning (when DHT enabled outside tactical)

**Adversary:** Tier 2.
**Scenario:** PLA Sybil attack on the DHT to misdirect mesh routing.

**Mycelium mitigation:** Tactical mode disables DHT entirely. In
non-tactical mode (lab/training), DHT is plaintext multicast +
fingerprint-pinned identity, so Sybil attempts do not yield trusted
peer status without an invite token.
**Residual risk:** Low (tactical) / Medium (non-tactical). Non-tactical
is not deployed to operational environments.
**Verification:** Day 6 tactical mode tests confirm DHT gated.

### T9. Battery exhaustion attack

**Adversary:** Tier 2.
**Scenario:** Adversary floods the mesh with bogus high-cost
inference requests to drain operator device batteries during a
denied-area mission.

**Mycelium mitigation:** Invite-token gate + per-peer reputation
scoring throttles untrusted peers. Forwarder request rate limiter
caps inbound concurrency per peer. v1.1 adds battery-aware
admission control on mobile clients.
**Residual risk:** Medium. Operator can manually evict the abusive
peer; automatic ban-on-suspicious-load is v1.1.
**Verification:** Existing `internal/mesh/loadbalancer.go` circuit
breaker; `LoadBalancer_CircuitBreaker_Transitions` test.

### T10. Audit log forensics by capture

**Adversary:** Tier 3.
**Scenario:** Captured device's `audit.log` reveals mission-relevant
patterns (which queries the operator made, when, against which
peers).

**Mycelium mitigation:** In tactical mode, audit log is short-TTL +
included in zeroize wipe. Operator can configure
`audit.log` to a tmpfs (RAM-only) volume.
**Residual risk:** Low if operator zeroizes before capture.
Significant if not. Operator runbook emphasizes the panic gesture.
**Verification:** Day 7 zeroize test
(TestZeroize_MeshLevelWipesEverything) verifies audit log is in the
default wipe set.

---

## Defense-in-depth summary

The tactical posture deliberately stacks mitigations so no single
control failure exposes the team:

```
Layer 1 (Boundary):     Tactical mode, mDNS off, DHT off, NAT off,
                        firewall scoped to Domain/Private only.
Layer 2 (Authentication): Invite token (HMAC, time-bound, single-use,
                        audience-bound).
Layer 3 (Transport):    mTLS 1.2/1.3 + cert fingerprint pinning,
                        FIPS-only ciphers.
Layer 4 (Authorization): RBAC + classification floor on peer
                        selection.
Layer 5 (Process):      systemd hardening + SELinux + Windows
                        LocalService + capability allowlist.
Layer 6 (Data):         Volatile keys, audit chain HMAC, zeroize on
                        gesture.
Layer 7 (Integrity):    cosign signature + SBOM + STIG-lite verify.
```

A captured device with broken Layer 6 still requires the adversary to
compromise Layers 4-1 to do anything useful with what they extract,
in the time before the team admin rotates the mesh secret.

---

## Out-of-scope threats (v1.1+)

- **Live RAM dump on a powered-on device.** Mitigated by TPM-backed
  key storage in v1.1.
- **Implanted firmware on Toughbook BIOS or RTX GPU.** Mitigated by
  measured-boot integration in v2.0.
- **Adversarial ML attack on the LLM** (jailbreaks, prompt injection,
  model exfiltration). Mitigated by the existing Mycelium safety
  layer (`internal/security/`); not Mycelium-mesh-specific.
- **State-level cryptanalysis of AES-GCM-256.** Out of scope; FIPS
  baseline assumes AES is secure.
