#!/bin/bash

if [ "x${REPO_ID}" != "x" ]; then
    # Try to find model_name from constants.py based on REPO_ID (DownloadSource.DEFAULT path)
    # If found, use it; otherwise fallback to extracting from REPO_ID
    if [ -f "/app/src/llamafactory/extras/constants.py" ]; then
        MODEL_NAME=$(python3 /etc/csghub/get_model_name.py "${REPO_ID}" 2>/dev/null)
    fi
    # Fallback if Python script fails or returns empty
    if [ -z "${MODEL_NAME}" ]; then
        MODEL_NAME=$(echo "$REPO_ID" | cut -d'/' -f2)
    fi

    sed -i "s#model_name = gr.Dropdown(choices=available_models, value=None, scale=2)#model_name = gr.Dropdown(choices=available_models,value=\"${MODEL_NAME}\", interactive=False, scale=2)#" /app/src/llamafactory/webui/components/top.py
    sed -i "s#model_path = gr.Textbox(scale=2)#model_path = gr.Textbox(value=\"${REPO_ID}\",scale=2)#" /app/src/llamafactory/webui/components/top.py
    sed -i "s#Hugging Face hub#CSGHub#g" /app/src/llamafactory/webui/locales.py
    sed -i "s#Hugging Face Hub#CSGHub#g" /app/src/llamafactory/webui/locales.py
    sed -i "s#HF Hub#CSGHub#g" /app/src/llamafactory/webui/locales.py
fi
if [ ! -f "/workspace/.csghub_init" ]; then
    if [ ! -d "/workspace/data" ]; then
        cp -rf /app/data /workspace/data
    fi
    if [ ! -d "/workspace/examples" ]; then
        cp -rf /app/examples /workspace/examples
    fi
    touch /workspace/.csghub_init
fi 

# fix revision if REVISION is not empty
if [ "x${REVISION}" != "x" ]; then
    sed -i "s/model_args.model_revision/\"$REVISION\"/g" /app/src/llamafactory/model/loader.py
fi
#fix upload issue
# huggingface_hub lives in different places depending on the base image:
# /usr/local/lib/python3.11/dist-packages in the GPU image, the venv's
# /opt/venv/lib/python3.11/site-packages in the AMD image. A hardcoded path makes the sed a
# no-op on AMD (start.sh has no set -e), so resolve the path from the actual import.
HUB_API=$(python3 -c 'import os, huggingface_hub; print(os.path.join(os.path.dirname(huggingface_hub.__file__), "hf_api.py"))' 2>/dev/null)
if [ -n "$HUB_API" ] && [ -f "$HUB_API" ]; then
    sed -i "s|and repo_type != constants.REPO_TYPE_MODEL||g" "$HUB_API"
else
    echo "[csghub][warn] huggingface_hub/hf_api.py not found, skip upload fix" >&2
fi

export GRADIO_ROOT_PATH="${CONTEXT_PATH}/proxy/7860"
ascend_env=/usr/local/Ascend/ascend-toolkit/set_env.sh
if [ -f "$ascend_env" ]; then
    source $ascend_env
    ASCEND_VISIBLE_DEVICES=0 llamafactory-cli webui
else
    CUDA_VISIBLE_DEVICES=0 llamafactory-cli webui
fi

