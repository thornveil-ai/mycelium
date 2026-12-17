# Mycelium Mycelium v1.0 -- 30-Second Brief Videos Storyboard

Six short videos for embedding in the dashboard help panel and the
operator runbook. Each script is shoot-ready: 30 seconds max, single
take where possible, voiceover only (no visible faces, no callsigns,
no actual mission detail).

**Production target:** 1080p MP4, h.264, AAC audio, < 5 MB per clip.
Subtitles burned in (operators may watch with audio off in shared
spaces).

**Where they ship:** dashboard `/dashboard/help/<scenario>` (each
clip embedded with HTML5 `<video>`), runbook PDF appendix (linked
QR codes), wallet-card back side (link via QR to clip).

---

## VIDEO 1 -- "Install on a Toughbook" (45 sec)

**Hook:** "Install Mycelium on a Toughbook in under a minute."

**Shots:**
1. (0-5s) Close-up: signed MSI file on Toughbook desktop. Cursor
   double-clicks. Win UAC prompt -> Allow.
2. (5-12s) Setup wizard appears. Click Next through the install
   prompts (default location, default service account).
3. (12-18s) "Install complete" panel. Wizard auto-launches the
   browser to the first-run setup page.
4. (18-30s) Operator clicks through 4 wizard screens:
   identify ("tom-toughbook") -> drag mesh-secret file -> drag
   peers.yaml file -> READY FOR MISSION green banner.
5. (30-40s) Tray icon turns green. Operator hovers: "HEALTHY,
   3/3 peers." Done.
6. (40-45s) Voiceover closer + Mycelium logo.

**Voiceover:**
> One signed installer. Four screens of setup. Three teammates
> already on the team mesh. From cold drive to ready-for-mission
> in under a minute.

---

## VIDEO 2 -- "The Panic Button" (25 sec)

**Hook:** "If your device is about to be captured, one key
dissolves it."

**Shots:**
1. (0-4s) Toughbook on a desk. Tray icon green.
2. (4-10s) Operator hand reaches for F12 (Toughbook A1 hotkey).
   Press + hold. Sound: distinct alarm tone.
3. (10-18s) Tray icon turns red. Tooltip: "ZEROIZED."
   Cut to disk view: config files vanish.
4. (18-25s) Voiceover closer.

**Voiceover:**
> Press one key. Two seconds later: TLS keys gone, mesh secret
> gone, peer manifest gone. The device is no longer a team-mesh
> member. The team admin rotates the secret remotely; the
> compromise is contained.

**Note:** record one variant with the tray-menu double-tap
gesture for operators on hardware without an F-key mapping.

---

## VIDEO 3 -- "SATCOM Just Dropped" (30 sec)

**Hook:** "Your team's AI keeps working when SATCOM drops."

**Shots:**
1. (0-5s) Operator chats normally with the team AI: "translate
   this Tagalog phrase." Response streams in 800ms.
2. (5-10s) Bottom corner: SATCOM uplink indicator goes from green
   to red. Visible cue: large RED OUT graphic.
3. (10-22s) Operator types another query: "summarize this
   document." Response streams in -- same speed, same quality.
4. (22-30s) Voiceover.

**Voiceover:**
> SATCOM dropped 12 seconds ago. The team's AI is still answering
> because every query routes to the team-pooled compute on
> teammates' Toughbooks. No reach-back. No degradation. No
> change in the operator's workflow.

**Note:** can record using our throttled-link harness (Day 10
SATCOM-class shaper) to make the demo authentic.

---

## VIDEO 4 -- "Add a Teammate by Radio" (30 sec)

**Hook:** "New device joins the team mesh in 60 seconds. No
network setup. Just five words."

**Shots:**
1. (0-5s) Admin clicks "Issue Invite" in the dashboard. QR + URL
   + 5-word phrase appear.
2. (5-15s) Admin reads the 5 words on a (simulated) radio:
   "frog blue table song nine."
3. (15-25s) Cut to new device. Operator opens the setup wizard,
   types the 5 words into the invite field.
4. (25-30s) Setup wizard turns green. Tray icon: HEALTHY, 4/4
   peers.

**Voiceover:**
> No camera. No QR. No internet. Five words on a radio. New
> device on the team mesh in under a minute.

---

## VIDEO 5 -- "What Pre-Flight Tells You" (35 sec)

**Hook:** "Five seconds before mission. Run pre-flight."

**Shots:**
1. (0-3s) Tray menu open: "Run Pre-flight" item highlighted.
2. (3-15s) Cut to terminal with preflight output. Each PASS line
   appears in green; one FAIL line (peer manifest missing)
   appears in red. Bottom: "DO NOT TAKE THIS DEVICE INTO THE
   FIELD."
3. (15-25s) Operator drags peers.yaml into the wizard. Re-runs
   preflight. All green. "READY FOR MISSION."
4. (25-35s) Voiceover.

**Voiceover:**
> Pre-flight is the gate before step-off. Seven checks in five
> seconds. Green means the device is mission-ready. Red means
> fix it or pull the device. No surprises in country.

---

## VIDEO 6 -- "If the Mesh Says No" (30 sec)

**Hook:** "Cert fingerprint mismatch. What that means and what
to do."

**Shots:**
1. (0-5s) Toast notification slides in: "TLS cert fingerprint
   mismatch on tom-toughbook. Connection rejected." Severity: red.
2. (5-15s) Voiceover explains the mismatch scenarios:
   - Teammate's device legitimately re-keyed.
   - OR an adversary is impersonating the teammate.
3. (15-25s) Cut to admin handing the new fingerprint over radio
   to the operator's S6, who confirms it's expected. Operator
   accepts via dashboard.
4. (25-30s) Voiceover closer.

**Voiceover:**
> Mycelium will never silently accept a different cert from a
> known teammate. If you see this toast, it's either a
> legitimate re-key or a serious problem. Confirm with your
> admin over radio before accepting. The mesh is paranoid by
> design.

---

## Production assets

- **Music bed:** none. Operators watch in shared spaces.
- **Branding:** small Mycelium logo lower-right corner of every clip.
- **Overlay font:** monospace for commands, system-default sans for
  voiceover subtitles.
- **Color palette:** matches dashboard (#0a0e14 bg, #d7dde3 fg,
  #58a6ff accent, #f8e249 warning, #f85149 alert).
- **Subtitle policy:** all spoken VO appears as burned-in subtitles.
  Subtitles are essential for shared-space viewing AND for
  partners whose first language isn't English.

## Embed targets in the product

| Video | URL on dashboard |
|---|---|
| 1 -- Install | `/dashboard/help/install` |
| 2 -- Panic | `/dashboard/help/panic` |
| 3 -- SATCOM | `/dashboard/help/satcom-drop` |
| 4 -- Add Teammate | `/dashboard/help/add-teammate` |
| 5 -- Pre-flight | `/dashboard/help/preflight` |
| 6 -- Mesh Says No | `/dashboard/help/cert-mismatch` |

The dashboard help panel renders each as a thumbnail; click expands
inline. Same six clips embed in the runbook PDF appendix; QR codes
on the wallet card link to the dashboard URLs.

## Production timeline

Outside the Mycelium v1.0 sprint scope -- production is contracted to
Thornveil's video partner (or an internal recording session on
RigRun + a Toughbook lab unit). Storyboards above are the
deliverable; recording happens after v1.0 ships.
