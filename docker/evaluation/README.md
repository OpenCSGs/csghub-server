# CSGHUB Nginx Images Building

## Login Container Registry

```bash
OPENCSG_ACR="opencsg-registry.cn-beijing.cr.aliyuncs.com"
OPENCSG_ACR_USERNAME=""
OPENCSG_ACR_PASSWORD=""
echo "$OPENCSG_ACR_PASSWORD" | docker login $OPENCSG_ACR -u $OPENCSG_ACR_USERNAME --password-stdin
```

## Build Multi-Platform Images

```bash
#opencsg-registry.cn-beijing.cr.aliyuncs.com/public/opencompass:0.4.2
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
export IMAGE_TAG=0.4.2
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/public/opencompass:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/public/opencompass:latest \
  -f Dockerfile.opencompass \
  --push .
#opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/evalscope:1.11.1-cu124
export IMAGE_TAG=1.11.1-cu124
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:latest \
  -f Dockerfile.evalscope-gpu \
  --push .
#opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/evalscope:1.11.1-cpu
export IMAGE_TAG=1.11.1-cpu
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:latest \
  -f Dockerfile.evalscope-cpu \
  --push .
#opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/evalscope-amd:1.11.1-rocm7.2.2
export IMAGE_TAG=1.11.1-rocm7.2.2
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/evalscope-amd:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/opencsghq/evalscope-amd:latest \
  -f Dockerfile.evalscope-amd \
  --push .

#opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/evalscope:1.11.1-npu-310p
# base image: ascendai/cann:9.0.1-310p-ubuntu22.04-py3.11-devel (Ascend 310P only,
# the 910b CANN base does not run on 310P hardware)
# local/npu-smi and local/driver must come from an amd64 310P node (driver 26.1.1)
# the image forces fp16 + eager attention (310P has no bf16 and its SDPA path fails)
# and sets EVALSCOPE_NPU_NO_JIT=1: the per-input-shape op graph build otherwise
# costs tens of minutes on the first evaluation sample
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
export IMAGE_TAG=1.11.1-npu-310p
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:${IMAGE_TAG} \
  -f Dockerfile.evalscope-npu-310p \
  --push .
# do not tag the npu build as latest: latest is used by the CPU/GPU variants and a
# single-arch npu image would break pulls on other hardware

#opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/evalscope:1.11.1-metax
# base image: cr.metax-tech.com/public-library/maca-pytorch:3.9.0.12-torch2.10-py312-ubuntu24.04-amd64
# MetaX (MACA) accelerators such as the MetaX C600-A. EvalScope reuses the MetaX
# torch build from the base image; installing torch from PyPI would hide MACA
# devices, so the Dockerfile must keep the base torch in place.
# cr.metax-tech.com requires a login. When that registry is not reachable, point
# MACA_BASE at a byte-identical mirror, e.g.
# --build-arg MACA_BASE=harbor.isuanova.com/mirrors/cr.metax-tech.com/public-library/maca-pytorch:3.9.0.12-torch2.10-py312-ubuntu24.04-amd64
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
export IMAGE_TAG=1.11.1-metax
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/evalscope:${IMAGE_TAG} \
  -f Dockerfile.evalscope-metax \
  --push .
# do not tag the metax build as latest: latest is used by the CPU/GPU variants and a
# single-arch metax image would break pulls on other hardware

# opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/security-eval:0.1.0
export IMAGE_TAG=0.1.0
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/security-eval:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/opencsghq/security-eval:latest \
  -f Dockerfile.security-eval \
  --push .

# opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/claw-eval:1.0.0
export IMAGE_TAG=1.0.0
docker build \
  --build-arg HTTP_PROXY="http://host.docker.internal:7890" \
  --build-arg HTTPS_PROXY="http://host.docker.internal:7890" \
  --build-arg CLAW_EVAL_REPO="https://github.com/claw-eval/claw-eval.git" \
  --build-arg CLAW_EVAL_REF="main" \
  -t ${OPENCSG_ACR}/opencsghq/claw-eval:${IMAGE_TAG} \
  -t ${OPENCSG_ACR}/opencsghq/claw-eval:latest \
  -f Dockerfile.claw-eval \
  .
```

_The above command will create `linux/amd64` and `linux/arm64` images with the tags `${IMAGE_TAG}` and `latest` at the same time._

## Test the opencompass Image

```bash
docker run \
  -e ACCESS_TOKEN=xxxx  \
  -e MODEL_ID="OpenCSG/csg-wukong-1B" \
  -e DATASET_IDS="xzgan/hellaswag" \
  -e HF_ENDPOINT=https://hub.opencsg.com \
  -e ASCEND_VISIBLE_DEVICES=7 \
  -e S3_ACCESS_ID="xxxx" \
  -e S3_ACCESS_SECRET="xxxx" \
  -e S3_BUCKET="xxxxx" \
  -e S3_ENDPOINT="xxxxx" \
  -e S3_SSL_ENABLED="true" \
  ${OPENCSG_ACR}/public/opencompass:${IMAGE_TAG}
```

## inference image name, version and cuda version

| Latest Image          | Version | CUDA Version |
| --------------------- | ------- | ------------ |
| opencompass           | 0.4.2   | 12.1         |
| claw-eval             | 1.0.0   | N/A (CPU)    |
| security-eval         | 0.1.0   | N/A (CPU)    |

## Test the claw-eval Image

Task selection is controlled via `CLAW_EVAL_TASKS`:

| Value | Description |
| ----- | ----------- |
| `all` | Run all 300 tasks (not recommended on current platform) |
| `normal` | **Recommended.** Run the 119 platform-runnable tasks (also temporarily excludes OfficeQA tasks T076-T085) |
| `general` | Run tasks tagged `general` |
| `multimodal` | Run tasks tagged `multimodal` |
| `multi_turn` | Run tasks tagged `multi_turn` |
| `1-9` | Run tasks in numeric ID range |
| `T009` | Filter match by task id/name |
| `T001-T002,T005-T006` | Run multiple task IDs/ranges (ASCII hyphen, en dash, and em dash are supported) |

If `CLAW_EVAL_JUDGE_MODEL` / API `judge_model` is not set, the container defaults to `qwen3.7-max`. Judge traffic uses platform AIGateway credentials injected as `CLAW_EVAL_JUDGE_BASE_URL` and `CLAW_EVAL_JUDGE_API_KEY` (not user-provided). Set `CLAW_EVAL_NO_JUDGE=true` only when you explicitly want to skip grading.

Example:

```bash
export IMAGE_TAG=1.0.0
docker run --rm \
  -e S3_ACCESS_ID="xxxx" \
  -e S3_ACCESS_SECRET="xxxx" \
  -e S3_BUCKET="opencsg-public-resource" \
  -e S3_ENDPOINT="oss-cn-beijing.aliyuncs.com" \
  -e S3_SSL_ENABLED="true" \
  -e CLAW_EVAL_MODEL="glm-5.1" \
  -e CLAW_EVAL_BASE_URL="http://host.docker.internal:11435/v1" \
  -e CLAW_EVAL_API_KEY="sk-local-test" \
  -e CLAW_EVAL_TASKS="1-9" \
  ${OPENCSG_ACR}/opencsghq/claw-eval:${IMAGE_TAG}
```

After the job finishes, `batch_summary.json` and `batch_results.json` under `traces/<model>_<timestamp>/` are uploaded to OSS.
