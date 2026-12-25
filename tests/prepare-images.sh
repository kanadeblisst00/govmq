#!/usr/bin/env bash
set -euo pipefail
source_dir="$(cd "$(dirname "$0")/.." && pwd)"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
mkdir -p "$test_dir/bin" "$test_dir/state"
cat > "$test_dir/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_STATE/calls"
if [[ "$1" == version ]]; then echo amd64; exit 0; fi
if [[ "$1 $2" == 'image inspect' ]]; then
  if [[ "$3" == --format ]]; then
    [[ "${FAKE_WRONG_ARCH:-0}" == 1 ]] && echo arm64 || echo amd64
    exit 0
  fi
  [[ -e "$FAKE_STATE/ready" ]]; exit
fi
if [[ "$1" == pull ]]; then
  if [[ "$*" == *mirror.gcr.io* && "${FAKE_MIRROR_FAIL:-0}" == 1 ]]; then exit 1; fi
  touch "$FAKE_STATE/ready"; exit 0
fi
[[ "$1 $2" == 'image tag' ]]
FAKE
chmod +x "$test_dir/bin/docker"
export PATH="$test_dir/bin:$PATH" FAKE_STATE="$test_dir/state"
touch "$FAKE_STATE/ready"
bash "$source_dir/scripts/prepare-images.sh" golang:1.27.2-alpine > "$test_dir/cached.log"
[[ "$(cat "$FAKE_STATE/calls")" != *pull* ]]
rm "$FAKE_STATE/ready" "$FAKE_STATE/calls"
FAKE_MIRROR_FAIL=1 bash "$source_dir/scripts/prepare-images.sh" golang:1.27.2-alpine > "$test_dir/fallback.log" 2>&1
calls="$(cat "$FAKE_STATE/calls")"
[[ "$calls" == *'pull --platform linux/amd64 mirror.gcr.io/library/golang:1.27.2-alpine'* ]]
[[ "$calls" == *'pull --platform linux/amd64 golang:1.27.2-alpine'* ]]
rm "$FAKE_STATE/ready" "$FAKE_STATE/calls"
if FAKE_WRONG_ARCH=1 bash "$source_dir/scripts/prepare-images.sh" golang:1.27.2-alpine > "$test_dir/wrong-arch.log" 2>&1; then
  echo '镜像架构不符未被拒绝' >&2; exit 1
fi
[[ "$(cat "$FAKE_STATE/calls")" != *'image tag'* ]]
echo '镜像缓存复用、官方回退及架构拒绝检查通过'

# The release tools must survive the subsequent checkout of a different tag.
(
  cd "$source_dir"
  export GITEA_ENV="$test_dir/env" GITEA_OUTPUT="$test_dir/output" TMPDIR="$test_dir"
  bash .gitea/scripts/prepare-release.sh > "$test_dir/prepare.log"
  tools_dir="$(sed -n 's/^VMQ_RELEASE_TOOLS=//p' "$GITEA_ENV")"
  [[ "$tools_dir" == "$test_dir"/govmq-release-tools.* ]]
  grep -Fxq "VMQ_SOURCE_DIR=$source_dir" "$GITEA_ENV"
  grep -Fxq "VMQ_DOCKERFILE_DIR=$tools_dir" "$GITEA_ENV"
  for file in scripts/check.sh .gitea/scripts/docker-release-build.sh .gitea/scripts/resolve-release.sh Dockerfile Dockerfile.test; do
    cmp "$file" "$tools_dir/$(basename "$file")"
  done
  cat > "$test_dir/bin/git" <<'FAKE'
#!/usr/bin/env bash
set -eu
case "$1" in
  check-ref-format) [[ "$2" == refs/tags/v1.2.3 ]] ;;
  rev-parse) echo fixture-revision ;;
  *) exit 2 ;;
esac
FAKE
  chmod +x "$test_dir/bin/git"
  EVENT_NAME=push TARGET_TAG=v1.2.3 bash "$tools_dir/resolve-release.sh"
  grep -Fxq "revision=fixture-revision" "$GITEA_OUTPUT"
  if EVENT_NAME=push TARGET_TAG=main bash "$tools_dir/resolve-release.sh"; then exit 1; fi
)
echo '发布工具留存与标签检查通过'
