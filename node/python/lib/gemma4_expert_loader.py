# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Gemma-4-26B-A4B expert loader.

Loads only the expert weights that a worker process needs to host, leaving
all non-expert parameters (attention, layernorms, embeddings, router gates
needed by the coordinator only) on disk. Each Mycelium worker process gets
a small, well-defined slice of the model's 28 layers x 128 experts = 3,584
expert slots.

Gemma-4 MoE storage convention:
  Each MoE layer stores its 128 experts as **fused 3D tensors**, not as a
  ModuleList of nn.Linear. There are two common variants we auto-detect:

    Variant A (separate g/u/d, the spec we expect for google/gemma-4-26B-A4B):
      model.layers.{L}.mlp.experts.gate_proj  shape [128, hidden, intermediate]
      model.layers.{L}.mlp.experts.up_proj    shape [128, hidden, intermediate]
      model.layers.{L}.mlp.experts.down_proj  shape [128, intermediate, hidden]

    Variant B (merged gate+up along output dim, sometimes shipped by re-quants):
      model.layers.{L}.mlp.experts.gate_up_proj  shape [128, hidden, 2*intermediate]
      model.layers.{L}.mlp.experts.down_proj     shape [128, intermediate, hidden]

  In either variant, the per-expert forward is:
    silu(gate_x) * up_x  ->  down  (SwiGLU; Gemma 4 ships with SwiGLU on the
    expert MLPs even though the dense backbone uses GeGLU).

  The router weight (model.layers.{L}.mlp.gate.weight, shape [128, hidden])
  is NOT loaded by the worker. Routing happens at the coordinator. Workers
  only know how to compute one expert's MLP given a hidden state.

This module never loads the full model. It walks the safetensors index,
opens only the shard files containing the expert tensors we need, and
slices the requested expert out of the fused 3D weight before placing it
on the configured device.
"""
from __future__ import annotations

import json
import os
from dataclasses import dataclass
from pathlib import Path
from typing import Dict, Iterable, List, Optional, Tuple

import torch
import torch.nn as nn
import torch.nn.functional as F


@dataclass(frozen=True)
class ExpertCoord:
    """Identifies one expert in the model: layer index, expert index."""
    layer_id: int
    expert_id: int


@dataclass
class Gemma4Topology:
    """Static facts about the loaded checkpoint."""
    num_layers: int
    num_experts_per_layer: int
    hidden_dim: int
    intermediate_dim: int
    expert_dtype: torch.dtype
    fused_gate_up: bool   # True if gate_up_proj exists, False if gate_proj+up_proj


class Gemma4Expert(nn.Module):
    """One expert MLP. Holds three weight slices, no bias (Gemma convention).

    Forward implements SwiGLU: down(silu(gate(x)) * up(x)).
    """

    def __init__(
        self,
        gate_weight: torch.Tensor,
        up_weight: torch.Tensor,
        down_weight: torch.Tensor,
    ):
        super().__init__()
        # Shapes after slicing the 3D fused tensor:
        #   gate_weight, up_weight: [hidden, intermediate]
        #   down_weight:            [intermediate, hidden]
        # Stored as Parameters so .to(device)/.cuda() / .eval() work uniformly.
        self.gate_weight = nn.Parameter(gate_weight, requires_grad=False)
        self.up_weight = nn.Parameter(up_weight, requires_grad=False)
        self.down_weight = nn.Parameter(down_weight, requires_grad=False)

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        # x: [..., hidden]
        # Cast input to weight dtype. The HTTP server upstream may have
        # promoted to fp32 for safe deserialization (expert_server.py does
        # this); we coerce back to the expert's native precision so
        # F.linear sees matching dtypes.
        if x.dtype != self.gate_weight.dtype:
            x = x.to(self.gate_weight.dtype)
        # F.linear expects weight as [out, in]; our slices are [in, out],
        # so transpose at call time. For inference-only this is a no-op
        # cost-wise after the first call (torch caches the transpose view).
        gate_x = F.linear(x, self.gate_weight.T)
        up_x = F.linear(x, self.up_weight.T)
        # Gemma 4 uses gelu_pytorch_tanh on the gate (config.hidden_activation),
        # NOT swish/silu. Using silu produces wildly different per-expert
        # outputs and degenerate text downstream. Verified against
        # transformers Gemma4TextExperts source.
        hidden = F.gelu(gate_x, approximate="tanh") * up_x
        return F.linear(hidden, self.down_weight.T)


class Gemma4ExpertLoader:
    """Lazily loads requested experts from a Gemma-4 safetensors checkpoint.

    Usage:
        loader = Gemma4ExpertLoader("/models/gemma-4-26B-A4B")
        topo = loader.topology()
        for coord in [(0, 0), (0, 1), (5, 17)]:
            expert = loader.load_expert(coord, device="cuda:0")
    """

    # Variant patterns for fused-tensor layouts (text-only Gemma 4 SKUs).
    # The multimodal FP8 production layout uses per-expert tensors and is
    # detected separately via VARIANT_C_PER_EXPERT (see _detect_variant_c).
    EXPERT_KEY_PATTERNS = [
        # Variant A: separate g / u / d, fused along expert dim
        ("model.layers.{L}.mlp.experts.gate_proj",
         "model.layers.{L}.mlp.experts.up_proj",
         "model.layers.{L}.mlp.experts.down_proj"),
        # Variant B: fused gate_up, fused along expert dim
        ("model.layers.{L}.mlp.experts.gate_up_proj",
         None,
         "model.layers.{L}.mlp.experts.down_proj"),
    ]
    # Variant C: multimodal FP8 production layout (RedHatAI/google ship this)
    #   model.language_model.layers.{L}.experts.{E}.{gate_proj|up_proj|down_proj}.weight
    #   model.language_model.layers.{L}.experts.{E}.{...}.weight_scale (FP8 scales)
    #   Per-expert nesting (NOT fused along expert dim). Each weight is
    #   F8_E4M3 quantized with a sibling BF16 weight_scale of shape
    #   (out_features, 1) -- per-output-channel scale.
    VARIANT_C_KEY = "model.language_model.layers.{L}.experts.{E}.{proj}.weight"
    VARIANT_C_SCALE = "model.language_model.layers.{L}.experts.{E}.{proj}.weight_scale"

    ROUTER_KEY = "model.layers.{L}.mlp.gate.weight"

    def __init__(self, model_path: str | os.PathLike):
        self.model_path = Path(model_path)
        if not self.model_path.is_dir():
            raise FileNotFoundError(f"model path is not a directory: {model_path}")

        self.config = self._read_config()
        self.weight_map = self._read_weight_map()
        self._topology: Optional[Gemma4Topology] = None
        # Cache of opened safetensors files: shard_filename -> safe_open handle.
        # Held weakly so we do not pin file descriptors after the worker
        # finishes loading its shard.
        self._open_handles: Dict[str, "SafeOpenHandle"] = {}

    def topology(self) -> Gemma4Topology:
        """Return static facts about this checkpoint. Detects MoE variant.

        Detection order:
          1. Variant C (multimodal FP8 per-expert) -- production layout
          2. Variant A (text-only, fused along expert dim, separate g/u/d)
          3. Variant B (text-only, fused gate_up)
        """
        if self._topology is not None:
            return self._topology

        cfg = self.config
        text_cfg = cfg.get("text_config", cfg)
        num_layers = int(text_cfg.get("num_hidden_layers")
                         or cfg.get("num_hidden_layers", 0))
        if num_layers == 0:
            raise ValueError("could not determine num_hidden_layers from config.json")

        # ---- Variant C detection: multimodal FP8 with per-expert tensors ----
        sample_c = self.VARIANT_C_KEY.format(L=0, E=0, proj="gate_proj")
        if sample_c in self.weight_map:
            self._topology = self._build_topology_c(num_layers, text_cfg)
            return self._topology

        # ---- Variant A / B detection: text-only fused layouts ----
        variant_a, variant_b = self.EXPERT_KEY_PATTERNS
        sample_gate_a = variant_a[0].format(L=0)
        sample_gate_up_b = variant_b[0].format(L=0)

        if sample_gate_a in self.weight_map:
            fused_gate_up = False
            shape = self._weight_shape(sample_gate_a)
            num_experts, hidden_dim, intermediate_dim = shape
        elif sample_gate_up_b in self.weight_map:
            fused_gate_up = True
            shape = self._weight_shape(sample_gate_up_b)
            num_experts, hidden_dim, two_intermediate = shape
            intermediate_dim = two_intermediate // 2
        else:
            raise KeyError(
                f"no expert tensors found for layer 0; checked variant C "
                f"({sample_c}), variant A ({sample_gate_a}), and variant B "
                f"({sample_gate_up_b}). Is this a Gemma-4 MoE checkpoint?"
            )

        sample_key = sample_gate_a if not fused_gate_up else sample_gate_up_b
        expert_dtype = self._weight_dtype(sample_key)

        self._topology = Gemma4Topology(
            num_layers=num_layers,
            num_experts_per_layer=num_experts,
            hidden_dim=hidden_dim,
            intermediate_dim=intermediate_dim,
            expert_dtype=expert_dtype,
            fused_gate_up=fused_gate_up,
        )
        return self._topology

    def _build_topology_c(self, num_layers: int, text_cfg: dict) -> Gemma4Topology:
        """Build topology for Variant C (multimodal per-expert FP8)."""
        # Count experts in layer 0 by scanning weight_map keys.
        prefix = "model.language_model.layers.0.experts."
        eids = set()
        for k in self.weight_map.keys():
            if k.startswith(prefix) and k.endswith(".gate_proj.weight"):
                # k = "...experts.{E}.gate_proj.weight"
                tail = k[len(prefix):]
                eid_str = tail.split(".", 1)[0]
                if eid_str.isdigit():
                    eids.add(int(eid_str))
        if not eids:
            raise KeyError("variant C detected via gate_proj key but expert "
                           "enumeration found 0 experts in layer 0")
        num_experts = max(eids) + 1
        if num_experts != len(eids):
            raise ValueError(f"variant C: expert IDs not contiguous "
                             f"(found {len(eids)} experts, max id {max(eids)})")

        # Pull dims from the first expert's gate_proj. Convention is
        # PyTorch Linear weight = [out_features, in_features].
        gate_key = self.VARIANT_C_KEY.format(L=0, E=0, proj="gate_proj")
        out_features, in_features = self._weight_shape(gate_key)
        # gate_proj input is hidden, output is intermediate.
        hidden_dim = in_features
        intermediate_dim = out_features
        # Sanity-check against config when available (config's intermediate_size
        # may refer to the dense MLP, not the per-expert MLP, so do not require
        # equality there; only require the hidden_size match).
        cfg_hidden = text_cfg.get("hidden_size")
        if cfg_hidden is not None and cfg_hidden != hidden_dim:
            raise ValueError(f"variant C: config.hidden_size={cfg_hidden} but "
                             f"gate_proj in_features={hidden_dim}")

        expert_dtype = self._weight_dtype(gate_key)

        return Gemma4Topology(
            num_layers=num_layers,
            num_experts_per_layer=num_experts,
            hidden_dim=hidden_dim,
            intermediate_dim=intermediate_dim,
            expert_dtype=expert_dtype,
            fused_gate_up=False,
        )

    def load_expert(self, coord: ExpertCoord, device: str = "cpu",
                    target_dtype: Optional[torch.dtype] = None) -> Gemma4Expert:
        """Load a single expert and place it on `device`.

        target_dtype: if set, convert weights to this dtype after loading.
        For variant C (FP8), defaults to bf16 (eager dequant). For
        variants A/B, defaults to the checkpoint dtype.
        """
        topo = self.topology()
        if coord.layer_id < 0 or coord.layer_id >= topo.num_layers:
            raise IndexError(f"layer_id {coord.layer_id} out of range [0, {topo.num_layers})")
        if coord.expert_id < 0 or coord.expert_id >= topo.num_experts_per_layer:
            raise IndexError(
                f"expert_id {coord.expert_id} out of range "
                f"[0, {topo.num_experts_per_layer})"
            )

        # Variant detection: check for the variant C marker key
        sample_c = self.VARIANT_C_KEY.format(L=coord.layer_id, E=coord.expert_id,
                                              proj="gate_proj")
        if sample_c in self.weight_map:
            # Variant C: per-expert FP8 with weight_scale dequant.
            if target_dtype is None:
                target_dtype = torch.bfloat16
            gate_w, up_w, down_w = self._slice_variant_c(coord, target_dtype)
            # Variant C weights use PyTorch Linear convention
            # [out_features, in_features], so transpose into the
            # [in, out] layout Gemma4Expert expects.
            gate_w = gate_w.T.contiguous()
            up_w = up_w.T.contiguous()
            down_w = down_w.T.contiguous()
        elif topo.fused_gate_up:
            gate_w, up_w, down_w = self._slice_variant_b(coord, topo)
        else:
            gate_w, up_w, down_w = self._slice_variant_a(coord, topo)

        expert = Gemma4Expert(gate_w, up_w, down_w)
        if device != "cpu":
            expert = expert.to(device)
        expert.eval()
        return expert

    def load_experts(
        self,
        coords: Iterable[ExpertCoord],
        device: str = "cpu",
        progress: Optional[callable] = None,
    ) -> Dict[Tuple[int, int], Gemma4Expert]:
        """Load many experts. Groups by (layer, file) so each shard opens once."""
        coords_list = list(coords)
        # Sort by (layer, expert) so contiguous expert ranges within a layer
        # benefit from the safetensors handle cache.
        coords_list.sort(key=lambda c: (c.layer_id, c.expert_id))
        result: Dict[Tuple[int, int], Gemma4Expert] = {}
        for i, coord in enumerate(coords_list):
            result[(coord.layer_id, coord.expert_id)] = self.load_expert(coord, device=device)
            if progress is not None:
                progress(i + 1, len(coords_list))
        # Close all opened safetensors handles after batch load. Workers
        # serve compute requests from in-memory weights; no need to keep
        # the on-disk shards open.
        self._close_handles()
        return result

    # ------------------------------------------------------------------
    # Internal helpers
    # ------------------------------------------------------------------

    def _read_config(self) -> dict:
        cfg_path = self.model_path / "config.json"
        if not cfg_path.exists():
            raise FileNotFoundError(f"config.json missing in {self.model_path}")
        with open(cfg_path, "r", encoding="utf-8") as f:
            return json.load(f)

    def _read_weight_map(self) -> Dict[str, str]:
        """Return tensor_name -> shard_filename map.

        Two cases:
        - Sharded checkpoint: model.safetensors.index.json maps every tensor.
        - Single-file checkpoint: model.safetensors holds everything; we
          synthesize a single-entry map after probing the file's keys.
        """
        index_path = self.model_path / "model.safetensors.index.json"
        if index_path.exists():
            with open(index_path, "r", encoding="utf-8") as f:
                idx = json.load(f)
            wm = idx.get("weight_map", {})
            if not wm:
                raise ValueError(f"weight_map empty in {index_path}")
            return wm

        single = self.model_path / "model.safetensors"
        if not single.exists():
            raise FileNotFoundError(
                f"no model.safetensors.index.json or model.safetensors in {self.model_path}"
            )
        # Open and enumerate keys.
        from safetensors import safe_open
        wm: Dict[str, str] = {}
        with safe_open(str(single), framework="pt") as f:
            for k in f.keys():
                wm[k] = "model.safetensors"
        return wm

    def _weight_shape(self, key: str) -> Tuple[int, ...]:
        handle = self._open_for(key)
        return tuple(handle.shape(key))

    def _weight_dtype(self, key: str) -> torch.dtype:
        handle = self._open_for(key)
        return handle.dtype(key)

    def _open_for(self, key: str) -> "SafeOpenHandle":
        if key not in self.weight_map:
            raise KeyError(f"tensor not in weight map: {key}")
        shard = self.weight_map[key]
        if shard not in self._open_handles:
            from safetensors import safe_open
            path = str(self.model_path / shard)
            self._open_handles[shard] = SafeOpenHandle(path)
        return self._open_handles[shard]

    def _close_handles(self):
        for h in list(self._open_handles.values()):
            h.close()
        self._open_handles.clear()

    def _slice_variant_a(
        self, coord: ExpertCoord, topo: Gemma4Topology,
    ) -> Tuple[torch.Tensor, torch.Tensor, torch.Tensor]:
        L, E = coord.layer_id, coord.expert_id
        gk = f"model.layers.{L}.mlp.experts.gate_proj"
        uk = f"model.layers.{L}.mlp.experts.up_proj"
        dk = f"model.layers.{L}.mlp.experts.down_proj"
        gate_full = self._open_for(gk).get_tensor(gk)  # [E, H, I]
        up_full = self._open_for(uk).get_tensor(uk)    # [E, H, I]
        down_full = self._open_for(dk).get_tensor(dk)  # [E, I, H]
        # Clone to detach the slice from the parent buffer so the parent
        # tensor can be GC'd after we have what we need.
        gate_w = gate_full[E].clone()
        up_w = up_full[E].clone()
        down_w = down_full[E].clone()
        del gate_full, up_full, down_full
        return gate_w, up_w, down_w

    def _slice_variant_c(
        self, coord: ExpertCoord, target_dtype: torch.dtype,
    ) -> Tuple[torch.Tensor, torch.Tensor, torch.Tensor]:
        """Variant C: per-expert FP8 with per-output-channel BF16 scales.

        Returns dequantized weights in target_dtype. Layout is PyTorch
        Linear's [out_features, in_features]; the caller (load_expert)
        transposes into the [in, out] convention Gemma4Expert expects.

        Dequantization: dequant = fp8_weight.to(target) * weight_scale.to(target)
        Scale broadcast: weight_scale shape is (out_features, 1) so it
        broadcasts cleanly along in_features.
        """
        L, E = coord.layer_id, coord.expert_id
        outs: list[torch.Tensor] = []
        for proj in ("gate_proj", "up_proj", "down_proj"):
            wkey = self.VARIANT_C_KEY.format(L=L, E=E, proj=proj)
            skey = self.VARIANT_C_SCALE.format(L=L, E=E, proj=proj)
            if wkey not in self.weight_map:
                raise KeyError(f"variant C: missing weight {wkey}")
            if skey not in self.weight_map:
                raise KeyError(f"variant C: missing scale {skey}")
            w_fp8 = self._open_for(wkey).get_tensor(wkey)
            scale = self._open_for(skey).get_tensor(skey)
            # Promote FP8 to fp32 for the multiply (FP8 * BF16 directly is
            # not supported in stock PyTorch on CPU; on Blackwell GPU we
            # could keep it FP8 + use a kernel, but for simplicity we
            # eagerly dequantize here once at load time).
            w = w_fp8.to(torch.float32) * scale.to(torch.float32)
            w = w.to(target_dtype).contiguous()
            outs.append(w)
            del w_fp8, scale
        return outs[0], outs[1], outs[2]

    def _slice_variant_b(
        self, coord: ExpertCoord, topo: Gemma4Topology,
    ) -> Tuple[torch.Tensor, torch.Tensor, torch.Tensor]:
        L, E = coord.layer_id, coord.expert_id
        gu_k = f"model.layers.{L}.mlp.experts.gate_up_proj"
        dk = f"model.layers.{L}.mlp.experts.down_proj"
        gate_up_full = self._open_for(gu_k).get_tensor(gu_k)  # [E, H, 2I]
        down_full = self._open_for(dk).get_tensor(dk)         # [E, I, H]
        gu = gate_up_full[E]  # [H, 2I]
        # Convention used by transformers' fused_gate_up: gate is the first
        # half along the output dim, up is the second half. Verified for
        # gemma-4-26B-A4B in the model card; if a re-quant flips the order,
        # the loader will still produce a runnable expert (gate vs up are
        # symmetric to the layout) but the SwiGLU output will be wrong --
        # a unit test elsewhere must catch that against a reference forward.
        I = topo.intermediate_dim
        gate_w = gu[:, :I].clone()
        up_w = gu[:, I:].clone()
        down_w = down_full[E].clone()
        del gate_up_full, down_full, gu
        return gate_w, up_w, down_w


class SafeOpenHandle:
    """Thin wrapper around safetensors.safe_open that survives GC.

    safetensors.safe_open is a context manager; we keep the underlying
    handle alive across many slice reads in a tight loop.
    """

    def __init__(self, path: str):
        from safetensors import safe_open
        self._cm = safe_open(path, framework="pt")
        self._h = self._cm.__enter__()

    def keys(self):
        return self._h.keys()

    def shape(self, key: str):
        return self._h.get_slice(key).get_shape()

    def dtype(self, key: str) -> torch.dtype:
        slc = self._h.get_slice(key)
        # safetensors returns a string like "F16" or "BF16"; map to torch.
        dtype_str = slc.get_dtype()
        return _safetensors_dtype_to_torch(dtype_str)

    def get_tensor(self, key: str) -> torch.Tensor:
        return self._h.get_tensor(key)

    def close(self):
        if self._cm is not None:
            try:
                self._cm.__exit__(None, None, None)
            except Exception:
                pass
            self._cm = None
            self._h = None


_DTYPE_MAP = {
    "F16": torch.float16,
    "BF16": torch.bfloat16,
    "F32": torch.float32,
    "F64": torch.float64,
    "I8": torch.int8,
    "U8": torch.uint8,
    "I16": torch.int16,
    "I32": torch.int32,
    "I64": torch.int64,
    "F8_E4M3": torch.float8_e4m3fn if hasattr(torch, "float8_e4m3fn") else torch.float16,
    "F8_E5M2": torch.float8_e5m2 if hasattr(torch, "float8_e5m2") else torch.float16,
}


def _safetensors_dtype_to_torch(s: str) -> torch.dtype:
    if s not in _DTYPE_MAP:
        raise ValueError(f"unknown safetensors dtype: {s}")
    return _DTYPE_MAP[s]
