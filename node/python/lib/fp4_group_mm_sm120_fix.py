# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""SM120 FP4 group GEMM fallback v4 — with per-expert NaN detection."""
import torch
import sys

_PATCHED = False
_CALL = 0


def _fallback(output, a_fp4, b_fp4, a_blockscale, b_blockscale, alphas,
              ab_strides, c_strides, problem_sizes, expert_offsets, sf_offsets):
    global _CALL
    from flashinfer import mm_fp4

    num_experts = problem_sizes.shape[0]
    k_full = problem_sizes[0, 2].item()
    n_full = problem_sizes[0, 1].item()

    total_b_sf = b_blockscale.numel()
    sf_per_expert = total_b_sf // num_experts

    _CALL += 1
    debug = _CALL <= 2

    if debug:
        print(f'[fp4v4] CALL {_CALL}: experts={num_experts} N={n_full} K={k_full}', file=sys.stderr, flush=True)

    nan_experts = 0
    for e in range(num_experts):
        m_e = problem_sizes[e, 0].item()
        if m_e == 0:
            continue

        tok_offset = expert_offsets[e].item()

        a_e = a_fp4[tok_offset:tok_offset + m_e]
        a_sf_e = a_blockscale[tok_offset:tok_offset + m_e]

        # B: transpose for mm_fp4 which expects [K//2, N]
        b_e = b_fp4[e].t().contiguous() if b_fp4.dim() == 3 else b_fp4[e * n_full:(e + 1) * n_full].t().contiguous()

        # B scales
        if b_blockscale.dim() == 3:
            b_sf_e = b_blockscale[e]
        else:
            b_sf_e = b_blockscale[e * sf_per_expert:(e + 1) * sf_per_expert]
            if b_sf_e.dim() != 2:
                sf_per_k = b_sf_e.numel() // n_full
                b_sf_e = b_sf_e.reshape(n_full, sf_per_k)

        alpha_e = alphas[e:e + 1].float() if alphas.numel() > 1 else alphas[:1].float()

        result = mm_fp4(
            a_e, b_e,
            a_descale=a_sf_e,
            b_descale=b_sf_e,
            alpha=alpha_e,
            out_dtype=output.dtype,
            backend='cutlass',
        )

        if debug and torch.isnan(result).any():
            nan_experts += 1
            if nan_experts <= 3:
                print(f'[fp4v4] NaN in expert {e}: a={a_e.shape} b={b_e.shape} a_sf={a_sf_e.shape} b_sf={b_sf_e.shape}', file=sys.stderr, flush=True)
                print(f'[fp4v4]   a nan={a_e.isnan().any().item()} b nan={b_e.isnan().any().item()}', file=sys.stderr, flush=True)
                print(f'[fp4v4]   a_sf nan={a_sf_e.isnan().any().item()} b_sf nan={b_sf_e.isnan().any().item()}', file=sys.stderr, flush=True)
                print(f'[fp4v4]   alpha={alpha_e.item():.4f}', file=sys.stderr, flush=True)

        output[tok_offset:tok_offset + m_e, :n_full] = result

    if debug:
        has_nan = torch.isnan(output).any().item()
        print(f'[fp4v4] output nan={has_nan} nan_experts={nan_experts}/{num_experts}', file=sys.stderr, flush=True)


def apply_fp4_group_mm_patch():
    global _PATCHED
    if _PATCHED:
        return
    if not torch.cuda.is_available():
        return
    cap = torch.cuda.get_device_capability()
    if cap[0] < 12:
        return
    try:
        import sgl_kernel

        def patched(a_fp4, b_fp4, a_blockscale, b_blockscale, alphas,
                    out_dtype, device, params):
            m_topk = a_fp4.shape[0]
            n = params['problem_sizes'][0, 1].item()
            output = torch.empty((m_topk, n), device=device, dtype=out_dtype)
            _fallback(
                output, a_fp4, b_fp4, a_blockscale, b_blockscale,
                alphas, params['ab_strides'], params['c_strides'],
                params['problem_sizes'], params['expert_offsets'],
                params.get('blockscale_offsets', params.get('sf_offsets')),
            )
            return output

        sgl_kernel.cutlass_fp4_group_mm = patched
        _PATCHED = True
        print('[fp4v4] SM120 FP4 group MM patched', file=sys.stderr, flush=True)
    except Exception as e:
        print(f'[fp4v4] Patch failed: {e}', file=sys.stderr, flush=True)

apply_fp4_group_mm_patch()
