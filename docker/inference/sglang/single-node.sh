#!/bin/bash

export PYTHONPATH="$(pwd):$PYTHONPATH"

python3 /etc/csghub/entry.py

# Version gate: SGLang threshold 0.4.4
ENGINE_VER_OK=false
if [[ "${ENGINE_VERSION:-}" =~ ^[^0-9]*([0-9]+)\.([0-9]+)\.([0-9]+) ]]; then
    ENGINE_MAJOR=${BASH_REMATCH[1]}; ENGINE_MINOR=${BASH_REMATCH[2]}; ENGINE_PATCH=${BASH_REMATCH[3]}
    if (( ENGINE_MAJOR > 0 )) || \
       { (( ENGINE_MAJOR == 0 )) && (( ENGINE_MINOR > 4 )); } || \
       { (( ENGINE_MAJOR == 0 )) && (( ENGINE_MINOR == 4 )) && (( ENGINE_PATCH >= 4 )); }; then
        ENGINE_VER_OK=true
    fi
fi

if [ -z "$GPU_NUM" ]; then
    GPU_NUM=1
fi
MEM_FRACTION_STATIC=0.8
ENGINE_ARGS="$ENGINE_ARGS --trust-remote-code --enable-mixed-chunk --host 0.0.0.0 --port 8000 --model-path $REPO_ID"
# torch.compile runs compile/autotune work inside the decode verify CUDA graph
# capture of speculative decoding and crashes the server (exit 137). Only
# auto-enable it for deployments without speculative decoding; an explicit
# --enable-torch-compile from the user is still honored.
if [[ $ENGINE_ARGS == *"--speculative-algorithm"* ]] && [[ $ENGINE_ARGS == *"--enable-torch-compile"* ]]; then
    echo "WARN: --enable-torch-compile with speculative decoding can crash during CUDA graph capture"
fi
if $ENGINE_VER_OK && [[ ! $ENGINE_ARGS == *"--enable-torch-compile"* ]] && [[ ! $ENGINE_ARGS == *"--speculative-algorithm"* ]]; then
    ENGINE_ARGS="$ENGINE_ARGS --enable-torch-compile --torch-compile-max-bs 16"
fi
if [[ ! $ENGINE_ARGS == *"--tensor-parallel-size"* ]]; then
    ENGINE_ARGS="$ENGINE_ARGS --tensor-parallel-size $GPU_NUM"
fi
if [[ ! $ENGINE_ARGS == *"--mem-fraction-static"* ]]; then
    ENGINE_ARGS="$ENGINE_ARGS --mem-fraction-static $MEM_FRACTION_STATIC"
fi
tokenizer_config="/workspace/$REPO_ID/tokenizer_config.json"
if ! grep -q "chat_template" "$tokenizer_config"; then
    if [ -f "/workspace/$REPO_ID/chat_template.jinja" ]; then
        ENGINE_ARGS="$ENGINE_ARGS --chat-template /workspace/$REPO_ID/chat_template.jinja"
    else
        ENGINE_ARGS="$ENGINE_ARGS --chat-template /etc/csghub/chat_template.jinja"
    fi
fi
echo "start running with args: $ENGINE_ARGS"
python3 -m sglang.launch_server $ENGINE_ARGS
