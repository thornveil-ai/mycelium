# tactical Toughbook Validation Matrix

Mycelium v1.0 targets ruggedized SOF tactical hardware: Panasonic
Toughbook 55/40, Getac B360, Zebra L10, plus the team-server class
(Crystal Group / GMS rugged servers with RTX A4000-class GPUs). This
document is the manual validation matrix for those targets.

For the Mycelium v1.0 sprint we validate on **BOOK-QKTI9H07U5**
(Tailscale `100.90.15.26`) as the Toughbook-class proxy: Win 10/11
Enterprise, ~8GB GPU, similar I/O profile.

## Target hardware classes

| Class | Example | OS | GPU/UMA | Mycelium tier |
|---|---|---|---|---|
| Operator portable | Panasonic Toughbook 55, Getac B360 | Win 10/11 Ent | RTX A2000 (8GB) | Edge |
| Operator portable, big | Toughbook 40 (i7) | Win 11 Ent | RTX A4000 (16GB) | Standard |
| Team server | Crystal Group RS363, GMS X9-Spider | RHEL 9 / Ubuntu 22.04 | RTX A4000 (16GB) - A6000 (48GB) | Standard / Power |
| Phone | Samsung S24 Tactical Edition | Android 14+ | 12GB UMA | Edge (v1.1) |
| Headless sensor | NUC-class edge box | Ubuntu 22.04 | None / iGPU | Micro |

## Pre-deploy validation (every new hardware class)

Run on actual hardware in approximate field conditions (battery, on
LTE/Wi-Fi if applicable). Each row produces a pass/fail.

### Boot + install

| # | Check | Expected | Notes |
|---|---|---|---|
| 1 | MSI install completes without errors | exit 0, service registered | Run as Admin |
| 2 | `mycelium-node init` detects GPU + RAM correctly | tier matches table above | Compare to vendor spec |
| 3 | `mycelium-node init` writes config in <5 sec | `node-config.yaml` exists | Cold start measure |
| 4 | First start generates TLS cert + persists (or volatile in `--tactical`) | cert.pem exists OR is in-memory | Inspect `C:\ProgramData\Mycelium\tls\` |
| 5 | DoD banner displays on first start | banner output to console + Event Log | AC-8 |
| 6 | Service auto-starts on boot | `Get-Service MyceliumNode` -> Running after reboot | |

### Hardening (STIG-lite)

| # | Check | Expected | Notes |
|---|---|---|---|
| 7 | `pwsh stig-check.ps1` returns exit 0 | all controls pass | Day 9 deliverable |
| 8 | Config dir ACL: SYSTEM + Admin only | no Users/Everyone/Authenticated | Verify with `Get-Acl` |
| 9 | Service runs as LocalService (not LocalSystem) | `Get-CimInstance Win32_Service` shows `StartName=NT AUTHORITY\LocalService` | AC-6 least priv |
| 10 | Windows FIPS policy enabled | `LsaFipsAlgorithmPolicy=1` | SC-13 |
| 11 | Windows Defender realtime monitoring enabled | `(Get-MpPreference).DisableRealtimeMonitoring` = $false | SI-3 |
| 12 | Firewall rule scoped to Domain+Private only | not on Public profile | Reduce attack surface in coffee shops |

### Performance + bandwidth

| # | Check | Expected | Notes |
|---|---|---|---|
| 13 | Cold-boot to ready: <30 sec on Toughbook 55 | Time `mycelium-node start` to first `/mesh/status` 200 | |
| 14 | Inference forward latency over LAN: <100ms TTFB | Two-node mesh on local subnet | Day 13 pilot |
| 15 | Inference forward latency over throttled link (`tc` SATCOM-class): <2 sec TTFB | Day 10 deliverable simulation | |
| 16 | RAM at idle: <100MB RSS | Task Manager / `Get-Process MyceliumNode` | |
| 17 | RAM under 1 concurrent inference: <250MB RSS | | |
| 18 | Battery impact: <3% per hour idle | Toughbook battery report after 2hr idle session | |

### Tactical mode (`--tactical`)

| # | Check | Expected | Notes |
|---|---|---|---|
| 19 | `--tactical` start succeeds | service running, mDNS not advertising | `tcpdump -i any 'udp port 5353'` should be quiet |
| 20 | NAT discovery skipped | log line: "NAT discovery disabled (tactical posture)" | |
| 21 | Volatile keys: cert NOT on disk | `Test-Path $configDir\tls\cert.pem` returns False | Day 7 |
| 22 | Cert fingerprint changes after restart in volatile mode | Compare `mycelium-node status` cert FP across restarts | Day 7 |
| 23 | `mycelium-node zeroize` removes all artifacts | Config dir empty after | Day 7 |
| 24 | Zeroize completes in <2 seconds | Time the call | Capture-friendly UX |

### Mesh interop on rugged hardware

| # | Check | Expected | Notes |
|---|---|---|---|
| 25 | Toughbook + RHEL team server pair via TLS + invite token | `/mesh/peers` lists each | |
| 26 | Inference forwarded Toughbook -> team server | SSE stream returns; `[DONE]` token observed | |
| 27 | Mesh survives Toughbook unplug + replug network | Reconnects within 30 sec | LTE failover scenario |
| 28 | Mesh survives team server restart | Toughbook re-discovers within next health cycle | |

### Failure modes

| # | Check | Expected | Notes |
|---|---|---|---|
| 29 | SATCOM uplink killed mid-inference | request fails fast (< 6 sec) with diagnostic body | Day 13 threat injection |
| 30 | Replayed invite token rejected | 401, "replay" in body | Day 3 |
| 31 | Tampered cert presented (different fingerprint) | TLS handshake fails | Day 4-5 |
| 32 | Backend (LM Studio etc.) crash mid-stream | request returns partial then error; service continues | |
| 33 | Disk fill (no space for audit log) | service degrades gracefully, alerts via journald/Event Log | |

## Recording results

For each new hardware class, record the matrix as:
`docs/validation/<hostname>-<date>.md` with one of: PASS, FAIL, N/A,
DEFERRED for each row, plus screenshots / event log excerpts for
failures.

## Acceptance for Mycelium v1.0 handoff

- BOOK-QKTI9H07U5 (Toughbook proxy): all 33 rows PASS or DEFERRED with
  justification.
- One real-Toughbook validation IF available before 2026-05-19.
- Team-server validation on RigRun (`100.109.172.64`).

## Out of scope for v1.0

- Samsung S24 Tactical Edition validation (Android client is v1.1).
- True Crystal Group / GMS rugged server validation (those units don't
  exist in our lab; deferred to operator-furnished pilot).
- BIOS-level + TPM measurements (v1.1 with TPM-backed key storage).
