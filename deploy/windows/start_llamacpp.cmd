@echo off
REM llama.cpp Vulkan launcher — pc-jeranaias Standard tier inference backend
REM Serves Gemma 4 26B Q4_K_M with EXPERT OFFLOAD to CPU.
REM
REM Hardware: AMD RX 9070 XT 16 GB
REM Result: 4.6 GB GPU dedicated VRAM, 29 tok/s
REM
REM Key flag: -ot "ffn_.*_exps\.weight=CPU"
REM This regex matches MoE expert FFN weights and pins them to CPU,
REM keeping only attention + shared layers on the GPU. The selective
REM offload preserves throughput while drastically reducing VRAM
REM (full GPU load would need ~15 GB).
REM
REM mmproj GGUF separate because llama.cpp gemma4 architecture loader
REM expects 1014 tensors total (658 LLM + 356 vision). Without --mmproj
REM flag pointing at vision GGUF, loader rejects 658-tensor text-only.

"C:\Users\jesse\llamacpp-vulkan\llama-server.exe" ^
    -m "C:\Users\jesse\gguf\gemma-4-26B-A4B-it-Q4_K_M.gguf" ^
    --mmproj "C:\Users\jesse\gguf\mmproj-f16.gguf" ^
    --host 0.0.0.0 ^
    --port 8080 ^
    --ctx-size 4096 ^
    --n-gpu-layers 99 ^
    -ot "ffn_.*_exps\.weight=CPU" ^
    --alias gemma4-26b ^
    > "C:\Users\jesse\llamacpp-vulkan\server.log" 2>&1
