# Mycelium — Live Endpoints

**As of**: 2026-04-25 (Phase 1 production, Gemma 4 era)

## Phase 1 Single-Node (RigRun Fortress tier) — LIVE

| Endpoint | Purpose | Access |
|---|---|---|
| `https://sn4622129582.tail5bcfa2.ts.net:8091/` | Mycelium-node Phase 1 | Tailnet only |
| `http://100.109.172.64:8091/` | Direct Tailscale IP | Tailnet only |
| `http://127.0.0.1:8091/` | Local on RigRun | localhost |

### Proxy chain
```
client → mycelium-node :8091
       → classification-proxy :8095   (5 ENFORCE Pyros pillars + SEC3-7 governance)
       → vllm-gemma4 :8094            (Gemma 4 26B FP8 + TurboQuant capture_only)
```

### Quick health check
```bash
curl -s http://127.0.0.1:8091/health | jq .
```

Expected response:
```json
{
  "status": "degraded",
  "version": "0.2.0",
  "ollama_status": "unavailable",
  "cloud_status": "not_configured",
  "cache_enabled": true
}
```
*Note*: `degraded` is normal — it just means optional ollama backend isn't configured. Mycelium routes to vLLM via classification-proxy.

### Available models (via OpenAI-compatible API)
```bash
curl -s http://127.0.0.1:8091/v1/models | jq .
```

Surfaces 7 model IDs through the unified OpenAI-compat surface: `auto`, `local`, `cache`, `cloud`, `haiku`, `sonnet`, `opus`. The `auto` route lands on `llama4-maverick` (alias preserved for Gemma 4 26B).

## Phase 4 Governance — LIVE (per session 2026-04-23)

All SEC3-7 bindings active in `classification-proxy :8095`:
- **SEC3** Owner Resolution (X-Commit-Owner, X-Agent-Id, X-Policy-Name)
- **SEC4** Sandbox preview gate (HIGH/DESTRUCTIVE tools require X-Tool-Preview-Confirmed)
- **SEC5** Three-step commit coordinator (`/opt/rigrun/lib/commit_coordinator.py`)
- **SEC6** Audit-coverage lint (`/opt/rigrun/bin/check_audit_coverage.py`)
- **SEC7** Red-team adversarial suite (49/51 = 96% pass)

## Reference benchmarks (Gemma 4 era)

Captured 2026-04-22 / 2026-04-23. Full per-question detail in `/opt/rigrun/logs/`.

| Bench | Raw vLLM (`:8094`) | Prod chain (`:8091` → `:8095` → `:8094`) | Δ |
|---|---|---|---|
| MMLU-Pro CoT n=140 | 75.71% (15.8 s avg) | 77.14% (2.93 s avg) | +1.43 pp |
| HumanEval pass@1 n=50 | 86.00% (2.67 s avg) | 92.00% (0.53 s avg) | +6.00 pp |
| GSM8K n=100 | 96.00% (4.73 s avg) | (read `gsm8k-prod-chain.json`) | — |

**Verdict**: full chain (mycelium-node + Pyros + classification-proxy) **does not degrade quality** vs raw vLLM. The slight gain is from action gate + hallucination refinement at the Pyros layer.

## Phase 2 prerequisites status

| Prereq | Status |
|---|---|
| pc-jeranaias hardware | ✓ AMD RX 9070 XT 16 GB + 125 GB RAM (per audit) |
| pc-jeranaias Tailscale | ✓ on tailnet |
| pc-jeranaias SSH key | **PENDING** (user installing) |
| Cross-compile Mycelium for Windows | ✓ binary built: `/opt/mycelium/bin/mesh-node.exe` (10 MB) |
| Gemma 4 26B Q4 GGUF | not yet downloaded — pending Phase 2 kickoff |

## Phase 6 PoI gate (do not demo publicly until met)

⚠ Do NOT publicly disclose the method (convergence metric, connectivity computation, recovery bound, growth rule, expert-dispatch mechanism). Public disclosure destroys trade-secret protection. Demos to named recipients under NDA only.

## File references

- Plan: `C:\Users\jesse\.claude\plans\effervescent-splashing-umbrella.md`
- Audit: `/opt/mycelium/AUDIT.md`
- Phase 1 baseline: `/opt/mycelium/runs/phase1-baseline.json`
- Service: `/etc/systemd/system/mycelium-node.service`
- Binary: `/opt/mycelium/bin/mycelium-node` (24 MB Linux), `mesh-node.exe` (10 MB Windows)
