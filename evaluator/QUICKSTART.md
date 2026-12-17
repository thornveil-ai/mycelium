# Mycelium evaluator — 5-minute quickstart

Want to see what the operator UX looks like without setting up a GPU mesh?
This stack runs the brand-coherent operator chat UI + ops dashboard on any
laptop with Docker. No GPU. No model checkpoint. ~50 MB image.

## What it is

* **Real:** the operator chat surface (status pill, voice button, action chips, KB toggle), the ops dashboard (six worker tiles, demo controls, adaptive headline), the kill/respawn interactions (server-side state toggles tiles red/green), the audit-verify endpoint shape.
* **Synthetic:** the inference. `/v1/chat/completions` returns a canned response that explains what's real and what isn't. The "model" is a string, not a loaded checkpoint.

## What it is NOT

This is **not** the production Mycelium distributed-inference stack. The real production stack is six GPU workers + a coordinator hosting Gemma-4-26B-A4B FP8 with substitute-on-failure dispatch. To run that you need a CUDA GPU and the model checkpoint — see `docs/INSTALL.md` and the bring-up scripts in `scripts/`.

The evaluator exists for one reason: every time someone asked "can I try Mycelium on my laptop?" the honest answer used to be "not really, the worker mesh needs a GPU." Now the honest answer is "docker compose up and you'll see what your operators see."

## Run it

```bash
git clone https://github.com/jeranaias/mycelium.git
cd mycelium
docker compose -f docker-compose.evaluator.yaml up
```

Then open:

* `http://localhost:8094/` — operator chat UI
* `http://localhost:8094/dashboard` — ops dashboard

## Try the core mechanism

1. Go to `/dashboard`
2. Click **Kill 1 worker** — one tile fades red. Headline still says everything's healthy.
3. Click **Half down** — three tiles red. Headline rewrites itself: *"3 dark — the team is still thinking. Substitute-on-failure dispatch is keeping it producing tokens."*
4. Click **Baseline** — all six come back.

The kill/respawn buttons toggle real server-side state. The headline genuinely reacts. The dispatch counters genuinely increment when you send a chat from `/`. What's stubbed is the actual inference — for that, the GPU stack.

## Wire it up to your own LLM (real responses)

The evaluator can proxy `/v1/chat/completions` to any OpenAI-compat backend you've already got running — Ollama, LM Studio, llama-server, vLLM, OpenAI, anything that speaks the wire. Streaming and non-streaming both pass through; the dashboard + operator UX stay synthetic, only the chat content becomes real.

Edit the `environment:` block in `docker-compose.evaluator.yaml`:

```yaml
environment:
  MYCELIUM_EVALUATOR: "1"
  MYCELIUM_BACKEND_URL: "http://host.docker.internal:11434"   # Ollama on Mac/Windows host
  MYCELIUM_BACKEND_MODEL: "llama3.2:3b"                       # optional model override
  MYCELIUM_BACKEND_API_KEY: "${OPENAI_API_KEY:-}"             # optional bearer token
```

Then bring it back up:

```bash
docker compose -f docker-compose.evaluator.yaml up --force-recreate
```

Now `/v1/chat/completions` proxies to your local LLM. Kill workers from the dashboard mid-chat to see the headline rewrite itself while your *real* model keeps producing. If the backend is unreachable, the shim falls back to a canned response with a clear "backend at X is down" banner so you always know what you're looking at.

| Env var | Purpose |
|---|---|
| `MYCELIUM_BACKEND_URL` | Base URL of an OpenAI-compatible backend. Setting it enables proxy mode. |
| `MYCELIUM_BACKEND_MODEL` | Optional. Override the `model` field sent to the backend (Ollama needs a specific model id; the operator UI doesn't care). |
| `MYCELIUM_BACKEND_API_KEY` | Optional bearer token for backends that need one. Incoming `Authorization` headers still pass through if present. |
| `MYCELIUM_BACKEND_TIMEOUT` | Seconds before backend request times out. Defaults to 120. |

**On Linux** `host.docker.internal` doesn't resolve by default — either run the evaluator with `--network host`, run your LLM as a sibling container, or set `MYCELIUM_BACKEND_URL: "http://172.17.0.1:11434"` (the docker bridge gateway).

## Tear it down

```bash
docker compose -f docker-compose.evaluator.yaml down
```

That's it. Image stays cached for next time.

---

For the production stack, the threat model, the NIST 800-53 mapping, the audit ledger, the cosign-signed binaries, and the proprietary design docs, see the [README](../README.md) and the GitHub Releases page.
