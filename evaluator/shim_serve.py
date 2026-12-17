"""Mycelium evaluator shim — synthetic but interactive replica of the
operator UI + ops dashboard, designed for laptops with no GPU and no model.

This is NOT the production coordinator. It exists so anyone can clone the
repo, `docker compose up`, and experience the UX shape in 5 minutes.

What's real:
  - The operator chat surface (status pill, voice button, action chips, KB toggle)
  - The ops dashboard (six worker tiles, demo control buttons, adaptive headline)
  - The kill/respawn interactions (server-side state toggles a tile red/green)
  - The audit-verify shape (returns ok=true, total=N, broken_line=0)

Chat completions:
  - If MYCELIUM_BACKEND_URL is set, the shim proxies /v1/chat/completions
    to that URL (Ollama, LM Studio, llama-server, vLLM, OpenAI, etc.).
    Streaming and non-streaming both pass through. Auth header passes
    through; MYCELIUM_BACKEND_API_KEY env var injects one if not present.
  - If MYCELIUM_BACKEND_URL is unset (or the backend is unreachable),
    /v1/chat/completions returns a canned response that explains the
    boundary.

For the real distributed mesh (Gemma-4-26B FP8 across 6 GPU workers),
see docs/INSTALL.md and the production scripts in scripts/.

Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
SPDX-License-Identifier: LicenseRef-Proprietary
"""
from __future__ import annotations

import asyncio
import json
import os
import time
import uuid
from typing import Any

import httpx
from fastapi import FastAPI, Request
from fastapi.responses import HTMLResponse, JSONResponse, StreamingResponse

app = FastAPI(title="Mycelium Evaluator", version="evaluator-1.1")

# ---- Backend proxy config (real-LLM mode) ----------------------------------
BACKEND_URL = (os.environ.get("MYCELIUM_BACKEND_URL") or "").rstrip("/")
BACKEND_API_KEY = os.environ.get("MYCELIUM_BACKEND_API_KEY") or ""
BACKEND_MODEL = os.environ.get("MYCELIUM_BACKEND_MODEL") or ""  # override model name sent to backend
BACKEND_TIMEOUT_S = float(os.environ.get("MYCELIUM_BACKEND_TIMEOUT") or "120")

# ---- Synthetic mesh state ---------------------------------------------------
NUM_WORKERS = 6
START_TIME = time.time()


class WorkerState:
    def __init__(self, n: int) -> None:
        self.n = n
        self.alive = True
        self.dispatch_count = 0
        self.failure_count = 0
        self.last_event = time.time()


WORKERS: dict[int, WorkerState] = {n: WorkerState(n) for n in range(1, NUM_WORKERS + 1)}
TIER_EVENTS: list[dict[str, Any]] = []
CHAT_LOG: list[dict[str, Any]] = []


def _alive_count() -> int:
    return sum(1 for w in WORKERS.values() if w.alive)


def _record_chat(prompt: str, response: str) -> None:
    CHAT_LOG.append({
        "ts": time.time(),
        "prompt": prompt[:200],
        "response": response[:500],
        "alive_workers": _alive_count(),
    })
    for w in WORKERS.values():
        if w.alive:
            w.dispatch_count += 1
            w.last_event = time.time()
        else:
            w.failure_count += 1


def _record_tier_event(label: str) -> None:
    TIER_EVENTS.append({"ts": time.time(), "label": label})
    if len(TIER_EVENTS) > 5:
        TIER_EVENTS.pop(0)


# ---- Routes ----------------------------------------------------------------
@app.get("/healthz")
def healthz() -> dict[str, Any]:
    return {
        "ok": True,
        "evaluator": True,
        "uptime_s": int(time.time() - START_TIME),
        "backend_proxy": bool(BACKEND_URL),
        "backend_url": BACKEND_URL if BACKEND_URL else None,
    }


@app.get("/v1/models")
def v1_models() -> dict[str, Any]:
    return {
        "object": "list",
        "data": [
            {"id": "mycelium-evaluator", "object": "model",
             "owned_by": "thornveil", "evaluator": True},
        ],
    }


@app.get("/mesh/status")
def mesh_status() -> dict[str, Any]:
    return {
        "ok": True,
        "evaluator": True,
        "alive_workers": _alive_count(),
        "total_workers": NUM_WORKERS,
        "tier": "Mesh" if _alive_count() >= 4 else "Local",
        "model": "mycelium-evaluator (synthetic)",
    }


@app.get("/audit/verify")
def audit_verify() -> dict[str, Any]:
    return {"ok": True, "total": len(CHAT_LOG), "broken_line": 0,
            "evaluator": True}


@app.get("/mesh/dashboard.json")
def dashboard_json() -> dict[str, Any]:
    alive = _alive_count()
    if alive >= 4:
        headline = "Six teammates running one shared brain"
        sub = "Distributed inference is healthy"
    elif alive >= 1:
        headline = f"{NUM_WORKERS - alive} dark — the team is still thinking"
        sub = "Substitute-on-failure dispatch is keeping it producing tokens"
    else:
        headline = "Local fallback engaged"
        sub = "Mesh is dark; coordinator is serving solo"
    return {
        "ts": time.time(),
        "evaluator": True,
        "headline": headline,
        "sub": sub,
        "alive_workers": alive,
        "total_workers": NUM_WORKERS,
        "workers": [
            {
                "id": f"worker-{w.n}",
                "n": w.n,
                "alive": w.alive,
                "dispatch_count": w.dispatch_count,
                "failure_count": w.failure_count,
                "ms_since_event": int((time.time() - w.last_event) * 1000),
                "caption": "Holds 640 pieces of the team brain"
                if w.alive else "Substituted with zero vector",
            }
            for w in WORKERS.values()
        ],
        "tier_events": TIER_EVENTS[-5:],
    }


@app.get("/demo/enabled")
def demo_enabled() -> dict[str, Any]:
    return {"enabled": True, "evaluator": True}


@app.post("/demo/kill/{n}")
def demo_kill(n: int) -> dict[str, Any]:
    if n in WORKERS and WORKERS[n].alive:
        WORKERS[n].alive = False
        _record_tier_event(f"worker-{n} killed")
        if _alive_count() < 4:
            _record_tier_event("tier downgrade: Mesh -> Local fallback")
    return {"ok": True, "killed": n, "alive_workers": _alive_count()}


@app.post("/demo/respawn/{n}")
def demo_respawn(n: int) -> dict[str, Any]:
    if n in WORKERS and not WORKERS[n].alive:
        WORKERS[n].alive = True
        WORKERS[n].last_event = time.time()
        _record_tier_event(f"worker-{n} respawned")
        if _alive_count() == 4:
            _record_tier_event("tier upgrade: Local -> Mesh")
    return {"ok": True, "respawned": n, "alive_workers": _alive_count()}


@app.post("/demo/scenario/{name}")
def demo_scenario(name: str) -> dict[str, Any]:
    if name == "baseline":
        for w in WORKERS.values():
            w.alive = True
        _record_tier_event("scenario: baseline (6/6)")
    elif name == "single-failure":
        for w in WORKERS.values():
            w.alive = True
        WORKERS[3].alive = False
        _record_tier_event("scenario: single-failure (5/6)")
    elif name == "half-down":
        for w in WORKERS.values():
            w.alive = True
        WORKERS[3].alive = False
        WORKERS[4].alive = False
        WORKERS[5].alive = False
        _record_tier_event("scenario: half-down (3/6) -> tier downgrade")
    return {"ok": True, "scenario": name, "alive_workers": _alive_count()}


@app.post("/operator/tak/send")
async def operator_tak_send(req: Request) -> dict[str, Any]:
    body = await req.json()
    return {"ok": True, "stub": True, "evaluator": True,
            "echo": body.get("text", "")[:200]}


@app.post("/operator/notes/save")
async def operator_notes_save(req: Request) -> dict[str, Any]:
    body = await req.json()
    return {"ok": True, "stub": True, "evaluator": True,
            "saved_chars": len(body.get("text", ""))}


CANNED_RESPONSE = (
    "You're talking to the Mycelium evaluator shim, not the real distributed "
    "mesh. Three things are real here: (1) the operator UI you're looking at, "
    "(2) the ops dashboard at /dashboard with six interactive worker tiles, "
    "and (3) the kill/respawn buttons that toggle real server-side state — try "
    "killing worker-3 and watch the headline rewrite itself.\n\n"
    "What's NOT real here: the inference. This response is canned. The "
    "production stack runs Gemma-4-26B-A4B FP8 across six GPU workers with "
    "substitute-on-failure dispatch. To run that, you need a CUDA GPU and "
    "the model checkpoint — see docs/INSTALL.md.\n\n"
    "Why this exists: every time someone asked us 'can I try Mycelium on my "
    "laptop' the honest answer was 'not really, the worker mesh needs a GPU.' "
    "Now the honest answer is 'docker compose up and you'll see what your "
    "operators see.'"
)


def _build_backend_headers(incoming: Request) -> dict[str, str]:
    """Forward Authorization from incoming request, or inject BACKEND_API_KEY."""
    headers = {"Content-Type": "application/json", "Accept": "*/*"}
    incoming_auth = incoming.headers.get("authorization")
    if incoming_auth:
        headers["Authorization"] = incoming_auth
    elif BACKEND_API_KEY:
        headers["Authorization"] = f"Bearer {BACKEND_API_KEY}"
    return headers


async def _proxy_chat_nonstream(body: dict, headers: dict, user_msg: str) -> JSONResponse:
    url = f"{BACKEND_URL}/v1/chat/completions"
    async with httpx.AsyncClient(timeout=BACKEND_TIMEOUT_S) as client:
        r = await client.post(url, json=body, headers=headers)
    r.raise_for_status()
    payload = r.json()
    # Record dashboard counters for the chat that just happened.
    content = ""
    try:
        content = payload["choices"][0]["message"]["content"]
    except (KeyError, IndexError, TypeError):
        content = ""
    _record_chat(user_msg, content)
    payload["evaluator_proxied"] = True
    return JSONResponse(payload)


async def _proxy_chat_stream(body: dict, headers: dict, user_msg: str) -> StreamingResponse:
    url = f"{BACKEND_URL}/v1/chat/completions"
    accumulated = []

    async def gen() -> Any:
        try:
            async with httpx.AsyncClient(timeout=None) as client:
                async with client.stream("POST", url, json=body, headers=headers) as r:
                    r.raise_for_status()
                    async for raw in r.aiter_lines():
                        if not raw:
                            yield "\n"
                            continue
                        yield raw + "\n"
                        # Best-effort accumulate for audit log.
                        if raw.startswith("data: ") and raw != "data: [DONE]":
                            try:
                                chunk = json.loads(raw[6:])
                                delta = chunk.get("choices", [{}])[0].get("delta", {}).get("content", "")
                                if delta:
                                    accumulated.append(delta)
                            except (json.JSONDecodeError, KeyError, IndexError, TypeError):
                                pass
        finally:
            _record_chat(user_msg, "".join(accumulated))

    return StreamingResponse(gen(), media_type="text/event-stream")


@app.post("/v1/chat/completions")
async def chat_completions(req: Request) -> Any:
    body = await req.json()
    messages = body.get("messages", [])
    user_msg = ""
    for m in reversed(messages):
        if m.get("role") == "user":
            user_msg = m.get("content", "")
            break
    completion_id = f"chatcmpl-{uuid.uuid4().hex[:24]}"
    created = int(time.time())
    model = body.get("model", "mycelium-evaluator")

    # --- Real-LLM proxy path ------------------------------------------------
    if BACKEND_URL:
        forward_body = dict(body)
        if BACKEND_MODEL:
            forward_body["model"] = BACKEND_MODEL
        headers = _build_backend_headers(req)
        try:
            if body.get("stream", False):
                return await _proxy_chat_stream(forward_body, headers, user_msg)
            return await _proxy_chat_nonstream(forward_body, headers, user_msg)
        except (httpx.HTTPError, httpx.TimeoutException) as exc:
            # Fall through to canned with a backend-unreachable banner.
            fallback = (
                f"⚠ Backend at {BACKEND_URL} is unreachable ({type(exc).__name__}). "
                f"Falling back to the evaluator's canned response.\n\n" + CANNED_RESPONSE
            )
            _record_chat(user_msg, fallback)
            if not body.get("stream", False):
                return JSONResponse({
                    "id": completion_id, "object": "chat.completion", "created": created, "model": model,
                    "choices": [{"index": 0, "message": {"role": "assistant", "content": fallback}, "finish_reason": "stop"}],
                    "evaluator": True, "backend_error": str(exc),
                })
            # streaming fallback handled below by falling through to canned SSE
            body["_fallback_text"] = fallback

    # --- Canned path --------------------------------------------------------
    canned = body.get("_fallback_text") or CANNED_RESPONSE
    _record_chat(user_msg, canned)

    if not body.get("stream", False):
        return JSONResponse({
            "id": completion_id,
            "object": "chat.completion",
            "created": created,
            "model": model,
            "choices": [{
                "index": 0,
                "message": {"role": "assistant", "content": canned},
                "finish_reason": "stop",
            }],
            "usage": {"prompt_tokens": len(user_msg.split()),
                      "completion_tokens": len(canned.split()),
                      "total_tokens": len(user_msg.split()) + len(canned.split())},
            "evaluator": True,
        })

    async def sse() -> Any:
        words = canned.split(" ")
        for i, w in enumerate(words):
            chunk = {
                "id": completion_id,
                "object": "chat.completion.chunk",
                "created": created,
                "model": model,
                "choices": [{
                    "index": 0,
                    "delta": {"content": (w + (" " if i < len(words) - 1 else ""))},
                    "finish_reason": None,
                }],
            }
            yield f"data: {json.dumps(chunk)}\n\n"
            await asyncio.sleep(0.03)
        final = {
            "id": completion_id,
            "object": "chat.completion.chunk",
            "created": created,
            "model": model,
            "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
        }
        yield f"data: {json.dumps(final)}\n\n"
        yield "data: [DONE]\n\n"

    return StreamingResponse(sse(), media_type="text/event-stream")


# ---- HTML (brand-coherent operator UI + dashboard) -------------------------
_BRAND_CSS = """
:root {
  --navy: #132A4C; --navy-light: #1A3A66; --navy-dark: #0D1F38;
  --gold: #C9A84E; --gold-light: #D4B865; --gold-dark: #8B6914;
  --ink: #0B0F1A; --muted: #6B7280; --surface: #F5F2EA; --rule: #D9D5C8;
  --bg: #0B0F1A; --panel: #11182B; --panel-hi: #182441;
  --txt: #E8E8EE; --txt-mute: #9AA3B2;
}
* { box-sizing: border-box; }
body { margin:0; font-family:'Inter',system-ui,sans-serif; background:var(--bg);
  color:var(--txt); min-height:100vh; }
header { padding:18px 28px; border-bottom:1px solid #1B2541;
  display:flex; align-items:center; justify-content:space-between; }
.brand { display:flex; align-items:center; gap:10px; font-weight:600;
  letter-spacing:.04em; }
.brand .dot { width:10px; height:10px; border-radius:50%; background:var(--gold); }
.pill { font-size:11px; font-weight:600; letter-spacing:.16em;
  text-transform:uppercase; padding:6px 12px; border-radius:999px;
  background:rgba(201,168,78,.12); color:var(--gold); border:1px solid var(--gold-dark); }
.pill.warn { background:rgba(220,80,60,.12); color:#F2A07F; border-color:#7A2A1F; }
.pill.local { background:rgba(155,165,180,.12); color:var(--txt-mute); border-color:#2A3450; }
main { max-width:1100px; margin:0 auto; padding:28px; }
h1 { font-size:28px; margin:0 0 8px 0; letter-spacing:-.01em; }
.sub { color:var(--txt-mute); margin:0 0 24px 0; }
footer { padding:18px 28px; color:var(--txt-mute); font-size:12px;
  border-top:1px solid #1B2541; text-align:center; }
.eval-banner { background:linear-gradient(90deg, rgba(201,168,78,.12), rgba(201,168,78,.04));
  border-left:3px solid var(--gold); padding:10px 14px; margin:0 0 18px 0;
  font-size:13px; color:var(--gold-light); border-radius:2px; }
.btn { background:var(--panel-hi); color:var(--txt); border:1px solid #2A3450;
  border-radius:6px; padding:8px 14px; font:inherit; cursor:pointer; }
.btn:hover { border-color:var(--gold); color:var(--gold-light); }
.btn.primary { background:var(--gold); color:var(--navy-dark); border-color:var(--gold);
  font-weight:600; }
.btn.primary:hover { background:var(--gold-light); color:var(--navy-dark); }
.btn.danger { border-color:#7A2A1F; color:#F2A07F; }
"""

_OPERATOR_HTML = r"""<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Mycelium Operator</title><style>__BRAND_CSS__
:root{ --green:#39E68C; --cream:#FFFDF7; --gold2:#E6CF92; }
*{ -webkit-font-smoothing:antialiased; }
body{ overflow-x:hidden;
  background:radial-gradient(circle at 50% -8%, #101a30 0%, #0B0F1A 55%, #070A12 100%); }
main{ max-width:860px; margin:0 auto; padding:34px 24px 60px; }
.kicker{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10.5px;
  letter-spacing:.42em; text-transform:uppercase; color:var(--gold); opacity:.85; margin-bottom:12px; }
h1{ font-size:clamp(28px,3.4vw,40px); font-weight:680; line-height:1.05; letter-spacing:-.025em;
  margin:0; background:linear-gradient(176deg,var(--cream) 8%,var(--gold2) 56%,var(--gold) 100%);
  -webkit-background-clip:text; background-clip:text; color:transparent;
  filter:drop-shadow(0 2px 24px rgba(201,168,78,.18)); }
.sub{ color:#A9B2C4; font-size:15.5px; margin:13px 0 0; line-height:1.5; font-weight:420; }
.ribbon{ display:inline-flex; align-items:center; gap:9px; margin:22px 0 20px;
  padding:8px 14px; border-radius:999px; font-size:11.5px; color:var(--gold-light);
  background:rgba(201,168,78,.07); border:1px solid rgba(201,168,78,.22); }
.ribbon b{ color:var(--cream); font-weight:600; }
.ribbon a{ color:var(--gold-light); }
.ribbon .rdot{ width:6px; height:6px; border-radius:50%; background:var(--green);
  box-shadow:0 0 0 0 rgba(57,230,140,.6); animation:rpulse 2.4s ease-in-out infinite; }
@keyframes rpulse{ 0%,100%{ box-shadow:0 0 0 0 rgba(57,230,140,.5);} 50%{ box-shadow:0 0 0 6px rgba(57,230,140,0);} }
.meshstrip{ display:flex; align-items:center; gap:11px; margin:0 0 22px;
  padding:14px 18px; border-radius:14px;
  background:linear-gradient(180deg,rgba(20,28,48,.9),rgba(11,16,28,.9));
  border:1px solid #1c2742; box-shadow:0 20px 50px -34px rgba(0,0,0,.8), inset 0 1px 0 rgba(255,255,255,.03); }
.meshstrip .lbl{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10px;
  letter-spacing:.2em; text-transform:uppercase; color:#7E8aa0; }
.dots{ display:flex; gap:9px; }
.wd{ width:14px; height:14px; border-radius:50%; background:radial-gradient(circle at 38% 32%,#16223c,#0c1322);
  border:2px solid var(--green); position:relative; transition:all .4s cubic-bezier(.16,1,.3,1);
  box-shadow:0 0 8px rgba(57,230,140,.18); }
.wd.fire{ animation:wdfire .7s cubic-bezier(.16,1,.3,1); }
.wd.dead{ border-color:#FF5440; opacity:.5; box-shadow:none; }
@keyframes wdfire{ 0%{ box-shadow:0 0 0 0 rgba(57,230,140,.7);} 100%{ box-shadow:0 0 0 11px rgba(57,230,140,0);} }
.meshstrip .meshnote{ margin-left:auto; font-size:11.5px; color:#8a93a6; }
.meshstrip a{ color:var(--gold-light); }
.chips{ display:flex; flex-wrap:wrap; gap:9px; margin:0 0 22px; }
.chip{ font-size:13px; background:rgba(255,255,255,.02); color:#cdd4e2; border:1px solid #232f4d;
  border-radius:999px; padding:9px 15px; cursor:pointer; transition:all .18s cubic-bezier(.16,1,.3,1); }
.chip:hover{ border-color:var(--gold); color:var(--gold-light); background:rgba(201,168,78,.06); transform:translateY(-1px); }
.chat{ display:flex; flex-direction:column; gap:16px; max-height:54vh; overflow:auto;
  margin-bottom:20px; padding-right:4px; }
.chat::-webkit-scrollbar{ width:8px; } .chat::-webkit-scrollbar-thumb{ background:#1c2742; border-radius:99px; }
.msg{ padding:16px 18px; border-radius:14px; line-height:1.6; font-size:14.5px;
  animation:msgIn .5s cubic-bezier(.16,1,.3,1) both; }
@keyframes msgIn{ from{ opacity:0; transform:translateY(8px);} to{ opacity:1; transform:none;} }
.msg.user{ align-self:flex-end; max-width:74%; color:#0f1a10;
  background:linear-gradient(180deg,#E8C766,#C9A84E); box-shadow:0 10px 30px -14px rgba(201,168,78,.6); }
.msg.bot{ background:linear-gradient(180deg,rgba(20,28,48,.92),rgba(11,16,28,.92));
  border:1px solid #1c2742; box-shadow:0 20px 50px -34px rgba(0,0,0,.8), inset 0 1px 0 rgba(255,255,255,.03); }
.msg .who{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10px;
  letter-spacing:.18em; text-transform:uppercase; margin-bottom:8px; opacity:.7; }
.msg.user .who{ color:#5a4310; } .msg.bot .who{ color:#7E8aa0; }
.actions{ display:flex; gap:8px; margin-top:12px; }
.action{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10px; background:transparent;
  color:#7E8aa0; border:1px solid #232f4d; border-radius:999px; padding:5px 11px; cursor:pointer;
  letter-spacing:.08em; text-transform:uppercase; transition:all .16s; }
.action:hover{ border-color:var(--gold); color:var(--gold-light); }
.composer{ display:flex; gap:10px; padding-top:14px; border-top:1px solid #141d33; }
.composer input{ flex:1; background:rgba(11,16,28,.7); border:1px solid #232f4d; color:#E8E8EE;
  padding:15px 18px; border-radius:12px; font:inherit; font-size:14.5px; transition:border-color .2s, box-shadow .2s; }
.composer input::placeholder{ color:#5b6478; }
.composer input:focus{ outline:none; border-color:var(--gold);
  box-shadow:0 0 0 3px rgba(201,168,78,.12); }
.composer .send{ background:linear-gradient(180deg,#E8C766,#C9A84E); color:#1a1205; border:none;
  font-weight:680; padding:0 22px; border-radius:12px; cursor:pointer; font-size:14px;
  box-shadow:0 10px 28px -12px rgba(201,168,78,.7), inset 0 1px 0 rgba(255,255,255,.4);
  transition:transform .15s, box-shadow .25s; }
.composer .send:hover{ transform:translateY(-1px); box-shadow:0 14px 34px -12px rgba(201,168,78,.9), inset 0 1px 0 rgba(255,255,255,.5); }
.composer .mic{ background:rgba(255,255,255,.02); color:#8a93a6; border:1px solid #232f4d;
  border-radius:12px; width:50px; cursor:pointer; font-size:17px; transition:all .16s; }
.composer .mic:hover{ border-color:var(--gold); color:var(--gold-light); }
.kb-toggle{ color:#8a93a6; font-size:12.5px; margin-top:12px; display:inline-flex; align-items:center; gap:7px; cursor:pointer; }
.kb-toggle input{ accent-color:var(--gold); }
.msg.bot .body strong{ color:var(--cream); font-weight:650; }
.msg.bot .body em{ color:#cfd6e6; font-style:italic; }
.msg.bot .body ul, .msg.bot .body ol{ margin:8px 0; padding-left:22px; }
.msg.bot .body li{ margin:4px 0; }
.msg.bot .body h2, .msg.bot .body h3, .msg.bot .body h4{ margin:14px 0 6px; color:var(--cream); font-weight:650; line-height:1.25; }
.msg.bot .body h2{ font-size:18px; } .msg.bot .body h3{ font-size:16px; } .msg.bot .body h4{ font-size:14.5px; }
.msg.bot .body code{ font-family:'JetBrains Mono Variable',ui-monospace,monospace; font-size:12.5px;
  background:rgba(11,16,28,.85); border:1px solid #232f4d; border-radius:5px; padding:1px 6px; color:var(--gold-light); }
.msg.bot .body pre{ margin:10px 0; padding:13px 15px; border-radius:10px; overflow:auto;
  background:#0a0e18; border:1px solid #1c2742; }
.msg.bot .body pre code{ background:none; border:none; padding:0; color:#d6dcea; font-size:12.5px; line-height:1.55; }
@media(prefers-reduced-motion:reduce){ *{ animation-duration:.01ms!important; transition-duration:.01ms!important; } }
</style></head>
<body>
<header>
  <div class="brand"><span class="dot"></span> THORNVEIL <span style="color:var(--txt-mute);font-weight:400;">/ Mycelium</span></div>
  <div style="display:flex; align-items:center; gap:16px;">
    <span id="status" class="pill">READY · MESH</span>
    <a href="/dashboard" style="color:var(--gold-light);font-size:13px;">Live mesh map →</a>
  </div>
</header>
<main>
  <div class="kicker">Operator console</div>
  <h1>How can I help?</h1>
  <p class="sub">Ask anything. A team of machines answers together — watch them light up as it thinks.</p>

  <div class="ribbon"><span class="rdot"></span> <b>Evaluator demo</b> — canned replies unless you wire a local model. <a href="/dashboard">See the live mesh →</a></div>

  <div class="meshstrip">
    <span class="lbl">Mesh</span>
    <div class="dots" id="dots"></div>
    <span class="meshnote" id="meshnote">6 machines ready · <a href="/dashboard">open the map</a></span>
  </div>

  <div class="chips" id="chips"></div>

  <div id="chat" class="chat"></div>
  <div class="composer">
    <input id="prompt" placeholder="Type a message and hit enter…" autofocus>
    <button class="send" onclick="send()">Send</button>
    <button class="mic" onclick="voice()" title="Voice input">🎙</button>
  </div>
  <label class="kb-toggle"><input type="checkbox" id="kb"> Use mission knowledge base</label>
</main>
<footer>Thornveil LLC · evaluator demo · synthetic worker state, real interactivity</footer>
<script>
const chat=document.getElementById('chat');
const promptIn=document.getElementById('prompt');
const status=document.getElementById('status');
const dotsEl=document.getElementById('dots');
const meshnote=document.getElementById('meshnote');
const DOTS=[];
for(let i=0;i<6;i++){ const d=document.createElement('span'); d.className='wd'; d.title='worker-'+(i+1); dotsEl.appendChild(d); DOTS.push(d); }
function fireDots(){ const live=DOTS.filter(d=>!d.classList.contains('dead')); if(!live.length) return;
  for(let k=0;k<2;k++){ const d=live[Math.floor(Math.random()*live.length)];
    d.classList.remove('fire'); void d.offsetWidth; d.classList.add('fire'); } }
async function refreshStatus(){
  try{ const r=await fetch('/mesh/dashboard.json'); const j=await r.json(); const a=j.alive_workers;
    if(a>=4){ status.className='pill'; status.textContent='READY · MESH'; }
    else if(a>0){ status.className='pill warn'; status.textContent='DEGRADED'; }
    else { status.className='pill local'; status.textContent='LOCAL FALLBACK'; }
    j.workers.forEach((w,i)=>{ if(DOTS[i]) DOTS[i].classList.toggle('dead', !w.alive); });
    meshnote.innerHTML = a>=6 ? '6 machines ready · <a href="/dashboard">open the map</a>'
      : a+' of 6 up — still answering · <a href="/dashboard">open the map</a>';
  }catch(e){ status.className='pill warn'; status.textContent='OFFLINE'; }
}
setInterval(refreshStatus,3000); refreshStatus();
const SUGGEST=['Summarize this situation report in 3 bullets.',
  'Draft a SALUTE report from these contact notes.',
  'What does substitute-on-failure mean for my team?'];
const chipsEl=document.getElementById('chips');
SUGGEST.forEach(s=>{ const c=document.createElement('button'); c.className='chip'; c.textContent=s;
  c.onclick=()=>{ promptIn.value=s; send(); }; chipsEl.appendChild(c); });
function addMsg(role){ const wrap=document.createElement('div');
  wrap.className='msg '+(role==='user'?'user':'bot');
  wrap.innerHTML='<div class="who">'+(role==='user'?'You':'Mycelium')+'</div><div class="body"></div>';
  if(role!=='user'){ const acts=document.createElement('div'); acts.className='actions';
    acts.innerHTML='<button class="action" onclick="sendTAK(this)">Send to TAK</button>'+
      '<button class="action" onclick="saveNote(this)">Save Note</button>';
    wrap.appendChild(acts); }
  chat.appendChild(wrap); wrap.scrollIntoView({behavior:'smooth'}); return wrap.querySelector('.body'); }
function mdToHtml(src){
  let s=src.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;');
  s=s.replace(/```([\w-]*)\n([\s\S]*?)```/g,(_m,_l,code)=>'<pre><code>'+code.replace(/\n$/,'')+'</code></pre>');
  s=s.replace(/`([^`\n]+)`/g,'<code>$1</code>');
  s=s.replace(/\*\*([^*]+)\*\*/g,'<strong>$1</strong>').replace(/(^|[^*])\*([^*\n]+)\*/g,'$1<em>$2</em>');
  s=s.replace(/^###\s+(.+)$/gm,'<h4>$1</h4>').replace(/^##\s+(.+)$/gm,'<h3>$1</h3>').replace(/^#\s+(.+)$/gm,'<h2>$1</h2>');
  s=s.replace(/(?:^[ \t]*[-*]\s+.+(?:\n|$))+/gm,(blk)=>'<ul>'+blk.trim().split(/\n/).map(l=>'<li>'+l.replace(/^[ \t]*[-*]\s+/,'')+'</li>').join('')+'</ul>');
  s=s.replace(/(?:^[ \t]*\d+\.\s+.+(?:\n|$))+/gm,(blk)=>'<ol>'+blk.trim().split(/\n/).map(l=>'<li>'+l.replace(/^[ \t]*\d+\.\s+/,'')+'</li>').join('')+'</ol>');
  s=s.replace(/\n{2,}/g,'<br><br>').replace(/(?<![>])\n(?![<])/g,'<br>');
  return s;
}
async function send(){ const text=promptIn.value.trim(); if(!text) return;
  promptIn.value=''; addMsg('user').textContent=text; const body=addMsg('assistant');
  const res=await fetch('/v1/chat/completions',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({model:'mycelium-evaluator',stream:true,messages:[{role:'user',content:text}]})});
  const reader=res.body.getReader(); const dec=new TextDecoder(); let buf=''; let tok=0; let raw='';
  while(true){ const {done,value}=await reader.read(); if(done) break;
    buf+=dec.decode(value,{stream:true}); const lines=buf.split('\n'); buf=lines.pop();
    for(const ln of lines){ if(!ln.startsWith('data: ')) continue; const data=ln.slice(6); if(data==='[DONE]'){ body.innerHTML=mdToHtml(raw); return; }
      try{ const j=JSON.parse(data); const c=j.choices?.[0]?.delta?.content||''; raw+=c; body.innerHTML=mdToHtml(raw);
        if(c && (tok++%2===0)) fireDots(); }catch(e){} } }
  body.innerHTML=mdToHtml(raw); }
promptIn.addEventListener('keydown',e=>{ if(e.key==='Enter') send(); });
function voice(){ alert('Voice input is wired to the Web Speech API in the production UI.'); }
async function sendTAK(btn){ const t=btn.closest('.msg').querySelector('.body').textContent;
  await fetch('/operator/tak/send',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text:t})});
  btn.textContent='Sent ✓'; setTimeout(()=>btn.textContent='Send to TAK',2000); }
async function saveNote(btn){ const t=btn.closest('.msg').querySelector('.body').textContent;
  await fetch('/operator/notes/save',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text:t})});
  btn.textContent='Saved ✓'; setTimeout(()=>btn.textContent='Save Note',2000); }
</script>
</body></html>
""".replace("__BRAND_CSS__", _BRAND_CSS)


_DASHBOARD_HTML = r"""<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Mycelium — Living Mesh</title><style>__BRAND_CSS__
:root{ --green:#39E68C; --green-dim:#157047; --red:#FF5440; --red-dim:#7A241A;
  --cream:#FFFDF7; --gold2:#E6CF92; }
*{ -webkit-font-smoothing:antialiased; }
body{ overflow-x:hidden; background:radial-gradient(circle at 50% -10%, #101a30 0%, #0B0F1A 55%, #070A12 100%); }
.wrap{ max-width:1180px; margin:0 auto; padding:0 24px 48px; }

.story{ text-align:center; padding:30px 0 6px; }
.story .kicker{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10.5px;
  letter-spacing:.42em; text-transform:uppercase; color:var(--gold);
  opacity:.85; margin-bottom:14px; }
.story h1{ font-size:clamp(28px,4vw,46px); font-weight:680; line-height:1.04;
  letter-spacing:-.025em; margin:0; transition:filter .6s ease;
  background:linear-gradient(176deg,var(--cream) 8%,var(--gold2) 56%,var(--gold) 100%);
  -webkit-background-clip:text; background-clip:text; color:transparent;
  filter:drop-shadow(0 2px 26px rgba(201,168,78,.20)); }
body.tense .story h1{
  background:linear-gradient(176deg,#FFEAE3 10%,#FFA992 60%,#FF6A52 100%);
  -webkit-background-clip:text; background-clip:text; color:transparent;
  filter:drop-shadow(0 2px 30px rgba(255,90,70,.30)); }
.story p.sub{ color:#A9B2C4; font-size:15.5px; margin:14px auto 0; max-width:660px;
  min-height:24px; line-height:1.5; transition:opacity .4s ease; font-weight:420; }

.stage{ position:relative; margin:14px auto 0; width:100%; max-width:780px;
  aspect-ratio:1/0.74; border-radius:20px; overflow:hidden;
  background:
    radial-gradient(circle at 50% 40%, rgba(201,168,78,.09), transparent 44%),
    radial-gradient(circle at 50% 52%, #0F1626 0%, #0A0E18 68%, #06080F 100%);
  box-shadow: inset 0 0 140px rgba(0,0,0,.65), inset 0 0 0 1px rgba(255,255,255,.03),
    0 40px 90px -40px rgba(0,0,0,.9); }
.stage canvas, .stage svg{ position:absolute; inset:0; width:100%; height:100%; }
#bg{ z-index:0; } #mesh{ z-index:1; } #fx{ z-index:2; pointer-events:none; }
.stage::after{ /* fine grain + vignette */
  content:''; position:absolute; inset:0; z-index:3; pointer-events:none;
  background:radial-gradient(circle at 50% 50%, transparent 55%, rgba(4,6,11,.55) 100%);
  mix-blend-mode:multiply; }
.hub-label{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:10px;
  letter-spacing:.2em; text-transform:uppercase; }
.nlabel{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:9.5px;
  letter-spacing:.12em; text-transform:uppercase; fill:#7E8aa0;
  transition:fill .5s ease; }
.ncount{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:13px; font-weight:600;
  fill:var(--gold2); transition:fill .4s ease; }
.flash-overlay{ position:fixed; inset:0; z-index:60; pointer-events:none; opacity:0;
  background:radial-gradient(circle at 50% 44%, transparent 30%, rgba(255,70,55,.22) 100%);
  transition:opacity .12s ease; }
body.flash .flash-overlay{ opacity:1; transition:opacity .5s ease; }

.deck{ display:flex; flex-wrap:wrap; gap:11px; justify-content:center;
  align-items:center; margin:18px 0 26px; }
.deck .play{ position:relative; background:linear-gradient(180deg,#E8C766,#C9A84E);
  color:#1a1205; border:none; font-weight:680; padding:13px 26px; border-radius:10px;
  cursor:pointer; font-size:14.5px; letter-spacing:.01em; display:inline-flex;
  align-items:center; gap:10px; box-shadow:0 10px 30px -10px rgba(201,168,78,.7),
  inset 0 1px 0 rgba(255,255,255,.4); transition:transform .16s cubic-bezier(.16,1,.3,1), box-shadow .25s; }
.deck .play:hover{ transform:translateY(-2px); box-shadow:0 16px 38px -10px rgba(201,168,78,.9), inset 0 1px 0 rgba(255,255,255,.5); }
.deck .play:active{ transform:translateY(0); }
.deck .play.busy{ opacity:.5; pointer-events:none; }
.deck .sep{ width:1px; height:28px; background:linear-gradient(#0000,#2A3450,#0000); margin:0 6px; }
.ghost{ background:rgba(255,255,255,.02); color:#8a93a6; border:1px solid #232f4d;
  border-radius:9px; padding:10px 16px; font:inherit; font-size:13px; cursor:pointer;
  transition:all .18s cubic-bezier(.16,1,.3,1); }
.ghost:hover{ border-color:var(--gold); color:var(--gold-light); background:rgba(201,168,78,.06); transform:translateY(-1px); }
.ghost.danger:hover{ border-color:var(--red-dim); color:#FF9A85; background:rgba(255,84,64,.06); }

.readout{ display:grid; grid-template-columns:1.1fr .9fr; gap:18px; margin-top:8px; }
@media(max-width:720px){ .readout{ grid-template-columns:1fr; } }
.card{ background:linear-gradient(180deg,rgba(20,28,48,.9),rgba(11,16,28,.9));
  border:1px solid #1c2742; border-radius:14px; padding:20px;
  box-shadow:0 20px 50px -30px rgba(0,0,0,.8), inset 0 1px 0 rgba(255,255,255,.03); }
.card h2{ margin:0 0 16px; font-size:10.5px; letter-spacing:.22em; text-transform:uppercase;
  color:var(--gold); font-weight:600; }
.cap-row{ display:flex; align-items:center; justify-content:space-between;
  padding:11px 0; border-bottom:1px solid #161f38; }
.cap-row:last-child{ border-bottom:none; }
.cap-row .k{ color:#8a93a6; font-size:13px; }
.cap-row .v{ font-family:'JetBrains Mono',ui-monospace,monospace; font-size:14px; font-weight:600;
  color:#E8E8EE; transition:color .4s ease; font-variant-numeric:tabular-nums; }
.cap-row .v.good{ color:var(--green); } .cap-row .v.bad{ color:var(--red); }
.alive-bar{ height:7px; border-radius:99px; background:#141d33; overflow:hidden; margin-top:6px;
  box-shadow:inset 0 1px 2px rgba(0,0,0,.5); }
.alive-bar i{ display:block; height:100%; border-radius:99px;
  background:linear-gradient(90deg,var(--green-dim),var(--green));
  box-shadow:0 0 12px rgba(57,230,140,.5);
  transition:width .7s cubic-bezier(.16,1,.3,1), background .4s, box-shadow .4s; }
.log{ list-style:none; margin:0; padding:0; font-family:'JetBrains Mono',ui-monospace,monospace;
  font-size:12px; line-height:1.5; max-height:196px; overflow:auto; }
.log li{ padding:7px 0 7px 18px; position:relative; color:#cdd4e2;
  border-bottom:1px solid #121a2e; animation:logIn .45s cubic-bezier(.16,1,.3,1) both; }
.log li::before{ content:'▸'; position:absolute; left:0; color:var(--gold); opacity:.7; }
.log li.bad{ color:#FFBDB0; } .log li.bad::before{ content:'✕'; color:var(--red); opacity:1; }
.log li.good{ color:#B6F2D4; } .log li.good::before{ content:'✓'; color:var(--green); opacity:1; }
@keyframes logIn{ from{opacity:0; transform:translateX(-6px);} to{opacity:1; transform:none;} }
.empty{ color:#6B7280; font-size:12px; font-style:italic; }
@media(prefers-reduced-motion:reduce){ *{ animation-duration:.01ms!important; transition-duration:.01ms!important; } }
</style></head>
<body>
<div class="flash-overlay"></div>
<header>
  <div class="brand"><span class="dot"></span> THORNVEIL <span style="color:var(--txt-mute);font-weight:400;">/ Mycelium</span></div>
  <div style="display:flex; align-items:center; gap:16px;">
    <span id="statuspill" class="pill">READY · MESH</span>
    <a href="/" style="color:var(--gold-light);font-size:13px;">Operator UI →</a>
  </div>
</header>
<div class="wrap">
  <div class="story">
    <div class="kicker">Live mesh · what survives when nodes go dark</div>
    <h1 id="headline">Six teammates, one shared brain.</h1>
    <p class="sub" id="subhead">Every glowing line is a thought moving between machines.</p>
  </div>
  <div class="stage" id="stage">
    <canvas id="bg"></canvas>
    <svg id="mesh" viewBox="0 0 780 577" preserveAspectRatio="xMidYMid meet"></svg>
    <canvas id="fx"></canvas>
  </div>
  <div class="deck">
    <button class="play" id="playbtn" onclick="playStory()">
      <span id="playicon">▶</span> <span id="playlabel">Watch the 20-second demo</span>
    </button>
    <span class="sep"></span>
    <button class="ghost" onclick="manual('baseline')">Reset</button>
    <button class="ghost danger" onclick="manual('single-failure')">Kill one</button>
    <button class="ghost danger" onclick="manual('half-down')">Kill half</button>
  </div>
  <div class="readout">
    <div class="card">
      <h2>Mesh capability</h2>
      <div class="cap-row"><span class="k">Workers online</span><span class="v good" id="cap-alive">6 / 6</span></div>
      <div class="alive-bar"><i id="cap-bar" style="width:100%"></i></div>
      <div class="cap-row"><span class="k">Status</span><span class="v good" id="cap-status">Full mesh</span></div>
      <div class="cap-row"><span class="k">Thoughts processed</span><span class="v" id="cap-dispatch">0</span></div>
      <div class="cap-row"><span class="k">Substituted on failure</span><span class="v" id="cap-sub">0</span></div>
    </div>
    <div class="card">
      <h2>Event log</h2>
      <ul class="log" id="log"><li class="empty">Press play, or kill a node — the mesh reacts live.</li></ul>
    </div>
  </div>
</div>
<footer>Thornveil LLC · evaluator demo · synthetic worker state, real interactivity</footer>
<script>
const W=780,H=577,CX=390,CY=289,R=205,HUBR=48,NODER=31,N=6;
const SVG=document.getElementById('mesh');
const BG=document.getElementById('bg'), bgx=BG.getContext('2d');
const FX=document.getElementById('fx'), fxx=FX.getContext('2d');
const NSU='http://www.w3.org/2000/svg';
const TAU=Math.PI*2;
const nodes=[];
for(let i=0;i<N;i++){ const a=-Math.PI/2+i*(TAU/N);
  nodes.push({n:i+1,x:CX+R*Math.cos(a),y:CY+R*Math.sin(a),ang:a,alive:true,
    phase:Math.random()*TAU,el:{}}); }
function el(t,a){ const e=document.createElementNS(NSU,t); for(const k in a) e.setAttribute(k,a[k]); return e; }

SVG.innerHTML=`<defs>
  <radialGradient id="hubg" cx="50%" cy="40%" r="72%">
    <stop offset="0%" stop-color="#FFF1C0"/><stop offset="48%" stop-color="#E6C766"/>
    <stop offset="100%" stop-color="#9C7A1E"/></radialGradient>
  <radialGradient id="nodeg" cx="50%" cy="38%" r="70%">
    <stop offset="0%" stop-color="#16223c"/><stop offset="100%" stop-color="#0c1322"/></radialGradient>
  <filter id="soft" x="-80%" y="-80%" width="260%" height="260%">
    <feGaussianBlur stdDeviation="6" result="b"/>
    <feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter></defs>`;

// links
for(const nd of nodes){
  const ln=el('line',{class:'link',x1:CX,y1:CY,x2:nd.x,y2:nd.y,stroke:'#2f6f55',
    'stroke-width':1.6,'stroke-opacity':.5,'stroke-linecap':'round'});
  SVG.appendChild(ln); nd.el.link=ln; }
// hub
const hubGlow=el('circle',{cx:CX,cy:CY,r:HUBR+14,fill:'#C9A84E','fill-opacity':.16,filter:'url(#soft)'});
SVG.appendChild(hubGlow);
const hub=el('circle',{cx:CX,cy:CY,r:HUBR,fill:'url(#hubg)',stroke:'#FFF1C0','stroke-width':1.5});
SVG.appendChild(hub);
const hubT1=el('text',{x:CX,y:CY-2,'text-anchor':'middle',class:'hub-label',fill:'#15110a'}); hubT1.textContent='MESH';
const hubT2=el('text',{x:CX,y:CY+13,'text-anchor':'middle',class:'hub-label',fill:'#15110a','font-size':'7.5','fill-opacity':'.7'}); hubT2.textContent='COORDINATOR';
SVG.appendChild(hubT1); SVG.appendChild(hubT2);
// nodes
for(const nd of nodes){
  const glow=el('circle',{cx:nd.x,cy:nd.y,r:NODER+8,fill:'#39E68C','fill-opacity':.10,filter:'url(#soft)'});
  const ring=el('circle',{cx:nd.x,cy:nd.y,r:NODER,fill:'url(#nodeg)',stroke:'#39E68C','stroke-width':2.2});
  const core=el('circle',{cx:nd.x,cy:nd.y,r:5.5,fill:'#39E68C'});
  const cnt=el('text',{class:'ncount',x:nd.x,y:nd.y+4,'text-anchor':'middle'}); cnt.textContent='0';
  const lblY=nd.y>CY?nd.y+NODER+17:nd.y-NODER-10;
  const lbl=el('text',{class:'nlabel',x:nd.x,y:lblY,'text-anchor':'middle'}); lbl.textContent='worker-'+nd.n;
  SVG.appendChild(glow); SVG.appendChild(ring); SVG.appendChild(core); SVG.appendChild(cnt); SVG.appendChild(lbl);
  nd.el={...nd.el,glow,ring,core,cnt,lbl};
  ring.style.cursor='pointer';
  ring.addEventListener('click',()=> nd.alive?manualKill(nd.n):manualRespawn(nd.n)); }

// canvas sizing
let DPR=Math.max(1,window.devicePixelRatio||1);
function sizeC(c,x){ const r=c.getBoundingClientRect();
  c.width=r.width*DPR; c.height=r.height*DPR;
  x.setTransform(DPR*r.width/W,0,0,DPR*r.height/H,0,0); }
function sizeAll(){ sizeC(BG,bgx); sizeC(FX,fxx); }
new ResizeObserver(sizeAll).observe(document.getElementById('stage'));

// ---- atmosphere (bg canvas) ----
const dust=[]; for(let i=0;i<46;i++) dust.push({x:Math.random()*W,y:Math.random()*H,
  r:Math.random()*1.4+.3,sp:Math.random()*.12+.03,a:Math.random()*.4+.1,
  dx:(Math.random()-.5)*.15});
const radar=[]; let radarT=0;
function drawBg(t){
  bgx.clearRect(0,0,W,H);
  // radar rings from hub
  radarT+=1; if(radarT>150){ radarT=0; radar.push({r:HUBR,a:.22}); }
  bgx.globalCompositeOperation='lighter';
  for(let i=radar.length-1;i>=0;i--){ const ring=radar[i];
    ring.r+=1.7; ring.a*=.986;
    if(ring.a<.01){ radar.splice(i,1); continue; }
    bgx.beginPath(); bgx.arc(CX,CY,ring.r,0,TAU);
    bgx.strokeStyle='rgba(201,168,78,'+ring.a+')'; bgx.lineWidth=1; bgx.stroke(); }
  // rotating sweep
  const sweepA=(t*0.00022)%TAU;
  const grd=bgx.createConicGradient ? bgx.createConicGradient(sweepA,CX,CY) : null;
  if(grd){ grd.addColorStop(0,'rgba(201,168,78,.05)'); grd.addColorStop(.08,'rgba(201,168,78,0)');
    grd.addColorStop(1,'rgba(201,168,78,0)');
    bgx.fillStyle=grd; bgx.beginPath(); bgx.arc(CX,CY,R+50,0,TAU); bgx.fill(); }
  // dust
  for(const d of dust){ d.y-=d.sp; d.x+=d.dx; if(d.y<-2){ d.y=H+2; d.x=Math.random()*W; }
    bgx.beginPath(); bgx.arc(d.x,d.y,d.r,0,TAU);
    bgx.fillStyle='rgba(180,200,230,'+d.a+')'; bgx.fill(); }
  bgx.globalCompositeOperation='source-over';
}

// ---- packets / splashes / bursts (fx canvas) ----
const packets=[], splashes=[], bursts=[];
let bowToggle=1;
function emitPacket(nd,inbound){ if(!nd.alive) return;
  const P0=inbound?{x:nd.x,y:nd.y}:{x:CX,y:CY};
  const P1=inbound?{x:CX,y:CY}:{x:nd.x,y:nd.y};
  const mx=(P0.x+P1.x)/2, my=(P0.y+P1.y)/2;
  const dx=P1.x-P0.x, dy=P1.y-P0.y, len=Math.hypot(dx,dy)||1;
  bowToggle*=-1; const bow=len*0.16*bowToggle;
  const C={x:mx + (-dy/len)*bow, y:my + (dx/len)*bow};
  packets.push({P0,C,P1,t:0,sp:0.020+Math.random()*0.012,hist:[],target:inbound?null:nd,
    hue:inbound?48:46}); }
function qbez(p,t){ const u=1-t;
  return { x:u*u*p.P0.x+2*u*t*p.C.x+t*t*p.P1.x,
           y:u*u*p.P0.y+2*u*t*p.C.y+t*t*p.P1.y }; }
function spawnBurst(x,y,color,count){ for(let i=0;i<count;i++){ const a=Math.random()*TAU;
  const s=Math.random()*2.6+.6; bursts.push({x,y,vx:Math.cos(a)*s,vy:Math.sin(a)*s,
  life:1,color}); } }
function spawnSplash(x,y,color){ splashes.push({x,y,r:NODER*0.5,a:.6,color}); }
let lastT=0;
function drawFx(t){
  const dt=Math.min(2,(t-lastT)/16.67||1); lastT=t;
  fxx.clearRect(0,0,W,H);
  fxx.globalCompositeOperation='lighter';
  // splashes
  for(let i=splashes.length-1;i>=0;i--){ const s=splashes[i]; s.r+=2.2*dt; s.a*=Math.pow(.92,dt);
    if(s.a<.02){ splashes.splice(i,1); continue; }
    fxx.beginPath(); fxx.arc(s.x,s.y,s.r,0,TAU);
    fxx.strokeStyle=(s.color||'rgba(230,210,140,')+s.a+')'; fxx.lineWidth=2; fxx.stroke(); }
  // packets w/ comet trail
  for(let i=packets.length-1;i>=0;i--){ const p=packets[i]; p.t+=p.sp*dt;
    if(p.t>=1){ const end=qbez(p,1); spawnSplash(end.x,end.y, p.target?'rgba(57,230,140,':'rgba(230,210,140,');
      packets.splice(i,1); continue; }
    const pt=qbez(p,p.t); p.hist.push(pt); if(p.hist.length>16) p.hist.shift();
    for(let h=0;h<p.hist.length;h++){ const hp=p.hist[h]; const f=h/p.hist.length;
      const rad=0.6+f*5.4; const al=f*f*0.5;
      const g=fxx.createRadialGradient(hp.x,hp.y,0,hp.x,hp.y,rad*2);
      g.addColorStop(0,'rgba(255,238,180,'+al+')'); g.addColorStop(1,'rgba(201,168,78,0)');
      fxx.fillStyle=g; fxx.beginPath(); fxx.arc(hp.x,hp.y,rad*2,0,TAU); fxx.fill(); }
    // bright head
    fxx.fillStyle='rgba(255,250,225,.95)'; fxx.beginPath(); fxx.arc(pt.x,pt.y,2.4,0,TAU); fxx.fill();
    const hg=fxx.createRadialGradient(pt.x,pt.y,0,pt.x,pt.y,9);
    hg.addColorStop(0,'rgba(255,240,190,.8)'); hg.addColorStop(1,'rgba(201,168,78,0)');
    fxx.fillStyle=hg; fxx.beginPath(); fxx.arc(pt.x,pt.y,9,0,TAU); fxx.fill(); }
  // bursts
  for(let i=bursts.length-1;i>=0;i--){ const b=bursts[i]; b.x+=b.vx*dt; b.y+=b.vy*dt;
    b.vx*=Math.pow(.94,dt); b.vy*=Math.pow(.94,dt); b.life*=Math.pow(.93,dt);
    if(b.life<.04){ bursts.splice(i,1); continue; }
    const rad=b.life*3+.5;
    const g=fxx.createRadialGradient(b.x,b.y,0,b.x,b.y,rad*2);
    g.addColorStop(0,b.color+(b.life*0.9)+')'); g.addColorStop(1,b.color+'0)');
    fxx.fillStyle=g; fxx.beginPath(); fxx.arc(b.x,b.y,rad*2,0,TAU); fxx.fill(); }
  fxx.globalCompositeOperation='source-over';
}

// ---- main loop: also breathes hub + nodes ----
function loop(t){
  drawBg(t); drawFx(t);
  const breathe=1+Math.sin(t*0.0016)*0.045;
  hub.setAttribute('r',(HUBR*breathe).toFixed(2));
  hubGlow.setAttribute('r',(HUBR+14+Math.sin(t*0.0016)*6).toFixed(2));
  hubGlow.setAttribute('fill-opacity',(0.13+Math.sin(t*0.0016)*0.05).toFixed(3));
  for(const nd of nodes){ if(!nd.alive) continue;
    const b=1+Math.sin(t*0.0021+nd.phase)*0.05;
    nd.el.glow.setAttribute('r',(NODER+8)*b);
    nd.el.glow.setAttribute('fill-opacity',(0.09+Math.sin(t*0.0021+nd.phase)*0.04).toFixed(3));
    nd.el.core.setAttribute('r',(5.5*b).toFixed(2)); }
  requestAnimationFrame(loop);
}
requestAnimationFrame(loop);

// ambient gentle traffic
setInterval(()=>{ const live=nodes.filter(n=>n.alive); if(!live.length) return;
  const nd=live[Math.floor(Math.random()*live.length)];
  emitPacket(nd,false); setTimeout(()=>emitPacket(nd,true),240); },600);

// ---- state ----
let lastDispatch={}, firstApply=true;
function flashScreen(){ document.body.classList.add('flash');
  setTimeout(()=>document.body.classList.remove('flash'),60); }
function applyState(j){
  const sp=document.getElementById('statuspill');
  if(j.alive_workers>=4){ sp.className='pill'; sp.textContent='READY · MESH'; }
  else if(j.alive_workers>0){ sp.className='pill warn'; sp.textContent='DEGRADED'; }
  else { sp.className='pill local'; sp.textContent='LOCAL FALLBACK'; }
  document.getElementById('headline').textContent=layHeadline(j);
  document.getElementById('subhead').textContent=laySub(j);
  document.body.classList.toggle('tense', j.alive_workers>0 && j.alive_workers<N);
  let totalSub=0, died=false;
  for(const w of j.workers){ const nd=nodes[w.n-1]; const was=nd.alive; nd.alive=w.alive;
    const col=w.alive?'#39E68C':'#FF5440', dim=w.alive?'#2f6f55':'#7A241A';
    nd.el.ring.setAttribute('stroke',col); nd.el.core.setAttribute('fill',col);
    nd.el.glow.setAttribute('fill',col);
    nd.el.link.setAttribute('stroke',dim); nd.el.link.setAttribute('stroke-opacity',w.alive?.5:.65);
    nd.el.link.setAttribute('stroke-dasharray',w.alive?'0':'3 6');
    nd.el.ring.setAttribute('opacity',w.alive?1:.55);
    nd.el.core.setAttribute('opacity',w.alive?1:.4);
    nd.el.cnt.textContent=w.alive?w.dispatch_count:'✕';
    nd.el.cnt.setAttribute('fill',w.alive?'#E6CF92':'#FF8A75');
    if(!w.alive) totalSub+=w.failure_count;
    if(!firstApply && was && !w.alive){ died=true; spawnBurst(nd.x,nd.y,'rgba(255,84,64,',26);
      spawnSplash(nd.x,nd.y,'rgba(255,84,64,'); }
    if(!firstApply && !was && w.alive){ spawnBurst(nd.x,nd.y,'rgba(57,230,140,',20);
      spawnSplash(nd.x,nd.y,'rgba(57,230,140,'); }
    if(w.alive && lastDispatch[w.n]!==undefined && w.dispatch_count>lastDispatch[w.n]){
      emitPacket(nd,false); setTimeout(()=>emitPacket(nd,true),200); }
    lastDispatch[w.n]=w.dispatch_count; }
  if(died) flashScreen();
  firstApply=false;
  const alive=j.alive_workers;
  const ca=document.getElementById('cap-alive'); ca.textContent=alive+' / '+N;
  ca.className='v '+(alive>=4?'good':'bad');
  document.getElementById('cap-bar').style.width=(alive/N*100)+'%';
  document.getElementById('cap-bar').style.background=alive>=4?'linear-gradient(90deg,#157047,#39E68C)':'linear-gradient(90deg,#7A241A,#FF5440)';
  document.getElementById('cap-bar').style.boxShadow=alive>=4?'0 0 12px rgba(57,230,140,.5)':'0 0 12px rgba(255,84,64,.5)';
  const cs=document.getElementById('cap-status');
  cs.textContent=alive>=4?'Full mesh':(alive>0?'Degraded — substituting':'Local fallback');
  cs.className='v '+(alive>=4?'good':'bad');
  document.getElementById('cap-dispatch').textContent=j.workers.reduce((s,w)=>s+w.dispatch_count,0);
  const cb=document.getElementById('cap-sub'); cb.textContent=totalSub; cb.className='v '+(totalSub>0?'bad':'');
  renderLog(j.tier_events); }
function layHeadline(j){ const a=j.alive_workers;
  if(a>=N) return 'Six teammates, one shared brain.';
  if(a>0) return (N-a)+' machines down — and it\'s still answering.';
  return 'Down to a single machine — still online.'; }
function laySub(j){ const a=j.alive_workers;
  if(a>=N) return 'Every glowing line is a thought moving between machines.';
  if(a>0) return 'The red machines are gone. The mesh filled the gap automatically — no restart, no error.';
  return 'Even alone, the node keeps serving from its on-board model.'; }
function renderLog(events){ const ul=document.getElementById('log');
  if(!events||!events.length){ ul.innerHTML='<li class="empty">Press play, or kill a node — the mesh reacts live.</li>'; return; }
  ul.innerHTML='';
  for(const e of events.slice().reverse()){ const li=document.createElement('li'); const lab=e.label||'';
    if(/kill|down|downgrade|dark/i.test(lab)) li.className='bad';
    else if(/respawn|baseline|upgrade|restored|recover/i.test(lab)) li.className='good';
    li.textContent=lab; ul.appendChild(li); } }

let polling=true;
async function refresh(){ if(!polling) return;
  try{ const r=await fetch('/mesh/dashboard.json'); applyState(await r.json()); }catch(e){} }
setInterval(refresh,1400); refresh();
async function manual(name){ await fetch('/demo/scenario/'+name,{method:'POST'}); refresh(); }
async function manualKill(n){ await fetch('/demo/kill/'+n,{method:'POST'}); refresh(); }
async function manualRespawn(n){ await fetch('/demo/respawn/'+n,{method:'POST'}); refresh(); }

// ---- story ----
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
let storyRunning=false;
function heavyTraffic(ms){ const end=performance.now()+ms;
  (function burst(){ const live=nodes.filter(n=>n.alive);
    if(live.length){ const nd=live[Math.floor(Math.random()*live.length)];
      emitPacket(nd,false); setTimeout(()=>emitPacket(nd,true),160); }
    if(performance.now()<end) setTimeout(burst,70+Math.random()*60); })(); }
async function playStory(){ if(storyRunning) return; storyRunning=true;
  const btn=document.getElementById('playbtn'); btn.classList.add('busy');
  document.getElementById('playicon').textContent='■';
  document.getElementById('playlabel').textContent='Playing…'; polling=false;
  const set=async(name)=>{ await fetch('/demo/scenario/'+name,{method:'POST'});
    const r=await fetch('/mesh/dashboard.json'); applyState(await r.json()); };
  await set('baseline'); heavyTraffic(2200); await sleep(2400);
  document.getElementById('subhead').textContent='A question arrives. Six machines start thinking together…';
  heavyTraffic(2600); await sleep(2600);
  await set('half-down'); await sleep(140); heavyTraffic(3600); await sleep(3800);
  document.getElementById('subhead').textContent='…and the answer finished anyway. The operator never noticed.';
  await sleep(2400);
  await set('baseline'); document.getElementById('subhead').textContent='Machines back online. Calm restored.';
  heavyTraffic(1600); await sleep(1900);
  polling=true; refresh(); btn.classList.remove('busy');
  document.getElementById('playicon').textContent='⟳';
  document.getElementById('playlabel').textContent='Replay'; storyRunning=false; }
setTimeout(()=>{ if(!storyRunning) playStory(); },1000);
</script>
</body></html>
""".replace("__BRAND_CSS__", _BRAND_CSS)


@app.get("/", response_class=HTMLResponse)
def operator_ui() -> HTMLResponse:
    return HTMLResponse(_OPERATOR_HTML)


@app.get("/dashboard", response_class=HTMLResponse)
def dashboard_ui() -> HTMLResponse:
    return HTMLResponse(_DASHBOARD_HTML)


@app.get("/ui", response_class=HTMLResponse)
def legacy_ui() -> HTMLResponse:
    return HTMLResponse(_OPERATOR_HTML)
