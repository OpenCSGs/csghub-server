#!/bin/bash
set -euo pipefail

# Check before entry.py: entry.py indexes os.environ and would exit with a
# KeyError traceback instead of this message.
if [ -z "${REPO_ID:-}" ]; then
    echo "REPO_ID is required (namespace/name), got empty" >&2
    exit 1
fi

python /etc/csghub/entry.py

PORT="${PORT:-${port:-8000}}"
DEVICE="${EASYOCR_DEVICE:-${DEVICE:-cuda}}"

exec python /etc/csghub/server.py \
    --host 0.0.0.0 \
    --port "${PORT}" \
    --device "${DEVICE}" \
    --model-path "/workspace/${REPO_ID}" \
    ${ENGINE_ARGS:-}
