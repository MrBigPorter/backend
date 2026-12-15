#!/usr/bin/env bash
# 迭代 7 压测基线入口：只跑服务层 BenchmarkGetPost / BenchmarkCreateComment。
#
# 用法：
#   TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
#     bash scripts/bench-baseline.sh
#   COUNT=1 TEST_DATABASE_URL='...' make bench
#
# 约束：只接受以 _test 结尾的独立测试库，绝不回退 DATABASE_URL；
# 不调用 Docker/Compose，不启动或停止任何服务。
set -euo pipefail
cd "$(dirname "$0")/.."

if [ -z "${TEST_DATABASE_URL:-}" ]; then
  echo "FAIL: TEST_DATABASE_URL 未设置；请指向独立测试库（如 blog_test）" >&2
  exit 1
fi

URL="$TEST_DATABASE_URL"
case "$URL" in
  postgres://* | postgresql://*)
    DBNAME="$(printf '%s' "$URL" | sed -E 's#^postgres(ql)?://[^/]+/([^?]+).*#\2#')"
    ;;
  *)
    DBNAME="$(printf '%s\n' "$URL" | tr ' ' '\n' | sed -n 's/^dbname=//p' | head -1)"
    ;;
esac
case "$DBNAME" in
  *_test) ;;
  *)
    echo "FAIL: TEST_DATABASE_URL 的数据库名必须以 _test 结尾（拒绝连接非测试库）" >&2
    exit 1
    ;;
esac

mask_dsn() {
  printf '%s' "$1" | sed -E 's#(://)[^/@]+@#\1***@#; s/password=[^ ]+/password=***/g'
}

COUNT="${COUNT:-3}"
BENCHTIME="${BENCHTIME:-1s}"
mkdir -p tmp/bench
LOG="tmp/bench/baseline-$(date +%Y%m%d-%H%M%S).log"

echo "目标测试库（脱敏）: $(mask_dsn "$URL")"
echo "压测参数: COUNT=${COUNT} BENCHTIME=${BENCHTIME}"
echo "日志文件: ${LOG}"

go test -run '^$' -bench 'BenchmarkGetPost|BenchmarkCreateComment' \
  -benchmem -benchtime="${BENCHTIME}" -count="${COUNT}" ./service 2>&1 | tee "$LOG"
