#!/bin/bash

# Resolve LLaMA-Factory paths dynamically in isolated mode (immune to /workspace shadowing):
# GPU/AMD images clone to /app, while NPU/DCU images clone to /etc/csghub/LLaMA-Factory.
LF_PKG_DIR=$(cd / && python3 -I -c 'import os, llamafactory; p = os.path.dirname(os.path.realpath(llamafactory.__file__)); print(p) if os.path.isfile(os.path.join(p, "webui/components/top.py")) and os.path.isfile(os.path.join(p, "model/loader.py")) else None' 2>/dev/null)
if [ -z "$LF_PKG_DIR" ]; then
    for d in /app/src/llamafactory /etc/csghub/LLaMA-Factory/src/llamafactory; do
        [ -f "$d/webui/components/top.py" ] && [ -f "$d/model/loader.py" ] && LF_PKG_DIR="$d" && break
    done
fi
LF_REPO_DIR=""
for d in "${LF_PKG_DIR:+$(dirname "$(dirname "$LF_PKG_DIR")")}" /app /etc/csghub/LLaMA-Factory; do
    [ -n "$d" ] && [ -f "$d/data/dataset_info.json" ] && LF_REPO_DIR="$d" && break
done

if [ "x${REPO_ID}" != "x" ] && [ -n "$LF_PKG_DIR" ]; then
    # Try to find model_name from constants.py based on REPO_ID (DownloadSource.DEFAULT path)
    # If found, use it; otherwise fallback to extracting from REPO_ID
    if [ -f "${LF_PKG_DIR}/extras/constants.py" ]; then
        MODEL_NAME=$(cd / && python3 -I /etc/csghub/get_model_name.py "${REPO_ID}" "${LF_PKG_DIR}/extras/constants.py" 2>/dev/null)
    fi
    # Fallback if Python script fails or returns empty
    if [ -z "${MODEL_NAME}" ]; then
        MODEL_NAME=$(echo "$REPO_ID" | cut -d'/' -f2)
    fi

    sed -i "s#model_name = gr.Dropdown(choices=available_models, value=None, scale=2)#model_name = gr.Dropdown(choices=available_models,value=\"${MODEL_NAME}\", interactive=False, scale=2)#" "${LF_PKG_DIR}/webui/components/top.py"
    sed -i "s#model_path = gr.Textbox(scale=2)#model_path = gr.Textbox(value=\"${REPO_ID}\",scale=2)#" "${LF_PKG_DIR}/webui/components/top.py"
    sed -i "s#Hugging Face hub#CSGHub#g" "${LF_PKG_DIR}/webui/locales.py"
    sed -i "s#Hugging Face Hub#CSGHub#g" "${LF_PKG_DIR}/webui/locales.py"
    sed -i "s#HF Hub#CSGHub#g" "${LF_PKG_DIR}/webui/locales.py"
fi
copy_if_missing() {
    local src="$1" dst="$2" required="$3"
    [ -d "$dst" ] && return 0
    [ -d "$src" ] || { echo "[csghub][warn] source dir ${src} not found, skip copy to ${dst}" >&2; return 1; }
    local tmp_dir
    tmp_dir=$(mktemp -d /workspace/.csghub_tmp.XXXXXX) || return 1
    if cp -rf "$src" "$tmp_dir/item" && { [ -z "$required" ] || [ -f "$tmp_dir/item/$required" ]; }; then
        if mv -T "$tmp_dir/item" "$dst" 2>/dev/null || [ -d "$dst" ]; then
            rm -rf "$tmp_dir"
            return 0
        fi
    fi
    rm -rf "$tmp_dir"
    return 1
}

if [ -n "$LF_REPO_DIR" ]; then
    init_ok=0
    copy_if_missing "${LF_REPO_DIR}/data" /workspace/data "dataset_info.json" || init_ok=1
    copy_if_missing "${LF_REPO_DIR}/examples" /workspace/examples "" || init_ok=1
    if [ ! -f "/workspace/.csghub_init" ] && [ "$init_ok" -eq 0 ]; then
        touch /workspace/.csghub_init
    fi
else
    echo "[csghub][warn] LLaMA-Factory data/dataset_info.json not found, skip workspace init" >&2
fi

# fix revision if REVISION is not empty
if [ "x${REVISION}" != "x" ] && [ -n "$LF_PKG_DIR" ]; then
    (cd / && python3 -I - "${LF_PKG_DIR}/model/loader.py" "$REVISION") <<'PY' || echo "[csghub][warn] failed to patch REVISION in ${LF_PKG_DIR}/model/loader.py" >&2
import io, pathlib, sys, tokenize
p = pathlib.Path(sys.argv[1])
rev_lit = repr(sys.argv[2])
text = p.read_text(encoding="utf-8")
lines = text.splitlines(keepends=True)
offsets = [0]
for ln in lines:
    offsets.append(offsets[-1] + len(ln))
toks = list(tokenize.generate_tokens(io.StringIO(text).readline))
spans = []
for i in range(len(toks) - 2):
    a, b, c = toks[i], toks[i + 1], toks[i + 2]
    if (i == 0 or not (toks[i - 1].type == tokenize.OP and toks[i - 1].string == ".")) and a.type == tokenize.NAME and a.string == "model_args" and b.type == tokenize.OP and b.string == "." and c.type == tokenize.NAME and c.string == "model_revision":
        spans.append((offsets[a.start[0] - 1] + a.start[1], offsets[c.end[0] - 1] + c.end[1]))
if spans:
    for s, e in reversed(spans):
        text = text[:s] + rev_lit + text[e:]
    p.write_text(text, encoding="utf-8")
elif not any(t.type == tokenize.STRING and t.string == rev_lit for t in toks):
    sys.exit(1)
PY
fi
#fix upload issue
# huggingface_hub lives in different places depending on the base image:
# /usr/local/lib/python3.11/dist-packages in the GPU image, the venv's
# /opt/venv/lib/python3.11/site-packages in the AMD image. A hardcoded path makes the sed a
# no-op on AMD (start.sh has no set -e), so resolve the path from the actual import.
HUB_API=$(cd / && python3 -I -c 'import os, huggingface_hub; print(os.path.join(os.path.dirname(huggingface_hub.__file__), "hf_api.py"))' 2>/dev/null)
if [ -n "$HUB_API" ] && [ -f "$HUB_API" ]; then
    sed -i "s|and repo_type != constants.REPO_TYPE_MODEL||g" "$HUB_API"
else
    echo "[csghub][warn] huggingface_hub/hf_api.py not found, skip upload fix" >&2
fi

patch_literal() {
    local file="$1" old="$2" new="$3"
    [ -f "$file" ] || { echo "[csghub][warn] ${file} not found, skip patch" >&2; return 1; }
    (cd / && python3 -I - "$file" "$old" "$new") <<'PY' || echo "[csghub][warn] failed to patch ${file}" >&2
import pathlib, sys
p = pathlib.Path(sys.argv[1])
old, new = sys.argv[2], sys.argv[3]
text = p.read_text(encoding="utf-8")
old_count, new_count = text.count(old), text.count(new)
if new_count == 1 and old_count == 0:
    sys.exit(0)
if old_count != 1 or new_count != 0:
    sys.exit(1)
p.write_text(text.replace(old, new, 1), encoding="utf-8")
PY
}

# Isolate per-instance WebUI cache from the shared user PVC (/workspace) so
# user_config.yaml from another model cannot override this instance's REPO_ID/REVISION.
if [ -n "$LF_PKG_DIR" ]; then
    patch_literal "${LF_PKG_DIR}/webui/common.py" \
        'DEFAULT_CACHE_DIR = "llamaboard_cache"' \
        'DEFAULT_CACHE_DIR = "/tmp/llamaboard_cache"'
fi

export GRADIO_ROOT_PATH="${CONTEXT_PATH}/proxy/7860"
ascend_env=/usr/local/Ascend/ascend-toolkit/set_env.sh
if [ -f "$ascend_env" ]; then
    # On Ascend NPUs without native bf16 support (e.g. 310P), default WebUI compute_type
    # to fp16 and avoid loading bfloat16 checkpoints via torch_dtype="auto".
    if [ -n "$LF_PKG_DIR" ]; then
        NPU_NO_BF16_EXPR='(__import__("transformers.utils", fromlist=["is_torch_npu_available"]).is_torch_npu_available() and not getattr(__import__("llamafactory.extras.misc", fromlist=["_is_bf16_available"]), "_is_bf16_available", True))'
        patch_literal "${LF_PKG_DIR}/webui/components/train.py" \
            'compute_type = gr.Dropdown(choices=["bf16", "fp16", "fp32", "pure_bf16"], value="bf16")' \
            "compute_type = gr.Dropdown(choices=[\"bf16\", \"fp16\", \"fp32\", \"pure_bf16\"], value=(\"fp16\" if ${NPU_NO_BF16_EXPR} else \"bf16\"))"
        patch_literal "${LF_PKG_DIR}/model/loader.py" \
            'init_kwargs["torch_dtype"] = "auto"' \
            "init_kwargs[\"torch_dtype\"] = (model_args.compute_dtype or torch.float16) if ${NPU_NO_BF16_EXPR} else \"auto\""
    fi
    source $ascend_env
    ASCEND_VISIBLE_DEVICES=0 llamafactory-cli webui
else
    CUDA_VISIBLE_DEVICES=0 llamafactory-cli webui
fi
