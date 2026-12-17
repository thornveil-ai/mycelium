# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""One-shot probe: can HF transformers load the production Gemma-4 FP8 ckpt?

Reports per-layer experts class + params + VRAM footprint. We use this to
decide whether the Day 26 coordinator can build on top of HF (clean swap
of layer.experts for MeshExperts) or has to ship a from-scratch forward
pass.
"""
import time
import torch
import torch.nn as nn

# Monkey-patch Gemma4TextExperts BEFORE importing the model class so the
# experts attribute on every decoder layer is a no-param shim. This lets
# us load the non-expert weights without allocating the ~44 GB of expert
# weights on the coordinator (they live on the mesh workers instead).
from transformers.models.gemma4 import modeling_gemma4 as _gemma4

_OriginalExperts = _gemma4.Gemma4TextExperts


class _NoOpExperts(nn.Module):
    """Param-less stand-in for Gemma4TextExperts so HF loading doesn't OOM.

    Carries 1-element placeholder Parameters with the expected names
    (gate_up_proj, down_proj) so HF's _init_weights doesn't choke on
    missing attributes. These placeholders are NEVER used at inference
    time -- they exist only to satisfy the init pass and the state_dict
    loader's existence checks. Production state_dict has different keys
    (per-expert gate_proj/up_proj/down_proj) and will simply not match;
    HF will report them as unexpected, which we ignore.
    """
    def __init__(self, config):
        super().__init__()
        self.num_experts = config.num_experts
        self.hidden_dim = config.hidden_size
        self.intermediate_dim = config.moe_intermediate_size
        # Placeholders so init.normal_(module.gate_up_proj, ...) doesn't
        # crash. 1-element each = 4 bytes total per layer.
        self.gate_up_proj = nn.Parameter(torch.empty(1))
        self.down_proj = nn.Parameter(torch.empty(1))

    def forward(self, hidden_states, top_k_index, top_k_weights):
        return torch.zeros_like(hidden_states)


_gemma4.Gemma4TextExperts = _NoOpExperts

# Also patch the model's _init_weights to skip our shim (otherwise it
# tries to write Gaussian noise into our 1-element placeholders, which
# works but is wasteful).
_orig_init_weights = _gemma4.Gemma4PreTrainedModel._init_weights
def _patched_init_weights(self, module):
    if isinstance(module, _NoOpExperts):
        return  # nothing to init
    return _orig_init_weights(self, module)
_gemma4.Gemma4PreTrainedModel._init_weights = _patched_init_weights

from transformers import Gemma4ForConditionalGeneration  # noqa: E402


def main():
    t0 = time.perf_counter()
    print("loading Gemma4ForConditionalGeneration in bf16 on cuda:0 ...")
    print("(experts replaced with no-op shim to avoid 44 GB allocation)")
    model = Gemma4ForConditionalGeneration.from_pretrained(
        "/opt/models/vllm-gemma4",
        dtype=torch.bfloat16,
        device_map="cuda:0",
        trust_remote_code=True,
    )
    print(f"loaded in {time.perf_counter()-t0:.1f}s")
    print(f"model class:         {type(model).__name__}")
    print(f"language_model cls:  {type(model.model.language_model).__name__}")
    torch.cuda.synchronize()
    print(f"VRAM allocated:      {torch.cuda.memory_allocated()/1e9:.2f} GB")
    print(f"VRAM reserved:       {torch.cuda.memory_reserved()/1e9:.2f} GB")

    layer0 = model.model.language_model.layers[0]
    print()
    print(f"layer0 class:        {type(layer0).__name__}")
    print(f"  has .experts:      {hasattr(layer0, 'experts')}")
    print(f"  has .router:       {hasattr(layer0, 'router')}")
    print(f"  has .mlp:          {hasattr(layer0, 'mlp')}")
    if hasattr(layer0, "experts"):
        e = layer0.experts
        print(f"  experts class:     {type(e).__name__}")
        total = 0
        for name, p in e.named_parameters():
            total += p.numel()
            print(f"    {name}: shape={tuple(p.shape)} dtype={p.dtype}")
        print(f"    total expert params on this layer: {total/1e6:.1f} M")

    # Try a tiny forward pass to confirm the model is functional.
    print()
    print("=== greedy forward smoke (prompt='Hello, world') ===")
    from transformers import AutoTokenizer
    tok = AutoTokenizer.from_pretrained("/opt/models/vllm-gemma4", trust_remote_code=True)
    ids = tok("Hello, world", return_tensors="pt").input_ids.to("cuda:0")
    print(f"input_ids shape: {tuple(ids.shape)}")
    t1 = time.perf_counter()
    with torch.no_grad():
        out = model(input_ids=ids)
    torch.cuda.synchronize()
    print(f"forward took {(time.perf_counter()-t1)*1000:.1f} ms")
    print(f"logits shape: {tuple(out.logits.shape)}")
    next_id = int(out.logits[0, -1].argmax())
    print(f"greedy next token id: {next_id} -> {tok.decode([next_id])!r}")


if __name__ == "__main__":
    main()
