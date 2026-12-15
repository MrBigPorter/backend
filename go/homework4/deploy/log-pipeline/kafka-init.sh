#!/bin/sh
# 幂等创建并校验演练 topic app-logs；任何参数不符即非零退出。
set -eu

BOOTSTRAP="${KAFKA_BOOTSTRAP:-kafka:9092}"
TOPIC="${TOPIC:-app-logs}"
KAFKA_BIN="${KAFKA_BIN:-/opt/kafka/bin}"

# 保留参数常量（静态校验也会检查这些值）。
"$KAFKA_BIN/kafka-topics.sh" --bootstrap-server "$BOOTSTRAP" \
  --create --if-not-exists \
  --topic "$TOPIC" \
  --partitions 3 \
  --replication-factor 1 \
  --config min.insync.replicas=1 \
  --config retention.ms=3600000 \
  --config retention.bytes=1073741824 \
  --config segment.bytes=134217728 \
  --config cleanup.policy=delete

desc="$("$KAFKA_BIN/kafka-topics.sh" --bootstrap-server "$BOOTSTRAP" --describe --topic "$TOPIC")"
printf '%s\n' "$desc"

partitions="$(printf '%s\n' "$desc" | sed -n 's/.*PartitionCount:[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n 1)"
replicas="$(printf '%s\n' "$desc" | sed -n 's/.*ReplicationFactor:[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n 1)"
configs="$(printf '%s\n' "$desc" | sed -n 's/.*Configs:[[:space:]]*//p' | head -n 1)"

[ "$partitions" = "3" ] || { echo "topic $TOPIC partitions=$partitions, expected 3" >&2; exit 1; }
[ "$replicas" = "1" ] || { echo "topic $TOPIC replication_factor=$replicas, expected 1" >&2; exit 1; }

for expected in \
  min.insync.replicas=1 \
  retention.ms=3600000 \
  retention.bytes=1073741824 \
  segment.bytes=134217728 \
  cleanup.policy=delete
do
  printf '%s\n' "$configs" | tr ',' '\n' | grep -Fx "$expected" >/dev/null || {
    echo "topic $TOPIC 缺少 topic 参数: $expected (actual Configs: $configs)" >&2
    exit 1
  }
done

echo "topic $TOPIC 校验通过: partitions=3 replication_factor=1 Configs=$configs"
