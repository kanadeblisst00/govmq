#!/usr/bin/env bash
set -euo pipefail

# 只补齐缺失的官方镜像，不更新 Runner 已缓存的镜像。
# 使用官方镜像缓存，避免依赖 Runner 直连 Docker Hub。
if [ "$#" -eq 0 ]; then
  set -- golang:1.27.2-alpine alpine:3.23 postgres:16-alpine
fi
host_arch="$(docker version --format '{{.Server.Arch}}')"
for image in "$@"; do
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    case "$image" in
      */*) mirror="mirror.gcr.io/$image" ;;
      *) mirror="mirror.gcr.io/library/$image" ;;
    esac
    echo "准备 $image（linux/$host_arch）"
    if docker pull --platform "linux/$host_arch" "$mirror"; then
      mirror_arch="$(docker image inspect --format '{{.Architecture}}' "$mirror")"
      if [ "$mirror_arch" != "$host_arch" ]; then
        echo "镜像 $mirror 架构为 $mirror_arch，期望 $host_arch" >&2
        exit 1
      fi
      docker image tag "$mirror" "$image"
    else
      echo "缓存镜像不可用，尝试官方来源 $image" >&2
      docker pull --platform "linux/$host_arch" "$image"
    fi
  fi
  image_arch="$(docker image inspect --format '{{.Architecture}}' "$image")"
  if [ "$image_arch" != "$host_arch" ]; then
    echo "缓存镜像 $image 架构为 $image_arch，期望 $host_arch" >&2
    exit 1
  fi
  echo "镜像已就绪: $image（$image_arch）"
done
