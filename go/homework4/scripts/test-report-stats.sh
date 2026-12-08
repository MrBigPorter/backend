#!/usr/bin/env bash
# 从 go test -v 日志生成测试报告的稳定统计块（不含耗时，便于跨机器比对）。
# 用法: test-report-stats.sh <log>
set -euo pipefail

LOG="${1:-}"

usage() {
	cat <<'EOF'
用法: test-report-stats.sh <log>

  log  必须是 `go test -race -count=1 -v ./...` 的完整输出。
        输出 Markdown 统计块（<!-- stats:begin --> … <!-- stats:end -->），
        作为 docs/test-report.md 中数字的唯一来源。
EOF
}

if [ -z "$LOG" ] || [ ! -f "$LOG" ]; then
	echo "日志不存在或未提供: ${LOG:-<空>}" >&2
	usage >&2
	exit 2
fi

count() {
	grep -cE "$1" "$LOG" || true
}

top="$(count '^=== RUN   Test[^/]+$')"
sub="$(count '^=== RUN   Test[^/]+/.+$')"
pass="$(count '^(    )?--- PASS:')"
fail="$(count '^(    )?--- FAIL:')"
skip="$(count '^(    )?--- SKIP:')"
total=$((top + sub))

if [ "$top" -eq 0 ]; then
	echo "日志里没有任何顶层 === RUN 行，无法统计: $LOG" >&2
	exit 1
fi

echo '<!-- stats:begin -->'
echo '| 口径 | 数量 |'
echo '|---|---:|'
echo "| 顶层测试 | ${top} |"
echo "| 子测试 | ${sub} |"
echo "| 合计 RUN | ${total} |"
echo "| PASS | ${pass} |"
echo "| FAIL | ${fail} |"
echo "| SKIP | ${skip} |"
echo
echo '| 包 | 顶层用例 | 结果 |'
echo '|---|---:|---|'
awk '
	/^=== RUN   Test[^\/]+$/ { cur++; next }
	/^(ok|FAIL)[ \t]+/ {
		if ($2 == "") next
		print $2 "\t" cur "\t" $1
		cur = 0
		next
	}
	/^\?[ \t]+/ {
		print $2 "\t0\tno test files"
		cur = 0
		next
	}
' "$LOG" | LC_ALL=C sort | while IFS=$'\t' read -r pkg n status; do
	printf '| `%s` | %s | %s |\n' "$pkg" "$n" "$status"
done
echo '<!-- stats:end -->'
