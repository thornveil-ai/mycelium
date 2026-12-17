# Troubleshooting

Common failure modes when installing or running `mycelium-node`, with
the actual fix.

## init

### "no GPU detected (CPU-only inference assumed)"

`init` could not find a GPU detection tool that reports any hardware.
The host falls back to **Micro** tier and recommends a CPU-only model.

What to check:

| If you have...      | Verify...                                                                            |
| ------------------- | ------------------------------------------------------------------------------------ |
| NVIDIA card (Linux) | `nvidia-smi` runs without error and reports the GPU. If not, install the NVIDIA driver. |
| NVIDIA card (Windows) | `nvidia-smi.exe` is on `PATH`. Default install path is `C:\Program Files\NVIDIA Corporation\NVSMI\`. |
| AMD card (Linux)    | `rocm-smi` runs and reports the card. Install `rocm-smi-lib` if missing.             |
| AMD card (Windows)  | The card appears in Device Manager > Display Adapters with a vendor driver (not the Microsoft Basic Display Adapter). |
| Apple Silicon       | `system_profiler SPDisplaysDataType -json` lists the GPU.                            |

If your GPU is genuinely unsupported by these probes (Habana, Cerebras,
Intel Gaudi, ...), override with `--tier` and edit the model
recommendation manually.

### Wrong tier picked (multi-GPU, eGPU, niche hardware)

Override with `mycelium-node init --force --tier <name>`. Supported
values: `micro`, `edge`, `standard`, `power`, `fortress`.

### Integrated GPU shows 2 GB on Windows

This is the BIOS-allocated dedicated frame buffer, not real usable
VRAM. Mycelium auto-corrects this by treating recognized integrated
GPUs as UMA (half of system RAM). If your card is still mis-classified,
file an issue including the `mycelium-node init` output so we can
tighten the heuristic.

### "config already exists at <path>"

`init` refuses to overwrite by default. Either use `--force` (re-runs
detection, overwrites the file) or edit the existing file directly.

### `init` is slow

Detection should complete in well under 5 seconds on healthy hosts.
Slowness usually means a vendor tool is timing out:

- `nvidia-smi` hanging often means the NVIDIA driver is in a bad
  state. Reboot or reload the driver.
- On Windows, the PowerShell GPU probe involves a CIM call that can
  stall if WMI is unhealthy. Run `Get-CimInstance Win32_VideoController`
  manually to confirm.

## start

### "no config at <path>"

`start` requires `init` to have written a config first. Run
`mycelium-node init`, then `mycelium-node start`. Override the path
with `--config <path>` or `MYCELIUM_CONFIG=...`.

### "port 8092 is already in use"

Another process is bound to the mesh listen port. Either stop that
process or pick a free port:

```bash
mycelium-node start --port 8093
```

You can also change `mesh.listen_port` in `node-config.yaml` to make
the new port persistent.

### Mesh starts but other nodes don't appear

For Phase A:

- Same LAN: peers should appear within ~10 seconds via mDNS. Check that
  multicast UDP isn't blocked by your router or firewall.
- Different network: WAN discovery (DHT) is in Phase B; Phase A is LAN
  only by default.

If two nodes are on the same LAN but never see each other, check
firewall rules for UDP/5353 (mDNS) and the mesh's listen TCP port.

### `STUN discovery complete` but `nat_type=unknown`

This is a STUN diagnostic, not a fatal error. NAT type detection is
best-effort; the node still publishes its public address for WAN
peers (Phase B feature).

### `UPnP discovery failed`

UPnP is optional. Mycelium falls back to STUN automatically. Disable
the warning by setting your router to expose the mesh port via manual
port forwarding instead.

## status

### "Live mesh state: NOT REACHABLE"

`status` probes `http://127.0.0.1:<mesh.listen_port>/health` with a
2-second timeout. Causes:

1. The node isn't running. Start it: `mycelium-node start`.
2. The node is running on a different port than `node-config.yaml`
   says. Re-check the loaded port (it's printed by `start`).
3. A firewall is blocking the local loopback (very rare). Check Windows
   Defender Firewall or `iptables -L`.

## Backend

### "backend: connection refused"

`mycelium-node start` itself doesn't require a backend to be running;
the mesh layer is up and other peers can route through this node. But
when you point a chat client at the mesh and the mesh decides to serve
locally, it needs a backend to be reachable at `backend.url`.

Common backends:

| Backend       | Default URL                  | Start command                             |
| ------------- | ---------------------------- | ----------------------------------------- |
| llama-server  | http://127.0.0.1:8080        | `llama-server -m <gguf>`                  |
| LM Studio     | http://127.0.0.1:1234        | LM Studio app, "Start Local Server"       |
| vLLM          | http://127.0.0.1:8000        | `vllm serve <model>`                      |
| Ollama        | http://127.0.0.1:11434       | `ollama serve`                            |

Set `backend.url` and `backend.type` in `node-config.yaml` to match
your backend. `backend.type: openai-compat` covers vLLM, llama-server,
LM Studio, mistral.rs, and any other OpenAI-compatible upstream.

### Model recommended but not installed

The recommender suggests a model; it does not download it. Click the
`Download:` URL printed during `init`, fetch the model yourself, and
update `backend.model` in `node-config.yaml` to the name your backend
exposes.

### Wrong recommendation for my hardware

Recommendations are derived from tier + GPU vendor. Edit
`node-config.yaml` directly:

```yaml
model:
  model: my/preferred-model
  display_name: "My Preferred Model"
  quantization: Q4_K_M
  context_window: 32768
backend:
  model: my/preferred-model
```

`status` will continue to display the recommendation even if you
override; the recommendation is informational, not enforced.

## Install scripts

### `install.sh: 'go' not on PATH`

Phase A builds from source. Install Go 1.24+ from
https://go.dev/dl/ or set `MYCELIUM_BIN` to the path of a pre-built
binary.

### `install.ps1: cannot find Go source tree`

The script expects to live at `<repo>/scripts/install.ps1` and walks up
to find `<repo>/node/go-server`. Set `$env:MYCELIUM_SRC` if your layout
differs.

### Install dir not on PATH after install

The script prints a hint when this happens. On Linux/macOS, add to
your shell rc:

```bash
export PATH="$HOME/.local/bin:$PATH"
```

On Windows, the script writes to the user PATH; open a new PowerShell
or terminal window for the change to take effect (running PowerShell
sessions don't pick up env changes).

## Still stuck?

Before filing an issue, gather:

1. The full output of `mycelium-node init`.
2. The full output of `mycelium-node status`.
3. `mycelium-node version`.
4. Your OS, CPU, GPU, and total RAM.

Then open an issue at https://github.com/jeranaias/mycelium/issues
(when public) or message the maintainer directly.
