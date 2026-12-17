# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Tests for the Gemma-4 expert loader and worker entrypoint.

Synthesizes a tiny fake-Gemma-4 checkpoint (variant A and variant B),
exercises Gemma4ExpertLoader, and verifies (a) topology detection,
(b) per-expert weight slicing, (c) SwiGLU forward correctness against
a hand-rolled reference.

These tests do not need the real ~50 GB Gemma-4 weights. They exist
to catch breakage when we run on RigRun against the real checkpoint.
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

import pytest
import torch
import torch.nn.functional as F

_HERE = Path(__file__).resolve().parent
_LIB = _HERE.parent / "lib"
_BIN = _HERE.parent / "bin"
for p in (_LIB, _BIN):
    if str(p) not in sys.path:
        sys.path.insert(0, str(p))

from gemma4_expert_loader import (  # noqa: E402
    ExpertCoord,
    Gemma4Expert,
    Gemma4ExpertLoader,
)


# Tiny dimensions so synthesized weights fit in a few MB on disk.
NUM_LAYERS = 2
NUM_EXPERTS = 4
HIDDEN = 16
INTERMEDIATE = 32


def _save_safetensors(path: Path, tensors: dict, metadata: dict | None = None):
    from safetensors.torch import save_file
    save_file(tensors, str(path), metadata=metadata or {"format": "pt"})


def _write_config(model_dir: Path):
    config = {
        "model_type": "gemma4",
        "num_hidden_layers": NUM_LAYERS,
        "hidden_size": HIDDEN,
        "intermediate_size": INTERMEDIATE,
        "num_local_experts": NUM_EXPERTS,
    }
    with open(model_dir / "config.json", "w", encoding="utf-8") as f:
        json.dump(config, f)


def make_variant_a_checkpoint(tmpdir: Path) -> Path:
    """Synthesize a Gemma-4 variant-A checkpoint (separate g/u/d)."""
    model_dir = tmpdir / "fake-gemma4-a"
    model_dir.mkdir(parents=True, exist_ok=True)
    _write_config(model_dir)

    tensors = {}
    torch.manual_seed(7)
    for L in range(NUM_LAYERS):
        gate = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
        up = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
        down = torch.randn(NUM_EXPERTS, INTERMEDIATE, HIDDEN, dtype=torch.float32)
        tensors[f"model.layers.{L}.mlp.experts.gate_proj"] = gate
        tensors[f"model.layers.{L}.mlp.experts.up_proj"] = up
        tensors[f"model.layers.{L}.mlp.experts.down_proj"] = down
        # Router (loader doesn't need it, but it's present in real ckpts).
        tensors[f"model.layers.{L}.mlp.gate.weight"] = torch.randn(
            NUM_EXPERTS, HIDDEN, dtype=torch.float32
        )

    _save_safetensors(model_dir / "model.safetensors", tensors)
    return model_dir


def make_variant_b_checkpoint(tmpdir: Path) -> Path:
    """Synthesize a Gemma-4 variant-B checkpoint (fused gate_up_proj)."""
    model_dir = tmpdir / "fake-gemma4-b"
    model_dir.mkdir(parents=True, exist_ok=True)
    _write_config(model_dir)

    tensors = {}
    torch.manual_seed(11)
    for L in range(NUM_LAYERS):
        # gate_up_proj: [E, H, 2I] -- gate is first I cols, up is last I cols.
        gate_up = torch.randn(NUM_EXPERTS, HIDDEN, 2 * INTERMEDIATE, dtype=torch.float32)
        down = torch.randn(NUM_EXPERTS, INTERMEDIATE, HIDDEN, dtype=torch.float32)
        tensors[f"model.layers.{L}.mlp.experts.gate_up_proj"] = gate_up
        tensors[f"model.layers.{L}.mlp.experts.down_proj"] = down
        tensors[f"model.layers.{L}.mlp.gate.weight"] = torch.randn(
            NUM_EXPERTS, HIDDEN, dtype=torch.float32
        )

    _save_safetensors(model_dir / "model.safetensors", tensors)
    return model_dir


def reference_swiglu_forward(
    x: torch.Tensor,
    gate_w: torch.Tensor,
    up_w: torch.Tensor,
    down_w: torch.Tensor,
) -> torch.Tensor:
    """Hand-rolled SwiGLU expert forward to compare against Gemma4Expert."""
    gate_x = x @ gate_w
    up_x = x @ up_w
    return (F.silu(gate_x) * up_x) @ down_w


# ---------------- topology detection ----------------

def test_detects_variant_a(tmp_path):
    model_dir = make_variant_a_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)
    topo = loader.topology()
    assert topo.num_layers == NUM_LAYERS
    assert topo.num_experts_per_layer == NUM_EXPERTS
    assert topo.hidden_dim == HIDDEN
    assert topo.intermediate_dim == INTERMEDIATE
    assert topo.fused_gate_up is False


def test_detects_variant_b(tmp_path):
    model_dir = make_variant_b_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)
    topo = loader.topology()
    assert topo.num_layers == NUM_LAYERS
    assert topo.num_experts_per_layer == NUM_EXPERTS
    assert topo.hidden_dim == HIDDEN
    assert topo.intermediate_dim == INTERMEDIATE
    assert topo.fused_gate_up is True


# ---------------- per-expert correctness (variant A) ----------------

def test_variant_a_expert_matches_reference(tmp_path):
    model_dir = make_variant_a_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)

    # Re-derive the ground-truth tensors from the same seed.
    torch.manual_seed(7)
    for _L in range(NUM_LAYERS):
        gate = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
        up = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
        down = torch.randn(NUM_EXPERTS, INTERMEDIATE, HIDDEN, dtype=torch.float32)
        _ = torch.randn(NUM_EXPERTS, HIDDEN, dtype=torch.float32)  # consume router rng
        if _L == 1:
            ref_gate, ref_up, ref_down = gate, up, down

    coord = ExpertCoord(layer_id=1, expert_id=2)
    expert = loader.load_expert(coord, device="cpu")

    x = torch.randn(3, HIDDEN, dtype=torch.float32)

    expected = reference_swiglu_forward(x, ref_gate[2], ref_up[2], ref_down[2])
    actual = expert(x)
    assert torch.allclose(actual, expected, atol=1e-5), \
        f"Gemma4Expert (variant A) forward diverged: max diff " \
        f"{(actual - expected).abs().max().item():.6f}"


# ---------------- per-expert correctness (variant B) ----------------

def test_variant_b_expert_matches_reference(tmp_path):
    model_dir = make_variant_b_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)

    torch.manual_seed(11)
    for _L in range(NUM_LAYERS):
        gate_up = torch.randn(NUM_EXPERTS, HIDDEN, 2 * INTERMEDIATE, dtype=torch.float32)
        down = torch.randn(NUM_EXPERTS, INTERMEDIATE, HIDDEN, dtype=torch.float32)
        _ = torch.randn(NUM_EXPERTS, HIDDEN, dtype=torch.float32)
        if _L == 0:
            ref_gate_up, ref_down = gate_up, down

    coord = ExpertCoord(layer_id=0, expert_id=3)
    expert = loader.load_expert(coord, device="cpu")

    ref_gate = ref_gate_up[3, :, :INTERMEDIATE]
    ref_up = ref_gate_up[3, :, INTERMEDIATE:]

    x = torch.randn(2, HIDDEN, dtype=torch.float32)
    expected = reference_swiglu_forward(x, ref_gate, ref_up, ref_down[3])
    actual = expert(x)
    assert torch.allclose(actual, expected, atol=1e-5), \
        f"Gemma4Expert (variant B) forward diverged: max diff " \
        f"{(actual - expected).abs().max().item():.6f}"


# ---------------- batch load + range ----------------

def test_load_experts_batch(tmp_path):
    model_dir = make_variant_a_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)
    coords = [ExpertCoord(L, E) for L in range(NUM_LAYERS) for E in range(NUM_EXPERTS)]
    experts = loader.load_experts(coords, device="cpu")
    assert len(experts) == NUM_LAYERS * NUM_EXPERTS
    for L in range(NUM_LAYERS):
        for E in range(NUM_EXPERTS):
            assert (L, E) in experts
            assert isinstance(experts[(L, E)], Gemma4Expert)


def test_out_of_range_raises(tmp_path):
    model_dir = make_variant_a_checkpoint(tmp_path)
    loader = Gemma4ExpertLoader(model_dir)
    with pytest.raises(IndexError):
        loader.load_expert(ExpertCoord(NUM_LAYERS, 0))
    with pytest.raises(IndexError):
        loader.load_expert(ExpertCoord(0, NUM_EXPERTS))


# ---------------- worker shard expansion ----------------

def test_shard_layers_expands_correctly(tmp_path):
    model_dir = make_variant_a_checkpoint(tmp_path)
    from expert_worker import expand_shard_layers
    coords = expand_shard_layers("0:2", NUM_LAYERS, NUM_EXPERTS)
    assert len(coords) == 2 * NUM_EXPERTS
    layers_seen = {c.layer_id for c in coords}
    assert layers_seen == {0, 1}


def test_shard_experts_explicit_form():
    from expert_worker import expand_shard_experts
    coords = expand_shard_experts("0:0,0:1,1:3, 2:5")
    assert coords == [
        ExpertCoord(0, 0), ExpertCoord(0, 1), ExpertCoord(1, 3), ExpertCoord(2, 5),
    ]


# ---------------- end-to-end via HTTP (the real proof) ----------------

def test_e2e_worker_serves_real_expert_compute(tmp_path):
    """Stand up a worker against a fake checkpoint and call /expert/compute.

    Proves the entire stack: loader -> ExpertStore -> ExpertComputeServer ->
    HTTP -> tensor decode -> expert forward -> response. This is the
    closest-to-production test we can run without the real Gemma-4 weights.
    """
    model_dir = make_variant_a_checkpoint(tmp_path)

    # Re-derive the ground-truth slice for layer 0 expert 1.
    torch.manual_seed(7)
    gate = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
    up = torch.randn(NUM_EXPERTS, HIDDEN, INTERMEDIATE, dtype=torch.float32)
    down = torch.randn(NUM_EXPERTS, INTERMEDIATE, HIDDEN, dtype=torch.float32)

    loader = Gemma4ExpertLoader(model_dir)
    expert = loader.load_expert(ExpertCoord(0, 1), device="cpu")

    from expert_server import ExpertStore, ExpertComputeServer
    store = ExpertStore(use_gpu=False)
    store.register(0, 1, expert)

    # Bind to ephemeral port via :0 trick: ExpertComputeServer doesn't
    # expose that directly, so pick a high-numbered port for the test.
    import socket
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()

    server = ExpertComputeServer(store, port=port, node_id="test-worker")
    server.start_background()

    # Wait briefly for the listener.
    import time
    time.sleep(0.2)

    try:
        # Hit /expert/compute with a real hidden state.
        import base64
        import json as _json
        import urllib.request

        x = torch.randn(HIDDEN, dtype=torch.float16)
        body = _json.dumps({
            "layer_id": 0,
            "expert_id": 1,
            "hidden_state": base64.b64encode(x.cpu().numpy().tobytes()).decode(),
            "dtype": "float16",
        }).encode()

        req = urllib.request.Request(
            f"http://127.0.0.1:{port}/expert/compute",
            data=body,
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=5) as resp:
            assert resp.status == 200
            payload = _json.loads(resp.read())

        assert payload["layer_id"] == 0
        assert payload["expert_id"] == 1
        out_bytes = base64.b64decode(payload["expert_output"])
        actual = torch.frombuffer(bytearray(out_bytes), dtype=torch.float16).float()

        # Reference: same SwiGLU on the same expert in fp32.
        expected = reference_swiglu_forward(
            x.float(), gate[1], up[1], down[1]
        )

        # fp16 round-trip + 32x32 matmul keeps us within 0.05 atol.
        assert torch.allclose(actual, expected, atol=5e-2, rtol=5e-2), (
            f"end-to-end /expert/compute output diverged: "
            f"max diff {(actual - expected).abs().max().item():.4f}\n"
            f"actual head:   {actual[:4].tolist()}\n"
            f"expected head: {expected[:4].tolist()}"
        )
    finally:
        server.stop()
