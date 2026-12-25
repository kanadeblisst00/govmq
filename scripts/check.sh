#!/usr/bin/env bash
set -euo pipefail
cd "${VMQ_SOURCE_DIR:-$(dirname "$0")/..}"
dockerfile_dir="${VMQ_DOCKERFILE_DIR:-$PWD}"
# 发布工具可用于旧标签；只在该源码版本包含新增回归时执行。
if [[ -z "${VMQ_SOURCE_DIR:-}" || -f tests/prepare-images.sh ]]; then bash tests/prepare-images.sh; fi
if [[ -z "${VMQ_SOURCE_DIR:-}" || -f tests/check-release-compatibility.sh ]]; then bash tests/check-release-compatibility.sh; fi
for image in golang:1.27.2-alpine alpine:3.23 postgres:16-alpine; do
  docker image inspect "$image" >/dev/null || { echo "请先缓存 $image" >&2; exit 1; }
done
for test in security monitor-security payment payment-actions qrcode qrcode-batch login email navigation settings settings-upload orders mcp; do
  if [[ -n "${VMQ_SOURCE_DIR:-}" && ! -f "tests/frontend-$test.js" && ( "$test" == payment-actions || "$test" == settings-upload || "$test" == mcp ) ]]; then continue; fi
  node "tests/frontend-$test.js"
done
suffix="${GITEA_RUN_ID:-local}-$$-${RANDOM}-${RANDOM}"
network="govmq-check-$suffix"
database="govmq-check-db-$suffix"
app="govmq-check-app-$suffix"
image="govmq-check:$suffix"
test_image="govmq-test:$suffix"
cleanup() {
  result=$?
  trap - EXIT
  docker rm -fv "$app" "$database" >/dev/null 2>&1 || true
  docker network rm "$network" >/dev/null 2>&1 || true
  docker image rm --no-prune "$image" "$test_image" >/dev/null 2>&1 || true
  exit "$result"
}
trap cleanup EXIT
docker build --pull=false --network=host --build-arg "GOPROXY=${GOPROXY:-https://proxy.golang.org,direct}" -f "$dockerfile_dir/Dockerfile.test" --target test -t "$test_image" .
docker build --pull=false --network=host --build-arg "GOPROXY=${GOPROXY:-https://proxy.golang.org,direct}" -f "$dockerfile_dir/Dockerfile" -t "$image" .
docker run --rm --pull never "$test_image" govulncheck ./...
docker network create --internal "$network" >/dev/null
docker run -d --pull never --network "$network" --name "$database" \
  -e POSTGRES_PASSWORD=isolated-check-password -e POSTGRES_DB=govmq_test postgres:16-alpine >/dev/null
ready=false
for _ in {1..30}; do
  if docker exec "$database" pg_isready -U postgres >/dev/null; then ready=true; break; fi
  sleep 1
done
[[ "$ready" == true ]]
docker run --rm --pull never --network "$network" \
  -e VMQ_TEST_DSN="postgres://postgres:isolated-check-password@$database:5432/govmq_test?sslmode=disable" \
  -e VMQ_REQUIRE_DB=1 -e VMQ_REQUIRE_JS=1 "$test_image" sh -ec 'go test -race -timeout 25m ./...; go vet ./...; go mod verify'
docker run -d --pull never --network "$network" --name "$app" \
  -e DATABASE_HOSTNAME="$database" -e DATABASE_DATABASE=govmq_test \
  -e DATABASE_USERNAME=postgres -e DATABASE_PASSWORD=isolated-check-password \
  -e DATABASE_SSLMODE=disable -e ADMIN_USERNAME=testadmin -e ADMIN_PASSWORD=check-password \
  "$image" >/dev/null
ready=false
for _ in {1..30}; do
  if docker exec "$app" wget -qO- http://127.0.0.1:28019/readyz | grep -q '"status":"ready"'; then ready=true; break; fi
  sleep 1
done
[[ "$ready" == true ]]
docker exec "$app" govmq healthcheck
docker exec "$app" govmq notify:work --once
docker stop "$database" >/dev/null
docker exec "$app" govmq healthcheck
# Readiness must fail when PostgreSQL is offline, even if initialization is cached.
if docker exec "$app" wget -qO- http://127.0.0.1:28019/readyz; then
  echo "数据库离线后 readyz 仍成功" >&2; exit 1
fi
docker start "$database" >/dev/null
ready=false
for _ in {1..30}; do
  if docker exec "$app" wget -qO- http://127.0.0.1:28019/readyz | grep -q '"status":"ready"'; then ready=true; break; fi
  sleep 1
done
[[ "$ready" == true ]] || { echo '数据库恢复后 readyz 未重新就绪' >&2; exit 1; }
docker exec "$app" govmq healthcheck
if [[ -n "${VMQ_ARTIFACT_DIR:-}" ]]; then
  mkdir -p "$VMQ_ARTIFACT_DIR"
  binary="$VMQ_ARTIFACT_DIR/govmq-linux-$(docker version --format '{{.Server.Arch}}')"
  docker cp "$app:/usr/local/bin/govmq" "$binary"
  sha256sum "$binary" > "$binary.sha256"
fi
echo 'Go、PostgreSQL、前端与容器检查通过'
