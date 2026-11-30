#!/bin/bash

export PYTHONPATH="$(pwd):$PYTHONPATH"

python3 /etc/csghub/entry.py

ENGINE_ARGS="$ENGINE_ARGS --trust-remote-code --host 0.0.0.0 --port 8000 --model-path $REPO_ID --node-rank $LWS_WORKER_INDEX --nnodes $LWS_GROUP_SIZE --tp $TOTAL_GPU --dist-init-addr $LWS_LEADER_ADDRESS:5000"
# Same guard as single-node.sh: do not auto-enable torch.compile together with
# speculative decoding, which crashes during decode verify CUDA graph capture.
if [[ $ENGINE_ARGS == *"--speculative-algorithm"* ]] && [[ $ENGINE_ARGS == *"--enable-torch-compile"* ]]; then
    echo "WARN: --enable-torch-compile with speculative decoding can crash during CUDA graph capture"
fi
if [[ ! $ENGINE_ARGS == *"--enable-torch-compile"* ]] && [[ ! $ENGINE_ARGS == *"--speculative-algorithm"* ]]; then
    ENGINE_ARGS="$ENGINE_ARGS --enable-torch-compile --torch-compile-max-bs 16"
fi
MEM_FRACTION_STATIC=0.8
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
