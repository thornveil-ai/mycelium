@echo off
REM Mycelium Mesh Node launcher — pc-jeranaias Standard tier
REM Run via Task Scheduler:
REM   schtasks /create /tn MeshNode /tr "C:\Users\jesse\mycelium\start_meshnode.cmd" /sc once /st 23:59 /f
REM   schtasks /run /tn MeshNode

"C:\Users\jesse\mycelium\mesh-node.exe" ^
    -port 8092 ^
    -node-id standard-pcjeranaias ^
    -model gemma4-26b ^
    -quantization Q4_K_M ^
    -context 4096 ^
    -tps 29 ^
    -classification UNCLASS ^
    > "C:\Users\jesse\mycelium\meshnode.log" 2>&1
