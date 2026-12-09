#!/bin/bash
set -euo pipefail

echo "Starting security evaluation for model ${SECURITY_EVAL_MODEL:-unknown}..."
python /etc/csghub/runner.py

summary_file=/workspace/output/security_summary.json
xlsx_file=/workspace/output/security_details.xlsx
for report in "${summary_file}" "${xlsx_file}"; do
    if [ ! -f "${report}" ]; then
        echo "Missing report file: ${report}"
        exit 1
    fi
done

# The workflow reads result[0] as the report URL and result[1] as the download
# URL, so the json summary is uploaded before the xlsx details.
echo "Uploading security evaluation reports..."
# Give every job its own object key so two jobs finishing in the same second
# cannot overwrite each other's reports.
if [ -n "${SECURITY_EVAL_JOB_ID:-}" ]; then
    export UPLOAD_FILE_PREFIX="${SECURITY_EVAL_JOB_ID}-"
fi
python /etc/csghub/upload_files.py upload "${summary_file},${xlsx_file}"
output=$(cat /tmp/output.txt)
echo "Security evaluation output: ${output}"
echo "finish security evaluation for ${SECURITY_EVAL_MODEL:-unknown}"
