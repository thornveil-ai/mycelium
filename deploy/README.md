# Mycelium Deployment Reference

Deployment artifacts for the live Phase 2 mesh as of 2026-04-26.

## Topology

```
                    Tailscale tailnet
                          ▲
                          │
    ┌─────────────────────┼─────────────────────┐
    │                     │                     │
    ▼                     ▼                     ▼
 RigRun              pc-jeranaias          (Edge tier - planned)
 100.109.172.64      100.84.86.82          BOOK-QKTI9H07U5
 96 GB Blackwell     16 GB AMD RX 9070 XT
```

## Live endpoints (tailnet only unless noted)

| URL | Purpose |
|---|---|
| `https://sn4622129582.tail5bcfa2.ts.net:8091/` | mycelium-node OpenAI-compat API (production chain) |
| `https://sn4622129582.tail5bcfa2.ts.net:8093/` | **Mesh dashboard** (live topology viewer) |
| `https://sn4622129582.tail5bcfa2.ts.net:8443/` | (Funnel, public) smart-router |

## Linux services (RigRun)

| Service unit | Port | Function |
|---|---|---|
| [`mycelium-node.service`](systemd/mycelium-node.service) | 8091 | Full OpenAI-compat server, proxies to classification-proxy |
| [`mesh-node.service`](systemd/mesh-node.service) | 8092 | Mesh management API (capability advertisement, peer registry) |
| [`mesh-dashboard.service`](systemd/mesh-dashboard.service) | 8093 | Aggregator + dashboard HTML |
| `classification-proxy.service` | 8095 | Pyros 23-layer safety chain |
| `vllm-gemma4.service` | 8094 | Gemma 4 26B FP8 + TurboQuant capture_only, **256K context** |

### Inference engine config (Fortress tier)

```
--model /opt/models/vllm-gemma4
--served-model-name llama4-maverick      (alias preserved for backward compat)
--gpu-memory-utilization 0.65            (~62 GB on 96 GB Blackwell)
--max-model-len 262144                   (256K native context)
--kv-cache-dtype fp8                     (halves KV memory vs fp16)
--max-num-seqs 16
--enforce-eager                          (required for TurboQuant monkey-patches)
TURBOQUANT_MODE=capture_only             (observation only — hybrid mode is the next major project)
```

## Windows services (pc-jeranaias)

| Scheduled task | Script | Function |
|---|---|---|
| `LlamaServer` | [`start_llamacpp.cmd`](windows/start_llamacpp.cmd) | llama.cpp Vulkan + expert offload (Gemma 4 26B Q4_K_M) |
| `MeshNode` | [`start_meshnode.cmd`](windows/start_meshnode.cmd) | mesh-node.exe — Standard tier capability advertisement |

### Inference engine config (Standard tier)

```
llama-server.exe
    -m gemma-4-26B-A4B-it-Q4_K_M.gguf
    --mmproj mmproj-f16.gguf             (vision tensors — required by gemma4 loader even for text-only)
    --port 8080
    --ctx-size 4096
    --n-gpu-layers 99
    -ot "ffn_.*_exps\.weight=CPU"        (MoE expert offload — this is the magic)
```

**Result**: 26B model running on a 16 GB consumer GPU at **4.6 GB dedicated VRAM, 29 tok/s**.

## Tailscale Serve mappings

```bash
# RigRun (one-time setup)
sudo tailscale serve --bg --https=8091 http://127.0.0.1:8091/      # mycelium-node
sudo tailscale serve --bg --https=8093 http://127.0.0.1:8093/      # mesh dashboard

# pc-jeranaias (one-time setup, run on the box itself)
tailscale serve --bg --tcp 8092 tcp://localhost:8092               # mesh-node :8092
tailscale serve --bg --tcp 8080 tcp://localhost:8080               # llama-server :8080
```

These create TCP-over-TLS forwarding through the Tailscale daemon, bypassing local Windows Firewall config.

## Initial peer wiring

After both nodes are running, manually peer them once:

```bash
# Add pc-jeranaias as peer on RigRun
ssh exx@100.109.172.64 \
  'curl -s -X POST http://127.0.0.1:8092/mesh/peers \
    -H "Content-Type: application/json" \
    -d "{\"address\":\"100.84.86.82:8092\"}"'

# Add RigRun as peer on pc-jeranaias
ssh -i ~/.ssh/id_ed25519_jeranaias jesse@100.84.86.82 \
  'curl -s -X POST http://127.0.0.1:8092/mesh/peers \
    -H "Content-Type: application/json" \
    -d "{\"address\":\"100.109.172.64:8092\"}"'
```

After 30s (one health-check cycle) both registries fill with full capabilities.
