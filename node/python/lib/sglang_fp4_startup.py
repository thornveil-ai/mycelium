# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Auto-loaded by PYTHONSTARTUP to patch SM120 FP4 group GEMM
import sys
sys.path.insert(0, '/opt/rigrun/lib')
try:
    import fp4_group_mm_sm120_fix
except Exception as e:
    print(f'[sglang_startup] FP4 patch failed: {e}')
