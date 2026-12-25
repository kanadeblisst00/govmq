#!/usr/bin/env bash
set -euo pipefail

target_arch="${1:?用法: docker-release-build.sh <amd64|arm64>}"
case "${target_arch}" in
  amd64|arm64) ;;
  *)
    echo "不支持的目标架构: ${target_arch}" >&2
    exit 1
    ;;
esac

base_image="alpine:3.23"
go_image="golang:1.27.2-alpine"
buildkit_image="moby/buildkit:buildx-stable-1"
registry_image="registry:2"
required_images=("${go_image}" "${base_image}" "${buildkit_image}" "${registry_image}")

host_arch="$(docker version --format '{{.Server.Arch}}')"
if [ "${host_arch}" != "${target_arch}" ]; then
  echo "Runner Docker daemon 架构为 ${host_arch}，期望 ${target_arch}" >&2
  exit 1
fi

for required_image in "${required_images[@]}"; do
  if ! docker image inspect "${required_image}" >/dev/null 2>&1; then
    echo "宿主机缺少必需镜像 ${required_image}；为避免访问 Docker Hub，构建已终止" >&2
    exit 1
  fi

  image_arch="$(docker image inspect --format '{{.Architecture}}' "${required_image}")"
  if [ "${image_arch}" != "${target_arch}" ]; then
    echo "宿主机镜像 ${required_image} 架构为 ${image_arch}，期望 ${target_arch}" >&2
    exit 1
  fi
done

image="${REGISTRY:?REGISTRY 未设置}/${IMAGE_NAME:?IMAGE_NAME 未设置}"
metadata_file="$(mktemp)"
buildkit_config="$(mktemp)"
builder_name="gitea-release-${target_arch}-${GITEA_RUN_ID:-$$}-${GITEA_RUN_ATTEMPT:-0}"
registry_container="gitea-local-registry-${target_arch}-${GITEA_RUN_ID:-$$}-${GITEA_RUN_ATTEMPT:-0}"
local_base_ref=""
local_go_ref=""
local_buildkit_ref=""

cleanup() {
  exit_code=$?
  trap - EXIT
  docker buildx rm --force "${builder_name}" >/dev/null 2>&1 || true
  docker rm --force "${registry_container}" >/dev/null 2>&1 || true
  if [ -n "${local_base_ref}" ]; then
    docker image rm "${local_base_ref}" >/dev/null 2>&1 || true
  fi
  if [ -n "${local_go_ref}" ]; then
    docker image rm "${local_go_ref}" >/dev/null 2>&1 || true
  fi
  if [ -n "${local_buildkit_ref}" ]; then
    docker image rm "${local_buildkit_ref}" >/dev/null 2>&1 || true
  fi
  rm -f "${metadata_file}" "${buildkit_config}"
  exit "${exit_code}"
}
trap cleanup EXIT

registry_image_id="$(docker image inspect --format '{{.Id}}' "${registry_image}")"

docker run --detach --pull never \
  --name "${registry_container}" \
  --publish 127.0.0.1::5000 \
  "${registry_image_id}" >/dev/null

registry_binding="$(docker port "${registry_container}" 5000/tcp | head -n 1)"
registry_port="${registry_binding##*:}"
case "${registry_port}" in
  ''|*[!0-9]*)
    echo "无法读取临时 Registry 端口: ${registry_binding}" >&2
    exit 1
    ;;
esac
registry_endpoint="127.0.0.1:${registry_port}"

local_base_ref="${registry_endpoint}/host-cache/alpine:3.23"
local_go_ref="${registry_endpoint}/host-cache/golang:1.27.2-alpine"
local_buildkit_ref="${registry_endpoint}/host-cache/buildkit:buildx-stable-1"
docker image tag "${go_image}" "${local_go_ref}"
docker image tag "${base_image}" "${local_base_ref}"
docker image tag "${buildkit_image}" "${local_buildkit_ref}"

registry_ready=false
for _ in $(seq 1 30); do
  if docker image push "${local_base_ref}"; then
    registry_ready=true
    break
  fi
  sleep 1
done
if [ "${registry_ready}" != "true" ]; then
  echo "临时 Registry 未能在 30 秒内接收镜像" >&2
  docker logs "${registry_container}" >&2 || true
  exit 1
fi
docker image push "${local_go_ref}"
docker image push "${local_buildkit_ref}"

printf '[registry."%s"]\n  http = true\n  insecure = true\n' \
  "${registry_endpoint}" > "${buildkit_config}"

docker buildx version
docker buildx create \
  --name "${builder_name}" \
  --driver docker-container \
  --driver-opt "image=${local_buildkit_ref}" \
  --driver-opt network=host \
  --buildkitd-flags '--allow-insecure-entitlement network.host' \
  --buildkitd-config "${buildkit_config}" \
  --use
docker buildx inspect --bootstrap "${builder_name}"
docker buildx build --builder "${builder_name}" --pull=false --provenance=false --network=host --allow network.host \
  --platform "linux/${target_arch}" \
  --build-arg "GO_IMAGE=${local_go_ref}" \
  --build-arg "GOPROXY=${GOPROXY:-https://proxy.golang.org,direct}" \
  --build-arg "BASE_IMAGE=${local_base_ref}" \
  --label "org.opencontainers.image.source=${SOURCE_URL:?SOURCE_URL 未设置}" \
  --label "org.opencontainers.image.revision=${REVISION:?REVISION 未设置}" \
  --label "org.opencontainers.image.version=${VERSION:?VERSION 未设置}" \
  --output "type=image,name=${image},push=true,push-by-digest=true,name-canonical=true" \
  --metadata-file "${metadata_file}" \
  --file "${VMQ_DOCKERFILE_DIR:-.}/Dockerfile" \
  .

digest="$(node -e 'const fs = require("fs"); const metadata = JSON.parse(fs.readFileSync(process.argv[1], "utf8")); const digest = metadata["containerimage.digest"]; if (typeof digest !== "string") process.exit(1); process.stdout.write(digest);' "${metadata_file}")"
case "${digest}" in
  sha256:*) ;;
  *)
    echo "无法从构建元数据读取 ${target_arch} digest" >&2
    exit 1
    ;;
esac
echo "digest=${digest}" >> "${GITEA_OUTPUT:?GITEA_OUTPUT 未设置}"
