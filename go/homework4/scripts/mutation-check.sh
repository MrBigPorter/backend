#!/usr/bin/env bash
# 对指定包做 mutation 抽检。默认只跑 ./repository，不阻塞日常提交。
#
# 用法：
#   TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable \
#     make mutation PKG=./repository
#
# 可调变量：PKG、TIMEOUT、WORKERS、THRESHOLD、REPORT_DIR。
# 退出码：gremlins 的退出码；阈值未达标或变异体存活时为非零。

set -euo pipefail

PKG="${PKG:-./repository}"
TIMEOUT="${TIMEOUT:-2m}"
WORKERS="${WORKERS:-4}"
THRESHOLD="${THRESHOLD:-100}"
REPORT_DIR="${REPORT_DIR:-/tmp/gremlins-report}"

if [ -z "${TEST_DATABASE_URL:-}" ]; then
  echo "TEST_DATABASE_URL 未设置；repository 测试会跳过，mutation 结果没有意义。" >&2
  echo "请指向独立测试库 blog_test，例如：postgres://blog:blog@localhost:5433/blog_test?sslmode=disable" >&2
  exit 2
fi

case "$TEST_DATABASE_URL" in
  *"/blog?"*|*"/blog")
    echo "拒绝执行：TEST_DATABASE_URL 指向开发库 blog，不是独立测试库。" >&2
    exit 2
    ;;
esac

mkdir -p "$REPORT_DIR"
LOG="$REPORT_DIR/last.log"
JSON="$REPORT_DIR/report-$(date +%Y%m%d-%H%M%S).json"

echo "gremlins: pkg=$PKG timeout=$TIMEOUT workers=$WORKERS threshold=$THRESHOLD"
echo "report: $JSON"

set +e
go run github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0 unleash \
  --timeout-max "$TIMEOUT" \
  --workers "$WORKERS" \
  --threshold-efficacy "$THRESHOLD" \
  --output "$JSON" \
  "$PKG" 2>&1 | tee "$LOG"
status=${PIPESTATUS[0]}
set -e

echo
echo "--- summary ---"
grep -E 'Killed|Lived|Not covered|Mutation score|Efficacy|Mutant coverage|Timed out|Errored' "$LOG" || true

exit "$status"
