#!/usr/bin/env bash
# 迭代 7 pprof 按需采样入口。
#
# 用法：
#   TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
#     bash scripts/bench-profile.sh
#   PROFILE=heap TARGET=BenchmarkCreateComment make bench-profile
#
# 支持 PROFILE=cpu|heap|block|mutex（默认 cpu），
#      TARGET=BenchmarkGetPost|BenchmarkCreateComment（默认 BenchmarkGetPost）。
#
# Go 1.27 `go test` 采样行为（`go help testflag` 与 testing.go 核实）：
#   - -cpuprofile / -memprofile：写出 cpu/mem profile；-memprofile 默认按
#     runtime.MemProfileRate（512KB 采样）。
#   - -blockprofile：设置该 flag 时 testing 默认调用
#     runtime.SetBlockProfileRate(1)（所有阻塞事件都记录），无需额外参数。
#   - -mutexprofile：设置该 flag 时 testing 默认调用
#     runtime.SetMutexProfileFraction(1)（所有锁竞争都记录），无需额外参数。
# 产物写入被 .gitignore 忽略的 tmp/bench/profiles/，不进入版本库。
set -euo pipefail
cd "$(dirname "$0")/.."

PROFILE="${PROFILE:-cpu}"
TARGET="${TARGET:-BenchmarkGetPost}"
BENCHTIME="${BENCHTIME:-1s}"

case "$PROFILE" in
  cpu) PROFILE_FLAG="-cpuprofile"; PROFILE_FILE="cpu.pprof" ;;
  heap) PROFILE_FLAG="-memprofile"; PROFILE_FILE="mem.pprof" ;;
  block) PROFILE_FLAG="-blockprofile"; PROFILE_FILE="block.pprof" ;;
  mutex) PROFILE_FLAG="-mutexprofile"; PROFILE_FILE="mutex.pprof" ;;
  *)
    echo "FAIL: 不支持 PROFILE=${PROFILE}；可选 cpu|heap|block|mutex" >&2
    exit 1
    ;;
esac

case "$TARGET" in
  BenchmarkGetPost | BenchmarkCreateComment) ;;
  *)
    echo "FAIL: 不支持 TARGET=${TARGET}；可选 BenchmarkGetPost|BenchmarkCreateComment" >&2
    exit 1
    ;;
esac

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

DIR="tmp/bench/profiles"
mkdir -p "$DIR"
BIN="$DIR/service.test"
OUT="$DIR/${PROFILE_FILE}"
LOG="$DIR/${PROFILE}-${TARGET}.log"
RUN_ID="$(date +%Y%m%d-%H%M%S)"

echo "目标测试库（脱敏）: $(mask_dsn "$URL")"
echo "采样参数: PROFILE=${PROFILE} TARGET=${TARGET} BENCHTIME=${BENCHTIME}"

# -o 把测试二进制放到 tmp/bench/profiles/，避免在当前目录留下 service.test。
go test -o "$BIN" -run '^$' -bench "^${TARGET}$" -benchmem -benchtime="${BENCHTIME}" \
  "$PROFILE_FLAG"="$OUT" ./service 2>&1 | tee "$LOG"

if [ ! -s "$OUT" ]; then
  echo "FAIL: profile 文件为空或不存在: ${OUT}" >&2
  exit 1
fi

echo "profile 文件: ${OUT}（运行标识 ${RUN_ID}）"
echo "查看命令: go tool pprof -top -nodecount=20 ${BIN} ${OUT}"
echo "--- pprof top 摘要 ---"
go tool pprof -top -nodecount=15 "$BIN" "$OUT" || echo "pprof top 暂无样本（profile 已生成）"
