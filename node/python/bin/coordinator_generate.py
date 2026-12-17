# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Coordinator-side generation: real Gemma-4 text from the distributed mesh.

Loads the Gemma-4 multimodal checkpoint via HF transformers with the
expert MLPs replaced by MeshExperts (calls mesh workers per-token,
per-expert). Runs greedy or temperature sampling and prints tokens.

Usage:
    coordinator_generate.py \\
        --model-path /opt/models/vllm-gemma4 \\
        --worker http://127.0.0.1:7001 \\
        --worker http://127.0.0.1:7002 \\
        ... (one --worker per mesh node) \\
        --prompt "The mission tonight is" \\
        --max-new-tokens 24
"""
from __future__ import annotations

import argparse
import sys
import time
from pathlib import Path

import torch

# Importable lib path
_HERE = Path(__file__).resolve().parent
_LIB = _HERE.parent / "lib"
if str(_LIB) not in sys.path:
    sys.path.insert(0, str(_LIB))

# Patch experts BEFORE importing transformers Gemma4 model.
from gemma4_coordinator import (  # noqa: E402
    MeshRouter,
    install_mesh_experts,
    _patch_no_op_experts,
)
_patch_no_op_experts()

from transformers import (  # noqa: E402
    AutoTokenizer,
    Gemma4ForConditionalGeneration,
)


def parse_args():
    p = argparse.ArgumentParser(description="Mycelium Gemma-4 coordinator generate")
    p.add_argument("--model-path", required=True)
    p.add_argument("--worker", action="append", required=True,
                   help="Mesh worker URL (repeatable)")
    p.add_argument("--prompt", default="Hello, world. The mission today is")
    p.add_argument("--chat", action="store_true",
                   help="Wrap prompt in Gemma chat template (recommended for "
                        "instruct-tuned ckpts).")
    p.add_argument("--max-new-tokens", type=int, default=16)
    p.add_argument("--device", default="cuda:0")
    p.add_argument("--dtype", choices=["bfloat16", "float16"], default="bfloat16")
    p.add_argument("--no-mesh", action="store_true",
                   help="Skip MeshExperts install (run with no-op experts; "
                        "useful baseline -- shows dense-MLP-only output)")
    p.add_argument("--temperature", type=float, default=0.0,
                   help="0 = greedy")
    p.add_argument("--top-k", type=int, default=50)
    p.add_argument("--top-p", type=float, default=0.95)
    return p.parse_args()


def main() -> int:
    args = parse_args()
    dtype = getattr(torch, args.dtype)

    print(f"[coord] loading tokenizer", flush=True)
    tok = AutoTokenizer.from_pretrained(args.model_path, trust_remote_code=True)

    print(f"[coord] loading model ({args.dtype}) on {args.device}", flush=True)
    t0 = time.perf_counter()
    model = Gemma4ForConditionalGeneration.from_pretrained(
        args.model_path,
        dtype=dtype,
        device_map=args.device,
        trust_remote_code=True,
    )
    model.eval()
    torch.cuda.synchronize()
    print(f"[coord] loaded in {time.perf_counter()-t0:.1f}s "
          f"(VRAM={torch.cuda.memory_allocated()/1e9:.2f} GB)", flush=True)

    if args.no_mesh:
        print(f"[coord] --no-mesh: experts return zeros (dense-only baseline)",
              flush=True)
    else:
        print(f"[coord] discovering {len(args.worker)} mesh workers ...",
              flush=True)
        router = MeshRouter(args.worker)
        print(f"[coord] mesh registry: {len(router)} (layer,expert) slots",
              flush=True)
        swapped, skipped = install_mesh_experts(model, router, dtype=dtype)
        print(f"[coord] installed MeshExperts on {swapped} decoder layers "
              f"(skipped {skipped} non-MoE)", flush=True)

    # Tokenize prompt with explicit attention mask. Gemma 4 has eos==pad
    # which makes HF unable to infer the mask; passing it explicitly
    # avoids "attention mask not set" warnings and the silent corruption
    # that follows when generation extends past the prompt.
    if args.chat:
        # Gemma instruct chat format: <bos><start_of_turn>user\n...<end_of_turn>\n<start_of_turn>model\n
        messages = [{"role": "user", "content": args.prompt}]
        chat_out = tok.apply_chat_template(
            messages, return_tensors="pt", add_generation_prompt=True,
        )
        # apply_chat_template can return either a Tensor (older transformers)
        # or a BatchEncoding (newer transformers, like 5.6.1).
        if hasattr(chat_out, "input_ids"):
            input_ids = chat_out.input_ids.to(args.device)
        else:
            input_ids = chat_out.to(args.device)
        attention_mask = torch.ones_like(input_ids)
    else:
        enc = tok(args.prompt, return_tensors="pt", padding=False).to(args.device)
        input_ids = enc.input_ids
        attention_mask = enc.get("attention_mask")
        if attention_mask is None:
            attention_mask = torch.ones_like(input_ids)
    print(f"[coord] prompt: {args.prompt!r}", flush=True)
    print(f"[coord] prompt tokens: {input_ids.shape[1]}", flush=True)
    print(f"[coord] generating max_new_tokens={args.max_new_tokens} ...",
          flush=True)
    print()

    # Build the full EOS stop-list. Gemma 4's chat template uses <turn|>
    # (id 106) as the end-of-turn marker, NOT <end_of_turn> -- naming
    # caught us out the first time. Also add <|channel>/<channel|>
    # (100/101) so a model that wants to start a new channel after its
    # response stops cleanly. The canonical <eos> (id 1) stays as the
    # primary stop, with the chat-turn markers as additional stops.
    eos_ids = []
    base_eos = tok.eos_token_id
    if isinstance(base_eos, list):
        eos_ids.extend(base_eos)
    elif base_eos is not None:
        eos_ids.append(base_eos)
    for tok_str in ("<turn|>", "<|channel>", "<channel|>"):
        tid = tok.convert_tokens_to_ids(tok_str)
        if tid is not None and tid != tok.unk_token_id and tid not in eos_ids:
            eos_ids.append(tid)
    print(f"[coord] eos token ids: {eos_ids}", flush=True)

    # Generate token by token. Use HF generate for speed but with
    # min/max overrides so we get the live stream.
    do_sample = args.temperature > 0
    gen_kwargs = dict(
        attention_mask=attention_mask,
        max_new_tokens=args.max_new_tokens,
        do_sample=do_sample,
        pad_token_id=eos_ids[0],
        eos_token_id=eos_ids,
    )
    if do_sample:
        gen_kwargs["temperature"] = args.temperature
        gen_kwargs["top_k"] = args.top_k
        gen_kwargs["top_p"] = args.top_p

    t0 = time.perf_counter()
    with torch.no_grad():
        out_ids = model.generate(input_ids, **gen_kwargs)
    elapsed = time.perf_counter() - t0
    new_ids = out_ids[0, input_ids.shape[1]:].tolist()
    # skip_special_tokens drops the chat-turn control markers from the
    # decoded string so the operator sees clean prose, not raw template tokens.
    new_text = tok.decode(new_ids, skip_special_tokens=True)

    print(f"=== generated ({len(new_ids)} tok in {elapsed:.1f}s, "
          f"{len(new_ids)/elapsed:.2f} tok/s) ===")
    print(args.prompt + new_text)
    print()
    print("=== mesh expert stats ===")
    if not args.no_mesh:
        # Walk back into the model and pull MeshExperts counters.
        text_model = model.model.language_model
        total_calls = 0
        total_failures = 0
        total_subs = 0
        for layer in text_model.layers:
            mx = getattr(layer, "experts", None)
            if mx is None or not hasattr(mx, "_calls"):
                continue
            total_calls += mx._calls
            total_failures += mx._failures
            total_subs += mx._substitutions
        print(f"total expert calls:    {total_calls}")
        print(f"total failures:        {total_failures}")
        print(f"total substitutions:   {total_subs}")
        if total_calls + total_failures > 0:
            success = 100.0 * total_calls / (total_calls + total_failures)
            print(f"success rate:          {success:.1f}%")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
