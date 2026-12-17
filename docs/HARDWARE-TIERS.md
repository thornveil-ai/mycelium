# Hardware Tiers

Mycelium auto-assigns each node a **tier** during `mycelium-node init`
based on detected GPU VRAM. Tier drives the default model
recommendation and the kind of work the mesh routes to the node.

## The tier table

| Tier         | GPU VRAM       | Typical hardware                                | Default recommended model                                   |
| ------------ | -------------- | ------------------------------------------------ | ----------------------------------------------------------- |
| **Fortress** | >= 80 GB       | H100, A100 80GB, RTX 6000 Ada 96GB, Blackwell    | Llama-4-Maverick 400B (FP8)                                  |
| **Power**    | 24 - 80 GB     | RTX 4090, RTX 3090 Ti, RX 7900 XTX, dual consumer | Llama-4-Maverick (offload) or Gemma-4-27B FP8                |
| **Standard** | 12 - 24 GB     | RTX 4080, RTX 3080, RX 7900 XT, RX 9070 XT       | Gemma-4-26B MoE (Q4) with expert offload trick on AMD       |
| **Edge**     | 4 - 12 GB      | RTX 4060, M-series Mac, modern iGPU              | Gemma-4-12B (Q4)                                             |
| **Micro**    | < 4 GB / none  | Older laptops, low-end integrated, mobile        | Llama-3.2-1B (Q4), CPU-only                                  |

The thresholds are inclusive on the lower bound (24 GB exactly = Power).

## How VRAM is measured

Mycelium probes the host with the standard vendor tools, no CGO
involved:

| OS      | Probe                                                                                                                    |
| ------- | ------------------------------------------------------------------------------------------------------------------------ |
| Linux   | `nvidia-smi --query-gpu=name,memory.total ...` (NVIDIA) and `rocm-smi --showproductname --showmeminfo vram --json` (AMD). |
| Windows | `nvidia-smi.exe` (NVIDIA) and a PowerShell registry probe of `HardwareInformation.qwMemorySize` (AMD/Intel).             |
| macOS   | `system_profiler SPDisplaysDataType -json`.                                                                              |

When detection cannot find a tool (no NVIDIA driver, no ROCm package,
no system_profiler), the host falls back to **Micro** with a CPU-only
recommendation. Detection failures are also recorded as **Warnings**
that `init` prints below the hardware summary.

## Special cases

### Multi-GPU

VRAM is summed across all detected GPUs of the same vendor. Two RTX
4090s (24 GB + 24 GB) lands you in **Power**. This is correct for tier
classification even when your inference framework can't actually pool
the cards seamlessly; the tier represents what models are reasonable to
attempt, not a guarantee of pooled memory.

### Apple Silicon (M-series)

Apple Silicon GPUs share memory with the system (UMA). Mycelium
counts **half** of system RAM as effective VRAM:

- 16 GB Mac mini  → 8 GB effective → **Edge**
- 32 GB Mac Studio → 16 GB effective → **Standard**
- 64 GB MacBook Pro → 32 GB effective → **Power**
- 128 GB Studio Ultra → 64 GB effective → **Power** (top of band)

This is a heuristic; real model footprint depends on quantization,
context length, and Metal backend tuning.

### Integrated Intel + AMD GPUs (Windows)

Modern integrated GPUs (Intel Arc 130/140/145 in Lunar Lake, AMD
Ryzen APU iGPUs) use shared system memory. The Windows registry
reports only the BIOS-allocated dedicated frame buffer (commonly 2 GB),
which underestimates real capacity. Mycelium detects integrated GPUs by
naming convention and applies the same UMA-half-share rule used for
Apple Silicon.

If your Intel discrete card (Arc A380, A750, A770, B580, ...) is
mis-detected as integrated, override the tier (see below) and file an
issue so we can tighten the heuristic.

### No GPU

A host with no detected GPU lands in **Micro** with a CPU-only
recommendation. Mycelium is still useful here as a safety + governance
proxy: even a Micro node can route heavy generation to mesh peers and
serve as a safety gate for incoming requests.

## Overriding the tier

If auto-detection picked the wrong tier (eGPU, multi-vendor, exotic
hardware):

```bash
mycelium-node init --force --tier power
```

Or edit the YAML directly:

```yaml
tier: power
model:
  model: my-custom-org/my-custom-model
  display_name: "My Custom Model"
  ...
```

Re-running `init` without `--force` will refuse to overwrite an
existing config; with `--force` it re-detects and overwrites everything
(including any manual edits). The supported override path is:

1. Run `init --force` once.
2. Hand-edit `node-config.yaml` afterwards.
3. Don't run `init --force` again unless you want to lose your edits.

## What the recommender suggests

The recommender returns more than a model name. For each tier it
provides:

- **Model identifier** (HF repo or Ollama tag)
- **Quantization** (FP8, Q4_K_M, etc.)
- **Approximate on-disk size**
- **Recommended context window**
- **Backend invocation fragment** (`llama-server` args or `vLLM` args)
- **Download URL** (you fetch the model yourself; Mycelium never
  auto-downloads multi-GB GGUFs without consent)
- **Notes** (e.g. AMD users on Standard get the
  `-ot "ffn_.*_exps\.weight=CPU"` expert-offload trick)

`mycelium-node init` prints all of this so you can copy/paste the
backend invocation into your own startup script.

## Why VRAM only?

Tier represents "what model class can this node serve." Modern LLM
inference is bound by VRAM: the model weights must fit in GPU memory
(or be offloaded with a measurable throughput penalty), but neither RAM
nor CPU cores are typically the bottleneck. So tier ignores them.
CPU/RAM are still detected and stored in `node-config.yaml.hardware`
for the curious.

## Coming in Phase D (distributed MoE)

Phase D enables real expert sharding across mesh peers. Once it lands,
a cluster of Edge-tier nodes can collectively run a Standard-tier model
that no single node could host alone. Tier will gain a "mesh effective
tier" notion that reflects the aggregate of all reachable peers. Until
then, tier is a per-node measure.
