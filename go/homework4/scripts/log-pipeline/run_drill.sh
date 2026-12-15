#!/usr/bin/env bash
# 隔离日志缓冲演练编排：D0–D5。只操作 Compose 项目 blog-log-pipeline 与自有临时目录。
# 用法: bash scripts/log-pipeline/run_drill.sh [d0|d1|d2|d3|d4|d5|all]
set -euo pipefail

export PYTHONDONTWRITEBYTECODE=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
LP_DIR="$ROOT/deploy/log-pipeline"
COMPOSE_FILE="$LP_DIR/compose.yml"
PROJECT="blog-log-pipeline"
MIN_MEM_BYTES=6442450944  # 6 GiB

ENV_FILE="$LP_DIR/.env"
[ -f "$ENV_FILE" ] || ENV_FILE="$LP_DIR/.env.example"

env_value() {
  local key="$1" default="$2" value
  value="$(grep -E "^${key}=" "$ENV_FILE" 2>/dev/null | tail -n 1 | cut -d= -f2- || true)"
  printf '%s' "${value:-$default}"
}

KAFKA_PORT="${KAFKA_PORT:-$(env_value KAFKA_PORT 29092)}"
LOKI_PORT="${LOKI_PORT:-$(env_value LOKI_PORT 13100)}"
GRAFANA_PORT="${GRAFANA_PORT:-$(env_value GRAFANA_PORT 13000)}"
GRAFANA_ADMIN_USER="${GRAFANA_ADMIN_USER:-$(env_value GRAFANA_ADMIN_USER admin)}"
GRAFANA_ADMIN_PASSWORD="${GRAFANA_ADMIN_PASSWORD:-$(env_value GRAFANA_ADMIN_PASSWORD drill-local-fake-only)}"
SENTINEL="${SENTINEL_ID:-$(env_value SENTINEL_ID LP_UNLABELED_SENTINEL_20261215)}"
GENERATOR_IMAGE="python:3.12-alpine3.22"
# 异步生成器默认写完等待 release 文件，由脚本确认 topic 已收齐后再移除容器，
# 避免 docker_logs 读流落后时容器先被 --rm 移除导致尾批丢失；同步小批次仍用固定保活。
GEN_HOLD_SECONDS="${GEN_HOLD_SECONDS:-10}"
GEN_RELEASE_TIMEOUT_SECONDS="${GEN_RELEASE_TIMEOUT_SECONDS:-180}"
GEN_RATE_LINES_PER_SEC="${GEN_RATE_LINES_PER_SEC:-20000}"

WORK_DIR="${LP_DRILL_DIR:-$ROOT/tmp/log-pipeline}"
LOG_DIR="$WORK_DIR/logs"
STATE_DIR="$WORK_DIR/state"
mkdir -p "$LOG_DIR" "$STATE_DIR"

compose() {
  docker compose -p "$PROJECT" -f "$COMPOSE_FILE" --env-file "$ENV_FILE" "$@"
}

section() {
  printf '\n== %s ==\n' "$1"
}

log() {
  printf '%s\n' "$1"
}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

require_cmds() {
  command -v docker >/dev/null 2>&1 || fail "缺少 docker 命令"
  command -v python3 >/dev/null 2>&1 || fail "缺少 python3 命令"
  command -v curl >/dev/null 2>&1 || fail "缺少 curl 命令"
  docker info >/dev/null 2>&1 || fail "Docker/Colima 未运行"
}

container_id() {
  compose ps -q "$1" 2>/dev/null | head -n 1
}

wait_healthy() {
  local service="$1" timeout="${2:-120}" status
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    local cid
    cid="$(container_id "$service")"
    if [ -n "$cid" ]; then
      status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      case "$status" in
        healthy|running) return 0 ;;
      esac
    fi
    sleep 1
  done
  fail "等待服务 $service 健康超时（${timeout}s）"
}

wait_running() {
  local service="$1" timeout="${2:-60}" running
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    local cid
    cid="$(container_id "$service")"
    if [ -n "$cid" ]; then
      running="$(docker inspect --format '{{.State.Running}}' "$cid" 2>/dev/null || true)"
      [ "$running" = "true" ] && return 0
    fi
    sleep 1
  done
  fail "等待服务 $service running 超时（${timeout}s）"
}

wait_stopped() {
  local service="$1" timeout="${2:-60}" running cid
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    cid="$(container_id "$service")"
    if [ -z "$cid" ]; then return 0; fi
    running="$(docker inspect --format '{{.State.Running}}' "$cid" 2>/dev/null || true)"
    [ "$running" = "false" ] && return 0
    sleep 1
  done
  fail "等待服务 $service 停止超时（${timeout}s）"
}

require_stack_running() {
  local service
  for service in kafka loki vector-shipper vector-consumer; do
    local cid running
    cid="$(container_id "$service")"
    [ -n "$cid" ] || fail "服务 $service 未创建；请先运行 d0"
    running="$(docker inspect --format '{{.State.Running}}' "$cid")"
    [ "$running" = "true" ] || fail "服务 $service 未运行；请先运行 d0"
  done
}

port_free() {
  local port="$1"
  python3 - "$port" <<'PY'
import socket, sys
port = int(sys.argv[1])
sock = socket.socket()
sock.settimeout(0.3)
try:
    rc = sock.connect_ex(("127.0.0.1", port))
finally:
    sock.close()
raise SystemExit(1 if rc == 0 else 0)
PY
}

topic_offsets_sum() {
  compose exec -T kafka /opt/kafka/bin/kafka-get-offsets.sh \
    --bootstrap-server kafka:9092 --topic app-logs 2>/dev/null \
    | awk -F: '{sum += $3} END {print sum + 0}' || true
}

wait_topic_delta() {
  local base="$1" expected="$2" timeout="${3:-120}" now delta
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    now="$(topic_offsets_sum)"
    delta=$(( ${now:-0} - base ))
    if (( delta >= expected )); then
      return 0
    fi
    sleep 0.2
  done
  fail "等待 topic app-logs 增加 $expected 条超时（${timeout}s，base=$base now=$(topic_offsets_sum)）"
}

now_ts() {
  python3 -c 'import time; print(f"{time.time():.6f}")'
}

# 等待 topic 增量达到目标立即返回并记录结束时间；超时直接失败（固定负载缺记录）。
wait_topic_round() {
  local base="$1" target="$2" timeout="$3"
  local now delta deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    now="$(topic_offsets_sum)"
    delta=$(( ${now:-0} - base ))
    if (( delta >= target )); then
      ROUND_END_TS="$(now_ts)"
      return 0
    fi
    sleep 0.2
  done
  fail "等待本轮 topic 写入结束超时（${timeout}s，base=$base now=$(topic_offsets_sum) target=${target}）"
}

wait_topic_settled() {
  local timeout="${1:-120}" stable_needed="${2:-5}" last=-1 stable=0 now
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    now="$(topic_offsets_sum)"
    if [ "$now" = "$last" ]; then
      stable=$((stable + 1))
      if (( stable >= stable_needed )); then return 0; fi
    else
      last="$now"
      stable=0
    fi
    sleep 1
  done
  fail "等待 topic app-logs 写入稳定超时（${timeout}s）"
}

group_lag() {
  local out
  if ! out="$(compose exec -T kafka /opt/kafka/bin/kafka-consumer-groups.sh \
      --bootstrap-server kafka:9092 --describe --group blog-log-pipeline 2>/dev/null)"; then
    echo "-1"
    return
  fi
  printf '%s\n' "$out" | awk -v g="blog-log-pipeline" -v t="app-logs" '
    $1 == g && $2 == t {
      found = 1
      if ($6 ~ /^[0-9]+$/) {
        sum += $6
      } else if ($4 ~ /^[0-9]+$/ && $5 ~ /^[0-9]+$/) {
        sum += $5 - $4
      } else if ($5 ~ /^[0-9]+$/) {
        # 从未提交 offset 的分区：CURRENT-OFFSET/LAG 为 "-"，未消费量即 LOG-END-OFFSET。
        sum += $5
      } else {
        bad = 1
      }
    }
    END {
      if (!found || bad) print -1
      else print sum + 0
    }'
}

wait_lag_zero() {
  local timeout="${1:-180}" lag
  local deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    lag="$(group_lag)"
    if [ "$lag" = "0" ]; then return 0; fi
    sleep 0.5
  done
  fail "等待消费组 blog-log-pipeline lag=0 超时（${timeout}s，当前 lag=$(group_lag)）"
}

copy_manifest() {
  local name="$1" dest="$2"
  docker run --rm -v log_pipeline_manifests:/manifests:ro "$GENERATOR_IMAGE" \
    cat "/manifests/$name" > "$dest"
  python3 - "$dest" <<'PY'
import json, sys
from pathlib import Path
try:
    data = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    assert isinstance(data, dict) and isinstance(data.get("expected_total"), int)
    assert isinstance(data.get("requests"), dict)
except Exception as exc:
    raise SystemExit(f"manifest 校验失败: {exc}")
PY
}

wait_manifest() {
  local name="$1" dest="$2" timeout="${3:-60}" deadline
  deadline=$((SECONDS + timeout))
  while (( SECONDS < deadline )); do
    if copy_manifest "$name" "$dest" 2>/dev/null; then return 0; fi
    sleep 0.2
  done
  fail "等待生成器 manifest 超时: $name"
}

release_generator() {
  local manifest="$1" pid="$2"
  docker run --rm -v log_pipeline_manifests:/manifests "$GENERATOR_IMAGE" \
    sh -c "touch \"/manifests/${manifest}.release\"" >/dev/null
  wait "$pid" || fail "生成器失败 manifest=$manifest"
}

manifest_total() {
  python3 - "$1" <<'PY'
import json, sys
from pathlib import Path
print(json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))["expected_total"])
PY
}

run_generator() {
  local mode="$1" batch_id="$2" manifest="$3" requests="$4" lines="$5" conc="$6"
  compose run --rm --no-deps -T \
    -e MODE="$mode" -e BATCH_ID="$batch_id" \
    -e REQUESTS="$requests" -e LINES_PER_REQUEST="$lines" -e CONCURRENCY="$conc" \
    -e MANIFEST_PATH="/manifests/$manifest" \
    -e HOLD_SECONDS="$GEN_HOLD_SECONDS" \
    -e RATE_LINES_PER_SEC="$GEN_RATE_LINES_PER_SEC" \
    log-generator >> "$LOG_DIR/generator.log" 2>&1
}

generate_async() {
  local mode="$1" batch_id="$2" manifest="$3" requests="$4" lines="$5" conc="$6"
  compose run --rm --no-deps -T \
    -e MODE="$mode" -e BATCH_ID="$batch_id" \
    -e REQUESTS="$requests" -e LINES_PER_REQUEST="$lines" -e CONCURRENCY="$conc" \
    -e MANIFEST_PATH="/manifests/$manifest" \
    -e HOLD_SECONDS=0 \
    -e RELEASE_PATH="/manifests/${manifest}.release" \
    -e RELEASE_TIMEOUT_SECONDS="$GEN_RELEASE_TIMEOUT_SECONDS" \
    -e RATE_LINES_PER_SEC="$GEN_RATE_LINES_PER_SEC" \
    log-generator >> "$LOG_DIR/generator.log" 2>&1 &
  GEN_PID=$!
}

export_kafka() {
  local dest="$1" total
  total="$(topic_offsets_sum)"
  [ "${total:-0}" -gt 0 ] || fail "topic app-logs 为空，无法导出: $dest"
  compose exec -T kafka /opt/kafka/bin/kafka-console-consumer.sh \
    --bootstrap-server kafka:9092 --topic app-logs --from-beginning \
    --max-messages "$total" --timeout-ms 300000 \
    --property print.key=true --property print.partition=true --property print.value=true \
    --property key.separator='|' > "$dest" 2> "$dest.stderr" || true
  python3 - "$dest" <<'PY'
import sys
from pathlib import Path
text = Path(sys.argv[1]).read_text(encoding="utf-8")
lines = [line for line in text.splitlines() if line.strip() and not line.startswith("Processed a total of ")]
if not lines:
    raise SystemExit(f"Kafka 导出为空: {sys.argv[1]}")
PY
}

verify_kafka() {
  local export_file="$1" manifest="$2" tag="$3"
  shift 3
  log "verify_kafka[$tag]"
  python3 "$ROOT/scripts/log-pipeline/verify_kafka_order.py" \
    --export "$export_file" --manifest "$manifest" "$@" | tee "$LOG_DIR/verify-kafka-$tag.log"
}

verify_loki_retry() {
  local manifest="$1" tag="$2" timeout="${3:-60}" out
  local deadline=$((SECONDS + timeout))
  shift 3
  while (( SECONDS < deadline )); do
    if out="$(python3 "$ROOT/scripts/log-pipeline/verify_loki_batch.py" \
        --loki-url "http://127.0.0.1:$LOKI_PORT" --manifest "$manifest" "$@" 2>&1)"; then
      printf '%s\n' "$out" | tee "$LOG_DIR/verify-loki-$tag.log"
      return 0
    fi
    sleep 1
  done
  echo "FAIL: Loki 校验重试超时（${timeout}s）: $out" >&2
  exit 1
}

count_batch_records() {
  python3 - "$1" "$2" <<'PY'
import json, sys
from pathlib import Path
export_file, batch_id = sys.argv[1], sys.argv[2]
total = 0
for line in Path(export_file).read_text(encoding="utf-8").splitlines():
    if not line.startswith("Partition:"):
        continue
    parts = line.split("|", 2)
    if len(parts) != 3:
        continue
    try:
        obj = json.loads(parts[2])
    except json.JSONDecodeError:
        continue
    if obj.get("batch_id") == batch_id:
        total += 1
print(total)
PY
}

set_shipper_config() {
  local cfg="$1"
  VECTOR_SHIPPER_CONFIG="$cfg" compose up -d --force-recreate --no-deps vector-shipper >/dev/null
  wait_running vector-shipper 60
  sleep 2
}

grafana_curl() {
  curl -fsS --user "$GRAFANA_ADMIN_USER:$GRAFANA_ADMIN_PASSWORD" "$@"
}

# ---------- D0 ----------
d0() {
  section "D0 前置、启动与基线"
  require_cmds
  export PYTHONDONTWRITEBYTECODE=1

  local mem
  mem="$(docker info --format '{{.MemTotal}}')"
  log "Docker/Colima MemTotal=$mem bytes（要求 >= $MIN_MEM_BYTES bytes）"
  if [ "$mem" -lt "$MIN_MEM_BYTES" ]; then
    fail "Colima 内存不足：需要 >= 6GiB，当前 $((mem / 1024 / 1024))MiB；请先增加 Colima 内存后重试，不自动修改全局配置"
  fi

  local port
  for port in "$KAFKA_PORT" "$LOKI_PORT" "$GRAFANA_PORT"; do
    port_free "$port" || fail "宿主端口 $port 已被占用（只允许演练前空闲）"
  done

  log "运行静态校验与离线自测"
  bash "$ROOT/scripts/check-log-pipeline-config.sh" | tee "$LOG_DIR/d0-static.log"
  bash "$ROOT/scripts/test-log-pipeline-config.sh" | tee "$LOG_DIR/d0-negative.log"
  python3 -m unittest "$ROOT/deploy/log-pipeline/generator/test_generate_logs.py" \
    >> "$LOG_DIR/d0-generator-test.log" 2>&1
  python3 "$ROOT/scripts/log-pipeline/test_verify_offline.py" \
    >> "$LOG_DIR/d0-verifier-test.log" 2>&1

  local existing
  existing="$(docker ps -a --filter 'name=^/blog-log-pipeline-' --format '{{.Names}}' || true)"
  [ -z "$existing" ] || fail "已有演练容器残留，先执行显式清理：docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml down -v --remove-orphans"
  existing="$(docker volume ls --format '{{.Name}}' | grep -E '^log_pipeline_(kafka|loki|vector|consumer|grafana|manifests)$' || true)"
  [ -z "$existing" ] || fail "已有演练卷残留，先执行显式清理：docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml down -v --remove-orphans"
  existing="$(docker network ls --filter 'name=^blog-log-pipeline-net$' --format '{{.Name}}' || true)"
  [ -z "$existing" ] || fail "已有演练网络残留，先执行显式清理：docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml down -v --remove-orphans"

  docker ps -a --format '{{.Names}}' | grep -v '^blog-log-pipeline' | sort > "$STATE_DIR/shared-containers.before"
  docker volume ls --format '{{.Name}}' | grep -vE '^log_pipeline_' | sort > "$STATE_DIR/shared-volumes.before"

  compose up -d kafka loki grafana >> "$LOG_DIR/d0-up.log" 2>&1
  wait_healthy kafka 180
  wait_healthy loki 180
  wait_healthy grafana 180
  curl -fsS "http://127.0.0.1:$LOKI_PORT/ready" >/dev/null
  curl -fsS "http://127.0.0.1:$GRAFANA_PORT/api/health" >/dev/null

  compose run --rm --no-deps -T kafka-init > "$LOG_DIR/d0-kafka-init.log" 2>&1
  cat "$LOG_DIR/d0-kafka-init.log"

  compose up -d vector-shipper vector-consumer >> "$LOG_DIR/d0-up.log" 2>&1
  wait_running vector-shipper 60
  wait_running vector-consumer 60
  sleep 2

  compose ps > "$LOG_DIR/d0-ps.log" 2>&1 || true
  docker stats --no-stream --format 'table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}\t{{.MemPerc}}' \
    $(container_id kafka) $(container_id loki) $(container_id grafana) \
    $(container_id vector-shipper) $(container_id vector-consumer) > "$LOG_DIR/d0-stats.log" 2>&1 || true
  docker system df -v > "$LOG_DIR/d0-df.log" 2>&1 || true
  log "D0 OK: 隔离栈已启动；topic 参数由 kafka-init 校验；诊断见 $LOG_DIR"
}

# ---------- D1 ----------
d1() {
  section "D1 夹具、过滤与保序"
  require_stack_running
  compose --profile noise up -d unlabeled-noise >> "$LOG_DIR/d1-noise.log" 2>&1
  wait_running unlabeled-noise 30
  local deadline=$((SECONDS + 30))
  until compose logs --no-color unlabeled-noise 2>&1 | grep -Fq "$SENTINEL"; do
    (( SECONDS < deadline )) || fail "未在 unlabeled-noise stdout 看到哨兵"
    sleep 1
  done
  sleep 2

  local base expected
  base="$(topic_offsets_sum)"
  generate_async fixture fixture fixture.json 8 4 4
  wait_manifest fixture.json "$STATE_DIR/fixture.json"
  expected="$(manifest_total "$STATE_DIR/fixture.json")"
  wait_topic_delta "$base" "$((expected + 1))" 90
  release_generator fixture.json "$GEN_PID"
  export_kafka "$LOG_DIR/d1-fixture-kafka.txt"
  verify_kafka "$LOG_DIR/d1-fixture-kafka.txt" "$STATE_DIR/fixture.json" "d1-fixture" --sentinel "$SENTINEL"
  wait_lag_zero 90
  verify_loki_retry "$STATE_DIR/fixture.json" "d1-fixture" 60 --check-labels --sentinel "$SENTINEL"

  base="$(topic_offsets_sum)"
  generate_async batch d1-batch d1-batch.json 60 4 8
  wait_manifest d1-batch.json "$STATE_DIR/d1-batch.json"
  expected="$(manifest_total "$STATE_DIR/d1-batch.json")"
  wait_topic_delta "$base" "$((expected + 1))" 120
  release_generator d1-batch.json "$GEN_PID"
  export_kafka "$LOG_DIR/d1-batch-kafka.txt"
  verify_kafka "$LOG_DIR/d1-batch-kafka.txt" "$STATE_DIR/d1-batch.json" "d1-batch" \
    --sentinel "$SENTINEL" --min-partitions 3 --batch-total
  wait_lag_zero 120
  verify_loki_retry "$STATE_DIR/d1-batch.json" "d1-batch" 60 --check-labels --sentinel "$SENTINEL"
  log "D1 OK: 夹具与并发批次保序/过滤/控制样本校验通过"
}

# ---------- D2 ----------
d2() {
  section "D2 缓冲、故障与恢复"
  require_stack_running
  wait_lag_zero 120

  # 1) 停消费者形成 5,000×4 积压。
  compose stop vector-consumer >/dev/null
  wait_stopped vector-consumer 60
  local base expected lag
  base="$(topic_offsets_sum)"
  generate_async batch d2-backlog d2-backlog.json 5000 4 16
  wait_manifest d2-backlog.json "$STATE_DIR/d2-backlog.json"
  expected="$(manifest_total "$STATE_DIR/d2-backlog.json")"
  wait_topic_delta "$base" "$((expected + 1))" 240
  release_generator d2-backlog.json "$GEN_PID"
  sleep 2
  lag="$(group_lag)"
  log "D2 backlog lag(before resume)=$lag"
  [ "$lag" -ge "$expected" ] || [ "$lag" = "-1" ] || fail "停消费者后 lag 未增长：实际 $lag，期望 >= ${expected}"
  [ "$lag" != "-1" ] || fail "消费组 blog-log-pipeline 未出现"
  printf '%s\n' "$lag" > "$STATE_DIR/d2-backlog-lag.txt"
  compose start vector-consumer >/dev/null
  wait_running vector-consumer 60
  wait_lag_zero 300
  verify_loki_retry "$STATE_DIR/d2-backlog.json" "d2-backlog" 120

  # 2) 停 Loki，确认消费者不提前提交 offset。
  compose stop loki >/dev/null
  wait_stopped loki 60
  base="$(topic_offsets_sum)"
  generate_async batch d2-loki-down d2-loki-down.json 20 4 4
  wait_manifest d2-loki-down.json "$STATE_DIR/d2-loki-down.json"
  expected="$(manifest_total "$STATE_DIR/d2-loki-down.json")"
  wait_topic_delta "$base" "$((expected + 1))" 120
  release_generator d2-loki-down.json "$GEN_PID"
  sleep 5
  lag="$(group_lag)"
  log "D2 loki-down lag=$lag expected>=$expected"
  [ "$lag" != "-1" ] || fail "停 Loki 后无法读取消费组 lag"
  [ "$lag" -ge "$expected" ] || fail "停 Loki 后消费者提前提交了 offset：lag=$lag expected>=$expected"
  printf '%s\n' "$lag" > "$STATE_DIR/d2-loki-down-lag.txt"
  compose start loki >/dev/null
  wait_healthy loki 180
  wait_lag_zero 240
  verify_loki_retry "$STATE_DIR/d2-loki-down.json" "d2-loki-down" 120

  # 3) 发送中 kill -9 消费者，重启后不丢并记录重复。
  wait_lag_zero 120
  base="$(topic_offsets_sum)"
  generate_async batch d2-crash d2-crash.json 1000 4 8
  wait_topic_delta "$base" 1 60
  local consumer_id
  consumer_id="$(container_id vector-consumer)"
  docker kill -s KILL "$consumer_id" >/dev/null
  wait_manifest d2-crash.json "$STATE_DIR/d2-crash.json"
  expected="$(manifest_total "$STATE_DIR/d2-crash.json")"
  wait_topic_delta "$base" "$((expected + 1))" 180
  release_generator d2-crash.json "$GEN_PID"
  compose start vector-consumer >/dev/null
  wait_running vector-consumer 60
  wait_lag_zero 300
  verify_loki_retry "$STATE_DIR/d2-crash.json" "d2-crash" 120 --allow-duplicates

  # 4) 停 Kafka -> 确认磁盘 buffer -> kill -9 shipper -> 重启 shipper -> 恢复 Kafka。
  wait_lag_zero 120
  base="$(topic_offsets_sum)"
  compose stop kafka >/dev/null
  wait_stopped kafka 60
  run_generator batch d2-shipper-buffer d2-shipper-buffer.json 10 2 4
  copy_manifest d2-shipper-buffer.json "$STATE_DIR/d2-shipper-buffer.json"
  expected="$(manifest_total "$STATE_DIR/d2-shipper-buffer.json")"
  sleep 2
  compose exec -T vector-shipper sh -c 'ls -la /var/lib/vector/buffer/v2/kafka 2>/dev/null; du -sb /var/lib/vector/buffer 2>/dev/null || true' \
    > "$LOG_DIR/d2-vector-buffer.log" 2>&1 || true
  compose exec -T vector-shipper sh -c 'test -n "$(ls -A /var/lib/vector/buffer/v2/kafka 2>/dev/null)"' \
    || fail "Kafka 停机后 Vector 磁盘 buffer 未写入文件"
  docker kill -s KILL "$(container_id vector-shipper)" >/dev/null
  sleep 1
  compose start vector-shipper >/dev/null
  wait_running vector-shipper 60
  sleep 2
  compose logs --no-color vector-shipper > "$LOG_DIR/d2-shipper-logs.log" 2>&1 || true
  compose start kafka >/dev/null
  wait_healthy kafka 180
  wait_topic_delta "$base" "$expected" 180
  export_kafka "$LOG_DIR/d2-shipper-buffer-kafka.txt"
  verify_kafka "$LOG_DIR/d2-shipper-buffer-kafka.txt" "$STATE_DIR/d2-shipper-buffer.json" \
    "d2-shipper-buffer" --allow-duplicates
  wait_lag_zero 180
  verify_loki_retry "$STATE_DIR/d2-shipper-buffer.json" "d2-shipper-buffer" 120 --allow-duplicates

  # 5) 记录 shipper 停机窗口不补采边界（docker_logs 无 checkpoint）。
  base="$(topic_offsets_sum)"
  compose stop vector-shipper >/dev/null
  wait_stopped vector-shipper 60
  run_generator batch d2-shipper-gap d2-shipper-gap.json 2 1 2
  copy_manifest d2-shipper-gap.json "$STATE_DIR/d2-shipper-gap.json"
  compose start vector-shipper >/dev/null
  wait_running vector-shipper 60
  sleep 3
  export_kafka "$LOG_DIR/d2-shipper-gap-kafka.txt"
  if grep -Fq "drill-d2-shipper-gap" "$LOG_DIR/d2-shipper-gap-kafka.txt"; then
    fail "shipper 停机窗口日志不应被补采，但出现在 Kafka"
  fi
  printf 'boundary confirmed: shipper 停机期间产生日志未补采（docker_logs 无 checkpoint）\n' \
    > "$STATE_DIR/d2-shipper-gap.txt"
  log "D2 OK: 积压/loki 故障/消费者强杀/shipper 缓冲均验证；停机窗口不补采边界已记录"
}

# ---------- D3 ----------
d3() {
  section "D3 acks=0/1/all 对比"
  require_stack_running
  compose stop vector-consumer >/dev/null || true
  wait_stopped vector-consumer 60 || true
  local tsv="$STATE_DIR/d3-throughput.tsv"
  printf 'acks\tround\tbatch_id\texpected\tactual\tseconds\trps\tverifier_rc\n' > "$tsv"

  local acks round
  for acks in 0 1 all; do
    set_shipper_config "vector-shipper.acks-$acks.yaml"
    for round in 1 2 3; do
      local batch_id="d3-a${acks}-r${round}" manifest="d3-a${acks}-r${round}.json"
      local base start end expected actual seconds rps rc=0
      base="$(topic_offsets_sum)"
      start="$(now_ts)"
      generate_async batch "$batch_id" "$manifest" 5000 4 16
      # 20,000 条批次 + 末尾 stderr 摘要 1 条；摘要最后写入，可作为流尾标记。
      wait_topic_round "$base" $((20000 + 1)) 180
      end="$ROUND_END_TS"
      release_generator "$manifest" "$GEN_PID"
      copy_manifest "$manifest" "$STATE_DIR/$manifest"
      expected="$(manifest_total "$STATE_DIR/$manifest")"
      export_kafka "$LOG_DIR/d3-${batch_id}-kafka.txt"
      if ! python3 "$ROOT/scripts/log-pipeline/verify_kafka_order.py" \
          --export "$LOG_DIR/d3-${batch_id}-kafka.txt" --manifest "$STATE_DIR/$manifest" \
          --allow-duplicates --batch-total > "$LOG_DIR/verify-kafka-d3-${batch_id}.log" 2>&1; then
        rc=1
      fi
      actual="$(count_batch_records "$LOG_DIR/d3-${batch_id}-kafka.txt" "$batch_id")"
      seconds="$(python3 - "$start" "$end" <<'PY'
import sys
print(f"{float(sys.argv[2]) - float(sys.argv[1]):.3f}")
PY
)"
      rps="$(python3 - "$actual" "$seconds" <<'PY'
import sys
print(f"{int(sys.argv[1]) / float(sys.argv[2]):.1f}")
PY
)"
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$acks" "$round" "$batch_id" "$expected" "$actual" "$seconds" "$rps" "$rc" >> "$tsv"
      log "D3 throughput acks=$acks round=$round expected=$expected records=$actual seconds=$seconds rps=$rps verify_rc=$rc"
      if [ "$rc" -ne 0 ] || [ "$actual" -ne "$expected" ]; then
        fail "D3 吞吐固定负载校验失败 batch=$batch_id expected=$expected actual=$actual verify_rc=$rc"
      fi
    done
  done

  python3 - "$tsv" <<'PY' | tee "$STATE_DIR/d3-throughput-summary.txt"
import csv, statistics, sys
rows = list(csv.DictReader(open(sys.argv[1], encoding="utf-8"), delimiter="\t"))
for acks in ("0", "1", "all"):
    subset = [r for r in rows if r["acks"] == acks]
    vals = [float(r["rps"]) for r in subset]
    if vals:
        expected = sum(int(r["expected"]) for r in subset)
        actual = sum(int(r["actual"]) for r in subset)
        print(
            f"acks={acks} median_rps={statistics.median(vals):.1f} rounds={len(vals)} "
            f"expected_total={expected} actual_total={actual} lost={expected - actual}"
        )
PY

  # broker 非优雅停机对比。
  local fail_tsv="$STATE_DIR/d3-broker-failure.tsv"
  printf 'acks\tbatch_id\texpected\tactual\tverifier_rc\n' > "$fail_tsv"
  for acks in 0 1 all; do
    set_shipper_config "vector-shipper.acks-$acks.yaml"
    local batch_id="d3-fail-a${acks}" manifest="d3-fail-a${acks}.json"
    local base expected actual rc=0
    base="$(topic_offsets_sum)"
    generate_async batch "$batch_id" "$manifest" 5000 4 16
    # 等约一半批次进入 topic 后非优雅停机；生成器保持存活，让剩余日志进入
    # shipper 的磁盘 buffer，再释放容器并恢复 broker。
    wait_topic_delta "$base" 10000 60
    compose kill kafka >/dev/null 2>&1 || true
    sleep 5
    release_generator "$manifest" "$GEN_PID"
    copy_manifest "$manifest" "$STATE_DIR/$manifest"
    expected="$(manifest_total "$STATE_DIR/$manifest")"
    sleep 5
    compose start kafka >/dev/null
    wait_healthy kafka 180
    sleep 5
    wait_topic_settled 120 10
    export_kafka "$LOG_DIR/d3-${batch_id}-kafka.txt"
    actual="$(count_batch_records "$LOG_DIR/d3-${batch_id}-kafka.txt" "$batch_id")"
    if ! python3 "$ROOT/scripts/log-pipeline/verify_kafka_order.py" \
        --export "$LOG_DIR/d3-${batch_id}-kafka.txt" --manifest "$STATE_DIR/$manifest" \
        --allow-duplicates --batch-total > "$LOG_DIR/d3-${batch_id}-verify.log" 2>&1; then
      rc=1
    fi
    printf '%s\t%s\t%s\t%s\t%s\n' "$acks" "$batch_id" "$expected" "$actual" "$rc" >> "$fail_tsv"
    log "D3 broker-failure acks=$acks expected=$expected actual=$actual verify_rc=$rc"
  done
  set_shipper_config "vector-shipper.acks-all.yaml"
  compose start vector-consumer >/dev/null
  wait_running vector-consumer 60
  log "D3 OK: 吞吐与 broker 故障对比已记录到 $tsv 与 ${fail_tsv}（消费者已恢复，后台追平积压）"
}

# ---------- D4 ----------
d4() {
  section "D4 Loki/Grafana 查询与标签"
  require_stack_running
  [ -f "$STATE_DIR/fixture.json" ] || fail "缺少 state/fixture.json；请先运行 d1"

  grafana_curl "http://127.0.0.1:$GRAFANA_PORT/api/datasources" > "$LOG_DIR/d4-grafana-datasources.json"
  python3 - "$LOG_DIR/d4-grafana-datasources.json" <<'PY'
import json, sys
items = json.load(open(sys.argv[1], encoding="utf-8"))
assert isinstance(items, list) and len(items) == 1, f"Grafana 数据源必须唯一: {items!r}"
ds = items[0]
assert ds.get("type") == "loki" and ds.get("uid") == "loki", ds
assert ds.get("url") == "http://loki:3100", ds
assert ds.get("isDefault") is True, ds
print("Grafana datasource OK:", ds.get("name"), ds.get("uid"), ds.get("url"), ds.get("isDefault"))
PY

  verify_loki_retry "$STATE_DIR/fixture.json" "d4-trace" 60 --check-labels --trace-id trace-123 --sentinel "$SENTINEL"

  local start_ns end_ns
  start_ns="$(python3 -c 'import time; print(int((time.time()-3600)*1e9))')"
  end_ns="$(python3 -c 'import time; print(int((time.time()+600)*1e9))')"
  grafana_curl --get \
    --data-urlencode 'query={job="blog"} | json | request_id="trace-123"' \
    --data-urlencode "start=$start_ns" --data-urlencode "end=$end_ns" \
    --data-urlencode "limit=100" \
    "http://127.0.0.1:$GRAFANA_PORT/api/datasources/proxy/uid/loki/loki/api/v1/query_range" \
    > "$LOG_DIR/d4-grafana-trace.json"
  python3 - "$LOG_DIR/d4-grafana-trace.json" <<'PY'
import json, sys
payload = json.load(open(sys.argv[1], encoding="utf-8"))
assert payload.get("status") == "success", payload
from datetime import datetime
rows = []
for stream in payload["data"]["result"]:
    for ts_ns, line in stream.get("values", []):
        obj = json.loads(line)
        assert obj.get("request_id") == "trace-123", obj
        for field in ("level", "msg", "component", "time"):
            assert field in obj, f"Grafana trace 日志缺字段 {field}: {obj!r}"
        app_time = datetime.fromisoformat(obj["time"].replace("Z", "+00:00"))
        rows.append((int(ts_ns), app_time, obj.get("seq")))
# Loki 时间戳毫秒截断，同一毫秒内用应用微秒 time 字段还原顺序。
rows.sort(key=lambda row: (row[0], row[1]))
seqs = [seq for _, _, seq in rows]
assert seqs == [1, 2, 3, 4], f"Grafana trace 链顺序不符: {seqs}"
print("Grafana trace query OK: seqs=", seqs)
PY

  curl -fsS "http://127.0.0.1:$LOKI_PORT/loki/api/v1/labels?start=$start_ns&end=$end_ns" \
    > "$LOG_DIR/d4-loki-labels.json"
  python3 - "$LOG_DIR/d4-loki-labels.json" "$LOKI_PORT" <<'PY'
import json, sys, urllib.request
payload = json.load(open(sys.argv[1], encoding="utf-8"))
labels = set(payload.get("data", []))
assert labels <= {"job", "service"}, f"Loki 出现高基数/额外标签: {sorted(labels)}"
print("Loki labels OK:", sorted(labels))
PY
  log "D4 OK: Grafana/Loki trace-123 查询与低基数标签校验通过"
}

# ---------- D5 ----------
d5() {
  section "D5 保留、持久与清理"
  require_stack_running

  compose exec -T kafka /opt/kafka/bin/kafka-topics.sh \
    --bootstrap-server kafka:9092 --describe --topic app-logs \
    | tee "$LOG_DIR/d5-topic-describe-before.log"
  python3 - "$LOG_DIR/d5-topic-describe-before.log" <<'PY'
import sys
from pathlib import Path
text = Path(sys.argv[1]).read_text(encoding="utf-8")
for expected in ("PartitionCount: 3", "ReplicationFactor: 1",
                 "retention.ms=3600000", "retention.bytes=1073741824",
                 "segment.bytes=134217728", "min.insync.replicas=1",
                 "cleanup.policy=delete"):
    assert expected in text, f"topic describe 缺少 {expected}: {text}"
print("topic retention/partition config OK")
PY

  # stop/start 保留卷数据。
  local offsets_before
  offsets_before="$(topic_offsets_sum)"
  compose stop kafka loki >/dev/null
  wait_stopped kafka 60
  wait_stopped loki 60
  compose start kafka loki >/dev/null
  wait_healthy kafka 180
  wait_healthy loki 180
  wait_running vector-consumer 60
  wait_running vector-shipper 60
  local offsets_after
  offsets_after="$(topic_offsets_sum)"
  [ "$offsets_after" -ge "$offsets_before" ] || fail "stop/start 后 Kafka 数据丢失：before=$offsets_before after=$offsets_after"
  verify_loki_retry "$STATE_DIR/fixture.json" "d5-persist" 120 --check-labels --sentinel "$SENTINEL"
  log "D5 stop/start persistence OK: kafka offsets before=$offsets_before after=$offsets_after"

  # 短 TTL 过期验证：临时用 5s 检查间隔重建 Kafka，仅在临时 topic 上验证后还原。
  ( export KAFKA_RETENTION_CHECK_INTERVAL_MS=5000; compose up -d --force-recreate --no-deps kafka >/dev/null )
  wait_healthy kafka 180
  sleep 2
  compose exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:9092 \
    --create --if-not-exists --topic app-logs-expiry --partitions 1 --replication-factor 1 \
    --config retention.ms=6000 --config segment.ms=2000 \
    --config cleanup.policy=delete > "$LOG_DIR/d5-expiry-create.log" 2>&1
  compose exec -T kafka sh -c 'printf "expiry-marker-%s\n" "$(date +%s)"' \
    > "$LOG_DIR/d5-expiry-marker.log" 2>&1
  local marker end_offset deadline earliest expiry_start
  marker="$(cat "$LOG_DIR/d5-expiry-marker.log")"
  compose exec -T kafka /opt/kafka/bin/kafka-console-producer.sh \
    --bootstrap-server kafka:9092 --topic app-logs-expiry <<<"$marker" >/dev/null 2>&1
  compose exec -T kafka /opt/kafka/bin/kafka-console-consumer.sh \
    --bootstrap-server kafka:9092 --topic app-logs-expiry --from-beginning --timeout-ms 3000 \
    > "$LOG_DIR/d5-expiry-before.log" 2>/dev/null || true
  grep -Fq "$marker" "$LOG_DIR/d5-expiry-before.log" || fail "短 TTL topic 写入后未读到标记"
  end_offset="$(compose exec -T kafka /opt/kafka/bin/kafka-get-offsets.sh \
    --bootstrap-server kafka:9092 --topic app-logs-expiry --time -1 \
    | awk -F: 'NR==1{print $3}')"
  [ "${end_offset:-0}" -ge 1 ] || fail "短 TTL topic end offset 异常: ${end_offset:-none}"
  # 保留清理周期受 broker 调度影响，轮询最早 offset 直到段被删除，避免固定 sleep 竞态。
  expiry_start=$SECONDS
  deadline=$((SECONDS + 60))
  earliest=0
  while (( SECONDS < deadline )); do
    earliest="$(compose exec -T kafka /opt/kafka/bin/kafka-get-offsets.sh \
      --bootstrap-server kafka:9092 --topic app-logs-expiry --time -2 \
      | awk -F: 'NR==1{print $3}')"
    if [ "${earliest:-0}" -ge "$end_offset" ]; then
      break
    fi
    sleep 2
  done
  if [ "${earliest:-0}" -lt "$end_offset" ]; then
    fail "短 TTL 过期等待超时（60s）：最早 offset=${earliest:-?}，期望 >= $end_offset"
  fi
  compose exec -T kafka /opt/kafka/bin/kafka-console-consumer.sh \
    --bootstrap-server kafka:9092 --topic app-logs-expiry --from-beginning --timeout-ms 3000 \
    > "$LOG_DIR/d5-expiry-after.log" 2>/dev/null || true
  if grep -Fq "$marker" "$LOG_DIR/d5-expiry-after.log"; then
    fail "短 TTL 过期后仍能读到标记"
  fi
  compose exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:9092 \
    --delete --topic app-logs-expiry >/dev/null 2>&1 || true
  log "D5 short TTL expiry OK: marker expired after $((SECONDS - expiry_start))s (earliest_offset=$earliest) and topic deleted"

  # 还原默认 broker 保留检查间隔，确认 app-logs 参数恢复默认。
  compose up -d --force-recreate --no-deps kafka >/dev/null
  wait_healthy kafka 180
  sleep 2
  compose run --rm --no-deps -T kafka-init > "$LOG_DIR/d5-kafka-init-restore.log" 2>&1
  compose exec -T kafka /opt/kafka/bin/kafka-topics.sh \
    --bootstrap-server kafka:9092 --describe --topic app-logs \
    | tee "$LOG_DIR/d5-topic-describe-after.log"

  compose ps > "$LOG_DIR/d5-ps-before-cleanup.log" 2>&1 || true
  docker stats --no-stream --format 'table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}\t{{.MemPerc}}' \
    > "$LOG_DIR/d5-stats.log" 2>&1 || true
  docker system df -v > "$LOG_DIR/d5-df.log" 2>&1 || true

  compose --profile noise down -v --remove-orphans > "$LOG_DIR/d5-down.log" 2>&1
  local leftover
  leftover="$(docker ps -a --filter 'name=^/blog-log-pipeline-' --format '{{.Names}}' || true)"
  [ -z "$leftover" ] || fail "清理后仍有演练容器残留: $leftover"
  leftover="$(docker volume ls --format '{{.Name}}' | grep -E '^log_pipeline_(kafka|loki|vector|consumer|grafana|manifests)$' || true)"
  [ -z "$leftover" ] || fail "清理后仍有演练卷残留: $leftover"
  leftover="$(docker network ls --filter 'name=^blog-log-pipeline-net$' --format '{{.Name}}' || true)"
  [ -z "$leftover" ] || fail "清理后仍有演练网络残留: $leftover"

  [ -f "$STATE_DIR/shared-containers.before" ] || fail "缺少 D0 共享容器基线；请先运行 d0 再运行 D5"
  docker ps -a --format '{{.Names}}' | grep -v '^blog-log-pipeline' | sort > "$STATE_DIR/shared-containers.after"
  docker volume ls --format '{{.Name}}' | grep -vE '^log_pipeline_' | sort > "$STATE_DIR/shared-volumes.after"
  diff -u "$STATE_DIR/shared-containers.before" "$STATE_DIR/shared-containers.after" \
    || fail "共享容器基线发生变化"
  diff -u "$STATE_DIR/shared-volumes.before" "$STATE_DIR/shared-volumes.after" \
    || fail "共享卷基线发生变化"
  log "D5 OK: 保留参数、stop/start 持久、短 TTL 过期、显式清理与共享基线核对全部通过"
}

case "${1:-all}" in
  d0) d0 ;;
  d1) d1 ;;
  d2) d2 ;;
  d3) d3 ;;
  d4) d4 ;;
  d5) d5 ;;
  all)
    d0
    d1
    d2
    d3
    d4
    d5
    ;;
  *)
    echo "用法: $0 [d0|d1|d2|d3|d4|d5|all]" >&2
    exit 2
    ;;
esac
