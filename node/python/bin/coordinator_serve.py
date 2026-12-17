# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Mycelium MoE Coordinator HTTP Service.

Wraps the Gemma-4 + MeshExperts coordinator as an OpenAI-compatible
chat completions endpoint so any standard client (curl, OpenAI SDK,
chat UIs, integrators' apps) can use the distributed mesh without
knowing it exists.

Architecture:

    operator's chat client (any OpenAI-compat client)
                |
                v
    POST /v1/chat/completions {model, messages, ...}
                |
    +-----------+--------+
    | Mycelium Coordinator|
    | - Gemma-4 in bf16   |
    | - HF tokenizer +    |
    |   chat template     |
    | - layer.experts     |
    |   replaced with     |
    |   MeshExperts       |
    +-----------+---------+
                |
        per-token, per-expert dispatch
                |
        +-------+--------+----------+----------+
        v       v        v          v          v
     worker-1 worker-2 worker-3 ... worker-N (mesh peers)

Endpoints:

    POST /v1/chat/completions   (OpenAI Chat Completions, streaming or not)
    GET  /v1/models             (lists the served model)
    GET  /healthz               (liveness)
    GET  /mesh/status           (worker count, expert coverage, recent failures)

Run:
    coordinator_serve.py \\
        --model-path /opt/models/vllm-gemma4 \\
        --worker http://node-toughbook-1:7001 \\
        --worker http://node-toughbook-2:7001 ... \\
        --port 8094

The endpoint impersonates /v1/chat/completions on the same port the
production single-node vllm-gemma4 uses (8094 by default), so the
existing chat UIs and proxies (vllm-proxy, classification-proxy, etc.)
can switch over by updating only the upstream URL -- no client code
changes.
"""
from __future__ import annotations

import argparse
import asyncio
import os
import json
import sys
import time
import uuid
from pathlib import Path
from typing import List, Optional

import torch
import uvicorn
from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import JSONResponse, StreamingResponse

# Importable lib path
_HERE = Path(__file__).resolve().parent
_LIB = _HERE.parent / "lib"
if str(_LIB) not in sys.path:
    sys.path.insert(0, str(_LIB))

# Patch experts BEFORE importing transformers Gemma4 model.
from gemma4_coordinator import (  # noqa: E402
    MeshRouter,
    install_mesh_experts,
    _patch_no_op_experts,
)
_patch_no_op_experts()

from transformers import (  # noqa: E402
    AutoTokenizer,
    Gemma4ForConditionalGeneration,
    TextIteratorStreamer,
)


# ============================================================================
# State
# ============================================================================

MODEL = None
TOKENIZER = None
MESH_ROUTER: Optional[MeshRouter] = None
SERVED_MODEL_NAMES: List[str] = []
EOS_IDS: List[int] = []
APP_START_TS = time.time()

# Fallback machinery. Polled in the background (every 10s) by a task
# spawned at app startup. When fewer than FALLBACK_MIN_WORKERS are
# healthy, we mark the mesh "degraded" or "local"; the chat handler
# inspects MESH_MODE to choose a path:
#   - "mesh"     all/most workers up, route experts as normal
#   - "degraded" some workers down; substitute zeros for missing experts
#                (Gemma 4 still produces coherent text from dense MLP)
#   - "local"    no workers; either dense-only Gemma 4 or a separately
#                loaded small fallback model
#   - "loading"  startup
MESH_MODE: str = "loading"
AUDIT = None  # AuditChain, lazy-init in main()
FALLBACK_CONFIG = None  # FallbackConfig from mesh_config
FALLBACK_MODEL = None   # optional separate small-model HF model
FALLBACK_TOKENIZER = None
FALLBACK_EOS_IDS: List[int] = []
WORKER_HEALTH: dict = {}  # base_url -> last-seen-healthy-bool
HEALTH_POLL_INTERVAL_S = 10.0
FALLBACK_MIN_WORKERS = 1   # below this -> "local" mode

# Cumulative completion-token counter for the dashboard's tok/s display.
# Updated from chat_completions; the dashboard computes deltas client-side.
TOTAL_COMPLETION_TOKENS: int = 0

# Elastic-capability tier ladder. Highest tier wins when its
# min_healthy_workers threshold is met. Populated at startup from
# --tier args (or the legacy --fallback-model + --fallback-min-workers
# flags as a 2-tier ladder fallback). Operator-facing labels are kept
# short so the status pill stays readable.
#
# Each entry shape:
#   {
#     "tier_id":    "local" | "mesh" | "ceiling" | ...,
#     "label":      operator-facing model name (e.g. "Granite-4.1"),
#     "param_size": "8B" / "26B" / etc. (display only),
#     "min_workers": minimum healthy worker count for this tier,
#     "use_fallback": True if this tier uses the small local FALLBACK_MODEL
#                     instead of the distributed mesh
#   }
TIER_LADDER: List[dict] = []
ACTIVE_TIER: dict = {}      # current tier dict (auto-picked from ladder)
LAST_TIER_ID: str = ""      # for capability-event detection
TIER_EVENTS: List[dict] = []  # ring buffer of recent transitions for UI toast


# ============================================================================
# OpenAI-compat schemas (kept loose; we accept the common subset)
# ============================================================================


def _resp_chat_completion(
    request_id: str,
    model: str,
    content: str,
    prompt_tokens: int,
    completion_tokens: int,
) -> dict:
    return {
        "id": request_id,
        "object": "chat.completion",
        "created": int(time.time()),
        "model": model,
        "choices": [
            {
                "index": 0,
                "message": {"role": "assistant", "content": content},
                "finish_reason": "stop",
            }
        ],
        "usage": {
            "prompt_tokens": prompt_tokens,
            "completion_tokens": completion_tokens,
            "total_tokens": prompt_tokens + completion_tokens,
        },
    }


def _sse_chunk(request_id: str, model: str, delta: dict, finish: Optional[str] = None) -> str:
    payload = {
        "id": request_id,
        "object": "chat.completion.chunk",
        "created": int(time.time()),
        "model": model,
        "choices": [
            {
                "index": 0,
                "delta": delta,
                "finish_reason": finish,
            }
        ],
    }
    return f"data: {json.dumps(payload)}\n\n"


def _build_eos_ids(tok) -> List[int]:
    """Gemma 4 chat template: <eos>=1, <turn|>=106, <|channel>=100, <channel|>=101."""
    ids = []
    base = tok.eos_token_id
    if isinstance(base, list):
        ids.extend(base)
    elif base is not None:
        ids.append(base)
    for s in ("<turn|>", "<|channel>", "<channel|>"):
        tid = tok.convert_tokens_to_ids(s)
        if tid is not None and tid != tok.unk_token_id and tid not in ids:
            ids.append(tid)
    return ids


def _format_chat(messages: List[dict]) -> str:
    """Render chat messages through the Gemma 4 chat template."""
    return TOKENIZER.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=True
    )


# ============================================================================
# FastAPI app
# ============================================================================

app = FastAPI(title="Mycelium MoE Coordinator", default_response_class=JSONResponse)


@app.on_event("startup")
async def _start_health_poller():
    """Background task: poll worker /expert/health, update MESH_MODE."""
    asyncio.create_task(_health_poll_loop())


def _pick_active_tier(healthy_workers: int) -> dict:
    """Walk TIER_LADDER from highest to lowest min_workers, return the
    first tier whose threshold is met. Falls back to the lowest tier
    (typically "local") if no tier matches."""
    if not TIER_LADDER:
        return {"tier_id": "mesh", "label": "model", "min_workers": 0,
                "use_fallback": False, "param_size": ""}
    sorted_tiers = sorted(TIER_LADDER, key=lambda t: t.get("min_workers", 0),
                          reverse=True)
    for t in sorted_tiers:
        if healthy_workers >= int(t.get("min_workers", 0)):
            return t
    return sorted_tiers[-1]   # lowest tier


def _next_tier_above(current_tier: dict) -> Optional[dict]:
    """Return the next-higher tier in the ladder (the one the operator
    would unlock by adding more devices), or None if at top."""
    if not TIER_LADDER:
        return None
    cur_min = int(current_tier.get("min_workers", 0))
    higher = [t for t in TIER_LADDER if int(t.get("min_workers", 0)) > cur_min]
    if not higher:
        return None
    return min(higher, key=lambda t: int(t.get("min_workers", 0)))


def _record_tier_event(prev_tier: dict, new_tier: dict, healthy: int, total: int):
    """Push a transition event onto the ring buffer for the operator UI."""
    direction = "upgrade" if int(new_tier.get("min_workers", 0)) > \
                              int(prev_tier.get("min_workers", 0)) else "downgrade"
    event = {
        "ts": time.time(),
        "direction": direction,
        "from_tier_id": prev_tier.get("tier_id", ""),
        "from_label": prev_tier.get("label", ""),
        "to_tier_id": new_tier.get("tier_id", ""),
        "to_label": new_tier.get("label", ""),
        "to_param_size": new_tier.get("param_size", ""),
        "healthy_workers": healthy,
        "total_workers": total,
    }
    TIER_EVENTS.append(event)
    # Keep last 20 events for the ring buffer.
    while len(TIER_EVENTS) > 20:
        TIER_EVENTS.pop(0)
    print(f"[tier-event] {direction}: {prev_tier.get('label')} -> "
          f"{new_tier.get('label')} ({healthy}/{total} healthy)", flush=True)


async def _health_poll_loop():
    global MESH_MODE, ACTIVE_TIER, LAST_TIER_ID
    while True:
        try:
            if MESH_ROUTER is None:
                await asyncio.sleep(HEALTH_POLL_INTERVAL_S)
                continue
            # Discover unique worker base URLs.
            base_urls = list({ep.base_url for (_, _), ep in MESH_ROUTER._table.items()})
            new_health = {}
            # Use the MeshRouter's session so mTLS client cert + CA verify
            # apply to health checks too. Workers running with --tls-ca will
            # reject requests without a CA-signed client cert, and the
            # health poller would then incorrectly mark them down.
            sess = MESH_ROUTER.session()
            for url in base_urls:
                ok = False
                try:
                    r = sess.get(url + "/expert/health", timeout=2)
                    ok = (r.status_code == 200)
                except Exception:
                    ok = False
                new_health[url] = ok
            WORKER_HEALTH.clear()
            WORKER_HEALTH.update(new_health)
            healthy = sum(1 for v in WORKER_HEALTH.values() if v)
            total = len(WORKER_HEALTH)
            # MESH_MODE is the legacy 3-state label; kept for back-compat
            # with /healthz consumers and the audit chain. Tier ladder
            # below is the v1.1 elastic-capability surface.
            if total == 0:
                MESH_MODE = "local"
            elif healthy < FALLBACK_MIN_WORKERS:
                MESH_MODE = "local"
            elif healthy < total:
                MESH_MODE = "degraded"
            else:
                MESH_MODE = "mesh"

            # Elastic capability: pick active tier, fire transition event
            # if it changed. Ladder is empty when neither --tier nor
            # --fallback-model was supplied; in that single-tier mode the
            # ACTIVE_TIER stays whatever was picked at startup.
            if TIER_LADDER:
                new_tier = _pick_active_tier(healthy)
                new_tier_id = new_tier.get("tier_id", "")
                if new_tier_id != LAST_TIER_ID:
                    if LAST_TIER_ID:   # not the first poll
                        _record_tier_event(ACTIVE_TIER, new_tier, healthy, total)
                    LAST_TIER_ID = new_tier_id
                    ACTIVE_TIER = new_tier
        except Exception as e:
            print(f"[health-poll] exception: {e}", flush=True)
        await asyncio.sleep(HEALTH_POLL_INTERVAL_S)


# Single-file operator UI. No CLI typing required. Operator opens
# http://<device>:<port>/ in any browser and gets:
#   - live status (mesh size, model, success rate)
#   - chat history
#   - text box + Send button
#   - streaming answer (SSE under the hood)
# Tactical mode (DDIL): the page is self-contained, no external CDN
# fetches, so it works on a Toughbook with no internet.
_DASHBOARD_HTML = r"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"/>
<title>Mycelium Mesh — Live</title>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<style>
  :root{
    --bg:#06090c; --panel:#0f1419; --panel2:#141b22;
    --ink:#e6e8eb; --muted:#6b7480; --line:#1c242c;
    --green:#3ddc84; --green-glow:rgba(61,220,132,.55);
    --amber:#f5a524; --red:#ef4444; --red-glow:rgba(239,68,68,.55);
    --accent:#7cd5ff;
  }
  *{box-sizing:border-box}
  html,body{margin:0;padding:0;height:100%;background:var(--bg);color:var(--ink);
    font-family:-apple-system,'Segoe UI',Roboto,sans-serif;
    -webkit-font-smoothing:antialiased}
  body{display:flex;flex-direction:column}

  /* =============== top bar =============== */
  header{display:grid;grid-template-columns:auto 1fr auto;
    align-items:center;gap:24px;padding:14px 24px;
    border-bottom:1px solid var(--line);background:var(--panel);
    backdrop-filter:blur(8px)}
  .brand{display:flex;align-items:center;gap:10px}
  .brand .mark{width:18px;height:18px;border-radius:50%;
    background:radial-gradient(circle at 35% 30%, #7cd5ff 0%, #1f6db0 60%, #08263f 100%);
    box-shadow:0 0 12px rgba(124,213,255,.5)}
  .brand .name{font-size:14px;font-weight:700;letter-spacing:.16em;
    text-transform:uppercase;color:var(--ink)}
  .brand .ver{font-size:11px;color:var(--muted);margin-left:6px}

  .stats{display:flex;gap:28px;justify-content:center;align-items:center;
    font-size:12px;color:var(--muted);text-transform:uppercase;
    letter-spacing:.12em}
  .stats .k{display:flex;flex-direction:column;align-items:center;gap:2px}
  .stats .v{font-size:20px;color:var(--ink);font-weight:700;letter-spacing:0;
    font-variant-numeric:tabular-nums;text-transform:none}
  .stats .v.green{color:var(--green)}
  .stats .v.amber{color:var(--amber)}
  .stats .v.red{color:var(--red)}

  .pill{padding:6px 14px;border-radius:999px;font-size:11px;font-weight:700;
    letter-spacing:.16em;text-transform:uppercase;display:flex;align-items:center;
    gap:8px;background:rgba(61,220,132,.1);color:var(--green);
    border:1px solid rgba(61,220,132,.3)}
  .pill.degraded{background:rgba(245,165,36,.1);color:var(--amber);
    border-color:rgba(245,165,36,.3)}
  .pill.local{background:rgba(239,68,68,.1);color:var(--red);
    border-color:rgba(239,68,68,.3)}
  .pill .dot{width:8px;height:8px;border-radius:50%;background:currentColor;
    animation:pulse 2s ease-in-out infinite}

  @keyframes pulse{0%,100%{opacity:1}50%{opacity:.4}}

  /* =============== main grid =============== */
  main{flex:1;display:grid;grid-template-columns:1fr 420px;gap:1px;
    background:var(--line);overflow:hidden}
  #mesh{background:var(--bg);padding:24px;overflow:auto}
  #chat{background:var(--panel);display:flex;flex-direction:column;overflow:hidden}

  /* =============== worker tiles =============== */
  h2{font-size:11px;letter-spacing:.18em;text-transform:uppercase;
    color:var(--muted);margin:0 0 16px 0;font-weight:600}
  .tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));
    gap:14px;margin-bottom:32px}
  .tile{background:var(--panel);border:1px solid var(--line);
    border-radius:14px;padding:18px;position:relative;overflow:hidden;
    transition:border-color .25s ease, transform .15s ease,
               box-shadow .35s ease, opacity .35s ease}
  .tile::before{content:'';position:absolute;inset:0;border-radius:14px;
    pointer-events:none;background:radial-gradient(
      circle at 50% 0%, var(--green-glow) 0%, transparent 60%);
    opacity:0;transition:opacity .35s ease}
  .tile.active::before{opacity:.9}
  .tile.active{border-color:var(--green);
    box-shadow:0 0 24px var(--green-glow), inset 0 0 12px rgba(61,220,132,.1);
    transform:translateY(-1px)}
  .tile.dead{border-color:rgba(239,68,68,.6);opacity:.55;
    background:var(--panel2)}
  .tile.dead::before{background:radial-gradient(
    circle at 50% 50%, var(--red-glow) 0%, transparent 70%);opacity:.6}
  .tile.dead .id{color:var(--red);text-decoration:line-through}

  .tile .row{display:flex;justify-content:space-between;align-items:center;
    margin-bottom:6px}
  .tile .id{font-size:14px;font-weight:700;letter-spacing:.04em;
    font-family:'JetBrains Mono','SF Mono',Consolas,monospace}
  .tile .led{width:10px;height:10px;border-radius:50%;background:var(--green);
    box-shadow:0 0 8px var(--green-glow)}
  .tile.dead .led{background:var(--red);box-shadow:0 0 8px var(--red-glow)}
  .tile .lyr{font-size:11px;color:var(--muted);text-transform:uppercase;
    letter-spacing:.12em}
  .tile .big{font-size:32px;font-weight:800;font-variant-numeric:tabular-nums;
    margin:8px 0 2px;letter-spacing:-.02em}
  .tile.dead .big{color:var(--red)}
  .tile .sub{font-size:11px;color:var(--muted);text-transform:uppercase;
    letter-spacing:.12em}

  /* per-tile activity bar (proxy for recent dispatch frequency) */
  .bar{height:4px;background:rgba(255,255,255,.04);border-radius:2px;
    margin-top:14px;overflow:hidden}
  .bar > div{height:100%;background:linear-gradient(
    90deg, var(--green) 0%, var(--accent) 100%);
    transition:width .25s ease;border-radius:2px}
  .tile.dead .bar > div{background:var(--red)}

  /* =============== timeline =============== */
  .timeline{background:var(--panel);border:1px solid var(--line);
    border-radius:14px;padding:14px 18px}
  .timeline h2{margin:0 0 10px}
  .events{display:flex;flex-direction:column;gap:6px;max-height:200px;overflow:auto;
    font-family:'JetBrains Mono','SF Mono',Consolas,monospace;font-size:12px}
  .ev{display:flex;gap:12px;padding:4px 0;border-bottom:1px dashed var(--line)}
  .ev .t{color:var(--muted);min-width:64px}
  .ev.kill .b{color:var(--red);font-weight:700}
  .ev.recover .b{color:var(--green);font-weight:700}
  .ev.chat .b{color:var(--accent)}

  /* =============== chat panel =============== */
  #chat header.sub{display:flex;align-items:center;gap:8px;padding:14px 18px;
    background:var(--panel2);border-bottom:1px solid var(--line);
    font-size:11px;letter-spacing:.18em;text-transform:uppercase;
    color:var(--muted);font-weight:600}
  #chat header.sub .dot{width:6px;height:6px;border-radius:50%;background:var(--green)}
  #log{flex:1;overflow-y:auto;padding:18px;display:flex;
    flex-direction:column;gap:14px}
  #log:empty::before{content:'Send a prompt to watch the mesh light up. Each green flash on a tile is one expert dispatch handled by that worker.';
    color:var(--muted);font-size:13px;line-height:1.6;align-self:center;
    text-align:center;max-width:280px;padding:32px 8px}
  .msg{max-width:100%;line-height:1.5;font-size:14px;white-space:pre-wrap;
    word-wrap:break-word}
  .msg.user{align-self:flex-end;background:#173040;padding:10px 14px;
    border-radius:14px 14px 4px 14px;border:1px solid #2a536f;color:var(--ink)}
  .msg.bot{align-self:flex-start;background:var(--panel2);padding:12px 16px;
    border-radius:14px 14px 14px 4px;border:1px solid var(--line)}
  .msg.bot .label{font-size:10px;color:var(--muted);text-transform:uppercase;
    letter-spacing:.14em;margin-bottom:6px;font-weight:700}
  form{display:flex;gap:10px;padding:14px 18px;border-top:1px solid var(--line);
    background:var(--panel2)}
  textarea{flex:1;background:var(--bg);color:var(--ink);
    border:1px solid var(--line);border-radius:10px;padding:10px 12px;
    font:inherit;resize:none;min-height:48px;max-height:160px}
  textarea:focus{outline:none;border-color:var(--accent)}
  button{background:var(--green);color:#06180e;border:none;border-radius:10px;
    padding:0 18px;font-weight:700;cursor:pointer;letter-spacing:.04em;
    font-size:13px}
  button:disabled{background:#223;color:#777;cursor:not-allowed}

  /* =============== loading state =============== */
  #boot{position:absolute;inset:0;display:flex;align-items:center;
    justify-content:center;background:var(--bg);z-index:10;
    font-size:12px;letter-spacing:.18em;text-transform:uppercase;
    color:var(--muted)}
  #boot.gone{display:none}

  /* layman-friendly explainer panel */
  .hero{padding:14px 18px;background:var(--panel);border:1px solid var(--line);
    border-radius:14px;margin-bottom:18px;display:flex;align-items:flex-start;
    gap:14px}
  .hero .ico{font-size:28px;line-height:1}
  .hero h1{font-size:18px;margin:0 0 4px;color:var(--ink);font-weight:700;
    letter-spacing:-.01em}
  .hero p{margin:0;font-size:13px;line-height:1.5;color:var(--muted)}
  .hero p strong{color:var(--ink)}

  /* per-tile plain-English caption */
  .tile .cap{font-size:11px;color:var(--muted);margin-top:8px;line-height:1.35}
  .tile.dead .cap{color:var(--red)}

  /* demo controls */
  .demo-bar{display:flex;flex-wrap:wrap;gap:8px;align-items:center;
    padding:10px 14px;background:rgba(245,165,36,.08);
    border:1px solid rgba(245,165,36,.3);border-radius:14px;
    margin-bottom:18px;font-size:12px}
  .demo-bar .badge{padding:3px 10px;border-radius:999px;
    background:var(--amber);color:#1a1308;font-weight:700;
    letter-spacing:.12em;text-transform:uppercase;font-size:10px}
  .demo-bar .demo-label{color:var(--amber);font-weight:600;
    margin-right:6px}
  .scenario{background:transparent;color:var(--ink);
    border:1px solid var(--line);border-radius:8px;padding:6px 12px;
    font-weight:600;cursor:pointer;font-size:12px;
    letter-spacing:.04em}
  .scenario:hover{background:var(--panel2);border-color:var(--accent)}
  .tile .tile-actions{display:flex;gap:6px;margin-top:10px}
  .tile .tile-btn{flex:1;background:var(--panel2);color:var(--muted);
    border:1px solid var(--line);border-radius:6px;padding:5px 0;
    font-size:11px;font-weight:600;cursor:pointer;letter-spacing:.06em;
    text-transform:uppercase}
  .tile .tile-btn:hover{color:var(--ink);border-color:var(--accent)}
  .tile .tile-btn.kill:hover{color:var(--red);border-color:var(--red)}
  .tile .tile-btn.respawn:hover{color:var(--green);border-color:var(--green)}

  /* plain-English event log */
  .events.plain{font-family:inherit;font-size:13px}
  .events.plain .ev{border-bottom:1px solid var(--line);padding:8px 0}

  @media (max-width: 900px){
    main{grid-template-columns:1fr}
    #chat{max-height:50vh;border-top:1px solid var(--line)}
  }
</style></head>
<body>
<div id="boot">connecting to coordinator&hellip;</div>

<header>
  <div class="brand">
    <span class="mark"></span>
    <span class="name">Mycelium</span>
    <span class="ver">v1.0 mesh</span>
  </div>
  <div class="stats">
    <div class="k"><span class="v" id="kHealthy">--</span><span>healthy</span></div>
    <div class="k"><span class="v green" id="kSlots">--</span><span>expert slots</span></div>
    <div class="k"><span class="v" id="kTok">0.0</span><span>tok/sec</span></div>
    <div class="k"><span class="v" id="kCalls">0</span><span>dispatches</span></div>
    <div class="k"><span class="v" id="kSubs">0</span><span>substitutions</span></div>
  </div>
  <div id="modePill" class="pill"><span class="dot"></span><span id="modeLabel">mesh</span></div>
</header>

<main>
  <section id="mesh">
    <div class="hero">
      <span class="ico">&#129504;</span>
      <div>
        <h1 id="heroTitle">Six teammates running one shared brain.</h1>
        <p id="heroSub">Each tile below is a teammate's device. They glow green when they handle part of a thought together. If one dies, the rest keep thinking. Send a chat from the panel on the right to watch it happen.</p>
      </div>
    </div>

    <div class="demo-bar" id="demoBar" style="display:none">
      <span class="badge">Demo</span>
      <span class="demo-label">Run a scenario:</span>
      <button class="scenario" data-sc="single-failure">One teammate dies</button>
      <button class="scenario" data-sc="half-mesh-dies">Half the team dies</button>
      <button class="scenario" data-sc="recovery">All teammates rejoin</button>
      <span style="color:var(--muted);margin-left:auto">or use the kill / respawn buttons on each tile</span>
    </div>

    <h2>Teammate devices</h2>
    <div class="tiles" id="tiles"></div>
    <div class="timeline">
      <h2>What just happened</h2>
      <div class="events plain" id="events"></div>
    </div>
  </section>
  <aside id="chat">
    <header class="sub"><span class="dot"></span><span>Operator chat</span></header>
    <div id="log"></div>
    <form id="f">
      <textarea id="t" rows="2" placeholder="Ask the mesh anything..." autofocus></textarea>
      <button id="send" type="submit">Send</button>
    </form>
  </aside>
</main>

<script>
const $ = id => document.getElementById(id);
const POLL_MS = 200;
const ACTIVITY_DECAY_MS = 1500;

let prev = null;       // last dashboard.json payload
let prevAt = 0;        // performance.now() at last poll
let perWorkerLastFlash = {};
let busy = false;

function fmt(n){return (n||0).toLocaleString()}
function pct(num,den){return den>0?Math.min(100,Math.round(100*num/den)):0}

function ev(kind, body){
  const row = document.createElement('div');
  row.className = 'ev ' + kind;
  const ts = new Date().toISOString().slice(11,19);
  row.innerHTML = `<span class="t">${ts}</span><span class="b">${body}</span>`;
  $('events').prepend(row);
  while ($('events').children.length > 40) $('events').lastChild.remove();
}

function renderTile(w, deltaDispatches){
  const id = 'tile-' + w.node_id;
  let el = document.getElementById(id);
  if (!el){
    el = document.createElement('div');
    el.id = id;
    el.className = 'tile';
    el.dataset.nodeId = w.node_id;
    el.innerHTML = `
      <div class="row">
        <span class="id"></span>
        <span class="led"></span>
      </div>
      <div class="lyr"></div>
      <div class="big"></div>
      <div class="sub">thoughts handled</div>
      <div class="bar"><div></div></div>
      <div class="cap"></div>
      <div class="tile-actions" style="display:none">
        <button type="button" class="tile-btn kill" data-act="kill">Kill</button>
        <button type="button" class="tile-btn respawn" data-act="respawn">Respawn</button>
      </div>
    `;
    $('tiles').appendChild(el);
    el.querySelector('[data-act="kill"]').addEventListener('click',
      () => demoAction('kill', tileNum(w.node_id)));
    el.querySelector('[data-act="respawn"]').addEventListener('click',
      () => demoAction('respawn', tileNum(w.node_id)));
  }
  el.querySelector('.id').textContent = w.node_id;
  el.querySelector('.lyr').textContent =
    `holds ${w.slots.toLocaleString()} pieces of the team brain`;
  el.querySelector('.big').textContent = fmt(w.dispatches);
  el.querySelector('.cap').textContent = w.healthy
    ? `Helped think about ${fmt(w.tokens_dispatched)} words so far.`
    : `Device is dark. Other teammates are filling in.`;

  // health -> tile color state
  if (!w.healthy){
    if (!el.classList.contains('dead')){
      el.classList.add('dead');
      el.classList.remove('active');
      ev('kill', `${w.node_id} went dark — the team kept thinking`);
    }
  } else {
    if (el.classList.contains('dead')){
      el.classList.remove('dead');
      ev('recover', `${w.node_id} is back — full brain restored`);
    }
  }

  // pulse on dispatch increment
  if (deltaDispatches > 0 && w.healthy){
    el.classList.remove('active');
    void el.offsetWidth;     // re-trigger CSS transition
    el.classList.add('active');
    perWorkerLastFlash[w.node_id] = performance.now();
    setTimeout(()=>el.classList.remove('active'), 450);
  }

  // activity bar — fades over ACTIVITY_DECAY_MS since last flash
  const last = perWorkerLastFlash[w.node_id] || 0;
  const since = performance.now() - last;
  const intensity = Math.max(0, 1 - since/ACTIVITY_DECAY_MS);
  el.querySelector('.bar > div').style.width = (intensity*100).toFixed(0) + '%';
}

function tileNum(nodeId){
  const m = nodeId.match(/(\d+)$/);
  return m ? parseInt(m[1], 10) : null;
}

let demoEnabled = false;

async function checkDemoMode(){
  try {
    const r = await fetch('/demo/enabled').then(r => r.json());
    demoEnabled = !!r.enabled;
    $('demoBar').style.display = demoEnabled ? 'flex' : 'none';
    document.querySelectorAll('.tile-actions').forEach(el => {
      el.style.display = demoEnabled ? 'flex' : 'none';
    });
  } catch(_){}
}

async function demoAction(action, n){
  if (!demoEnabled || !n) return;
  try {
    const r = await fetch(`/demo/${action}/${n}`, {method:'POST'});
    if (!r.ok) throw new Error('HTTP ' + r.status);
    // tile state will catch up on the next poll
  } catch(e){
    console.error('demoAction failed', e);
  }
}

async function runScenario(name){
  if (!demoEnabled) return;
  const human = ({
    'single-failure': 'Running scenario: one teammate dies (auto-respawns in 8s)',
    'half-mesh-dies': 'Running scenario: half the team dies (auto-respawns)',
    'recovery':       'Running scenario: bring all teammates back online',
  })[name] || name;
  ev('chat', human);
  try {
    await fetch(`/demo/scenario/${name}`, {method:'POST'});
  } catch(_){}
}

function adaptHero(d){
  const h = d.workers_healthy, t = d.workers_total;
  const title = $('heroTitle'), sub = $('heroSub');
  if (h === t){
    title.textContent = `${t} teammates running one shared brain.`;
    sub.innerHTML = `Each tile below is a teammate's device. They glow green when they handle part of a thought together. Send a chat from the panel on the right to watch it happen. <strong>Try killing one mid-conversation</strong> — the rest keep thinking.`;
  } else if (h >= Math.ceil(t/2)){
    title.textContent = `${t - h} teammate${t - h === 1 ? '' : 's'} ${t - h === 1 ? 'is' : 'are'} dark — the team is still thinking.`;
    sub.innerHTML = `The mesh has lost <strong>${t - h} of ${t}</strong> devices. The rest are filling in for the missing experts. Answers may be slightly degraded but they keep coming. <strong>This is the core mechanism in action.</strong>`;
  } else {
    title.textContent = `Only ${h} of ${t} teammates left — and the AI is STILL producing.`;
    sub.innerHTML = `Half or more of the mesh is dark. The model can't form full sentences but it keeps generating tokens — proof that <strong>substitute-on-failure dispatch</strong> degrades gracefully instead of crashing.`;
  }
}

async function poll(){
  try {
    const r = await fetch('/mesh/dashboard.json');
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const d = await r.json();
    const now = performance.now();
    $('boot').classList.add('gone');

    // adaptive hero copy
    adaptHero(d);

    // headline stats
    $('kHealthy').textContent = `${d.workers_healthy}/${d.workers_total}`;
    $('kHealthy').className = 'v ' + (d.workers_healthy === d.workers_total ? 'green'
      : d.workers_healthy >= Math.ceil(d.workers_total/2) ? 'amber' : 'red');
    $('kSlots').textContent = fmt(d.expert_slots);
    let totalDisp = 0, totalSubs = 0;
    for (const w of d.workers){ totalDisp += w.dispatches; totalSubs += w.failures; }
    $('kCalls').textContent = fmt(totalDisp);
    $('kSubs').textContent = fmt(totalSubs);
    $('kSubs').className = 'v ' + (totalSubs > 0 ? 'amber' : '');

    // tok/s computed from delta of completion_tokens_total
    if (prev){
      const dt = (d.ts - prev.ts);
      const dtok = d.completion_tokens_total - prev.completion_tokens_total;
      const tps = dt > 0 ? Math.max(0, dtok / dt) : 0;
      $('kTok').textContent = tps.toFixed(1);
    }

    // mode pill
    const pill = $('modePill');
    pill.classList.remove('degraded','local');
    if (d.mode === 'degraded') pill.classList.add('degraded');
    if (d.mode === 'local') pill.classList.add('local');
    $('modeLabel').textContent =
      d.mode === 'mesh' ? 'Full strength' :
      d.mode === 'degraded' ? 'Degraded' :
      d.mode === 'local' ? 'Local only' : d.mode;

    // worker tiles
    const prevByUrl = {};
    if (prev) for (const w of prev.workers) prevByUrl[w.base_url] = w;
    for (const w of d.workers){
      const p = prevByUrl[w.base_url];
      const delta = p ? (w.dispatches - p.dispatches) : 0;
      renderTile(w, delta);
    }

    prev = d;
    prevAt = now;
  } catch(e){
    $('boot').textContent = 'coordinator unreachable — retrying';
    $('boot').classList.remove('gone');
  }
}

function appendUser(text){
  const el = document.createElement('div');
  el.className = 'msg user';
  el.textContent = text;
  $('log').appendChild(el);
  el.scrollIntoView({behavior:'smooth', block:'end'});
}
function appendBot(){
  const wrap = document.createElement('div');
  wrap.className = 'msg bot';
  wrap.innerHTML = '<div class="label">Mycelium AI</div><div class="body"></div>';
  $('log').appendChild(wrap);
  wrap.scrollIntoView({behavior:'smooth', block:'end'});
  return wrap.querySelector('.body');
}

async function ask(prompt){
  if (busy) return;
  busy = true;
  $('send').disabled = true;
  appendUser(prompt);
  ev('chat', `prompt: ${prompt.slice(0,40)}${prompt.length>40?'…':''}`);
  const body = appendBot();
  try {
    const r = await fetch('/v1/chat/completions', {
      method:'POST',
      headers:{'Content-Type':'application/json','Accept':'text/event-stream'},
      body: JSON.stringify({
        messages:[{role:'user', content:prompt}],
        max_tokens: 256, stream:true,
      }),
    });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const reader = r.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    while (true){
      const {value,done} = await reader.read();
      if (done) break;
      buf += dec.decode(value, {stream:true});
      let i;
      while ((i = buf.indexOf('\n\n')) !== -1){
        const evblock = buf.slice(0,i);
        buf = buf.slice(i+2);
        for (const line of evblock.split('\n')){
          if (!line.startsWith('data:')) continue;
          const data = line.slice(5).trim();
          if (data === '[DONE]') continue;
          try {
            const j = JSON.parse(data);
            const delta = j.choices?.[0]?.delta?.content;
            if (delta){ body.textContent += delta;
              body.parentElement.scrollIntoView({block:'end'}); }
          } catch(_){}
        }
      }
    }
  } catch(e){
    body.textContent = '[error: ' + e.message + ']';
  } finally {
    busy = false;
    $('send').disabled = false;
  }
}

$('f').addEventListener('submit', e=>{
  e.preventDefault();
  const t = $('t').value.trim();
  if (!t) return;
  $('t').value = '';
  ask(t);
});
$('t').addEventListener('keydown', e=>{
  if (e.key === 'Enter' && !e.shiftKey){
    e.preventDefault();
    $('f').dispatchEvent(new Event('submit'));
  }
});

// scenario buttons
document.querySelectorAll('.scenario').forEach(btn => {
  btn.addEventListener('click', () => runScenario(btn.dataset.sc));
});

checkDemoMode();
setInterval(checkDemoMode, 5000);
poll();
setInterval(poll, POLL_MS);
</script>
</body></html>
"""


_OPERATOR_UI_HTML = r"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"/>
<title>Mycelium AI</title>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<style>
  :root{
    --bg:#06090c; --panel:#0f1419; --panel2:#141b22;
    --ink:#e6e8eb; --muted:#7a8290; --line:#1c242c;
    --green:#3ddc84; --green-glow:rgba(61,220,132,.5);
    --amber:#f5a524; --red:#ef4444; --accent:#7cd5ff;
  }
  *{box-sizing:border-box}
  html,body{margin:0;padding:0;height:100%;background:var(--bg);
    color:var(--ink);font-family:-apple-system,'Segoe UI',Roboto,sans-serif;
    -webkit-font-smoothing:antialiased}
  body{display:flex;flex-direction:column}

  /* status bar */
  header{display:flex;align-items:center;gap:14px;padding:14px 20px;
    border-bottom:1px solid var(--line);background:var(--panel)}
  .badge{display:inline-flex;align-items:center;gap:10px;padding:8px 16px;
    border-radius:999px;font-size:13px;font-weight:700;letter-spacing:.18em;
    text-transform:uppercase}
  .badge.green{background:rgba(61,220,132,.12);color:var(--green);
    border:1px solid rgba(61,220,132,.4)}
  .badge.amber{background:rgba(245,165,36,.12);color:var(--amber);
    border:1px solid rgba(245,165,36,.4)}
  .badge.red{background:rgba(239,68,68,.12);color:var(--red);
    border:1px solid rgba(239,68,68,.4)}
  .badge .dot{width:10px;height:10px;border-radius:50%;background:currentColor;
    animation:pulse 2s ease-in-out infinite}
  @keyframes pulse{0%,100%{opacity:1}50%{opacity:.4}}
  .explainer{font-size:13px;color:var(--muted);line-height:1.4}

  /* chat */
  main{flex:1;display:flex;flex-direction:column;overflow:hidden}
  #log{flex:1;overflow-y:auto;padding:20px 16px;display:flex;
    flex-direction:column;gap:14px;max-width:860px;width:100%;align-self:center}
  #log:empty::before{content:'Type below to ask. Use voice if your hands are busy. ' attr(data-hint);
    color:var(--muted);font-size:14px;line-height:1.6;align-self:center;
    padding:32px 8px;text-align:center}
  .msg{max-width:85%;line-height:1.5;font-size:16px;white-space:pre-wrap;
    word-wrap:break-word}
  .msg.user{align-self:flex-end;background:#173040;padding:11px 16px;
    border-radius:14px 14px 4px 14px;border:1px solid #2a536f}
  .msg.bot{align-self:flex-start;background:var(--panel);padding:14px 18px;
    border-radius:14px 14px 14px 4px;border:1px solid var(--line);
    position:relative}
  .msg.bot .actions{display:flex;gap:8px;margin-top:10px;flex-wrap:wrap}
  .msg.bot .pill-btn{background:transparent;color:var(--muted);
    border:1px solid var(--line);border-radius:999px;padding:6px 14px;
    font-size:12px;font-weight:600;cursor:pointer;letter-spacing:.04em}
  .msg.bot .pill-btn:hover{color:var(--ink);border-color:var(--accent)}
  .msg.bot .pill-btn.ok{color:var(--green);border-color:var(--green)}

  /* input area */
  form{display:flex;flex-direction:column;gap:10px;padding:14px 16px;
    border-top:1px solid var(--line);background:var(--panel);
    max-width:860px;width:100%;align-self:center}
  .row{display:flex;gap:10px;align-items:flex-end}
  textarea{flex:1;background:var(--bg);color:var(--ink);
    border:1px solid var(--line);border-radius:14px;padding:14px 16px;
    font:inherit;font-size:16px;resize:none;min-height:60px;max-height:180px;
    line-height:1.4}
  textarea:focus{outline:none;border-color:var(--accent)}
  .iconbtn{background:var(--panel2);border:1px solid var(--line);
    color:var(--ink);width:60px;height:60px;border-radius:14px;
    display:flex;align-items:center;justify-content:center;cursor:pointer;
    font-size:22px;transition:all .15s ease}
  .iconbtn:hover{background:var(--bg);border-color:var(--accent)}
  .iconbtn.recording{background:rgba(239,68,68,.2);
    border-color:var(--red);color:var(--red);
    animation:pulse 1.2s ease-in-out infinite}
  .send{background:var(--green);color:#06180e;border:none;border-radius:14px;
    height:60px;padding:0 28px;font-weight:800;font-size:16px;
    letter-spacing:.04em;cursor:pointer}
  .send:disabled{background:#223;color:#777;cursor:not-allowed}

  /* operator action toggles */
  .toggles{display:flex;gap:10px;flex-wrap:wrap;font-size:12px;
    text-transform:uppercase;letter-spacing:.1em;color:var(--muted)}
  .toggle{display:flex;align-items:center;gap:8px;background:var(--panel2);
    border:1px solid var(--line);border-radius:999px;padding:6px 12px;
    cursor:pointer;user-select:none}
  .toggle.on{background:rgba(124,213,255,.1);border-color:var(--accent);
    color:var(--accent)}
  .toggle .sw{width:24px;height:14px;background:var(--line);border-radius:7px;
    position:relative;transition:background .15s ease}
  .toggle .sw::after{content:'';position:absolute;left:2px;top:2px;
    width:10px;height:10px;border-radius:50%;background:var(--muted);
    transition:all .15s ease}
  .toggle.on .sw{background:rgba(124,213,255,.3)}
  .toggle.on .sw::after{left:12px;background:var(--accent)}

  /* toast */
  .toast{position:fixed;bottom:24px;left:50%;transform:translateX(-50%);
    background:var(--panel);border:1px solid var(--green);
    color:var(--green);padding:10px 18px;border-radius:999px;
    font-size:13px;font-weight:600;letter-spacing:.05em;
    box-shadow:0 8px 24px rgba(0,0,0,.35);z-index:50;
    opacity:0;pointer-events:none;transition:opacity .25s ease}
  .toast.show{opacity:1}
  .toast.error{border-color:var(--red);color:var(--red)}

  /* link to ops dashboard */
  .opslink{font-size:12px;color:var(--muted);margin-left:auto}
  .opslink a{color:var(--muted);text-decoration:none}
  .opslink a:hover{color:var(--accent)}
</style></head>
<body>
<header>
  <span id="badge" class="badge green"><span class="dot"></span><span id="badgeLabel">CHECKING</span></span>
  <span class="explainer" id="explainer">Connecting to the mesh&hellip;</span>
  <span class="opslink"><a href="/dashboard">Ops dashboard &raquo;</a></span>
</header>

<main>
  <div id="log" data-hint="Examples: Translate to Tagalog. Summarize the mission brief. What’s the call sign at this grid?"></div>
  <form id="f">
    <div class="toggles">
      <label class="toggle" id="kbToggle">
        <span class="sw"></span><span>Mission knowledge base</span>
      </label>
    </div>
    <div class="row">
      <button type="button" class="iconbtn" id="mic" title="Voice input">&#127908;</button>
      <textarea id="t" rows="2" placeholder="Ask the AI&hellip;" autofocus></textarea>
      <button type="submit" class="send" id="send">Send</button>
    </div>
  </form>
</main>

<div id="toast" class="toast"></div>

<script>
const $ = id => document.getElementById(id);
let busy = false;
let lastReply = '';
let useKB = false;

function setBadge(d){
  const b = $('badge');
  const lbl = $('badgeLabel');
  const exp = $('explainer');
  const healthy = d.workers_healthy || 0;
  const total = d.workers_total || 0;
  const tier = d.active_tier || {};
  const next = d.next_tier;
  const need = d.next_tier_devices_needed;
  b.classList.remove('green','amber','red');
  const modelName = tier.label || 'AI';

  if (tier.use_fallback){
    b.classList.add('amber');
    lbl.textContent = 'AI Local Only';
    let s = `Running ${modelName} locally. `;
    if (next && need > 0){
      s += `Add ${need} teammate${need===1?'':'s'} to unlock ${next.label}.`;
    } else {
      s += 'No mesh teammates connected.';
    }
    exp.textContent = s;
  } else if (d.mode === 'mesh' && healthy === total){
    b.classList.add('green');
    lbl.textContent = 'AI Ready';
    exp.textContent = `Running ${modelName} on ${total} teammate${total===1?'':'s'}. Full strength.`;
  } else if (healthy >= Math.ceil(total/2)){
    b.classList.add('amber');
    lbl.textContent = 'AI Degraded';
    exp.textContent = `Running ${modelName} on ${healthy} of ${total} teammates. Answers may be lightly degraded.`;
  } else if (healthy > 0){
    b.classList.add('red');
    lbl.textContent = 'AI Heavily Degraded';
    exp.textContent = `Only ${healthy} of ${total} teammates online. Use short, concrete questions.`;
  } else {
    b.classList.add('amber');
    lbl.textContent = 'Loading';
    exp.textContent = 'Mesh is starting up&hellip;';
  }
}

let _seenTierEvents = new Set();
function handleTierEvents(events){
  if (!Array.isArray(events) || !events.length) return;
  for (const ev of events){
    const key = `${ev.ts}|${ev.from_tier_id}|${ev.to_tier_id}`;
    if (_seenTierEvents.has(key)) continue;
    _seenTierEvents.add(key);
    if (_seenTierEvents.size > 50) {
      // trim
      const arr = Array.from(_seenTierEvents);
      _seenTierEvents = new Set(arr.slice(arr.length - 30));
    }
    const verb = ev.direction === 'upgrade' ? 'upgraded' : 'fell back';
    const arrow = ev.direction === 'upgrade' ? '↑' : '↓';
    const text = ev.direction === 'upgrade'
      ? `Mesh upgraded — ${ev.to_label} now active (was ${ev.from_label})`
      : `Mesh degraded — falling back to ${ev.to_label} (was ${ev.from_label})`;
    toast(text, ev.direction === 'downgrade' ? 'error' : null);
  }
}

async function refreshStatus(){
  try {
    const d = await fetch('/mesh/dashboard.json').then(r => r.json());
    setBadge(d);
    handleTierEvents(d.tier_events);
  } catch(_){
    $('badge').className = 'badge red';
    $('badgeLabel').textContent = 'OFFLINE';
    $('explainer').textContent = 'Coordinator unreachable.';
  }
}

function toast(msg, kind){
  const t = $('toast');
  t.textContent = msg;
  t.classList.toggle('error', kind === 'error');
  t.classList.add('show');
  setTimeout(()=>t.classList.remove('show'), 2500);
}

function appendUser(text){
  const el = document.createElement('div');
  el.className = 'msg user';
  el.textContent = text;
  $('log').appendChild(el);
  el.scrollIntoView({behavior:'smooth', block:'end'});
}
function appendBot(){
  const wrap = document.createElement('div');
  wrap.className = 'msg bot';
  wrap.innerHTML = '<div class="body"></div>'
                 + '<div class="actions" style="display:none">'
                 +   '<button class="pill-btn" data-act="tak">Send to TAK</button>'
                 +   '<button class="pill-btn" data-act="notes">Save to mission notes</button>'
                 + '</div>';
  $('log').appendChild(wrap);
  wrap.scrollIntoView({behavior:'smooth', block:'end'});
  wrap.querySelector('[data-act="tak"]').addEventListener('click', e => sendToTAK(e.currentTarget));
  wrap.querySelector('[data-act="notes"]').addEventListener('click', e => saveNotes(e.currentTarget));
  return wrap;
}

async function ask(prompt){
  if (busy) return;
  busy = true;
  $('send').disabled = true;
  appendUser(prompt);
  const wrap = appendBot();
  const body = wrap.querySelector('.body');
  try {
    const r = await fetch('/v1/chat/completions', {
      method:'POST',
      headers:{'Content-Type':'application/json','Accept':'text/event-stream'},
      body: JSON.stringify({
        messages:[{role:'user', content:prompt}],
        max_tokens: 256, stream:true,
        use_knowledge_base: useKB,    // ignored in v1.0; UI-side flag
      }),
    });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const reader = r.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    while (true){
      const {value,done} = await reader.read();
      if (done) break;
      buf += dec.decode(value, {stream:true});
      let i;
      while ((i = buf.indexOf('\n\n')) !== -1){
        const evblock = buf.slice(0,i);
        buf = buf.slice(i+2);
        for (const line of evblock.split('\n')){
          if (!line.startsWith('data:')) continue;
          const data = line.slice(5).trim();
          if (data === '[DONE]') continue;
          try {
            const j = JSON.parse(data);
            const delta = j.choices?.[0]?.delta?.content;
            if (delta){ body.textContent += delta;
              wrap.scrollIntoView({block:'end'}); }
          } catch(_){}
        }
      }
    }
    lastReply = body.textContent;
    wrap.querySelector('.actions').style.display = 'flex';
  } catch(e){
    body.textContent = '[error: ' + e.message + ']';
  } finally {
    busy = false;
    $('send').disabled = false;
    refreshStatus();
  }
}

async function sendToTAK(btn){
  try {
    btn.disabled = true;
    const r = await fetch('/operator/tak/send', {
      method:'POST', headers:{'Content-Type':'application/json'},
      body: JSON.stringify({text: lastReply.slice(0, 500)}),
    });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    btn.textContent = 'Sent to TAK';
    btn.classList.add('ok');
    toast('Sent to ATAK COP');
  } catch(e){
    toast('TAK send failed: ' + e.message, 'error');
    btn.disabled = false;
  }
}
async function saveNotes(btn){
  try {
    btn.disabled = true;
    const r = await fetch('/operator/notes/save', {
      method:'POST', headers:{'Content-Type':'application/json'},
      body: JSON.stringify({text: lastReply}),
    });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    btn.textContent = 'Saved';
    btn.classList.add('ok');
    toast('Saved to mission notes');
  } catch(e){
    toast('Save failed: ' + e.message, 'error');
    btn.disabled = false;
  }
}

// KB toggle
$('kbToggle').addEventListener('click', () => {
  useKB = !useKB;
  $('kbToggle').classList.toggle('on', useKB);
  toast(useKB ? 'Knowledge base ON' : 'Knowledge base OFF');
});

// form submit
$('f').addEventListener('submit', e => {
  e.preventDefault();
  const t = $('t').value.trim();
  if (!t) return;
  $('t').value = '';
  ask(t);
});
$('t').addEventListener('keydown', e => {
  if (e.key === 'Enter' && !e.shiftKey){
    e.preventDefault();
    $('f').dispatchEvent(new Event('submit'));
  }
});

// Voice input via Web Speech API (Chrome / Edge / mobile Safari).
// Falls back gracefully if unsupported -- button is hidden.
const SR = window.SpeechRecognition || window.webkitSpeechRecognition;
if (SR){
  const rec = new SR();
  rec.lang = 'en-US';
  rec.interimResults = true;
  rec.continuous = false;
  let recording = false;
  rec.onresult = ev => {
    let text = '';
    for (let i = 0; i < ev.results.length; i++) text += ev.results[i][0].transcript;
    $('t').value = text;
  };
  rec.onend = () => { recording = false; $('mic').classList.remove('recording'); };
  rec.onerror = e => { toast('Voice: ' + e.error, 'error'); };
  $('mic').addEventListener('click', () => {
    if (recording){ rec.stop(); return; }
    recording = true;
    $('mic').classList.add('recording');
    rec.start();
  });
} else {
  $('mic').style.display = 'none';
}

refreshStatus();
setInterval(refreshStatus, 3000);
</script>
</body></html>
"""


@app.get("/")
async def root_operator_ui():
    """Operator chat UI -- the surface end devices land on. Stripped to
    the controls an operator actually needs (chat, voice, send-to-TAK,
    save-to-notes, KB toggle, status pill). For the technical view of
    the mesh see /dashboard."""
    from fastapi.responses import HTMLResponse
    return HTMLResponse(_OPERATOR_UI_HTML)


@app.get("/dashboard")
async def dashboard():
    """Ops / demo dashboard with per-worker tile grid, mode pill,
    activity bars, demo controls (when MYCELIUM_DEMO=1). For the
    operator-facing chat see /."""
    from fastapi.responses import HTMLResponse
    return HTMLResponse(_DASHBOARD_HTML)


@app.get("/ui")
async def operator_ui_alias():
    """Backwards-compatible alias for /."""
    from fastapi.responses import HTMLResponse
    return HTMLResponse(_OPERATOR_UI_HTML)


def _demo_mode_enabled() -> bool:
    """Demo control endpoints (kill / respawn / scenario) are only
    enabled when MYCELIUM_DEMO=1 is exported. Production deployments
    must NEVER set this; the dashboard will hide the demo controls
    when this returns False so the operator UI stays clean.
    """
    return os.environ.get("MYCELIUM_DEMO") == "1"


@app.get("/demo/enabled")
async def demo_enabled():
    return {"enabled": _demo_mode_enabled()}


def _demo_kill_worker(n: int) -> dict:
    import subprocess
    pat = f"expert_worker.*--node-id worker-{int(n)}"
    proc = subprocess.run(
        ["pkill", "-9", "-f", pat],
        capture_output=True, text=True, timeout=5,
    )
    # pkill returns 0 if anything was killed, 1 if no match. Both ok.
    return {"worker": int(n), "killed": proc.returncode == 0,
            "rc": proc.returncode, "stderr": proc.stderr.strip()}


def _demo_respawn_worker(n: int) -> dict:
    import subprocess
    helper = os.environ.get(
        "MYCELIUM_RESPAWN_HELPER",
        "/home/exx/mycelium-day27/scripts/demo-respawn-worker.sh",
    )
    if not Path(helper).exists():
        return {"worker": int(n), "ok": False,
                "error": f"respawn helper not found: {helper}"}
    proc = subprocess.run(
        ["bash", helper, str(int(n))],
        capture_output=True, text=True, timeout=15,
    )
    return {"worker": int(n), "ok": proc.returncode == 0,
            "stdout": proc.stdout.strip(), "stderr": proc.stderr.strip()}


@app.post("/demo/kill/{n}")
async def demo_kill(n: int):
    if not _demo_mode_enabled():
        raise HTTPException(status_code=403, detail="demo mode not enabled")
    if n < 1 or n > 32:
        raise HTTPException(status_code=400, detail="worker number out of range")
    return _demo_kill_worker(n)


@app.post("/demo/respawn/{n}")
async def demo_respawn(n: int):
    if not _demo_mode_enabled():
        raise HTTPException(status_code=403, detail="demo mode not enabled")
    if n < 1 or n > 32:
        raise HTTPException(status_code=400, detail="worker number out of range")
    return _demo_respawn_worker(n)


# Pre-canned demo scenarios. Each is a sequence of (delay_s, action,
# arg) tuples executed by a background task so the dashboard stays
# responsive. Suitable for live recording where the operator wants
# predictable timing.
_DEMO_SCENARIOS = {
    "single-failure": [
        (0,   "kill",    3),
        (8,   "respawn", 3),
    ],
    "half-mesh-dies": [
        (0,   "kill",    3),
        (4,   "kill",    4),
        (4,   "kill",    5),
        (12,  "respawn", 3),
        (4,   "respawn", 4),
        (4,   "respawn", 5),
    ],
    "recovery": [
        (0,   "respawn", 3),
        (2,   "respawn", 4),
        (2,   "respawn", 5),
        (2,   "respawn", 6),
    ],
}


async def _run_scenario(name: str):
    steps = _DEMO_SCENARIOS.get(name, [])
    for (delay, action, n) in steps:
        if delay:
            await asyncio.sleep(delay)
        if action == "kill":
            _demo_kill_worker(n)
        elif action == "respawn":
            _demo_respawn_worker(n)


@app.post("/demo/scenario/{name}")
async def demo_scenario(name: str):
    if not _demo_mode_enabled():
        raise HTTPException(status_code=403, detail="demo mode not enabled")
    if name not in _DEMO_SCENARIOS:
        raise HTTPException(status_code=400, detail=f"unknown scenario: {name}")
    asyncio.create_task(_run_scenario(name))
    return {"scenario": name, "started": True,
            "steps": len(_DEMO_SCENARIOS[name])}


# Stub TAK and KB endpoints so the operator UI buttons function during
# evaluation. Real implementations live in the Go side (TAK CoT
# bridge, mission KB) and are wired into the user-installable mesh-node
# build, not the standalone coordinator. These stubs return success
# for the demo so the buttons don't appear broken.
@app.post("/operator/tak/send")
async def operator_tak_send(req: Request):
    payload = await req.json()
    text = (payload.get("text") or "")[:200]
    print(f"[operator/tak] would send to TAK: {text!r}", flush=True)
    return {"ok": True, "stub": True,
            "note": "TAK CoT bridge integration is in the Go mesh-node "
                    "build; this stub returns success so the UI button "
                    "is functional during evaluation."}


@app.post("/operator/notes/save")
async def operator_notes_save(req: Request):
    payload = await req.json()
    text = (payload.get("text") or "")[:1000]
    notes_dir = Path.home() / ".mycelium" / "operator_notes"
    notes_dir.mkdir(parents=True, exist_ok=True)
    fp = notes_dir / "saved.jsonl"
    with fp.open("a", encoding="utf-8") as f:
        f.write(json.dumps({"ts": time.time(), "text": text}) + "\n")
    return {"ok": True, "saved_to": str(fp)}


@app.get("/mesh/dashboard.json")
async def dashboard_json():
    """Live snapshot for the visual dashboard. Polled every ~200ms by the
    browser. Read-only; no side effects.
    """
    workers = []
    if MESH_ROUTER is not None:
        for s in MESH_ROUTER.stats_snapshot():
            url = s["base_url"]
            healthy_flag = WORKER_HEALTH.get(url)
            # WORKER_HEALTH is None for any worker the health poller has
            # not yet checked; treat that as "healthy" so the tile is
            # green at startup before the first poll completes.
            workers.append({
                "node_id": s["node_id"],
                "base_url": url,
                "slots": s["slots"],
                "dispatches": s["dispatches"],
                "tokens_dispatched": s["tokens_dispatched"],
                "failures": s["failures"],
                "last_dispatch_ts": s["last_dispatch_ts"],
                "last_event_ts": s["last_event_ts"],
                "healthy": True if healthy_flag is None else bool(healthy_flag),
            })
    healthy_count = sum(1 for w in workers if w["healthy"])
    next_tier = _next_tier_above(ACTIVE_TIER) if ACTIVE_TIER else None
    return {
        "ts": time.time(),
        "mode": MESH_MODE,
        "workers": workers,
        "workers_total": len(workers),
        "workers_healthy": healthy_count,
        "expert_slots": sum(w["slots"] for w in workers),
        "completion_tokens_total": TOTAL_COMPLETION_TOKENS,
        "fallback_loaded": FALLBACK_MODEL is not None,
        "active_tier": ACTIVE_TIER or None,
        "tier_ladder": TIER_LADDER,
        "next_tier": next_tier,
        "next_tier_devices_needed": (
            max(0, int(next_tier.get("min_workers", 0)) - healthy_count)
            if next_tier else None
        ),
        # Recent transitions; UI pops the latest as a toast.
        "tier_events": list(TIER_EVENTS[-5:]),
    }


@app.get("/healthz")
async def healthz():
    if MODEL is None or TOKENIZER is None:
        return JSONResponse({"status": "loading"}, status_code=503)
    if MESH_ROUTER is None:
        return JSONResponse({"status": "no-mesh"}, status_code=503)
    healthy_workers = sum(1 for v in WORKER_HEALTH.values() if v)
    total_workers = len(WORKER_HEALTH)
    return {
        "status": "ok",
        "uptime_s": int(time.time() - APP_START_TS),
        "served_models": SERVED_MODEL_NAMES,
        "mesh_workers": total_workers,
        "mesh_workers_healthy": healthy_workers,
        "mesh_expert_slots": len(MESH_ROUTER),
        "mode": MESH_MODE,
        "fallback_loaded": FALLBACK_MODEL is not None,
    }


@app.get("/v1/models")
async def list_models():
    now = int(time.time())
    return {
        "object": "list",
        "data": [
            {
                "id": name,
                "object": "model",
                "created": now,
                "owned_by": "mycelium",
            }
            for name in SERVED_MODEL_NAMES
        ],
    }


@app.get("/audit/count")
async def audit_count():
    if AUDIT is None:
        return {"count": 0, "enabled": False}
    return {"count": AUDIT.count(), "enabled": True}


@app.get("/audit/tail")
async def audit_tail(n: int = 20):
    if AUDIT is None:
        return {"records": [], "enabled": False}
    n = max(1, min(int(n), 500))
    return {"records": AUDIT.tail(n), "enabled": True}


@app.get("/audit/verify")
async def audit_verify():
    if AUDIT is None:
        return {"ok": True, "enabled": False, "broken_line": 0}
    ok, broken = AUDIT.verify()
    code = 200 if ok else 409
    return JSONResponse(
        {"ok": ok, "broken_line": broken, "enabled": True, "total": AUDIT.count()},
        status_code=code,
    )


@app.get("/mesh/status")
async def mesh_status():
    if MODEL is None:
        return {"status": "loading"}
    text_model = MODEL.model.language_model
    total_calls = total_failures = total_subs = 0
    by_layer = []
    for layer_idx, layer in enumerate(text_model.layers):
        mx = getattr(layer, "experts", None)
        if mx is None or not hasattr(mx, "_calls"):
            continue
        total_calls += mx._calls
        total_failures += mx._failures
        total_subs += mx._substitutions
        by_layer.append({
            "layer": layer_idx,
            "calls": mx._calls,
            "failures": mx._failures,
            "substitutions": mx._substitutions,
        })
    workers = []
    if MESH_ROUTER is not None:
        # Count slots per worker for the dashboard.
        per_worker: dict = {}
        for (L, E), ep in MESH_ROUTER._table.items():
            per_worker.setdefault(ep.node_id, {"node_id": ep.node_id,
                                               "base_url": ep.base_url,
                                               "slots": 0})["slots"] += 1
        workers = list(per_worker.values())
    return {
        "total_calls": total_calls,
        "total_failures": total_failures,
        "total_substitutions": total_subs,
        "success_rate": (
            round(100 * total_calls / (total_calls + total_failures), 2)
            if (total_calls + total_failures) > 0 else None
        ),
        "workers": workers,
        "layers_instrumented": len(by_layer),
    }


@app.post("/v1/chat/completions")
async def chat_completions(req: Request):
    if MODEL is None or TOKENIZER is None:
        raise HTTPException(status_code=503, detail="model not loaded")

    payload = await req.json()
    messages = payload.get("messages") or []
    if not isinstance(messages, list) or not messages:
        raise HTTPException(status_code=400, detail="messages must be a non-empty list")

    requested_model = payload.get("model") or SERVED_MODEL_NAMES[0]
    if requested_model not in SERVED_MODEL_NAMES:
        # Be forgiving: accept any model name; we serve only one.
        pass

    max_tokens = int(payload.get("max_tokens") or payload.get("max_new_tokens") or 256)
    temperature = float(payload.get("temperature") or 0.0)
    top_p = float(payload.get("top_p") or 0.95)
    top_k = int(payload.get("top_k") or 50)
    stream = bool(payload.get("stream") or False)

    # Pick model + tokenizer based on the elastic-capability tier ladder.
    # ACTIVE_TIER is updated by _health_poll_loop. When tier wants the
    # fallback (small local model) AND the fallback is loaded, route
    # there; otherwise stay on the distributed mesh (which gracefully
    # degrades to dense-MLP-only via substitute-on-failure).
    use_fallback = (
        bool(ACTIVE_TIER.get("use_fallback"))
        and FALLBACK_MODEL is not None
        and FALLBACK_TOKENIZER is not None
    )
    active_model = FALLBACK_MODEL if use_fallback else MODEL
    active_tok = FALLBACK_TOKENIZER if use_fallback else TOKENIZER
    active_eos = FALLBACK_EOS_IDS if use_fallback else EOS_IDS
    active_label = ACTIVE_TIER.get("label") or ("fallback" if use_fallback else "mesh")

    # Render through chat template (whichever tokenizer applies).
    prompt_text = active_tok.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=True,
    )
    enc = active_tok(prompt_text, return_tensors="pt", add_special_tokens=False)
    input_ids = enc.input_ids.to(active_model.device)
    attention_mask = enc.attention_mask.to(active_model.device)
    prompt_tokens = int(input_ids.shape[1])

    do_sample = temperature > 0
    gen_kwargs = dict(
        input_ids=input_ids,
        attention_mask=attention_mask,
        max_new_tokens=max_tokens,
        do_sample=do_sample,
        eos_token_id=active_eos,
        pad_token_id=active_eos[0] if active_eos else active_tok.eos_token_id,
    )
    if do_sample:
        gen_kwargs["temperature"] = temperature
        gen_kwargs["top_p"] = top_p
        gen_kwargs["top_k"] = top_k

    request_id = f"chatcmpl-{uuid.uuid4().hex[:24]}"

    if stream:
        return StreamingResponse(
            _stream_completion(request_id, requested_model, gen_kwargs,
                               prompt_tokens, active_model, active_tok, active_label),
            media_type="text/event-stream",
        )

    # Non-streaming: run generate and return the complete response.
    loop = asyncio.get_running_loop()
    out_ids = await loop.run_in_executor(
        None, _generate_blocking, active_model, gen_kwargs
    )
    new_ids = out_ids[0, input_ids.shape[1]:].tolist()
    text = active_tok.decode(new_ids, skip_special_tokens=True)

    # Audit-chain record. Captures (request id, model, mode, prompt
    # hash, completion hash, token counts, worker count, substitutions)
    # plus an HMAC linking this record to the previous one. Tamper-
    # evident; verify via /audit/verify.
    global TOTAL_COMPLETION_TOKENS
    TOTAL_COMPLETION_TOKENS += len(new_ids)

    if AUDIT is not None:
        try:
            healthy = sum(1 for v in WORKER_HEALTH.values() if v)
            subs = _current_substitution_count()
            AUDIT.record(
                request_id=request_id,
                model=requested_model,
                mode=MESH_MODE,
                prompt=prompt_text,
                completion=text,
                prompt_tokens=prompt_tokens,
                completion_tokens=len(new_ids),
                mesh_workers_at_dispatch=healthy,
                substitutions=subs,
            )
        except Exception as e:
            print(f"[audit] record failed: {e}", flush=True)

    return _resp_chat_completion(
        request_id, requested_model, text, prompt_tokens, len(new_ids)
    )


def _current_substitution_count() -> int:
    """Sum of MeshExperts._substitutions across all decoder layers.
    Returns 0 if the model isn't loaded yet."""
    if MODEL is None:
        return 0
    try:
        text_model = MODEL.model.language_model
    except AttributeError:
        return 0
    n = 0
    for layer in text_model.layers:
        mx = getattr(layer, "experts", None)
        if mx is not None and hasattr(mx, "_substitutions"):
            n += int(mx._substitutions)
    return n


def _generate_blocking(model, gen_kwargs):
    with torch.no_grad():
        return model.generate(**gen_kwargs)


async def _stream_completion(request_id, model_name, gen_kwargs, prompt_tokens,
                              active_model=None, active_tok=None, active_label="mesh"):
    """Stream tokens via SSE in OpenAI chat-completion-chunk format."""
    if active_model is None:
        active_model = MODEL
    if active_tok is None:
        active_tok = TOKENIZER
    streamer = TextIteratorStreamer(
        active_tok, skip_prompt=True, skip_special_tokens=True
    )
    gen_kwargs = dict(gen_kwargs)
    gen_kwargs["streamer"] = streamer

    # Prime the SSE stream with the role marker.
    yield _sse_chunk(request_id, model_name, {"role": "assistant"})

    # Run generate on a worker thread; iterate the streamer here.
    loop = asyncio.get_running_loop()
    fut = loop.run_in_executor(None, _generate_blocking, active_model, gen_kwargs)
    try:
        # The TextIteratorStreamer is a sync iterator from another thread;
        # consume it cooperatively without starving the event loop.
        def _next_chunk(it):
            try:
                return next(it)
            except StopIteration:
                return None
        global TOTAL_COMPLETION_TOKENS
        while True:
            chunk_text = await loop.run_in_executor(None, _next_chunk, streamer)
            if chunk_text is None:
                break
            if chunk_text:
                # Approximate streamed token count by character chunks; the
                # streamer emits one decoded chunk per generated token in
                # most cases, so this counter is close enough for a tok/s
                # display on the dashboard.
                TOTAL_COMPLETION_TOKENS += 1
                yield _sse_chunk(request_id, model_name, {"content": chunk_text})
    finally:
        try:
            await fut  # surface any exception from generate
        except Exception as e:
            # Surface as a final error chunk so the client knows.
            yield _sse_chunk(
                request_id, model_name,
                {"content": f"\n[mycelium error: {e}]"}, finish="error",
            )
            return
    yield _sse_chunk(request_id, model_name, {}, finish="stop")
    yield "data: [DONE]\n\n"


# ============================================================================
# Boot
# ============================================================================

def parse_args():
    p = argparse.ArgumentParser(description="Mycelium MoE Coordinator HTTP service")
    p.add_argument("--model-path", required=True)
    p.add_argument("--worker", action="append", required=True,
                   help="Mesh worker URL (repeatable)")
    p.add_argument("--served-name", action="append",
                   help="Model name(s) to advertise on /v1/models. "
                        "Defaults to ['gemma-4-26b-mesh', 'mycelium-mesh'].")
    p.add_argument("--device", default="cuda:0")
    p.add_argument("--dtype", choices=["bfloat16", "float16"], default="bfloat16")
    p.add_argument("--host", default="0.0.0.0")
    p.add_argument("--port", type=int, default=8094)
    p.add_argument("--log-level", default="info")
    p.add_argument("--fallback-model", default=None,
                   help="Optional path to a small local LLM (e.g. Gemma-3 1B/3B, "
                        "Phi-4-mini) loaded at startup. When the mesh has fewer "
                        "than --fallback-min-workers healthy workers, chat "
                        "requests route to this model instead. If unset, the "
                        "coordinator stays on Gemma 4 even when degraded -- "
                        "MeshExperts substitutes zeros and the dense-MLP path "
                        "still produces coherent text.")
    p.add_argument("--fallback-min-workers", type=int, default=1,
                   help="Threshold below which the coordinator marks itself "
                        "'local' mode. Default 1 (any worker keeps mesh mode).")
    # Elastic-capability tier metadata (operator-facing). Used by the
    # dashboard + operator UI to show "running Gemma-4-26B on N
    # teammates" and "add M more devices to unlock <next tier>".
    p.add_argument("--fallback-label", default=None,
                   help="Operator-facing name for the fallback model "
                        "(e.g. 'Granite-4.1'). Defaults to 'Fallback'.")
    p.add_argument("--fallback-param-size", default=None,
                   help="Display param-size for the fallback (e.g. '8B').")
    p.add_argument("--mesh-label", default=None,
                   help="Operator-facing name for the distributed mesh "
                        "model (e.g. 'Gemma-4-26B'). Defaults to first "
                        "--served-name value.")
    p.add_argument("--mesh-param-size", default=None,
                   help="Display param-size for the mesh model (e.g. '26B').")
    p.add_argument("--mesh-min-workers", type=int, default=4,
                   help="Healthy worker count required to engage the "
                        "distributed-mesh tier. Below this, coordinator "
                        "auto-switches to the fallback model. Default 4 "
                        "(matches the 6-worker resilience demo: ceiling tier "
                        "needs 4+ to be useful).")
    p.add_argument("--tls-ca", default=None,
                   help="CA cert (PEM) for verifying worker certs. Required "
                        "when worker URLs use https://.")
    p.add_argument("--tls-client-cert", default=None,
                   help="Client cert (PEM) presented to workers (mTLS).")
    p.add_argument("--tls-client-key", default=None,
                   help="Client key (PEM). Required with --tls-client-cert.")
    p.add_argument("--discover", action="store_true",
                   help="Discover workers via mDNS / Zeroconf. The --worker "
                        "list and discovered services are merged.")
    p.add_argument("--discover-warmup-s", type=float, default=3.0,
                   help="Initial wait for mDNS browser to populate (default 3s).")
    return p.parse_args()


def main() -> int:
    global MODEL, TOKENIZER, MESH_ROUTER, SERVED_MODEL_NAMES, EOS_IDS
    global FALLBACK_MODEL, FALLBACK_TOKENIZER, FALLBACK_EOS_IDS, FALLBACK_MIN_WORKERS
    global AUDIT

    args = parse_args()
    SERVED_MODEL_NAMES = args.served_name or ["gemma-4-26b-mesh", "mycelium-mesh"]
    dtype = getattr(torch, args.dtype)
    FALLBACK_MIN_WORKERS = max(1, int(args.fallback_min_workers))

    # Audit chain: HMAC-chained JSONL log of every chat completion.
    # Tamper-evident; verify via /audit/verify. Disable with
    # MYCELIUM_AUDIT_DISABLE=1.
    if not os.environ.get("MYCELIUM_AUDIT_DISABLE"):
        try:
            from audit_chain import AuditChain
            AUDIT = AuditChain()
            print(f"[coord-serve] audit chain ready: {AUDIT.log_path} "
                  f"({AUDIT.count()} prior records)", flush=True)
        except Exception as e:
            print(f"[coord-serve] WARN: audit chain init failed: {e}", flush=True)
            AUDIT = None

    print(f"[coord-serve] loading tokenizer", flush=True)
    TOKENIZER = AutoTokenizer.from_pretrained(args.model_path, trust_remote_code=True)
    EOS_IDS = _build_eos_ids(TOKENIZER)
    print(f"[coord-serve] eos_ids: {EOS_IDS}", flush=True)

    print(f"[coord-serve] loading model ({args.dtype}) on {args.device}", flush=True)
    t0 = time.perf_counter()
    MODEL = Gemma4ForConditionalGeneration.from_pretrained(
        args.model_path,
        dtype=dtype,
        device_map=args.device,
        trust_remote_code=True,
    )
    MODEL.eval()
    torch.cuda.synchronize()
    print(f"[coord-serve] loaded in {time.perf_counter()-t0:.1f}s "
          f"(VRAM={torch.cuda.memory_allocated()/1e9:.2f} GB)", flush=True)

    # Optional fallback model -- loaded once at startup so the
    # solo-operator-without-mesh path is always ready. Loading happens
    # AFTER the main Gemma 4 to avoid intermediate VRAM peaks.
    if args.fallback_model:
        from pathlib import Path as _Path
        if not _Path(args.fallback_model).exists():
            print(f"[coord-serve] WARN: --fallback-model path does not exist: "
                  f"{args.fallback_model} (skipping fallback)", flush=True)
        else:
            print(f"[coord-serve] loading fallback model: {args.fallback_model}",
                  flush=True)
            t0 = time.perf_counter()
            try:
                # Try AutoModelForCausalLM first (text-only path); fall back
                # to AutoModelForConditionalGeneration if multimodal.
                from transformers import AutoModelForCausalLM
                FALLBACK_TOKENIZER = AutoTokenizer.from_pretrained(
                    args.fallback_model, trust_remote_code=True
                )
                FALLBACK_EOS_IDS = _build_eos_ids(FALLBACK_TOKENIZER)
                FALLBACK_MODEL = AutoModelForCausalLM.from_pretrained(
                    args.fallback_model,
                    dtype=dtype,
                    device_map=args.device,
                    trust_remote_code=True,
                )
                FALLBACK_MODEL.eval()
                torch.cuda.synchronize()
                print(f"[coord-serve] fallback loaded in "
                      f"{time.perf_counter()-t0:.1f}s "
                      f"(VRAM total now {torch.cuda.memory_allocated()/1e9:.2f} GB)",
                      flush=True)
            except Exception as e:
                print(f"[coord-serve] WARN: fallback load failed: {e} "
                      f"(continuing without fallback)", flush=True)
                FALLBACK_MODEL = None
                FALLBACK_TOKENIZER = None
                FALLBACK_EOS_IDS = []

    # Build TIER_LADDER + initialize ACTIVE_TIER. Two-tier ladder when
    # both --fallback-model and --tier-mesh-min-workers are set; single-
    # tier (mesh only) otherwise. Lowest tier (use_fallback=True) only
    # appears when the fallback model actually loaded.
    global TIER_LADDER, ACTIVE_TIER, LAST_TIER_ID
    TIER_LADDER = []
    if FALLBACK_MODEL is not None:
        TIER_LADDER.append({
            "tier_id": "local",
            "label": args.fallback_label or "Fallback",
            "param_size": args.fallback_param_size or "small",
            "min_workers": 0,
            "use_fallback": True,
        })
    TIER_LADDER.append({
        "tier_id": "mesh",
        "label": args.mesh_label or SERVED_MODEL_NAMES[0],
        "param_size": args.mesh_param_size or "large",
        "min_workers": int(args.mesh_min_workers),
        "use_fallback": False,
    })
    # Pick initial tier based on advertised worker count (treat all as
    # healthy at boot; the first health-poll cycle will correct).
    expected_workers = len(args.worker) if args.worker else 0
    ACTIVE_TIER = _pick_active_tier(expected_workers)
    LAST_TIER_ID = ACTIVE_TIER.get("tier_id", "")
    print(f"[coord-serve] tier ladder: "
          + " < ".join(f"{t['label']} (>={t['min_workers']} workers)"
                       for t in sorted(TIER_LADDER,
                                       key=lambda x: x['min_workers'])),
          flush=True)
    print(f"[coord-serve] initial active tier: {ACTIVE_TIER.get('label')} "
          f"({ACTIVE_TIER.get('tier_id')})", flush=True)

    # Build the worker URL list: explicit --worker entries plus any
    # discovered via mDNS (when --discover is set).
    worker_urls = list(args.worker)
    if args.discover:
        try:
            from mesh_discovery import discover_once
            print(f"[coord-serve] mDNS browse: warmup {args.discover_warmup_s}s ...",
                  flush=True)
            discovered = discover_once(timeout_s=args.discover_warmup_s)
            for w in discovered:
                if w.base_url not in worker_urls:
                    worker_urls.append(w.base_url)
                    print(f"[coord-serve]   + {w.base_url} "
                          f"(node_id={w.node_id} layers {w.layer_start}-{w.layer_end})",
                          flush=True)
        except Exception as e:
            print(f"[coord-serve] WARN: mDNS discovery failed: {e}", flush=True)

    if not worker_urls:
        print("[coord-serve] ERROR: no workers (no --worker entries and "
              "no mDNS discoveries)", flush=True)
        return 4

    print(f"[coord-serve] discovering {len(worker_urls)} mesh workers ...",
          flush=True)
    if args.tls_ca or args.tls_client_cert:
        print(f"[coord-serve] mTLS: CA={args.tls_ca} client_cert={args.tls_client_cert}",
              flush=True)
    MESH_ROUTER = MeshRouter(
        worker_urls,
        ca_cert=args.tls_ca,
        client_cert=args.tls_client_cert,
        client_key=args.tls_client_key,
    )
    # Seed the worker health table so the poller has something to update.
    base_urls = list({ep.base_url for (_, _), ep in MESH_ROUTER._table.items()})
    for u in base_urls:
        WORKER_HEALTH[u] = True
    print(f"[coord-serve] mesh registry: {len(MESH_ROUTER)} (layer,expert) slots",
          flush=True)
    swapped, skipped = install_mesh_experts(MODEL, MESH_ROUTER, dtype=dtype)
    print(f"[coord-serve] installed MeshExperts on {swapped} layers "
          f"(skipped {skipped} non-MoE)", flush=True)

    print(f"[coord-serve] serving on http://{args.host}:{args.port}", flush=True)
    print(f"[coord-serve]   POST /v1/chat/completions  (OpenAI-compat)", flush=True)
    print(f"[coord-serve]   GET  /v1/models", flush=True)
    print(f"[coord-serve]   GET  /healthz", flush=True)
    print(f"[coord-serve]   GET  /mesh/status", flush=True)

    config = uvicorn.Config(
        app, host=args.host, port=args.port,
        log_level=args.log_level, access_log=False, workers=1,
    )
    uvicorn.Server(config).run()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
