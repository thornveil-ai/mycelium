# Mycelium Mycelium v1.0 — Security Architecture Brief

**Audience:** tactical deploy POC, security officer, mission planner.
**Length:** 5 pages. Read in 10 minutes.
**Companion docs:** `COMPLIANCE-NIST-800-53.md` (auditor matrix),
`THREAT-MODEL.md` (adversary analysis),
`SECURITY-STIG-LITE-CHECKLIST.md` (operational verification),
`RUGGED-DEVICE-VALIDATION.md` (hardware acceptance).

---

## What Mycelium is, in one paragraph

Mycelium is a peer-to-peer mesh that pools the AI inference compute of
every device in a SOF team. A team of 6-12 operators on Toughbooks,
ruggedized servers, and tactical phones can run an LLM that no single
device could host alone, and continue running it when SATCOM is jammed.
The mesh authenticates every peer, encrypts every byte, and dissolves
cleanly on operator gesture if a device is captured.

---

## 1. Trust model (one diagram)

```
                                Team Admin
                                    |
                                    | mints
                                    v
                            +---------------+
                            | Mesh Secret   |  (shared HMAC key)
                            | Mesh ID       |  (audience binding)
                            +-------+-------+
                                    |
                  +-----------------+-----------------+
                  | distributes (out-of-band) to     |
                  v                                  v
         +-------+--+                          +-----+----+
         | Toughbook|                          |Team Server|
         | (Edge)   |                          |(Standard) |
         +----+-----+                          +----+------+
              |                                     |
              |  invite token (signed, single-use)  |
              +-------------------------------------+
                                |
                                v
                       +--------+--------+
                       | mTLS handshake  |
                       | + cert pin TOFU |
                       +-----------------+
                                |
                                v
                       Encrypted mesh comms
                       (AES-GCM only, FIPS 140-3)
```

**Three trust anchors:**

1. **Mesh secret (HMAC).** The team admin holds it. Distributing it
   admits a device into the mesh. Rotating it evicts every device that
   has not rotated to the new secret.

2. **Cert fingerprint pin.** Each device has a unique TLS cert. The
   first time two peers shake hands, they pin each other's fingerprint
   (TOFU). A different fingerprint with the same identity is rejected
   on subsequent handshakes (active MITM detected).

3. **Invite-token JTI.** Each token has a unique JTI; using it consumes
   it. A captured token cannot be replayed by an adversary because the
   honest operator already burned the JTI.

---

## 2. Trust boundaries

```
[Operator]                            [Adversary territory]
    |                                          |
    v                                          v
+---+----+         +-----------+         +-----+-------+
| Browser|---http->| Mycelium  |--mTLS-->|Mesh Peer    |
|or app  |         | local node|         |(another team|
+--------+         |           |         | device)     |
                   +-----+-----+         +-------------+
                         |
              +----------+----------+
              v                     v
     +--------+------+      +-------+--------+
     | Local LLM     |      | Audit Chain    |
     | backend       |      | + Mesh Secret  |
     | (LM Studio /  |      | + Pin Store    |
     |  vLLM / etc.) |      | (in-process    |
     +---------------+      |  in tactical   |
                            |  mode)         |
                            +----------------+
```

**Boundary 1 (App ↔ Mycelium local node):** Loopback. Trust = host OS.
No network exposure.

**Boundary 2 (Mycelium ↔ Mesh peer):** Network. Defense:
- mTLS 1.2/1.3 (FIPS-only ciphers)
- Cert fingerprint pin (TOFU + invite-anchored)
- Bandwidth-aware compression (gzip)
- Classification floor on peer selection

**Boundary 3 (Mycelium ↔ Local backend):** Loopback. Trust = host OS +
operator-furnished backend. Mycelium runs as `LocalService` /
`mycelium` user; backend RCE does NOT yield mesh secret.

**Boundary 4 (Mycelium ↔ Disk):** File system. Defense:
- ACL/mode 0600/0700 (owner-only)
- Volatile-keys mode for tactical: nothing on disk
- HMAC-chained audit log
- `mycelium-node zeroize` for capture gesture

---

## 3. Cryptographic posture (FIPS 140-3)

| Use | Algorithm | Why this choice |
|---|---|---|
| TLS key | ECDSA P-256 | FIPS-approved, ~1KB cert (radio-friendly) |
| TLS cipher | AES-GCM (128/256) with SHA-256/384 | FIPS-approved, AEAD |
| TLS KEX | ECDHE-P256/P384 | Forward secrecy, FIPS-approved |
| Invite signature | HMAC-SHA256 | FIPS-approved, compact, no PKI |
| Audit chain | HMAC-SHA256 | Same primitive, tamper-evident |
| Cert fingerprint | SHA-256 (hex) | Stable across implementations |
| CSPRNG | crypto/rand (kernel) | OS-supplied, NIST SP 800-90A |

**Excluded from FIPS builds:**
ChaCha20-Poly1305, Curve25519/X25519, Ed25519 as a primitive (we use
HMAC-SHA256 instead for invite signing), RC4, 3DES, CBC modes.

**Verification:** `internal/security/fips_enforcement_test.go` ensures
the cipher allowlist matches FIPS requirements at build time. STIG-lite
check confirms `LsaFipsAlgorithmPolicy=1` (Windows) or
`/proc/sys/crypto/fips_enabled=1` (Linux) at runtime.

---

## 4. Operational modes

### Standard mode (lab / training / non-tactical)
- mDNS discovery on
- DHT bootstrap on
- NAT discovery on
- TLS persisted to disk (ACL-protected)
- Mesh secret persisted to disk (mode 0400, owner-only)
- Invite gate optional (defaults open in v1.0 for backwards-compat)
- Audit log persisted

### Tactical mode (`--tactical`)
- mDNS **off** (no EM signature)
- DHT **off** (no internet dependency)
- NAT **off** (no public-IP probe)
- Volatile keys **on by default** (nothing on disk, fresh fingerprint
  per restart)
- Mesh secret **wipeable** via `EnsureSecretFromMemory(volatile=true)`
- Invite gate **always on**
- Static peer manifest required (`PeerManifestPath`)
- `mycelium-node zeroize` removes all on-disk artifacts in <2 seconds

The tactical mode is the **default posture** for Mycelium v1.0 deploys.
Standard mode exists for the lab + training workflow only.

---

## 5. Capture-resistance gesture

Two-step zeroize from any state:

```bash
# Step 1: stop the mesh node (cuts comms immediately).
sudo systemctl stop mycelium-node

# Step 2: wipe everything from disk.
sudo mycelium-node zeroize
```

**What gets wiped (Linux):**
- `/etc/mycelium/node-config.yaml`
- `/etc/mycelium/tls/cert.pem`, `key.pem`
- `/etc/mycelium/mesh-secret`
- `/etc/mycelium/peers.yaml`
- `/var/log/mycelium/audit.log` + `audit.log.hmac`
- `/etc/mycelium/pins.json`

**What it does internally:**
1. Wipes invite secret in process memory (in-place zero of the byte
   slice).
2. Clears the pin store and registry.
3. Random-byte-overwrites each disk file (defeats spinning-media
   recovery; SSD trim makes this best-effort, hardware destruction is
   the gold standard for highest-value targets).
4. Removes each file.

Idempotent. Fast. No-confirm by default (capture-friendly UX).

---

## 6. Supply chain

**Build:** GitHub Actions tag-driven pipeline. Reproducible build
flags (`-trimpath -buildvcs=false -buildid=`) produce byte-identical
binaries from identical source + toolchain.

**Sign:** cosign keyless via Sigstore OIDC. Every binary carries a
`.sig` (signature) + `.pem` (cert) attached to the GitHub Release.

**Inventory:** CycloneDX SBOM emitted per binary (`*.cdx.json`) lists
every Go module compiled in, with version + hash.

**Verify (operator):** `docs/VERIFY-RELEASE.md` is the field
card. Three steps: SHA-256 checksum, cosign verify-blob, optional SBOM
inspection. Air-gapped sites use a bundled Sigstore root.

**Distribute:**
- RPM for RHEL 8/9
- DEB for Ubuntu 22.04 LTS
- MSI for Win 10/11 Enterprise

All packages are also cosign-signed.

---

## 7. Logging and audit

| Destination | Linux | Windows |
|---|---|---|
| Operational log | journald + syslog | Mycelium-Operational Event Log |
| Audit chain | `/var/log/mycelium/audit.log` (HMAC-chained) | same path under `C:\ProgramData\Mycelium\` |
| Metrics | `/metrics` (Prometheus format) | same |
| SIEM forwarding | rsyslog / fluent-bit (host-level) | Windows Event Forwarding |

**Tamper-evidence:** Each audit event chains its HMAC to the previous
event's HMAC. Modifying any event breaks the chain. Verify with
`mycelium-node audit verify` at any time.

---

## 8. What's NOT in v1.0

Honest scope-cut list:

- **PIV/CAC HSM-backed auth.** v1.1. v1.0 uses invite token + mTLS.
- **Distributed MoE / model sharding across mesh.** v1.1. v1.0 is
  whole-request forwarding only.
- **Android tactical client.** v1.1. v1.0 is RHEL/Ubuntu/Windows only.
- **Auto-update.** v1.1+. v1.0 is manual update via signed release.
- **Multi-CA federation for coalition partners.** v1.1. v1.0 is
  single-CA per mesh.
- **TPM-backed key storage.** v1.1. v1.0 protects against disk
  forensics; live RAM dump on running device is out of scope.
- **IL6 / SCIF compliance.** v2.0.
- **Centralized SIEM integration.** Use host-level syslog forwarding
  in v1.0; native integration is v1.1.

---

## 9. Acceptance for v1.0 deploy

1. Operator + deploy POC have read this brief.
2. `scripts/stig-check.{sh,ps1}` clean on target hardware.
3. `docs/RUGGED-DEVICE-VALIDATION.md` matrix passes on the chosen
   platform class.
4. Three-node pilot (Day 13) including DDIL threat injection passes.
5. Verify-card (`docs/VERIFY-RELEASE.md`) followed for the
   binary install.
6. Tactical-mode bundle (`--tactical` config + peer manifest +
   sealed install bundle) reviewed by mission planner.

---

**Contact:** Jesse Morgan, Thornveil LLC. jesse@thornveil.ai.
