# RigRun Deployment Runbook — Mycelium v1.0 Mesh Resilience Demo

The 6-worker distributed-MoE deployment runs on RigRun's RTX 6000
(96 GB VRAM) by spawning six Python processes, each constrained to
~16 GB VRAM via `torch.cuda.set_per_process_memory_fraction`, and
driving them with the Go MoE coordinator.

This runbook is the step-by-step for opening a GPU window, validating
the mesh, and tearing down cleanly. Designed to be readable cold by
anyone with SSH access to RigRun.

## Hardware preconditions

- **GPU**: 96 GB VRAM free. Six workers carve ~16 GB each; allow ~4 GB
  headroom for the kernel allocator. The standing production stack
  on RigRun is **three GPU-resident inference services** (`vllm-gemma4`,
  `tribunal-phi4`, `llama-vision-pixtral`); all three must be paused
  before launching the demo (see "Pause production stack" below).
- **CPU + RAM**: Worker startup transiently spikes RAM as safetensors
  files map. Plan for ~30 GB RAM during the load phase, falling to
  ~6 GB once experts are on GPU.
- **Disk**: Gemma-4-26B-A4B is ~52 GB on disk (bf16) or ~16 GB
  (NVFP4 quant). Confirm download finished before launching.

## Hard guardrails — DO NOT touch these

The user's standing rule: **do not lock me out of the server.** That means:

- **NEVER** `systemctl restart sshd` or stop sshd
- **NEVER** modify firewall (`ufw`, `iptables`, `nftables`)
- **NEVER** stop or disable Tailscale (`tailscaled`)
- **NEVER** `reboot`, `shutdown`, `poweroff`, or `systemctl reboot`
- **NEVER** `dpkg --remove`, `apt remove`, or change network config
- **NEVER** `pkill -9 -f python` (broad kill nukes anything; use exact PID
  list from the launcher's `WORKER_PIDS` array, or `pkill -f expert_worker.py`
  with the specific script name)
- **NEVER** modify `/etc/ssh/`, `/etc/network/`, or `/etc/systemd/network/`

Always operate from inside `tmux` so a dropped SSH session does not kill
the demo, and so the user has a separate session for recovery.

## Pause production stack (three GPU-resident services)

Per `feedback_unload_between_deploys` memory: **stop service + verify
GPU/RAM clear before loading next**. Don't chain six worker launches
on top of the live production stack.

The three services to pause (in this order — proxies first so in-flight
requests drain before the model engines die):

```bash
ssh exx@100.109.172.64
tmux new -s demo                              # so a dropped SSH does not kill anything

# 1. Confirm the three are running
sudo systemctl status vllm-gemma4 tribunal-phi4 llama-vision-pixtral
nvidia-smi --query-gpu=memory.used --format=csv

# 2. Stop in dependency order (proxies stay up; they will degrade
#    gracefully and their /v1/chat/completions calls will return
#    503 until the demo is over)
sudo systemctl stop llama-vision-pixtral
sudo systemctl stop tribunal-phi4
sudo systemctl stop vllm-gemma4

# 3. Wait until VRAM clears (give vLLM ~30 sec to release the FP8 KV pool)
sleep 30
nvidia-smi --query-gpu=memory.used --format=csv
# Expect < 1000 MiB before proceeding. If higher, see "Stuck VRAM" below.
```

**Stuck VRAM** (model engine refused to release): inspect with
`nvidia-smi pmon -c 1` to find the holding PID, then SIGTERM (NOT KILL)
that exact PID. Never `pkill -f vllm` blindly — could kill the wrong
thing.

## Restore production stack (after demo)

When tearing down, restart in REVERSE dependency order so engines are
ready before the proxies start sending traffic:

```bash
sudo systemctl start vllm-gemma4
# wait for ready (model load is ~60 sec on Gemma 4 FP8)
until curl -sf http://localhost:8094/v1/models >/dev/null 2>&1; do sleep 2; done
sudo systemctl start tribunal-phi4
sudo systemctl start llama-vision-pixtral
```

Verify all three are healthy:

```bash
curl -sf http://localhost:8094/v1/models | jq .data[0].id   # gemma 4
curl -sf http://localhost:8401/v1/models | jq .data[0].id   # phi-4 tribunal
curl -sf http://localhost:8403/v1/models | jq .data[0].id   # pixtral vision
```

## Pre-flight checks

```bash
ssh rigrun
cd /opt/mycelium    # or wherever the repo lives on RigRun

# 1. Pull latest
git pull origin main

# 2. Confirm Gemma-4 checkpoint is staged
ls /models/gemma-4-26B-A4B-it/      # path may vary; pass via MODEL_PATH
#  expect: config.json, model.safetensors.index.json,
#          model-00001-of-NN.safetensors, ...

# 3. Confirm Python deps are present
python3 -c "import torch, safetensors, transformers; \
            print('torch', torch.__version__); \
            print('safetensors', safetensors.__version__); \
            print('cuda', torch.cuda.is_available())"

# 4. Confirm Go toolchain + build the validator binary
cd node/go-server
go build -o /tmp/moe-mesh-smoke ./cmd/moe-mesh-smoke
cd ../..
```

## Step 1 — Launch the 6-worker mesh

```bash
export MODEL_PATH=/models/gemma-4-26B-A4B-it
./scripts/launch-moe-demo.sh
```

The script will:

1. Validate the checkpoint dir + read `num_hidden_layers` from config.
2. Confirm GPU has ≥80 GB free.
3. Compute layer ranges (28 layers / 6 workers → workers 1-4 host
   5 layers each, workers 5-6 host 4 each).
4. Spawn six `expert_worker.py` processes with per-process VRAM caps.
5. Wait up to 10 minutes for each worker to respond on
   `/expert/health`. Big checkpoint loads can be slow on first
   warmup.
6. Block until Ctrl-C, watching every PID; if any worker dies, the
   whole mesh tears down.

Expected output during steady-state:

```
[launch-moe] === all 6 workers ready ===
memory.used [MiB], memory.free [MiB], memory.total [MiB]
 95680, 1500, 98304

[launch-moe] mesh is up. Endpoints:
[launch-moe]   node-toughbook-1  http://127.0.0.1:7001
[launch-moe]   node-toughbook-2  http://127.0.0.1:7002
[launch-moe]   node-toughbook-3  http://127.0.0.1:7003
[launch-moe]   node-toughbook-4  http://127.0.0.1:7004
[launch-moe]   node-toughbook-5  http://127.0.0.1:7005
[launch-moe]   node-toughbook-6  http://127.0.0.1:7006
```

If any worker fails to come up, the script prints its tail-30 log and
exits. Common failures and fixes:

| Symptom | Fix |
|---|---|
| `RuntimeError: --vram-fraction was set but torch.cuda.is_available() is False` | NVIDIA driver not loaded; `nvidia-smi` should work first. |
| `KeyError: model.layers.0.mlp.experts.gate_proj` | Your Gemma-4 ckpt uses a variant the loader does not recognize; re-run with `--shard-experts` debug or open `gemma4_expert_loader.py:EXPERT_KEY_PATTERNS`. |
| `OutOfMemoryError` mid-load | Drop `NUM_WORKERS=5` and re-run; per-process VRAM grows. |
| Worker crashes silently | Check `/tmp/mycelium-moe-demo/worker-N.log`. |

## Step 2 — Python smoke test (in a second SSH session)

While the launcher holds the mesh up, open another session:

```bash
ssh rigrun
cd /opt/mycelium
python3 ./scripts/smoke-moe-mesh.py --num-workers 6 --base-port 7001
```

Three phases:

1. **Health + inventory**: every worker answers `/expert/health` and
   `/expert/inventory`.
2. **Coverage analysis**: union of hosted experts is layer-contiguous
   with no gaps and no overlaps.
3. **Compute round-trip**: one synthetic `/expert/compute` per worker
   returns a tensor of the correct shape.

Exit 0 = mesh is healthy at the worker level.

## Step 3 — Go validator (the core mechanism, end-to-end)

```bash
/tmp/moe-mesh-smoke \
    --worker http://127.0.0.1:7001 \
    --worker http://127.0.0.1:7002 \
    --worker http://127.0.0.1:7003 \
    --worker http://127.0.0.1:7004 \
    --worker http://127.0.0.1:7005 \
    --worker http://127.0.0.1:7006 \
    --num-layers 28 --experts-per-layer 128 \
    --top-k 8 --hidden-dim 3072 \
    --max-tokens 16
```

This drives the full coordinator pipeline (per-token top-K dispatch
across all 28 layers) and verifies every worker received at least one
dispatch via `/expert/stats` delta polling.

Exit 0 = the core mechanism works against the live mesh with real
Gemma-4 expert weights. The output should look like:

```
[smoke] registry: 3584 (layer,expert) slots from 6 workers
[smoke] generate: max_tokens=16  topK=8  layers=28  hidden=3072
[smoke]   tok   1: "the"
[smoke]   tok   2: " "
...
[smoke] generate complete: tokens=16 degraded=false elapsed=2.4s rate=6.67 tok/s
[smoke] coordinator stats: layer_calls=448 substitutions=0 per_token=149ms

[smoke] === per-worker dispatch counts (delta from /expert/stats) ===
  http://127.0.0.1:7001  node=node-toughbook-1  592 dispatches
  http://127.0.0.1:7002  node=node-toughbook-2  604 dispatches
  http://127.0.0.1:7003  node=node-toughbook-3  611 dispatches
  http://127.0.0.1:7004  node=node-toughbook-4  588 dispatches
  http://127.0.0.1:7005  node=node-toughbook-5  515 dispatches
  http://127.0.0.1:7006  node=node-toughbook-6  474 dispatches
[smoke] total dispatches across workers: 3384  expected ≈ 448 * 8 = 3584
[smoke] PASS: every worker served at least one dispatch; distributed MoE
        end-to-end on the live mesh.
```

The dispatch totals will under-count the expected by a small margin
because the coordinator's `runForwardPass` substitutes for any expert
whose home worker is unreachable; in healthy steady-state this should
be < 5%. If it's higher, look for transient timeouts in the worker
logs.

## Step 4 — Tear down

In the launcher's terminal: **Ctrl-C**.

The launcher's signal handler kills every worker SIGTERM, waits up to
10 seconds for graceful shutdown, then SIGKILLs anything still alive.
Watch for the `[launch-moe] all workers stopped` line.

Verify GPU is clear before re-starting Maverick or other production
workloads:

```bash
ssh rigrun nvidia-smi --query-gpu=memory.used --format=csv
# expect < 1000 MiB
```

If memory does not clear within 30 seconds:

```bash
# Find any leftover Python expert worker processes
ssh rigrun pgrep -af expert_worker.py
# Kill them
ssh rigrun pkill -9 -f expert_worker.py
```

## Estimated time budget

| Phase | Time |
|---|---|
| Pre-flight + Maverick stop | ~2 min |
| Worker spawn + warmup (6 procs loading expert weights) | 4-8 min |
| Smoke tests (Python + Go) | ~30 sec |
| Tear-down + GPU clear | ~30 sec |
| **Total per validation cycle** | **~10 min** |

Day 26 (fingerprint validation) and Day 27 (recorded demo) each need
one full cycle plus their own work; budget ~45 min of GPU window per
session.

## Failure modes that warrant rollback

- **Gemma-4-A4B safetensors variant unrecognized**: the loader prints
  the missing key. Decision tree:
  1. Inspect `model.safetensors.index.json` keys for `experts.*proj`.
  2. If a third variant emerges, add a pattern entry to
     `gemma4_expert_loader.py:EXPERT_KEY_PATTERNS`.
  3. If keys look truly unfamiliar, fall back to Mixtral-8x7B
     (separate ckpt path) per the standing approval to switch if
     Gemma surgery is gnarly.
- **Per-process VRAM cap insufficient**: workers OOM on load. Drop to
  5 workers or use NVFP4 quantized ckpt.
- **Coordinator quorum fails**: `[smoke] FATAL: registry build` —
  workers came up but `/expert/inventory` returned wrong shape (Day 24
  wire format fix not deployed). Confirm `node/python/lib/expert_server.py`
  has the dict-form inventory.

## Confirmed constraints (2026-05-07)

- **Audience**: SOF + tactical SOF operators and HQ. Frame the demo as
  capability the team gets, not as marketing. Operator language, no
  hype, technical detail backed by the core mechanism.
- **Model**: Gemma-4-26B-A4B is mandatory. No Mixtral fallback. If
  expert extraction surgery is gnarly, fix the loader, do not switch
  models.
- **Pause scope**: three GPU-resident services (`vllm-gemma4`,
  `tribunal-phi4`, `llama-vision-pixtral`). CPU-side proxies and
  governance services stay up.
- **Hard rule**: do not lock the user out of RigRun. See "Hard
  guardrails" above.

## Pending decisions

1. **GPU window timing**: when can the demo claim the RTX 6000 for
   the multi-day occupancy that Days 25-27 need? Roughly ~45 min
   per validation cycle (Days 25-26) + ~2 hr for the recorded demo
   on Day 27.
2. **Per-device fallback LLM**: SOF Toughbooks need a small on-device
   model (Gemma-3-Nano-3B / Phi-4-Mini class) so they remain useful
   when the mesh degrades to one node. Tracked as Day 28 scope.
