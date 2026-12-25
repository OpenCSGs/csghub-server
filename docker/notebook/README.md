# CSGHub Notebook Images Building

## Login Container Registry

```bash
OPENCSG_ACR="opencsg-registry.cn-beijing.cr.aliyuncs.com"
OPENCSG_ACR_USERNAME=""
OPENCSG_ACR_PASSWORD=""
echo "$OPENCSG_ACR_PASSWORD" | docker login $OPENCSG_ACR -u $OPENCSG_ACR_USERNAME --password-stdin
```

## Build Multi-Platform Images

```bash
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
```

### PyTorch CPU

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-py311-torch2.3.1 \
  -f Dockerfile.pytorch-cpu \
  --push .
```

### PyTorch CPU (torch 2.15.0)

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-py311-torch2.15.0 \
  -f Dockerfile.pytorch-cpu \
  --push .
```

### PyTorch CUDA 11.8

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-24.04-cuda11.8-py313-torch2.7.1 \
  -f Dockerfile.pytorch-cu118 \
  --push .
```

### PyTorch CUDA 12

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-24.04-cuda12.8-py313-torch2.8.0 \
  -f Dockerfile.pytorch-cu12 \
  --push .
```

### PyTorch CUDA 12 (torch 2.11.0)

```bash
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-26.04-cuda12.8-py313-torch2.11.0 \
  -f Dockerfile.pytorch-cu12 \
  --push .
```

### PyTorch AMD ROCm

```bash
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:rocm7.1_ubuntu22.04_py3.11_pytorch_release_2.9.1 \
  -f Dockerfile.pytorch-amd \
  --push .
```

### PyTorch NPU (Ascend 310P)

```bash
# base image: ascendai/cann:9.0.1-310p-ubuntu22.04-py3.11-devel (Ascend 310P only,
# the 910b CANN base does not run on 310P hardware)
# local/npu-smi and local/driver must come from an amd64 310P node (npu driver
# 26.1.1; the 9.0.1 in the image tag and configs/notebook/notebook.json is the
# CANN version); they can also be copied from the pushed
# opencsghq/evalscope:1.11.1-npu-310p image. local/ is gitignored, do not commit it.
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p \
  -f Dockerfile.pytorch-npu-310p \
  --push .
# do not tag the npu build as latest: latest is used by the multi-arch CPU/GPU
# images and a single-arch npu image would break pulls on other hardware
```

### PyTorch MetaX (C600)

```bash
# base image: cr.metax-tech.com/public-library/maca-pytorch:3.9.0.12-torch2.10-py312-ubuntu24.04-amd64
# (the MetaX registry requires a login; a byte-identical copy is published at
# harbor.isuanova.com/mirrors/cr.metax-tech.com/public-library/maca-pytorch, pass
# it as --build-arg MACA_BASE=<mirror>@sha256:<digest> when cr.metax-tech.com is
# not reachable; the 3.9.0.12 copy is
# sha256:06f56238d89af54ba097dd1ec9a0994f9c5f4d409c7345e47aa0de5ac0cc81cd)
# the tag follows the vendor base tag; the runtime reports MACA 3.9.0.29 and
# torch 2.10.0+metax3.9.0.8
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-24.04-maca3.9.0.12-py312-torch2.10.0-metax \
  -f Dockerfile.pytorch-metax \
  --push .
```

### TensorFlow GPU

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-cuda12.3-py311-tensorflow2.20.0 \
  -f Dockerfile.tensorflow \
  --push .
```

### TensorFlow GPU (2.21.0)

```bash
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-cuda12.3-py311-tensorflow2.21.0 \
  -f Dockerfile.tensorflow \
  --push .
```

### Unsloth

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-22.04-cuda12.6-py311-unsloth2025.8.10 \
  -f Dockerfile.unsloth \
  --push .
```

### Unsloth (nightly-2026.10.28)

```bash
docker buildx build --platform linux/amd64 \
  -t ${OPENCSG_ACR}/opencsghq/notebook:ubuntu-24.04-cuda12.8-py312-unsloth2026.10.28 \
  -f Dockerfile.unsloth \
  --push .
```

## Notebook Images

| Dockerfile | Image Tag | Framework | CUDA/ROCm/CANN | Python | OS |
|---|---|---|---|---|---|
| Dockerfile.pytorch-cpu | `ubuntu-22.04-py311-torch2.3.1` | PyTorch 2.3.1 | CPU only | 3.11 | Ubuntu 22.04 |
| Dockerfile.pytorch-cpu | `ubuntu-22.04-py311-torch2.15.0` | PyTorch 2.15.0 | CPU only | 3.11 | Ubuntu 22.04 |
| Dockerfile.pytorch-cu118 | `ubuntu-24.04-cuda11.8-py313-torch2.7.1` | PyTorch 2.7.1 | CUDA 11.8 | 3.13 | Ubuntu 24.04 |
| Dockerfile.pytorch-cu12 | `ubuntu-24.04-cuda12.8-py313-torch2.8.0` | PyTorch 2.8.0 | CUDA 12.8 | 3.13 | Ubuntu 24.04 |
| Dockerfile.pytorch-cu12 | `ubuntu-26.04-cuda12.8-py313-torch2.11.0` | PyTorch 2.11.0 | CUDA 12.8 | 3.13 | Ubuntu 26.04 |
| Dockerfile.pytorch-amd | `rocm7.1_ubuntu22.04_py3.11_pytorch_release_2.9.1` | PyTorch 2.9.1 | ROCm 7.1 | 3.11 | Ubuntu 22.04 |
| Dockerfile.pytorch-npu-310p | `ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p` | PyTorch 2.7.1 + torch-npu 2.7.1.post4 | CANN 9.0.1 (Ascend 310P) | 3.11 | Ubuntu 22.04 |
| Dockerfile.pytorch-metax | `ubuntu-24.04-maca3.9.0.12-py312-torch2.10.0-metax` | PyTorch 2.10.0 | MACA 3.9.0.12 (MetaX C600) | 3.12 | Ubuntu 24.04 |
| Dockerfile.tensorflow | `ubuntu-22.04-cuda12.3-py311-tensorflow2.20.0` | TensorFlow 2.20.0 | CUDA 12.3 | 3.11 | Ubuntu 22.04 |
| Dockerfile.tensorflow | `ubuntu-22.04-cuda12.3-py311-tensorflow2.21.0` | TensorFlow 2.21.0 | CUDA 12.3 | 3.11 | Ubuntu 22.04 |
| Dockerfile.unsloth | `ubuntu-22.04-cuda12.6-py311-unsloth2025.8.10` | Unsloth 2025.8.10 | CUDA 12.6 | 3.11 | Ubuntu 22.04 |
| Dockerfile.unsloth | `ubuntu-24.04-cuda12.8-py312-unsloth2026.10.28` | Unsloth 2026.10.28 | CUDA 12.8 | 3.12 | Ubuntu 24.04 |
