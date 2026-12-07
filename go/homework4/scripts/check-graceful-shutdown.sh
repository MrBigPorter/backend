#!/usr/bin/env bash
# 11.4 relay / worker 进程级生命周期验收。
#
# 用 docker compose 起两个一次性容器（不碰正在运行的 blog-outbox-relay /
# blog-transcode-worker），等它们完成启动后发 SIGTERM（docker stop 默认信号），
# 记录退出码、退出耗时和关键日志。
#
# 前置：blog-db、blog-kafka 已启动，且测试库 blog_test 已迁移。
# 不处理真实 outbox 行：relay 指向 blog_test（默认空），worker 用独立
# consumer group，不会抢现有 worker 的任务。
#
# 用法：
#   ./scripts/check-graceful-shutdown.sh
#   LIFECYCLE_DATABASE_URL='postgres://...' ./scripts/check-graceful-shutdown.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

compose=(docker compose)
db_url="${LIFECYCLE_DATABASE_URL:-postgres://blog:blog@db:5432/blog_test?sslmode=disable}"
stop_timeout="${LIFECYCLE_STOP_TIMEOUT:-40}"

relay="h4-lifecycle-relay-$$"
worker="h4-lifecycle-worker-$$"

cleanup() {
  docker rm -f "$relay" "$worker" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

# wait_for_log 等容器打印启动日志；容器提前退出时直接报错并带日志。
wait_for_log() {
  local name="$1" pattern="$2" deadline=$((SECONDS + 20))
  while :; do
    if docker logs "$name" 2>&1 | grep -q "$pattern"; then
      return 0
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "启动超时：$name 未出现「$pattern」" >&2
      docker logs "$name" 2>&1 | tail -20 >&2
      return 1
    fi
    if [ "$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null || echo false)" != "true" ]; then
      echo "容器已退出：$name" >&2
      docker logs "$name" 2>&1 | tail -20 >&2
      return 1
    fi
    sleep 0.2
  done
}

# stop_and_check 发 SIGTERM，断言退出码、耗时与退出日志。
stop_and_check() {
  local name="$1" expected="$2"
  local t0=$SECONDS
  docker stop -t "$stop_timeout" "$name" >/dev/null
  local elapsed=$((SECONDS - t0))
  local code
  code="$(docker inspect -f '{{.State.ExitCode}}' "$name")"
  local logs
  logs="$(docker logs "$name" 2>&1)"

  if [ "$code" != "0" ]; then
    echo "FAIL: $name 退出码 $code，期望 0" >&2
    echo "$logs" | tail -20 >&2
    return 1
  fi
  if [ "$elapsed" -gt 10 ]; then
    echo "FAIL: $name 退出耗时 ${elapsed}s，超过 10s（宽限 ${stop_timeout}s 内应已退出）" >&2
    return 1
  fi
  if ! grep -q "$expected" <<<"$logs"; then
    echo "FAIL: $name 日志缺少「$expected」" >&2
    echo "$logs" | tail -20 >&2
    return 1
  fi
  echo "OK: $name exit=$code elapsed=${elapsed}s"
}

echo "启动一次性 relay（DATABASE_URL 指向 blog_test）"
"${compose[@]}" run -d --no-deps --name "$relay" \
  -e "DATABASE_URL=$db_url" outbox-relay >/dev/null
wait_for_log "$relay" "outbox relay 启动"

echo "启动一次性 worker（独立 consumer group，不抢现有任务）"
"${compose[@]}" run -d --no-deps --name "$worker" \
  -e "DATABASE_URL=$db_url" \
  -e "KAFKA_CONSUMER_GROUP=h4-lifecycle-check" transcode-worker >/dev/null
wait_for_log "$worker" "转码 worker 进程启动"

stop_and_check "$relay" "outbox relay 收到退出信号，停止"
stop_and_check "$worker" "所有 worker 已退出"

# relay 每轮 tick 的失败日志意味着停机不是干净退出；正常应为 0 行。
if docker logs "$relay" 2>&1 | grep -q "outbox relay 本轮失败"; then
  echo "FAIL: relay 退出前出现「本轮失败」" >&2
  exit 1
fi

# 在途任务不写成 failed 由 TestWorkerDoesNotFailJobDuringShutdown 覆盖；
# 未提交的 Kafka offset 在重启后由 consumer group 重投，无需额外断言。
echo "全部通过：relay/worker 收到 SIGTERM 后退出码 0、10s 内退出、日志符合预期"
