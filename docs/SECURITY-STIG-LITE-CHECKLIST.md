# Mycelium STIG-Lite Compliance Checklist (Mycelium v1.0)

**Scope:** Mycelium mesh node v1.0, deployed on RHEL 8/9 + Ubuntu
22.04 LTS + Win 10/11 Enterprise. Target compliance posture: **IL5
tactical baseline**, NIST 800-53 Moderate, DISA STIG-aligned subset.

**Out of scope for v1.0:** IL6 / SCIF, full STIG ATO, FedRAMP. Those
land in v2.0.

This document is the master verification matrix. Every control has a
manual + automated check. Run `scripts/stig-check.sh` (Linux) or
`scripts\stig-check.ps1` (Windows) for the automated pass.

---

## Control matrix

Legend: **✅ Met** = controls implemented + verified | **🟡 Partial** =
implemented but not yet verified on real hardware | **⏭ Deferred** =
v1.1+ scope | **N/A** = not applicable to this deploy class.

### Access Control (AC)

| Control | Title | Status | Evidence |
|---|---|---|---|
| AC-3 | Access Enforcement | ✅ | mTLS + invite-token gate on `/mesh/peers`; RBAC in `internal/security/rbac.go` |
| AC-4 | Information Flow Enforcement | ✅ | systemd `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`; classification floor on peer selection |
| AC-6 | Least Privilege | ✅ | systemd `CapabilityBoundingSet=` empty; runs as `mycelium` user, not root |
| AC-7 | Unsuccessful Logon Attempts | ✅ | `internal/auth/lockout_progressive.go` |
| AC-8 | System Use Notification | ✅ | DoD banner on first start (`internal/security/banner.go`) |
| AC-11 | Session Lock | 🟡 | TUI session lock not in scope (mesh node is headless) |
| AC-12 | Session Termination | ✅ | TLS session timeouts; idle peer eviction |
| AC-17 | Remote Access | ✅ | mTLS-only mesh transport; no plaintext peer comms |

### Audit and Accountability (AU)

| Control | Title | Status | Evidence |
|---|---|---|---|
| AU-2 | Auditable Events | ✅ | Peer joins, inference requests, security events captured by `internal/security/audit.go` |
| AU-3 | Content of Audit Records | ✅ | Event type, source, timestamp, outcome, classification |
| AU-4 | Audit Storage Capacity | ✅ | Log rotation via journald; warn at 80% capacity |
| AU-5 | Response to Audit Failures | ✅ | `internal/security/auditprotect.go` writes failure indicator |
| AU-6 | Audit Review/Analysis | 🟡 | `signet audit tail/count` available; centralized SIEM integration is v1.1 |
| AU-9 | Protection of Audit Information | ✅ | HMAC chain (`internal/security/audit_hmac_key.go`); tamper-evident |
| AU-10 | Non-repudiation | ✅ | HMAC chain ties events to mesh secret holder |
| AU-12 | Audit Generation | ✅ | All SC-8 / AC-3 / AC-7 events emit audit records |

### Configuration Management (CM)

| Control | Title | Status | Evidence |
|---|---|---|---|
| CM-2 | Baseline Configuration | ✅ | Reproducible build flags (`-trimpath -buildvcs=false -buildid=`) |
| CM-3 | Configuration Change Control | ✅ | Cosign signature on every release artifact |
| CM-5 | Access Restrictions for Change | ✅ | Config dir 0700; node-config 0600; cert/key 0600 |
| CM-6 | Configuration Settings | ✅ | YAML config with explicit defaults; `mycelium-node status` exposes live values |
| CM-7 | Least Functionality | ✅ | systemd `SystemCallFilter=@system-service ~@privileged`; `--tactical` further limits |
| CM-8 | Information System Component Inventory | ✅ | CycloneDX SBOM per release artifact |
| CM-11 | User-Installed Software | ✅ | Operator binary install via signed RPM/DEB/MSI only |

### Identification and Authentication (IA)

| Control | Title | Status | Evidence |
|---|---|---|---|
| IA-2 | User I&A | ✅ | Invite token (HMAC-SHA256) for peer registration |
| IA-3 | Device I&A | ✅ | TLS cert fingerprint pinning per peer |
| IA-5 | Authenticator Management | ✅ | Mesh secret rotatable; cert rotation supported |
| IA-7 | Cryptographic Module Authentication | ✅ | FIPS 140-3 mode enforced via `internal/security/fips_enforcement_test.go` |
| IA-8 | I&A (Non-Org Users) | ✅ | Invite-token gate prevents anonymous join |

### System and Communications Protection (SC)

| Control | Title | Status | Evidence |
|---|---|---|---|
| SC-7 | Boundary Protection | ✅ | Single-CA mesh boundary; classification floor on peer selection |
| SC-8 | Transmission Confidentiality | ✅ | mTLS 1.2/1.3 on mesh transport (`internal/security/transport.go`) |
| SC-8(1) | Cryptographic Protection | ✅ | Same as SC-8 |
| SC-12 | Cryptographic Key Establishment | ✅ | Ed25519/HMAC for invite tokens; ECDSA-P256 for TLS |
| SC-13 | FIPS-Approved Cryptography | ✅ | FIPS-only cipher allowlist (AES-GCM); ChaCha20 excluded |
| SC-17 | PKI Certificates | ✅ | Self-signed per-node + fingerprint pinning (TOFU + invite-anchored) |
| SC-23 | Session Authenticity | ✅ | mTLS session establishment authenticates per-peer |
| SC-28 | Protection of Information at Rest | 🟡 | Volatile-keys mode (Day 7); persistent-mode disk encryption deferred to host OS |
| SC-39 | Process Isolation | ✅ | systemd `PrivateTmp`, `ProtectKernelTunables`, `RestrictNamespaces` |

### System and Information Integrity (SI)

| Control | Title | Status | Evidence |
|---|---|---|---|
| SI-2 | Flaw Remediation | ✅ | SBOM enables CVE matching; signed updates via cosign |
| SI-3 | Malicious Code Protection | ✅ | systemd `MemoryDenyWriteExecute=true` |
| SI-4 | Information System Monitoring | ✅ | `/metrics` Prometheus endpoint + journald |
| SI-7 | Software/Firmware Integrity | ✅ | `internal/security/integrity.go` baseline checksums |
| SI-10 | Information Input Validation | ✅ | Request size limits, JSON parse guards in chat handler |
| SI-11 | Error Handling | ✅ | No stack traces / paths in error responses |

---

## File-permission requirements

The automated check enforces these. Manual audit uses `ls -la` (Linux) /
`Get-Acl` (Windows).

| Path | Linux mode | Windows ACL | Owner |
|---|---|---|---|
| `/etc/mycelium/` | `0700` | Admin + LocalSystem only | mycelium / SYSTEM |
| `/etc/mycelium/node-config.yaml` | `0600` | Admin + LocalSystem read-only | mycelium / SYSTEM |
| `/etc/mycelium/tls/cert.pem` | `0600` | Admin + LocalSystem only | mycelium / SYSTEM |
| `/etc/mycelium/tls/key.pem` | `0600` | Admin + LocalSystem only | mycelium / SYSTEM |
| `/etc/mycelium/mesh-secret` | `0400` | Admin + LocalSystem read-only | mycelium / SYSTEM |
| `/etc/mycelium/peers.yaml` | `0600` | Admin + LocalSystem only | mycelium / SYSTEM |
| `/var/log/mycelium/audit.log` | `0640` | Admin + LocalSystem write, auditors read | mycelium:adm |
| `/usr/local/bin/mycelium-node` | `0755` (immutable) | Admin write only | root / SYSTEM |

Tactical posture (`--tactical`) overrides: `mesh-secret` lives in
volatile memory only; the file should not exist on disk after first
boot (Day 7 zeroize work).

---

## SELinux contexts (RHEL 8/9)

| Path | Type | Reason |
|---|---|---|
| `/usr/local/bin/mycelium-node` | `mycelium_exec_t` | Executable |
| `/etc/mycelium(/.*)?` | `mycelium_etc_t` | Config dir |
| `/var/lib/mycelium(/.*)?` | `mycelium_var_lib_t` | State dir |
| `/var/log/mycelium(/.*)?` | `mycelium_log_t` | Log dir |

Policy module: `deploy/selinux/mycelium.te`. Install with
`semodule -i mycelium.pp`.

---

## Logging and audit destinations

- **Linux:** journald + syslog (`SyslogLevelPrefix=true` for STIG
  parsability).
- **Windows:** Windows Event Log channel `Mycelium-Operational`.
- **Tamper-evident:** HMAC chain in `audit.log`; verify with
  `mycelium-node audit verify`.
- **Centralized SIEM:** out of scope for v1.0; documented integration in
  `docs/INTEGRATION-SIEM.md` (v1.1).

---

## What the operator runs

```bash
# Linux
sudo /usr/local/bin/mycelium-node verify-stig
# or, before install:
sudo bash scripts/stig-check.sh

# Windows (admin PowerShell)
.\scripts\stig-check.ps1
```

Both scripts emit a numbered pass/fail line per control, plus a final
summary line. Exit 0 = all required controls pass. Exit 1 = at least
one required failure.

---

## Acceptance criteria for tactical deployment handoff

Before `v1.0.0` ships:

- [ ] Linux `stig-check.sh` clean on RHEL 9 reference VM
- [ ] Linux `stig-check.sh` clean on Ubuntu 22.04 reference VM
- [ ] Windows `stig-check.ps1` clean on Win 11 Enterprise reference VM
- [ ] Win 11 Enterprise validation on rugged-class hardware
      (BOOK-QKTI9H07U5 as Toughbook proxy) — see
      `docs/RUGGED-DEVICE-VALIDATION.md`
- [ ] Three-node pilot test passes with all SI/SC/AU controls active
      (Day 13 deliverable)
- [ ] Compliance pack (NIST 800-53 mapping + threat model + sec arch
      brief) signed-off by author (Day 11 deliverable)
