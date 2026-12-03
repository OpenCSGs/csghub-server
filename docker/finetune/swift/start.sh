#!/usr/bin/env bash

set -u

REPO_ID="${REPO_ID:-Qwen/Qwen2.5-7B-Instruct}"
REVISION="${REVISION:-main}"
CONTEXT_PATH="${CONTEXT_PATH:-}"
MODEL_NAME="${REPO_ID##*/}"
MODEL_NAME="${MODEL_NAME%%:*}"

touch /workspace/.csghub_init

swift_path="$(python -c 'import pathlib, swift; print(pathlib.Path(swift.__file__).resolve().parent)')"
if [ ! -d "$swift_path" ]; then
    echo "Unable to locate the ms-swift package directory: $swift_path" >&2
    exit 1
fi

model_template="$(python /etc/csghub/get_model_info_clean.py "$MODEL_NAME")"
echo "$model_template"
IFS=',' read -r model_type template_type _ <<< "$model_template"

export REPO_ID REVISION model_type template_type swift_path
python - <<'PY' || exit 1
import os
import re
import sys
from pathlib import Path

swift_path = Path(os.environ["swift_path"])
repo_id = os.environ["REPO_ID"]
revision = os.environ["REVISION"]
model_type = os.environ["model_type"]
template_type = os.environ["template_type"]

warns = []
errors = []


# Form 1: plain string replacement anchored on `old`. Do not test `new in content` first:
# `new` (e.g. the default repo id) may also appear elsewhere in the file, which would make
# an unpatched file look already patched.
# Returns (content, ok); `ok` feeds the "nothing matched" check.
def patch_str(content, old, new, label, hard=False):
    if old in content:
        return content.replace(old, new), True
    if new in content:
        return content, True  # already patched, treat as success (idempotent)
    (errors if hard else warns).append(f"{label}: target string not found")
    return content, False


# Form 2: regex replacement. `value='...'` is optional in the pattern, so re-running is
# idempotent; use subn's count to decide whether anything matched, not the presence of `new`.
def patch_re(content, pattern, new, label):
    new_content, n = re.subn(pattern, new, content)
    if n > 0:
        return new_content, True
    if new in content:
        return content, True  # already patched
    warns.append(f"{label}: pattern not matched")
    return content, False


ui_paths = [
    swift_path / "ui/llm_train/model.py",
    swift_path / "ui/llm_infer/model.py",
    swift_path / "ui/llm_export/model.py",
    swift_path / "ui/llm_eval/model.py",
]

# All four files missing can only mean upstream restructured the UI dir; the whole
# injection mechanism is gone, so fail hard.
missing = [p for p in ui_paths if not p.is_file()]
if len(missing) == len(ui_paths):
    errors.append("ui/llm_*/model.py: all 4 files missing, upstream may have restructured the UI dir")
else:
    for ui_path in missing:
        warns.append(f"{ui_path.relative_to(swift_path)}: file missing, skip default value injection")

for ui_path in ui_paths:
    if not ui_path.is_file():
        continue
    name = str(ui_path.relative_to(swift_path))
    content = ui_path.read_text()
    ok = attempted = 0

    content, hit = patch_str(content, "Qwen/Qwen2.5-7B-Instruct", repo_id, f"{name}: default model name")
    ok += hit
    attempted += 1

    # Keep the original empty-value guard: get_model_info_clean.py prints ,,no for unknown
    # models, so both patterns are empty and must be skipped.
    if model_type:
        content, hit = patch_re(
            content,
            r"elem_id='model_type'(?:,\s*value='[^']*')?",
            f"elem_id='model_type', value='{model_type}'",
            f"{name}: model_type",
        )
        ok += hit
        attempted += 1
    if template_type:
        content, hit = patch_re(
            content,
            r"elem_id='template'(?:,\s*value='[^']*')?",
            f"elem_id='template', value='{template_type}'",
            f"{name}: template",
        )
        ok += hit
        attempted += 1

    # Every attempted target missed, and at least 2 were attempted: the injection
    # mechanism is broken. Missing only the default model name / only elem_id is a soft
    # degradation (the user can still pick or type a value), so do not kill the UI for that.
    if ok == 0:
        if attempted >= 2:
            errors.append(f"{name}: none of {attempted} targets matched")
        else:
            warns.append(f"{name}: only the default model name was attempted and it missed (model may be absent from meta)")

    ui_path.write_text(content)

infer_ui_path = swift_path / "ui/llm_infer/llm_infer.py"
if infer_ui_path.is_file():
    content = infer_ui_path.read_text()
    content, _ = patch_str(
        content,
        "gr.Textbox(elem_id='port', lines=1, value='8000', scale=4)",
        "gr.Textbox(elem_id='port', lines=1, value='9000', scale=4)",
        "ui/llm_infer/llm_infer.py: default port",
    )
    infer_ui_path.write_text(content)
else:
    warns.append("ui/llm_infer/llm_infer.py: file missing, skip port injection")

hub_utils_path = swift_path / "utils/hub_utils.py"
if hub_utils_path.is_file():
    content = hub_utils_path.read_text()
    content, _ = patch_str(
        content,
        "hub.download_model(model_id_or_path, revision, ignore_patterns",
        "hub.download_model(model_id_or_path, revision or os.getenv('REVISION'), ignore_patterns",
        "utils/hub_utils.py: REVISION injection",
        # A miss silently downloads the wrong revision when REVISION != main, and the user
        # cannot recover from it, so this one must fail hard.
        hard=revision != "main",
    )
    hub_utils_path.write_text(content)
else:
    (errors if revision != "main" else warns).append(
        "utils/hub_utils.py: file missing, cannot inject REVISION"
    )

for w in warns:
    print(f"[csghub][warn] {w}", file=sys.stderr)
if errors:
    print("[csghub][error] ms-swift patch failed:", *errors, sep="\n  ", file=sys.stderr)
    sys.exit(1)
PY

export GRADIO_ROOT_PATH="${CONTEXT_PATH}/proxy/7860"
export USE_HF=1
export SWIFT_UI_LANG=en

ascend_env=/usr/local/Ascend/ascend-toolkit/set_env.sh
if [ -f "$ascend_env" ]; then
    # shellcheck disable=SC1090
    source "$ascend_env"
fi

exec swift web-ui

