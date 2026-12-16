#!/usr/bin/env python3
"""
Wrapper script for evalscope that registers custom datasets before running.
"""
from evalscope.cli.cli import run_cmd
import sys
import os

# Ascend 310P builds an op graph for every new input shape on first use, so the
# first evaluation sample can spend tens of minutes compiling. Disabling JIT
# compile keeps ops in eager mode and avoids that per-shape build. Only enabled
# by images that set EVALSCOPE_NPU_NO_JIT (the 310P eval image does).
if os.environ.get('EVALSCOPE_NPU_NO_JIT') == '1':
    try:
        import torch
        import torch_npu  # noqa: F401
        torch.npu.set_compile_mode(jit_compile=False)
        print("[INFO] NPU JIT compile disabled")
    except Exception as e:
        print(f"[WARNING] Failed to disable NPU JIT compile: {e}")

# Add custom datasets path to Python path
sys.path.insert(0, '/etc/csghub')

# Register custom datasets BEFORE importing evalscope
try:
    from custom_datasets import register_custom_datasets
    register_custom_datasets()
    print("[INFO] Custom datasets registered successfully")
except Exception as e:
    print(f"[WARNING] Failed to register custom datasets: {e}")
    import traceback
    traceback.print_exc()

# Now run evalscope CLI

if __name__ == '__main__':
    sys.exit(run_cmd())
