# Mycelium Field Runbook — Mycelium v1.0

For: Team Sergeants, Team Leaders, S6.
Read time: 20 minutes.
Carry as: laminated card or PDF on tactical phone.

---

## What this thing does (one paragraph)

Mycelium pools your team's AI compute into a single brain. Six
operators with Toughbooks plus one ruggedized server in the truck =
one team-wide AI you can ask questions, translate documents, analyze
captured drone footage. No SATCOM uplink needed once installed. If
SATCOM drops, the team brain keeps working. If a Toughbook dies, the
team brain keeps working on the others. If a device gets captured,
one command erases everything that could compromise the team.

That's it. That's the whole thing.

---

## What you need before deploy

| Item | Where it comes from |
|---|---|
| Signed installer (RPM, DEB, or MSI) | Authoritative download page; verify signature with provided card |
| Team mesh secret (32 random bytes) | Team admin / S6 generates one; you carry it on a USB or in your password manager |
| Team peer manifest (`peers.yaml`) | Team admin builds it from your team's installed devices; lists each device's IP + cert fingerprint |
| Local LLM backend installed | LM Studio, llama-server, vLLM, or Ollama already running on each device |
| Time | 10 minutes per device, not counting LLM download |

If any of those four are missing, **STOP**. Get them before continuing.

---

## Quick install (every device)

This is the same on every team device. Do it once per device.

### Linux (RHEL or Ubuntu)
```bash
# 1. Install the signed package.
sudo dnf install ./mycelium-node-1.0.0-tactical.x86_64.rpm   # RHEL
# or:
sudo dpkg -i ./mycelium-node_1.0.0-tactical_amd64.deb        # Ubuntu

# 2. Verify the binary signature.
cosign verify-blob --certificate /usr/local/bin/mycelium-node.pem \
  --signature /usr/local/bin/mycelium-node.sig \
  --certificate-identity-regexp='.*' \
  --certificate-oidc-issuer-regexp='.*' \
  /usr/local/bin/mycelium-node

# 3. Run the init wizard.
sudo mycelium-node init

# 4. Drop the team mesh secret in place.
sudo install -m 0400 -o mycelium -g mycelium \
  /path/to/mesh-secret /etc/mycelium/mesh-secret

# 5. Drop the peer manifest in place.
sudo install -m 0600 -o mycelium -g mycelium \
  /path/to/peers.yaml /etc/mycelium/peers.yaml

# 6. Start the service.
sudo systemctl enable --now mycelium-node
```

### Windows (Toughbook)
```powershell
# Run as Administrator:

# 1. Install + verify.
.\Mycelium-Setup-1.0.0-tactical.msi /quiet
cosign verify-blob --certificate "C:\Program Files\Mycelium\mycelium-node.exe.pem" `
  --signature "C:\Program Files\Mycelium\mycelium-node.exe.sig" `
  --certificate-identity-regexp='.*' `
  --certificate-oidc-issuer-regexp='.*' `
  "C:\Program Files\Mycelium\mycelium-node.exe"

# 2. Init.
mycelium-node.exe init

# 3. Drop mesh secret + peer manifest.
Copy-Item .\mesh-secret 'C:\ProgramData\Mycelium\mesh-secret'
Copy-Item .\peers.yaml 'C:\ProgramData\Mycelium\peers.yaml'

# 4. Install + start service (sets ACLs + firewall rules).
.\Install-Service.ps1
```

---

## Pre-flight smoke test (run BEFORE going operational)

Every device, every time you set up. Run the smoke-test script:

```bash
sudo bash /usr/local/share/mycelium/preflight.sh   # Linux
.\preflight.ps1                                      # Windows
```

You want to see:
```
[PASS] binary signature
[PASS] config dir permissions
[PASS] mesh secret loaded
[PASS] TLS cert valid
[PASS] peer manifest parsed (N peers)
[PASS] backend reachable
[PASS] mesh /health 200
Summary: 7/7 checks passed
```

If you see any **[FAIL]** lines, **DO NOT TAKE THE DEVICE INTO THE
FIELD**. Fix it or pull the device from the mission.

---

## Day-of-mission checklist

Before you step off:

- [ ] Mycelium service running on every team device (`systemctl status
      mycelium-node` / `Get-Service MyceliumNode`)
- [ ] Pre-flight smoke test passed today on every device
- [ ] At least one peer visible in the dashboard (`mycelium-node status`
      shows online_peer_count >= 1)
- [ ] Tactical mode confirmed in config (run `mycelium-node status`
      and look for `tactical: true`)
- [ ] Local LLM backend running on each device (LM Studio / llama-server
      / vLLM responding to `/health`)
- [ ] Operator knows the zeroize command + when to use it (see below)

---

## In-mission scenarios

### "SATCOM just dropped"
Nothing changes. Your team's mesh is local. AI queries continue to
work. The only thing that stops working is uplink to outside services
(reachback chat, cloud APIs, etc.). The team brain is already on
your devices.

**Test it:** Ask Mycelium any question via your normal chat tool.
Response should arrive in the usual 1-3 sec. If you get an error or
hang, see "Common errors" below.

### "I lost a teammate" (device powered off / battery dead / out of range)
The mesh degrades gracefully. Other peers detect the missing device
within 90 sec and stop forwarding to it. Your queries route to the
remaining devices. Throughput drops proportionally; capability stays
the same as long as at least one capable peer is online.

**Action:** No action required. Mycelium handles it. If the lost
device contained the team's only Power-tier (16+ GB GPU) node and
the team needs Power-tier inference, escalate to the team leader.

### "I lost a teammate to capture"
Different problem. The captured device's TLS cert is still in the
team mesh's pin list. Adversary cannot impersonate the operator
because invite tokens are single-use (already burned), and a
fresh-cert handshake from a captured device fails fingerprint pinning.
But: data the captured device collected may be on its disk.

**Action immediately:**
1. The captured operator (if able) hits zeroize before capture
   completes:
   ```bash
   sudo systemctl stop mycelium-node && sudo mycelium-node zeroize
   ```
   This wipes everything in <2 seconds.
2. The team admin rotates the mesh secret + redistributes a fresh
   peer manifest to every other team device. The captured device
   becomes invalid even if the operator failed to zeroize.
3. Any pending intel collected before capture is assumed compromised.

### "We're in a SCIF and need to disable EM emissions completely"
Mycelium tactical mode is already off-network for discovery (no mDNS
multicast, no DHT bootstrap, no NAT/STUN). Confirm by running
`mycelium-node status` and checking `tactical: true`. If you need
even more silent: stop the service and operate the device offline
with no mesh.

### "My Toughbook overheats and dies mid-mission"
Same as "I lost a teammate". Mesh continues. Device is gone.
Recover the hardware after mission; before re-deploy, re-run the
pre-flight smoke test (cert/key may need regeneration in volatile
mode).

### "We need a new device added in the field"
Hard to do tactically. Volatile-mode invite tokens are usually
pre-distributed. If genuinely necessary mid-mission:
1. Team admin generates an invite token via:
   ```bash
   mycelium-node invite --ttl 1h --audience <mesh-id>
   ```
2. Token displays as 5 spoken-aloud words (radio-friendly) + a
   QR code for paired-device handoff.
3. New device's operator runs `mycelium-node init --invite-from
   "word1 word2 word3 word4 word5"` then continues normal install.

---

## Zeroize gesture (the panic button)

When you decide a device must not survive in adversary hands.

**Linux:**
```bash
sudo systemctl stop mycelium-node && sudo mycelium-node zeroize
```

**Windows:**
```powershell
Stop-Service MyceliumNode; mycelium-node zeroize
```

What this does:
- Stops the service (cuts comms immediately)
- Wipes the TLS cert + key from disk
- Wipes the mesh secret from disk
- Wipes the peer manifest from disk
- Wipes the audit log from disk
- Random-byte-overwrites each file before delete
- Returns exit 0 in <2 seconds

What this does NOT do:
- Does not deactivate the captured operator's identity in the team
  mesh (that's the team admin's job — rotate the mesh secret)
- Does not erase the LLM model weights on the device (those are
  unclassified COTS, generally OK to leave)
- Does not destroy the hardware (use other means)

**After zeroize:** consider the device dead. Do not attempt to
re-init in the field; pull it back to base.

---

## Common errors

### "no inference path available" (HTTP 503)
Your local backend isn't reachable AND no mesh peer answered. Check:
1. Is LM Studio / llama-server / vLLM running on this device?
   ```
   curl -s http://localhost:8080/v1/models | head
   ```
2. Are any team peers online?
   ```
   mycelium-node status
   ```
   If `online_peer_count == 0`, your team is fragmented. Check
   physical comms (Wi-Fi, LTE, mesh radio) before suspecting Mycelium.

### "invite token invalid: replay"
You tried to reuse a token. Tokens are single-use. Get a fresh one
from the team admin.

### "invite token invalid: expired"
Tokens are time-bound (default 1 hour). Get a fresh one.

### "tls: cert fingerprint mismatch"
The peer's cert does not match what your pin store expects.
Possible causes:
- The peer regenerated its cert (volatile mode + restart). Re-run
  the team admin's "rotate manifest" command.
- A rogue device is impersonating the peer. **STOP, escalate to
  team admin.** Do not accept the new fingerprint without admin
  confirmation.

### "service won't start" / "exit 1"
Read the journal:
```bash
sudo journalctl -u mycelium-node -n 50 --no-pager
```
The error message is usually self-explanatory. If you can't fix it
in 5 minutes, call S6.

---

## Recovery / restart

Restart the service:
```bash
sudo systemctl restart mycelium-node
```

If that doesn't fix it:
1. Run the pre-flight smoke test.
2. Read the journal.
3. Re-run init if config got corrupted:
   ```bash
   sudo mycelium-node init --force
   ```
   (You will need to re-drop the mesh secret + peer manifest.)

---

## When to call for help

Call S6 / team admin when:
- Pre-flight smoke test shows multiple [FAIL] lines you can't fix
- You suspect a captured-device situation
- Mesh secret rotation is needed
- A new device must be added mid-mission
- You see an error message that doesn't match anything in this
  runbook

Don't call for help for:
- Service restart fixes the symptom
- Pre-flight smoke test passes
- Mesh continues to work even if one device is offline

---

## Glossary (radio-friendly terms)

- **Mesh secret:** The shared 32-byte HMAC key your team uses.
  Whoever has it can mint invites + verify them.
- **Invite token:** A signed credential a new device uses to join
  the mesh. Single-use, time-bound.
- **TLS cert / fingerprint:** Per-device identity. Pinned in the
  manifest so a different device with the same name is rejected.
- **Pin store:** Local list of expected cert fingerprints per
  peer.
- **Peer manifest:** YAML file listing every authorized device in
  the team's mesh.
- **Volatile mode:** TLS keys live in RAM only; gone on restart.
  Default for tactical posture.
- **Zeroize:** The panic-button command that wipes everything.
- **Tactical mode:** All phone-home channels off (no mDNS, no DHT,
  no NAT). Static peer manifest only.
- **DDIL:** Disconnected, Degraded, Intermittent, Limited. The
  comms environment Mycelium is built for.

---

## One-page wallet card

Print this, laminate it, carry it.

```
+---------------------------------------------------+
| MYCELIUM FIELD CARD                  v1.0 |
+---------------------------------------------------+
| START:    sudo systemctl start mycelium-node      |
| STOP:     sudo systemctl stop mycelium-node       |
| STATUS:   mycelium-node status                    |
| LOGS:     journalctl -u mycelium-node -f          |
| SMOKE:    sudo bash /usr/local/share/mycelium/    |
|             preflight.sh                          |
+---------------------------------------------------+
| ZEROIZE (PANIC BUTTON):                           |
|   sudo systemctl stop mycelium-node && \          |
|   sudo mycelium-node zeroize                      |
+---------------------------------------------------+
| INVITE NEW DEVICE:                                |
|   mycelium-node invite --ttl 1h                   |
|   (read 5 words to operator on radio)             |
+---------------------------------------------------+
| ROTATE SECRET (after compromise):                 |
|   1. Generate new 32-byte secret                  |
|   2. Distribute to every team device              |
|   3. systemctl restart mycelium-node              |
|      (every device, simultaneously)               |
+---------------------------------------------------+
| CALL S6 IF:                                       |
|   - smoke test fails repeatedly                   |
|   - captured device suspected                     |
|   - error message not in runbook                  |
+---------------------------------------------------+
```

---

**Version:** v1.0
**Maintainer:** Thornveil LLC, jesse@thornveil.ai
**Updated:** see `git log -1 --format=%ai docs/OPERATOR-RUNBOOK.md`
