# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""NaN debugger — hooks into model layers to find where NaN first appears."""
import torch
import sys

_hooked = False
_nan_found = False

def _make_hook(name):
    def hook(module, input, output):
        global _nan_found
        if _nan_found:
            return
        # Check output for NaN
        if isinstance(output, torch.Tensor):
            if torch.isnan(output).any():
                print(f'[NaN] FOUND in {name} output: shape={output.shape} dtype={output.dtype}', file=sys.stderr, flush=True)
                _nan_found = True
                # Check input too
                for i, inp in enumerate(input):
                    if isinstance(inp, torch.Tensor):
                        has_nan = torch.isnan(inp).any().item()
                        print(f'[NaN]   input[{i}]: shape={inp.shape} nan={has_nan}', file=sys.stderr, flush=True)
        elif isinstance(output, tuple):
            for j, o in enumerate(output):
                if isinstance(o, torch.Tensor) and torch.isnan(o).any():
                    print(f'[NaN] FOUND in {name} output[{j}]: shape={o.shape} dtype={o.dtype}', file=sys.stderr, flush=True)
                    _nan_found = True
                    break
    return hook

def install_nan_hooks(model):
    global _hooked
    if _hooked:
        return
    _hooked = True
    count = 0
    for name, module in model.named_modules():
        # Hook key layers
        if any(k in name for k in ['embed', 'lm_head', 'linear_attn', 'self_attn', 'mlp', 'moe', 'norm', 'gate']):
            module.register_forward_hook(_make_hook(name))
            count += 1
    print(f'[NaN debugger] Installed {count} hooks', file=sys.stderr, flush=True)


def check_quant_config(model):
    """Check if the quantization config ignore list was mapped correctly."""
    import sys
    for name, module in model.named_modules():
        if 'layers.0.linear_attn.in_proj_qkv' in name:
            has_scheme = hasattr(module, 'scheme')
            scheme = getattr(module, 'scheme', None)
            print(f'[NaN] layer {name}: has_scheme={has_scheme} scheme={scheme}', file=sys.stderr, flush=True)
            if hasattr(module, 'weight'):
                w = module.weight
                print(f'[NaN]   weight: shape={w.shape} dtype={w.dtype} nan={w.isnan().any().item()}', file=sys.stderr, flush=True)
            # Check for quantized weight attributes
            for attr in ['weight_packed', 'weight_scale', 'input_scale']:
                if hasattr(module, attr):
                    t = getattr(module, attr)
                    if isinstance(t, torch.Tensor):
                        print(f'[NaN]   {attr}: shape={t.shape} dtype={t.dtype}', file=sys.stderr, flush=True)
            break
