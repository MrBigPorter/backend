#!/usr/bin/env bash
# 测试报告核对：报告数字必须与本次日志一致，跑过的用例不能漏写，写到的测试名必须存在。
# 用法: check-test-report.sh <report> <log>
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPORT="${1:-}"
LOG="${2:-}"

usage() {
	cat <<'EOF'
用法: check-test-report.sh <report> <log>

  report  例如 docs/test-report.md，需包含 <!-- stats:begin --> … <!-- stats:end -->
  log     `go test -race -count=1 -v ./...` 的完整输出

检查三件事：
  1. 报告中的统计块与日志重新生成的结果逐字一致；
  2. 日志里每个顶层 TestXxx 都在报告中出现；
  3. 报告里提到的每个 TestXxx 都能在 *_test.go 找到 `func TestXxx(`。
EOF
}

if [ -z "$REPORT" ] || [ ! -f "$REPORT" ] || [ -z "$LOG" ] || [ ! -f "$LOG" ]; then
	echo "用法错误：report/log 必须是存在的文件" >&2
	usage >&2
	exit 2
fi

tmp="$(mktemp "${TMPDIR:-/tmp}/h4-report-stats.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
"$ROOT/scripts/test-report-stats.sh" "$LOG" >"$tmp"

failed=0

# 1. 统计块逐字比对。
if ! grep -q '<!-- stats:begin -->' "$REPORT"; then
	echo "FAIL: 报告缺少 <!-- stats:begin --> 统计块；用 scripts/test-report-stats.sh 生成后粘贴"
	exit 1
fi

actual="$(sed -n '/<!-- stats:begin -->/,/<!-- stats:end -->/p' "$REPORT")"
if [ "$actual" != "$(cat "$tmp")" ]; then
	echo "FAIL: 报告统计块与日志不一致（差异如下，左=日志生成，右=报告）："
	diff -u "$tmp" <(printf '%s\n' "$actual") || true
	echo "修复：先重跑测试，再用 scripts/test-report-stats.sh <log> 更新统计块。"
	failed=1
fi

# 2. 日志里的顶层用例必须在报告出现。
missing=""
while IFS= read -r name; do
	[ -n "$name" ] || continue
	if ! grep -qE "(^|[^A-Za-z0-9_])${name}([^A-Za-z0-9_]|$)" "$REPORT"; then
		missing="${missing}  - ${name}"$'\n'
	fi
done <<EOF
$(grep -oE '^=== RUN   Test[^/]+$' "$LOG" | sed 's/^=== RUN   //' | sort -u)
EOF

if [ -n "$missing" ]; then
	echo "FAIL: 以下用例在日志里执行过，但报告没有出现："
	printf '%s' "$missing"
	failed=1
fi

# 3. 报告里出现的测试名必须在代码中存在。
bad=""
while IFS= read -r name; do
	[ -n "$name" ] || continue
	if ! grep -rqE "^func ${name}\(" --include='*_test.go' "$ROOT"; then
		bad="${bad}  - ${name}"$'\n'
	fi
done <<EOF
$(grep -oE 'Test[A-Za-z0-9_]+' "$REPORT" | sort -u)
EOF

if [ -n "$bad" ]; then
	echo "FAIL: 报告提到以下测试名，但代码里没有对应的 func："
	printf '%s' "$bad"
	failed=1
fi

if [ "$failed" -ne 0 ]; then
	exit 1
fi

echo "OK: 报告与日志一致；日志中的顶层用例全部覆盖；报告中的测试名全部存在"
