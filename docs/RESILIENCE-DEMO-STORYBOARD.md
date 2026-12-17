# Mesh Resilience Demo Storyboard

**Subject:** Distributed Mixture-of-Experts inference across an
authenticated mesh. Six simulated-Toughbook processes on an
RTX 6000 (96 GB) running real Gemma-4-26B weights. Coordinator-
driven per-token top-K dispatch, substitute-on-failure, ATAK COP
integration.

**Recording target:** 4-5 minute MP4 for the SOF + tactical walkthrough
on Day 28. Audience is operators and HQ, not marketing. Tone is
technical and operator-facing: "this is what your team gets in the
field," not "look how cool this is." No press release language.

**Production status as of 2026-05-06:** Go-side coordinator + protocol
shipped (Day 22-23). Python expert_server.py + multi-process
orchestration land Days 24-25. Behavioral fingerprint validation
Day 26. Recording Day 27.

---

## Why this demo matters

Without the resilience demo, Mycelium v1.0 is "polished tactical mesh
forwarding with TAK and RAG." Real value, but explicable by other
mesh products.

With the resilience demo, Mycelium v1.0 demonstrates a **26B-parameter
model running across six small-GPU tactical devices that none of
them could host alone, with substitute-on-failure dispatch
(Thornveil proprietary) so the AI keeps producing when a teammate's device
dies under fire**. We are not aware of another shipping product
that combines distributed expert sharding with substitute-on-failure
on the same authenticated tactical mesh, but a thorough prior-art
search has not been completed; the core mechanism itself is the
defensive position.

That capability is the differentiator the recording is meant to
show. This storyboard is the production script.

---

## Hardware setup (RTX 6000 simulation)

One physical machine: RigRun, RTX 6000 96 GB.

Six Python processes, each loading a subset of Gemma-4-26B's expert
layers. Each process constrained to **~16 GB VRAM** via
`torch.cuda.set_per_process_memory_fraction(0.166)` or CUDA MPS.

```
Process  | Hosts                       | Port  | VRAM cap
---------|-----------------------------|-------|----------
worker-1 | layers 0-4 expert weights   | 7001  | 16 GB
worker-2 | layers 5-9 expert weights   | 7002  | 16 GB
worker-3 | layers 10-14 expert weights | 7003  | 16 GB
worker-4 | layers 15-19 expert weights | 7004  | 16 GB
worker-5 | layers 20-23 expert weights | 7005  | 16 GB
worker-6 | layers 24-27 expert weights | 7006  | 16 GB
coord    | Mycelium coordinator        | 8092  |  ~2 GB (tokenizer + router only)
```

Total: ~98 GB if each worker fully loads its slice. Tight on a
96 GB GPU; falls back to:
- Workers swap experts in/out of VRAM per dispatch (slower, fits)
- OR drop to 5 workers (each with one extra layer)
- OR use Mixtral-8x7B fallback (smaller model, same core mechanism)

Fallback decision: Day 25 smoke test will reveal the right choice.

**Gemma-4-26B-A4B specifics confirmed for Day 24 loader:**
- 128 experts per MoE layer, top-8 routing
- Fused 3D expert tensors: `model.layers.{L}.mlp.experts.gate_proj`
  and friends, shape `[128, hidden, intermediate]` (loader handles
  both separate-g/u/d and merged-gate_up variants)
- Per-expert SwiGLU forward: `down(silu(gate(x)) * up(x))`
- Per-process VRAM cap via `torch.cuda.set_per_process_memory_fraction`

## On-screen layout

```
+------------------------------------------------------------+
|  worker-1     worker-2     worker-3     worker-4           |
|  [nvtop]      [nvtop]      [nvtop]      [nvtop]            |
|  GPU mem      GPU mem      GPU mem      GPU mem            |
|  GPU util     GPU util     GPU util     GPU util           |
+------------------------------------------------------------+
|  worker-5     worker-6     coordinator log                 |
|  [nvtop]      [nvtop]      tok=42 layer=12                 |
|                            -> w-3 expert=27                |
|                            -> w-3 expert=8                 |
+------------------------------------------------------------+
|  Operator chat (browser SSE stream):                       |
|  > what is the call sign of the friendly RV at grid X?    |
|                                                            |
|  Mycelium-AI: The call sign is GHOST-6, located at MGRS   |
|  33S WB 12345 67890. They are friendly forces from the    |
|  Philippine Marines, holding overwatch on the eastern...  |
+------------------------------------------------------------+
```

Captured via OBS Studio multi-source layout. 1080p at 30fps.

---

## Voiceover script (~4 minutes)

### Beat 1 (0:00-0:30) — Cold open with the bar

> "Mixture-of-Experts models like Gemma-4-26B carry most of their
> parameters in 128 expert sub-networks per layer. Each token, a
> small router picks just eight experts to fire. That means a 26
> billion parameter model uses about 3.8 billion parameters per
> token. The opportunity: if we can distribute those experts across
> a team of devices, no single device needs to hold the whole model.
> Six tactical Toughbooks pooling eight gigabytes of GPU each can
> together host what one Toughbook never could."

(B-roll: Gemma-4-26B model card, expert visualization animation,
Toughbook product photo.)

### Beat 2 (0:30-1:30) — Show the mesh come up

(On-screen: terminal, launching the orchestration script.)

> "We're on a single RTX 6000 with 96 gigabytes of VRAM. We're
> simulating six Toughbook-class workers as separate processes,
> each constrained to 16 gigabytes. This is real distributed
> inference; the only difference from six physical Toughbooks
> is that the network is loopback instead of a tactical LAN.
> Loopback is faster, so the demo looks better than reality."

```bash
$ ./scripts/launch-moe-demo.sh
[worker-1] loaded layers 0-4, 15.2 GB VRAM, listening on :7001
[worker-2] loaded layers 5-9, 15.4 GB VRAM, listening on :7002
[worker-3] loaded layers 10-14, 15.3 GB VRAM, listening on :7003
[worker-4] loaded layers 15-19, 15.5 GB VRAM, listening on :7004
[worker-5] loaded layers 20-23, 12.8 GB VRAM, listening on :7005
[worker-6] loaded layers 24-27, 13.1 GB VRAM, listening on :7006
[coord]   inventory complete: 6 workers / 28 layers / 128 experts each (top-8 routing)
[coord]   ready: http://127.0.0.1:8092/v1/chat/completions
```

(On-screen: nvtop showing all six processes occupying GPU memory
in distinct chunks. The 96-gig card visibly populated with six
~16-gig occupants.)

### Beat 3 (1:30-2:30) — Generate

(On-screen: browser open to a chat UI pointing at the coordinator.)

> "The operator's chat client points at the coordinator, not at
> any single worker. The model name carries the moe suffix; that's
> the only operator-visible difference. Tokens are about to stream
> back."

(Operator types: "Translate to Tagalog and summarize: the team will
move at zero-five-thirty local through the eastern wash and hold
overwatch from the ridgeline above grid 33S WB 12345 67890.")

(On-screen: SSE deltas streaming, tokens appearing one at a time.
Coordinator log scrolls per-token expert dispatches: "tok=14
layer=8 dispatch=[expert=22 -> worker-2, expert=51 -> worker-2]".
Each worker's nvtop spikes briefly during its dispatch.)

> "Per token, the coordinator queries the router for eight experts
> per layer, dispatches them in parallel to whichever workers host
> them, collects results, weighted-sum-combines, sends to the next
> layer. After all 28 layers, we sample a token. Stream it. Repeat."

(Token rate counter visible, around 12-18 tokens per second.)

### Beat 4 (2:30-3:30) — Failure injection

> "Now the operationally interesting part. SOF teams operate in
> environments where a teammate's device might die. Loss of power,
> heat shutdown, physical damage. We need the team brain to keep
> producing tokens even when one of those devices dies under fire."

(On-screen: terminal. Operator types `kill -9 $(pgrep -f
'expert_server.*--rank 3')`.)

> "I'm killing worker-3 mid-stream. Watch the chat output."

(On-screen: nvtop shows worker-3's panel go black. Coordinator log:
"worker-3 unreachable, substituting expert outputs". GenerateResult
flag flips to `Degraded=true`. Chat output keeps streaming -- output
slightly degraded but legible.)

> "Substitution kicked in. The coordinator emits a degraded vector
> for the missing expert and continues the pipeline. The mesh stays
> alive even when a teammate's device dies. The operator sees the
> degraded flag in their UI but the AI keeps producing."

(On-screen: terminal. Restart worker-3.)

```bash
$ ./scripts/restart-worker.sh 3
[worker-3] re-loading layers 10-14, 15.3 GB VRAM, listening on :7003
[coord]   worker-3 re-discovered: 320 expert capabilities
```

> "Restart the worker. Coordinator picks it back up on the next
> dispatch. No degraded flag on subsequent tokens. Recovery is
> automatic."

### Beat 5 (3:30-4:00) — Why this matters

> "What you just saw: a 26-billion-parameter model running on six
> small-GPU devices that none of them could host alone. With one
> device killed mid-stream and recovered. With every byte of inter-
> node traffic encrypted via the same mTLS plus invite-token mesh
> the Mycelium v1.0 release ships with."
>
> "Distributed Mixture-of-Experts on a tactical mesh, with substitute-
> on-failure. The core mechanism, proprietary to Thornveil LLC. And
> deployable today with a one-line install: `mycelium-node init`."
>
> "Each Toughbook also ships with a small on-device model -- Gemma-3
> Nano-3B class -- so when a team member is alone outside mesh range,
> they still have AI on the device. When they rejoin the team, the
> mesh upgrades them to the full 26B distributed model automatically.
> Same chat client, no operator action required."

(End frame: Mycelium logo, "Mycelium v1.0 — 2026-06-04 ship date,
jesse@thornveil.ai".)

---

## Recording checklist

- [ ] OBS Studio configured with 7-source layout (6 nvtop + chat)
- [ ] Browser zoomed for legible chat text
- [ ] Coordinator log filtered to per-token dispatch lines (no
      noise)
- [ ] All six workers' VRAM caps visible in nvtop title bars
- [ ] Burned-in subtitles for the voiceover (operators may watch
      with audio off)
- [ ] Mycelium logo lower-right corner of every frame
- [ ] Final 1080p MP4, h.264, AAC, < 50 MB
- [ ] Saved to D:\projects\mycelium\demo-videos\resilience-moe-v1.0.mp4
- [ ] Cosign-signed alongside the v1.0.0 release artifacts

## Rehearsal pass (Day 26)

Run the entire demo without recording first. Verify:
- All six workers come up cleanly
- Token stream is smooth (no long pauses)
- Failure injection produces a visible degraded flag
- Recovery is fast (coord re-discovers worker within 30 sec)
- Subtitles match the actual voiceover timing

If any rehearsal item fails, fix Day 26; record Day 27 morning.
Buffer afternoon to re-record if first take is rough.

## Honest framing for the tactical POC walkthrough

When presenting this demo on Day 28:

- "Six Toughbook-class processes on a single RTX 6000. Process
  isolation enforced via per-process VRAM caps. Real Gemma-4-26B
  weights distributed across them via the proprietary
  coordinator. Real failover when a process dies. The only thing
  this demo simulates is the network: loopback instead of LAN.
  Tactical LAN deployment lands as v1.1 hardware validation."

- The fingerprint validation results from Day 26 also get presented:
  "Single-node baseline vs distributed produced X% token-equivalent
  output across the validation set; differences attributable to
  router determinism." Audit-friendly.

- The Day 24 worker code lives in `node/python/lib/expert_server.py`
  and is reproducible; customer engineers can run it themselves on
  their own hardware to verify.

This framing wins the room. Honest, technical, demoable. Not
"trust us, the protocol works"; the demo IS the protocol.

---

**Author:** Jesse Morgan, Thornveil LLC (jesse@thornveil.ai)
**Intellectual property:** Proprietary methods held as trade secrets by Thornveil LLC
**Code reference:** D:\projects\mycelium\node\go-server\internal\mesh\coordinator.go
