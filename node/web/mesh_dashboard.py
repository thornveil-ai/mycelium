# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Mycelium Mesh Dashboard — single-process aggregator + static HTML server.

Polls /mesh/peers + /mesh/status from each known node and serves a unified
view at /. Intended to be served via Tailscale Serve at port 8093 so the
forum demo URL is one click away.

Pure stdlib (no flask/aiohttp dep), runs on RigRun next to the mesh-node.
"""
from __future__ import annotations

import json
import logging
import threading
import time
import urllib.request
import urllib.error
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# Hard-coded mesh node management endpoints we know about. Add more as we
# bring tiers online (Edge laptop, Micro phone). Each entry maps a friendly
# tier name to its mesh-node :8092 URL.
NODES = {
    "fortress-rigrun":      "http://127.0.0.1:8092",         # local
    "standard-pcjeranaias": "http://100.84.86.82:8092",      # Tailscale
}

POLL_INTERVAL_SEC = 5

# In-memory aggregated snapshot, refreshed by background poller.
_state_lock = threading.Lock()
_state = {
    "as_of": None,
    "nodes": {},      # name -> {ok, status, peers, error}
}

logging.basicConfig(level=logging.INFO,
                    format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("mesh-dash")


def _fetch(url: str, timeout: float = 5.0):
    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode("utf-8"))


def poll_loop():
    while True:
        snap = {}
        for name, base in NODES.items():
            entry = {"ok": False, "status": None, "peers": [], "self": None, "error": None}
            try:
                entry["status"] = _fetch(f"{base}/mesh/status", timeout=4.0)
                entry["peers"] = _fetch(f"{base}/mesh/peers", timeout=4.0)
                entry["self"] = _fetch(f"{base}/health", timeout=4.0)
                entry["ok"] = True
            except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError, OSError) as e:
                entry["error"] = str(e)
            snap[name] = entry
        with _state_lock:
            _state["as_of"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
            _state["nodes"] = snap
        time.sleep(POLL_INTERVAL_SEC)


HTML = """<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Mycelium Mesh — Live Topology</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  :root {
    --bg: #0b0d10;
    --panel: #14181d;
    --panel-2: #1a1f25;
    --border: #2a3138;
    --fg: #e6edf3;
    --fg-dim: #8b949e;
    --green: #3fb950;
    --red: #f85149;
    --amber: #d29922;
    --blue: #58a6ff;
    --purple: #bc8cff;
  }
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Helvetica Neue", Arial, sans-serif;
    background: var(--bg); color: var(--fg);
    min-height: 100vh;
    padding: 24px;
    line-height: 1.5;
  }
  header { max-width: 1200px; margin: 0 auto 24px; }
  h1 { font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
  h1 .small { color: var(--fg-dim); font-weight: 400; font-size: 16px; margin-left: 8px; }
  .meta { color: var(--fg-dim); font-size: 13px; margin-top: 4px; font-variant-numeric: tabular-nums; }
  .container { max-width: 1200px; margin: 0 auto; display: grid; gap: 24px; }
  .grid { display: grid; grid-template-columns: 1fr 1fr; gap: 24px; }
  @media (max-width: 720px) { .grid { grid-template-columns: 1fr; } }
  .node {
    background: var(--panel);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 20px;
    position: relative;
    overflow: hidden;
  }
  .node::before {
    content: "";
    position: absolute; top: 0; left: 0; right: 0; height: 3px;
    background: linear-gradient(90deg, var(--blue), var(--purple));
  }
  .node.degraded::before { background: var(--amber); }
  .node.offline::before { background: var(--red); }
  .node-head { display: flex; justify-content: space-between; align-items: baseline; margin-bottom: 12px; }
  .node-name { font-size: 18px; font-weight: 600; letter-spacing: -0.01em; }
  .node-tier { font-size: 12px; color: var(--fg-dim); text-transform: uppercase; letter-spacing: 0.1em; }
  .node-status {
    font-size: 11px; font-weight: 600; text-transform: uppercase;
    padding: 3px 8px; border-radius: 4px; letter-spacing: 0.05em;
  }
  .status-healthy { background: rgba(63,185,80,.15); color: var(--green); }
  .status-degraded { background: rgba(210,153,34,.15); color: var(--amber); }
  .status-isolated { background: rgba(248,81,73,.15); color: var(--red); }
  .specs { display: grid; grid-template-columns: 1fr 1fr; gap: 8px 16px; margin: 12px 0; }
  .spec { display: flex; flex-direction: column; }
  .spec .label { font-size: 11px; color: var(--fg-dim); text-transform: uppercase; letter-spacing: 0.05em; }
  .spec .value { font-size: 14px; font-weight: 500; font-variant-numeric: tabular-nums; }
  .clr-fortress { color: var(--purple); }
  .clr-standard { color: var(--blue); }
  .clr-edge { color: var(--green); }
  .clr-micro { color: var(--amber); }
  .peer-list { margin-top: 16px; padding-top: 12px; border-top: 1px solid var(--border); }
  .peer-list h3 { font-size: 12px; color: var(--fg-dim); text-transform: uppercase; letter-spacing: 0.08em; margin-bottom: 8px; }
  .peer { background: var(--panel-2); padding: 10px 12px; border-radius: 6px; margin-bottom: 6px; font-size: 13px; }
  .peer .nm { font-weight: 600; margin-right: 8px; }
  .peer .addr { color: var(--fg-dim); font-family: ui-monospace, SFMono-Regular, monospace; font-size: 11px; }
  .peer.online { border-left: 2px solid var(--green); }
  .peer.offline { border-left: 2px solid var(--red); opacity: 0.6; }
  .peer .badge { display: inline-block; padding: 1px 5px; background: rgba(88,166,255,.15); color: var(--blue); border-radius: 3px; font-size: 10px; margin-left: 4px; }
  .empty { color: var(--fg-dim); font-size: 13px; font-style: italic; padding: 8px; }
  .err { color: var(--red); font-size: 12px; font-family: ui-monospace, monospace; padding: 8px; background: rgba(248,81,73,.08); border-radius: 4px; }
  footer { max-width: 1200px; margin: 24px auto 0; color: var(--fg-dim); font-size: 12px; text-align: center; }
  footer a { color: var(--blue); text-decoration: none; }
  footer a:hover { text-decoration: underline; }
</style>
</head>
<body>
  <header>
    <h1>Mycelium Mesh<span class="small">live topology</span></h1>
    <div class="meta">
      polling every 5s · <span id="asof">--</span>
      · proxy chain : <code>mycelium-node :8091 → classification-proxy :8095 → vllm-gemma4 :8094</code>
    </div>
  </header>
  <div class="container">
    <div class="grid" id="nodes"></div>
  </div>
  <footer>
    <a href="https://github.com/jeranaias/mycelium" target="_blank">github.com/jeranaias/mycelium</a>
    · proprietary and confidential · Thornveil LLC trade secret
  </footer>
<script>
const TIER_BY_CLASS = {
  "TS/SCI": "fortress",
  "TOPSECRET": "fortress",
  "TS": "fortress",
  "SECRET": "standard",
  "CUI": "standard",
  "UNCLASS": "standard",
  "UNCLASSIFIED": "standard",
  "EDGE": "edge",
  "MICRO": "micro",
};

function tierOf(node) {
  if (!node || !node.self) return "?";
  const cls = (node.self.classification || "").toUpperCase();
  if (cls.startsWith("TS")) return "fortress";
  if (cls.startsWith("SEC")) return "standard";
  if (cls === "CUI") return "standard";
  if (cls.startsWith("UNCLASS")) return (node.self.throughput_tps >= 50) ? "standard" : "edge";
  return "?";
}

function render(state) {
  const root = document.getElementById("nodes");
  root.innerHTML = "";
  document.getElementById("asof").textContent = state.as_of || "--";
  const names = Object.keys(state.nodes);
  for (const name of names) {
    const n = state.nodes[name];
    const card = document.createElement("div");
    card.className = "node";
    if (!n.ok) card.className += " offline";
    else if (n.status && n.status.status === "degraded") card.className += " degraded";

    const tier = tierOf(n);
    const tierClass = "clr-" + tier;
    const self = n.self || {};
    const status = n.status || {};

    let peerHTML = "";
    if (Array.isArray(n.peers) && n.peers.length > 0) {
      peerHTML = n.peers.map(p => {
        const onl = p.online ? "online" : "offline";
        const ms = p.last_seen ? new Date(p.last_seen).toLocaleTimeString() : "?";
        return `<div class="peer ${onl}">
          <span class="nm">${p.node_id || "?"}</span>
          <span class="addr">${p.address}</span>
          <div style="margin-top:4px;color:var(--fg-dim);font-size:11px;">
            ${p.model || "?"}
            <span class="badge">${p.quantization || "?"}</span>
            <span class="badge">${p.context_window || "?"} ctx</span>
            <span class="badge">${p.throughput_tps || "?"} tps</span>
            <span class="badge">${p.classification || "?"}</span>
            · seen ${ms}
          </div>
        </div>`;
      }).join("");
    } else {
      peerHTML = `<div class="empty">no peers (isolated)</div>`;
    }

    let errHTML = "";
    if (!n.ok) errHTML = `<div class="err">unreachable: ${n.error || "?"}</div>`;

    card.innerHTML = `
      <div class="node-head">
        <div>
          <div class="node-name">${name}</div>
          <div class="node-tier ${tierClass}">${tier} tier</div>
        </div>
        <span class="node-status status-${status.status || "isolated"}">${status.status || "offline"}</span>
      </div>
      ${errHTML}
      <div class="specs">
        <div class="spec"><span class="label">Model</span><span class="value">${self.model || "?"}</span></div>
        <div class="spec"><span class="label">Quantization</span><span class="value">${self.quantization || "?"}</span></div>
        <div class="spec"><span class="label">Context</span><span class="value">${(self.context_window||"?").toLocaleString()} tok</span></div>
        <div class="spec"><span class="label">Throughput</span><span class="value">${self.throughput_tps || "?"} tok/s</span></div>
        <div class="spec"><span class="label">Classification</span><span class="value">${self.classification || "?"}</span></div>
        <div class="spec"><span class="label">Listen Port</span><span class="value">${status.listen_port || "?"}</span></div>
      </div>
      <div class="peer-list">
        <h3>peers (${(n.peers||[]).length}) · ${(status.online_peer_count||0)}/${(status.peer_count||0)} online</h3>
        ${peerHTML}
      </div>
    `;
    root.appendChild(card);
  }
}

async function tick() {
  try {
    const r = await fetch("/api/mesh", { cache: "no-cache" });
    const s = await r.json();
    render(s);
  } catch (e) {
    document.getElementById("asof").textContent = "fetch error: " + e;
  }
}
tick();
setInterval(tick, 5000);
</script>
</body>
</html>
"""


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        log.debug(fmt % args)

    def do_GET(self):
        if self.path in ("/", "/index.html", "/mesh.html"):
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-cache")
            self.end_headers()
            self.wfile.write(HTML.encode("utf-8"))
            return
        if self.path == "/api/mesh":
            with _state_lock:
                body = json.dumps(_state).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Access-Control-Allow-Origin", "*")
            self.end_headers()
            self.wfile.write(body)
            return
        if self.path == "/healthz":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')
            return
        self.send_response(404)
        self.end_headers()


if __name__ == "__main__":
    threading.Thread(target=poll_loop, daemon=True).start()
    server = ThreadingHTTPServer(("0.0.0.0", 8093), Handler)
    log.info("mesh dashboard serving on :8093")
    server.serve_forever()
