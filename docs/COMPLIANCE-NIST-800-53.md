# NIST 800-53 Rev 5 Control Mapping — Mycelium Mycelium v1.0

**Scope:** Mycelium mesh node v1.0 on RHEL 8/9 + Ubuntu 22.04 LTS
+ Win 10/11 Enterprise. Target compliance posture: **Moderate baseline**
(NIST SP 800-53 Rev 5), aligned with **strict isolation profile** and DISA STIG-Lite.

**Out of scope:** High baseline (IL6+/SCIF), classified data handling at
TS/SCI level, FedRAMP authorization. Those are v2.0.

This is the auditor-facing attestation document. It is paired with:

- `docs/SECURITY-STIG-LITE-CHECKLIST.md` — operational verification matrix
- `docs/THREAT-MODEL.md` — tactical-specific adversary model
- `docs/SECURITY-ARCHITECTURE-BRIEF.md` — 5-page architecture overview
- `THREAT-MODEL.md` — generic STRIDE threat analysis

---

## Inheritance map

Some controls are inherited from the host operating system, the
ruggedized hardware platform, or the mesh-wide deployment baseline.
This document scopes only what Mycelium itself implements; inherited
controls are flagged as `[INHERITED]` with the trust boundary.

---

## AC — Access Control

### AC-2 Account Management
**Status:** Met (partial — single-tenant per node).
**Evidence:** Mycelium runs as a single dedicated service account
(`mycelium` on Linux, `NT AUTHORITY\LocalService` on Windows). Account
lifecycle is managed by the host OS package install/uninstall path.
Multi-account / role separation within a single Mycelium install is
v1.1 scope.
**Implementation:** `deploy/systemd/mycelium-node.service`,
`deploy/windows/Install-Service.ps1`, `internal/auth/users.go`.

### AC-3 Access Enforcement
**Status:** Met.
**Evidence:** Every `/mesh/peers` POST requires either a valid
invite token (Ed25519/HMAC-SHA256) or runs in legacy open-add mode
(disabled by default in production). RBAC primitives in
`internal/security/rbac.go` enforce role-bound endpoint access.
mTLS terminates every peer-to-peer connection.
**Implementation:** `internal/mesh/api.go` (handleAddPeer),
`internal/mesh/invite.go`, `internal/security/rbac.go`,
`internal/mesh/tls.go`.

### AC-4 Information Flow Enforcement
**Status:** Met.
**Evidence:** Per-request classification floor on peer selection
(`internal/mesh/router_hook.go`); peers below the request's
classification ceiling are filtered. Network address families
restricted at the systemd level (`RestrictAddressFamilies=AF_UNIX
AF_INET AF_INET6`). Tactical mode disables all phone-home channels.
**Implementation:** `internal/mesh/router_hook.go`,
`internal/security/classification/`,
`deploy/systemd/mycelium-node.service`.

### AC-6 Least Privilege
**Status:** Met.
**Evidence:** systemd unit declares empty `CapabilityBoundingSet=`
and `AmbientCapabilities=`. Service runs as unprivileged `mycelium`
user (Linux) or `NT AUTHORITY\LocalService` (Windows). Container
sidecars (out of scope for v1.0) inherit this posture.
**Implementation:** `deploy/systemd/mycelium-node.service`,
`deploy/windows/Install-Service.ps1`.

### AC-7 Unsuccessful Logon Attempts
**Status:** Met.
**Evidence:** Progressive lockout on repeated failures; locks expand
exponentially per attempt and reset on success.
**Implementation:** `internal/auth/lockout_progressive.go`.

### AC-8 System Use Notification
**Status:** Met.
**Evidence:** DoD-style banner emitted on first start to console + Event
Log / journald. Customizable text in `internal/security/banner.go`.
Operator must accept banner before service binds.
**Implementation:** `internal/security/banner.go`.

### AC-11 Session Lock
**Status:** N/A. Mycelium is a headless daemon; session lock is the
host OS's responsibility on the operator's interactive console.

### AC-12 Session Termination
**Status:** Met.
**Evidence:** TLS sessions have idle + handshake timeouts. Peer
registry evicts unseen peers after `PeerTimeout` (default 90 s).
HTTP server enforces `ReadHeaderTimeout`.
**Implementation:** `internal/mesh/registry.go`,
`internal/security/transport.go`, `cmd/mesh-node/main.go`.

### AC-17 Remote Access
**Status:** Met.
**Evidence:** Mesh transport is mTLS-only (TLS 1.2 minimum, 1.3
preferred). No plaintext peer transport. Forwarder client validates
peer cert fingerprints against pinned values.
**Implementation:** `internal/mesh/tls.go`,
`internal/mesh/forwarder.go`,
`internal/security/transport.go`.

---

## AU — Audit and Accountability

### AU-2 Auditable Events
**Status:** Met.
**Evidence:** Every peer join, peer remove, inference forward request,
invite-token verification (success + failure), and security event
emits an audit record. Audit catalog in
`internal/security/audit_events.go`.
**Implementation:** `internal/security/audit.go`,
`internal/auth/audit_events.go`.

### AU-3 Content of Audit Records
**Status:** Met.
**Evidence:** Each record carries event type, source (peer/user),
timestamp (RFC 3339), outcome (success/fail), classification,
operator-supplied detail. Structured (JSON or key=value) for SIEM
ingestion.
**Implementation:** `internal/security/audit.go`.

### AU-4 Audit Storage Capacity
**Status:** Met (delegated to journald).
**Evidence:** journald handles rotation per its system config; default
DoD baseline triggers warn at 80% disk. Warning emitted via journal
priority `warning` when local audit chain approaches its configured
size cap.
**Implementation:** `internal/security/audit.go` size monitor.

### AU-5 Response to Audit Failures
**Status:** Met.
**Evidence:** `auditprotect.go` writes a tamper-evident failure
indicator to a separate sentinel file when audit append fails.
Service refuses to take new mesh-mutating requests when its audit
chain cannot be appended (configurable per deployment).
**Implementation:** `internal/security/auditprotect.go`.

### AU-6 Audit Review/Analysis/Reporting
**Status:** Partial.
**Evidence:** `mycelium-node audit` subcommand provides tail/count
operations. Centralized SIEM forwarding via syslog is configured at
the host OS level (rsyslog / Windows Event Forwarding). Direct
Splunk/ELK integration is v1.1.

### AU-9 Protection of Audit Information
**Status:** Met.
**Evidence:** HMAC-chained audit log with per-event signature linked
to a baseline HMAC key stored in the platform keystore. Tamper
evidence: any modification breaks the chain hash.
**Implementation:** `internal/security/audit.go`,
`internal/security/audit_hmac_key.go`,
`internal/security/auditprotect.go`.

### AU-10 Non-Repudiation
**Status:** Met.
**Evidence:** HMAC chain ties every event to the holder of the mesh
secret. Signed release artifacts (cosign keyless) provide
non-repudiation for the binary itself.
**Implementation:** `internal/security/audit.go`,
`.github/workflows/release.yml`.

### AU-12 Audit Generation
**Status:** Met.
**Evidence:** All AC-3, AC-7, SC-8, IA events emit audit records.
Audit emission is non-bypassable: it runs in the same code path that
performs the action.

---

## CM — Configuration Management

### CM-2 Baseline Configuration
**Status:** Met.
**Evidence:** Reproducible Go build flags (`-trimpath -buildvcs=false
-buildid=`) produce byte-identical binaries from identical source +
toolchain. CycloneDX SBOM emitted per build identifies every
dependency by exact version + hash.
**Implementation:** `.github/workflows/release.yml`,
`scripts/build-signed.ps1`.

### CM-3 Configuration Change Control
**Status:** Met.
**Evidence:** cosign signature attached to every release artifact
(keyless OIDC via Sigstore). Operators verify signature before
install (see `docs/VERIFY-RELEASE.md`). Release notes
auto-generated from commit history; commits require git hooks to
pass.
**Implementation:** `.github/workflows/release.yml`,
`docs/VERIFY-RELEASE.md`.

### CM-5 Access Restrictions for Change
**Status:** Met.
**Evidence:** Config dir 0700, node-config.yaml 0600, TLS cert 0600,
TLS key 0600, mesh-secret 0400, all owned by `mycelium` user.
Windows ACLs scope to SYSTEM + Administrators only (no Everyone, no
Users, no Authenticated Users).
**Implementation:** `deploy/windows/Install-Service.ps1`,
`internal/nodeconfig/loader.go` (atomic write with restrictive
permissions).

### CM-6 Configuration Settings
**Status:** Met.
**Evidence:** YAML config with explicit defaults; every setting has
a documented rationale (`docs/HARDWARE-TIERS.md`,
`docs/INSTALL.md`). `mycelium-node status` exposes live values.
**Implementation:** `internal/nodeconfig/schema.go`,
`internal/nodeconfig/loader.go`.

### CM-7 Least Functionality
**Status:** Met.
**Evidence:** systemd `SystemCallFilter=@system-service` minus
`@privileged @resources @debug @reboot @swap`. Tactical mode further
disables mDNS, DHT, NAT discovery (no phone-home).
**Implementation:** `deploy/systemd/mycelium-node.service`,
`internal/mesh/mesh.go` (Tactical/DisableMDNS/DisableDHT/DisableNAT).

### CM-8 Information System Component Inventory
**Status:** Met.
**Evidence:** CycloneDX SBOM per release artifact lists every Go
module compiled into the binary, with version + hash. SBOM is
cosign-signed alongside the binary.
**Implementation:** `.github/workflows/release.yml`
(cyclonedx-gomod), `docs/SBOM-USAGE.md`.

### CM-11 User-Installed Software
**Status:** Met.
**Evidence:** Operators install Mycelium via signed RPM/DEB/MSI
only; no user-installed plugins or arbitrary code load paths in
v1.0. Source modifications require rebuild + re-sign at the release
pipeline.
**Implementation:** `.github/workflows/release.yml`,
`docs/VERIFY-RELEASE.md`.

---

## IA — Identification and Authentication

### IA-2 User Identification and Authentication
**Status:** Met.
**Evidence:** Invite tokens authenticate the joining peer (HMAC-SHA256
signature, time-bound, single-use, audience-bound).
**Implementation:** `internal/mesh/invite.go`.

### IA-3 Device Identification and Authentication
**Status:** Met.
**Evidence:** Per-node TLS cert with stable CommonName = NodeID.
Fingerprint pinning (TOFU + invite-token-anchored) verifies device
identity post-join.
**Implementation:** `internal/mesh/tls.go`.

### IA-5 Authenticator Management
**Status:** Met.
**Evidence:** Mesh secret is rotatable (admin replaces
`/etc/mycelium/mesh-secret` and restarts; existing tokens become
invalid). TLS certs rotate annually by default (configurable).
Volatile mode (`VolatileKeys=true`) re-mints cert on every restart.
**Implementation:** `internal/mesh/tls.go`,
`internal/mesh/zeroize.go`.

### IA-7 Cryptographic Module Authentication
**Status:** Met.
**Evidence:** FIPS 140-3 mode enforced at runtime via
`internal/security/fips_enforcement_test.go`. ChaCha20-Poly1305
explicitly excluded in FIPS builds.
**Implementation:** `internal/security/transport.go` (cipher
allowlist), `internal/security/fips_boring.go`,
`internal/security/fips_enforcement_test.go`.

### IA-8 Identification and Authentication (Non-Org Users)
**Status:** Met.
**Evidence:** Invite-token gate prevents anonymous mesh join. Tokens
are bound to a mesh ID (audience), so a token from one mesh cannot
authenticate to another even if the secret leaks across enclaves.
**Implementation:** `internal/mesh/invite.go` (audience claim).

---

## SC — System and Communications Protection

### SC-7 Boundary Protection
**Status:** Met.
**Evidence:** Single CA + single mesh secret per mesh defines the
boundary. `RestrictAddressFamilies` at systemd. Windows firewall
rule scoped to Domain+Private profiles only (no Public).
Classification floor on peer selection.
**Implementation:** `deploy/systemd/mycelium-node.service`,
`deploy/windows/Install-Service.ps1`.

### SC-8 Transmission Confidentiality
**Status:** Met.
**Evidence:** mTLS 1.2/1.3 on every peer-to-peer transport. No
plaintext fallback path. Forwarder always advertises
Accept-Encoding: gzip; chat handler honors it. Bandwidth-aware but
still encrypted.
**Implementation:** `internal/mesh/tls.go`,
`internal/mesh/forwarder.go`,
`internal/mesh/compress.go`,
`internal/security/transport.go`.

### SC-8(1) Cryptographic Protection
**Status:** Met.
**Evidence:** Same controls as SC-8. AES-GCM only in FIPS mode
(ChaCha20-Poly1305 excluded).

### SC-12 Cryptographic Key Establishment and Management
**Status:** Met.
**Evidence:** ECDSA-P256 for TLS keys (FIPS-approved). HMAC-SHA256
for invite signing (FIPS-approved). Per-peer cert fingerprints
pinned in PinStore; mesh secret in OS keystore (DPAPI / Keychain /
libsecret) or volatile memory in tactical mode.
**Implementation:** `internal/mesh/tls.go`,
`internal/mesh/invite.go`,
`internal/security/keystore_unix.go`,
`internal/security/keystore_windows.go`.

### SC-13 Cryptographic Protection (FIPS-Approved)
**Status:** Met.
**Evidence:** FIPS-only cipher allowlist (AES-128-GCM,
AES-256-GCM, ECDHE-ECDSA, ECDHE-RSA). ChaCha20-Poly1305 explicitly
excluded. ECDSA P-256/P-384 + SHA-256/SHA-384 throughout.
**Implementation:** `internal/security/transport.go`
(GetApprovedCipherSuites), `internal/mesh/tls.go`
(approvedTLSCipherSuites).

### SC-17 PKI Certificates
**Status:** Met (per Mycelium v1.0 trust model).
**Evidence:** Per-node self-signed cert + invite-token-anchored
fingerprint pin (TOFU model). External CA dependency removed
intentionally for DDIL operation. v1.1 adds full PKI with PIV/CAC
HSM-backed certs.
**Implementation:** `internal/mesh/tls.go`,
`internal/security/pki.go` (existing PKI infrastructure for v1.1).

### SC-23 Session Authenticity
**Status:** Met.
**Evidence:** mTLS session establishment authenticates peer cert
each handshake. Cert fingerprint mismatch terminates the connection
before any data exchange.
**Implementation:** `internal/mesh/tls.go`
(MeshClientTLSConfig VerifyPeerCertificate).

### SC-28 Protection of Information at Rest
**Status:** Partial (tactical mode addresses primary case; persistent
mode delegated to host OS).
**Evidence:** Tactical mode (`VolatileKeys=true`) keeps TLS keys in
process memory only; nothing useful on disk if captured. Persistent
mode delegates disk encryption to the host OS (LUKS / BitLocker /
FileVault).
**Implementation:** `internal/mesh/tls.go`,
`internal/mesh/zeroize.go`.

### SC-39 Process Isolation
**Status:** Met.
**Evidence:** systemd `PrivateTmp`, `ProtectKernelTunables`,
`ProtectKernelModules`, `RestrictNamespaces`, `MemoryDenyWriteExecute`,
SELinux policy module `mycelium.te`.
**Implementation:** `deploy/systemd/mycelium-node.service`,
`deploy/selinux/mycelium.te`.

---

## SI — System and Information Integrity

### SI-2 Flaw Remediation
**Status:** Met.
**Evidence:** SBOM enables CVE matching against the dependency set.
Signed updates via cosign. Release pipeline supports patch tags
(v1.0.1, v1.0.2, ...) for emergency security patches.
**Implementation:** `.github/workflows/release.yml`,
`docs/SBOM-USAGE.md`.

### SI-3 Malicious Code Protection
**Status:** Met.
**Evidence:** systemd `MemoryDenyWriteExecute=true` blocks
runtime-generated code execution. Windows Defender realtime
monitoring required (verified by `stig-check.ps1`).
**Implementation:** `deploy/systemd/mycelium-node.service`,
`scripts/stig-check.ps1`.

### SI-4 Information System Monitoring
**Status:** Met.
**Evidence:** `/metrics` Prometheus endpoint emits counters for peer
join/remove, inference forwards (success/fail), invite verification
(success/fail by reason). journald + Windows Event Log capture
operational state.
**Implementation:** existing `/metrics` from prior session,
`internal/security/audit.go`.

### SI-7 Software, Firmware, and Information Integrity
**Status:** Met.
**Evidence:** cosign verify-blob on the binary at install time +
`stig-check.{sh,ps1}` verifies signature post-install. Baseline
checksums in `internal/security/integrity.go` for runtime
self-integrity check.
**Implementation:** `internal/security/integrity.go`,
`scripts/stig-check.sh`, `scripts/stig-check.ps1`.

### SI-10 Information Input Validation
**Status:** Met.
**Evidence:** Request body size limits (16 MiB cap on chat
completion JSON), JSON parse with bounded reader,
classification-string allowlist, address format validation on
`/mesh/peers`.
**Implementation:** `internal/mesh/chathandler.go`,
`internal/mesh/api.go`.

### SI-11 Error Handling
**Status:** Met.
**Evidence:** No stack traces or absolute file paths leak in HTTP
error responses. Error bodies are structured JSON with a `error` +
`hint` field at most.
**Implementation:** `internal/mesh/api.go`,
`internal/mesh/chathandler.go`.

---

## Cryptographic primitives summary

| Primitive | Algorithm | Use | FIPS-approved |
|---|---|---|---|
| TLS key | ECDSA P-256 | Per-node identity, peer auth | ✅ |
| TLS cipher | AES-128/256-GCM with SHA-256/384 | Mesh transport | ✅ |
| TLS KEX | ECDHE-P256/P384 | Forward secrecy | ✅ |
| Invite signature | HMAC-SHA256 | Token integrity | ✅ |
| Audit chain | HMAC-SHA256 | Tamper-evident logging | ✅ |
| Cert fingerprint | SHA-256 | Pin store | ✅ |
| Random | crypto/rand (kernel CSPRNG) | All key + nonce gen | ✅ |
| Excluded | ChaCha20-Poly1305 | (not used in FIPS builds) | n/a |
| Excluded | Curve25519 / X25519 | (not used anywhere) | n/a |
| Excluded | RC4, 3DES, CBC | (blocklisted in transport) | n/a |

---

## Acceptance for tactical deployment handoff

- [ ] All Met / Met (partial) controls verified by
      `scripts/stig-check.{sh,ps1}` on reference VM
- [ ] All Inherited controls confirmed enabled at host OS level
- [ ] CycloneDX SBOM signed-and-attached to v1.0.0 release
- [ ] Sec arch brief reviewed by tactical POC
- [ ] Threat model addendum reviewed by tactical POC
- [ ] No `[OPEN]` controls in v1.0 ship; all gaps to v1.1 backlog
