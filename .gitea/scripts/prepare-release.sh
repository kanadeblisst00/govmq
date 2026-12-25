#!/usr/bin/env bash
set -euo pipefail
bash scripts/prepare-images.sh golang:1.27.2-alpine alpine:3.23 postgres:16-alpine moby/buildkit:buildx-stable-1 registry:2
tools_dir="$(mktemp -d "${TMPDIR:-/tmp}/govmq-release-tools.XXXXXXXX")"
cp scripts/check.sh .gitea/scripts/docker-release-build.sh .gitea/scripts/resolve-release.sh Dockerfile Dockerfile.test "$tools_dir/"
echo "VMQ_RELEASE_TOOLS=$tools_dir" >> "$GITEA_ENV"
echo "VMQ_DOCKERFILE_DIR=$tools_dir" >> "$GITEA_ENV"
echo "VMQ_SOURCE_DIR=$PWD" >> "$GITEA_ENV"
