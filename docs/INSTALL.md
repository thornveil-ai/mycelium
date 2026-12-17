# Installing Mycelium

This guide walks you through installing the `mycelium-node` binary and
running your first node. Mycelium runs on Linux, macOS, and Windows.
Inference happens on your local LLM (Ollama, llama-server, LM Studio,
vLLM, or any OpenAI-compatible server); Mycelium adds the safety,
governance, and mesh-routing layer on top.

## Quickstart

### From a source checkout (Phase A)

```bash
# Linux / macOS
git clone https://github.com/jeranaias/mycelium.git
cd mycelium
bash scripts/install.sh
```

```powershell
# Windows (PowerShell)
git clone https://github.com/jeranaias/mycelium.git
cd mycelium
.\scripts\install.ps1
```

The installer will:

1. Build `mycelium-node` from source (requires Go 1.24+).
2. Place the binary in your local install dir
   (`~/.local/bin` on Unix, `%LOCALAPPDATA%\Mycelium\` on Windows).
3. Add the install dir to your `PATH` on Windows (Linux/macOS may need a
   manual `export PATH="$HOME/.local/bin:$PATH"`).
4. Run `mycelium-node init` to detect hardware and write a default
   `node-config.yaml`.

After install:

```bash
mycelium-node status   # show config + tier + recommendation
mycelium-node start    # run the node in the foreground
```

### From a release binary (future)

When binary releases are available, you'll be able to install with one
line. For now use the source-checkout path above.

## What `init` writes

`mycelium-node init` writes a YAML file at the platform-standard
location:

| OS               | Path                                                          |
| ---------------- | ------------------------------------------------------------- |
| Linux            | `$XDG_CONFIG_HOME/mycelium/node-config.yaml` (or `~/.mycelium/node-config.yaml`) |
| macOS            | `~/.mycelium/node-config.yaml`                                |
| Windows          | `%APPDATA%\Mycelium\node-config.yaml`                         |

You can override with the `MYCELIUM_CONFIG` environment variable or the
`--config` flag on any subcommand.

The file is readable, editable YAML. Common edits:

```yaml
backend:
  type: openai-compat       # or "ollama"
  url: http://localhost:1234 # LM Studio default; set to your local LLM
  model: gemma-4-12b-it     # the name your backend knows the model by
  timeout_seconds: 600

mesh:
  listen_port: 8092
  enable_mdns: true
  enable_dht: true

safety:
  classification: UNCLASS    # UNCLASS | CUI | SECRET | TS | TS/SCI
  enforcement_mode: enforce  # enforce | warn | audit
```

Re-running `mycelium-node init --force` re-detects hardware and
overwrites the file. Use `--force` only when you've changed hardware
(e.g. swapped a GPU).

## Subcommands

| Command                | Purpose                                              |
| ---------------------- | ---------------------------------------------------- |
| `mycelium-node init`    | Detect hardware, assign tier, write `node-config.yaml`. |
| `mycelium-node start`   | Load config and run the node (foreground).          |
| `mycelium-node status`  | Print the loaded config + probe live mesh state.    |
| `mycelium-node version` | Print the binary version.                            |
| `mycelium-node help`    | Show the top-level usage banner.                     |

Each subcommand accepts `-h` for its own flags
(e.g. `mycelium-node init -h`).

## Running as a service

### Linux (systemd)

```bash
sudo bash scripts/install.sh --service
sudo systemctl start mycelium-node
sudo journalctl -u mycelium-node -f
```

### Windows (Scheduled Task)

```powershell
.\scripts\install.ps1 -Service
Start-ScheduledTask -TaskName 'MyceliumNode'
```

The Scheduled Task runs `mycelium-node start` at next logon.

### macOS

For Phase A, run `mycelium-node start` under your normal terminal or
launch via `launchd` (template TBD). A `launchctl` recipe will land in
Phase B.

## Uninstalling

```bash
bash scripts/uninstall.sh           # keeps node-config.yaml
bash scripts/uninstall.sh --purge   # also removes node-config.yaml
```

```powershell
.\scripts\uninstall.ps1            # keeps node-config.yaml
.\scripts\uninstall.ps1 -Purge     # also removes node-config.yaml
```

## Verifying the install

After `mycelium-node start`:

```bash
curl -s http://127.0.0.1:8092/health | jq .
```

You should see something like:

```json
{
  "node_id": "node-x7k3a",
  "status": "ok",
  "load": 0.0,
  "model": "google/gemma-4-12b-it-Q4_K_M",
  "context_window": 32768,
  "quantization": "Q4_K_M",
  "classification": "UNCLASS"
}
```

If you don't have `jq`, plain `curl` is fine.

`mycelium-node status` (in another terminal) reports the same values
plus the live mesh state.

## Next steps

- Read `HARDWARE-TIERS.md` to understand which model your tier suggests
  and how to override.
- Read `TROUBLESHOOTING.md` if init or start surprises you.
- Point your OpenAI SDK at the node and route a chat through Mycelium's
  safety pipeline (the same wire protocol your backend uses, with
  policy + audit added).
