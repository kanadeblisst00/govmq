#!/usr/bin/env bash
set -euo pipefail
source_dir="$(cd "$(dirname "$0")/.." && pwd)"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
mkdir -p "$test_dir/bin" "$test_dir/old/tests" "$test_dir/new/tests"
cat > "$test_dir/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  image|rm|network) exit 0 ;;
  build) exit 79 ;;
  *) echo "测试不应执行 docker $1" >&2; exit 77 ;;
esac
FAKE
cat > "$test_dir/bin/node" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
[[ -f "$1" ]] || exit 75
printf '%s\n' "$1" >> "$FAKE_STATE/node-calls"
FAKE
chmod +x "$test_dir/bin/docker" "$test_dir/bin/node"
export PATH="$test_dir/bin:$PATH"
for test in security monitor-security payment qrcode qrcode-batch login email navigation settings orders; do
  touch "$test_dir/old/tests/frontend-$test.js" "$test_dir/new/tests/frontend-$test.js"
done
for test in payment-actions settings-upload mcp; do touch "$test_dir/new/tests/frontend-$test.js"; done
cat > "$test_dir/new/tests/prepare-images.sh" <<'FAKE'
#!/usr/bin/env bash
touch "$FAKE_STATE/prepared"
FAKE
for version in old new; do
  export FAKE_STATE="$test_dir/$version"
  result=0
  VMQ_SOURCE_DIR="$FAKE_STATE" bash "$source_dir/scripts/check.sh" > "$test_dir/$version.log" 2>&1 || result=$?
  [[ "$result" == 79 ]] || { cat "$test_dir/$version.log"; echo "未到达构建入口：$version，退出 $result" >&2; exit 1; }
  expected=10
  if [[ "$version" == new ]]; then expected=13; [[ -f "$FAKE_STATE/prepared" ]]; fi
  [[ "$(wc -l < "$FAKE_STATE/node-calls" | tr -d ' ')" == "$expected" ]]
done
# 旧标签仍须执行原有必需检查，不能把任意缺失的测试吞掉。
rm "$test_dir/old/tests/frontend-security.js"
result=0
FAKE_STATE="$test_dir/old" VMQ_SOURCE_DIR="$test_dir/old" bash "$source_dir/scripts/check.sh" > "$test_dir/missing.log" 2>&1 || result=$?
[[ "$result" == 75 ]]
echo '旧标签、新版源码与必需测试缺失的发布入口回归通过'
