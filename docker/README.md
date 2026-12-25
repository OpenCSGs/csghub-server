# CSGHUB Server Base Images Building

## Login Container Registry
```bash
OPENCSG_ACR="opencsg-registry.cn-beijing.cr.aliyuncs.com"
OPENCSG_ACR_USERNAME=""
OPENCSG_ACR_PASSWORD=""
echo "$OPENCSG_ACR_PASSWORD" | docker login $OPENCSG_ACR -u $OPENCSG_ACR_USERNAME --password-stdin
```

## Build Multi-Platform Images
### Runtime Base Image
```bash
export IMAGE_TAG=base-3.0-runtime-v2
docker buildx build --provenance false --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsg_public/csghub_server:${IMAGE_TAG} \
  -f docker/Dockerfile-base-runtime \
  --push .
```

### GOLANG Base Image
```bash
export IMAGE_TAG=base-3.0-build-go1.27.4
docker buildx build --provenance false --platform linux/amd64,linux/arm64 \
  -t ${OPENCSG_ACR}/opencsg_public/csghub_server:${IMAGE_TAG} \
  -f docker/Dockerfile-base-build \
  --push .
```
