#!/usr/bin/env bash
# 日志演练配置静态校验的临时副本负例：每个用例只修改 mktemp 副本，不触碰工作区。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

make_copy() {
  local dest="$1"
  mkdir -p "$dest/deploy/log-pipeline"
  cp -R "$ROOT/deploy/log-pipeline/." "$dest/deploy/log-pipeline/"
}

run_case() {
  local name="$1" expected="$2" mutation="$3"
  local case_root="$TMP_ROOT/$name"
  make_copy "$case_root"
  python3 - "$case_root" "$mutation" <<'PY'
import sys
from pathlib import Path

root = Path(sys.argv[1])
mutation = sys.argv[2]
lp = root / "deploy" / "log-pipeline"


def rewrite(rel, old, new, count=-1):
    path = lp / rel
    text = path.read_text()
    if old not in text:
        raise SystemExit(f"mutation pattern missing in {rel}: {old!r}")
    path.write_text(text.replace(old, new, count))


def rewrite_all(pattern, old, new):
    for path in lp.glob(pattern):
        text = path.read_text()
        if old not in text:
            raise SystemExit(f"mutation pattern missing in {path.name}: {old!r}")
        path.write_text(text.replace(old, new))


if mutation == "missing_label_filter":
    rewrite("vector-shipper.yaml",
            "    include_labels:\n      - log_pipeline=drill\n", "")
elif mutation == "non_loopback_port":
    rewrite("compose.yml",
            '"127.0.0.1:${KAFKA_PORT:-29092}:29092"',
            '"0.0.0.0:${KAFKA_PORT:-29092}:29092"', 1)
elif mutation == "missing_retention":
    rewrite("kafka-init.sh", "  --config retention.ms=3600000 \\\n", "")
elif mutation == "shared_project":
    rewrite("compose.yml", "name: blog-log-pipeline", "name: homework4", 1)
elif mutation == "shared_volume":
    rewrite("compose.yml",
            "  log_pipeline_kafka:\n    name: log_pipeline_kafka",
            "  log_pipeline_kafka:\n    name: homework4_kafka", 1)
elif mutation == "latest_image":
    rewrite("compose.yml", "timberio/vector:0.64.0-debian", "timberio/vector:latest")
elif mutation == "docker_socket_writable":
    rewrite("compose.yml",
            "/var/run/docker.sock:/var/run/docker.sock:ro",
            "/var/run/docker.sock:/var/run/docker.sock:rw", 1)
elif mutation == "missing_acks_variant":
    (lp / "vector-shipper.acks-1.yaml").unlink()
elif mutation == "high_cardinality_label":
    rewrite("vector-consumer.yaml",
            '      job: "blog"\n',
            '      job: "blog"\n      request_id: "{{ request_id }}"\n', 1)
elif mutation == "wrong_loki_endpoint":
    rewrite("vector-consumer.yaml",
            "    endpoint: http://loki:3100\n",
            "    endpoint: http://loki:3100/loki/api/v1/push\n", 1)
elif mutation == "loki_retention":
    rewrite("loki.yml", "  retention_period: 24h", "  retention_period: 1h", 1)
elif mutation == "discover_service_name":
    rewrite("loki.yml", "  discover_service_name: []", "  discover_service_name: [service]", 1)
elif mutation == "shard_streams":
    rewrite("loki.yml",
            "  shard_streams:\n    enabled: false\n",
            "  shard_streams:\n    enabled: true\n", 1)
elif mutation == "vector_port":
    rewrite("compose.yml",
            "    container_name: blog-log-pipeline-vector-consumer\n",
            "    container_name: blog-log-pipeline-vector-consumer\n"
            "    ports:\n      - \"127.0.0.1:19091:19091\"\n", 1)
elif mutation == "grafana_second_datasource":
    path = lp / "grafana" / "provisioning" / "datasources" / "loki.yml"
    path.write_text(path.read_text() + """
  - name: Extra
    type: loki
    uid: extra
    url: http://loki:3100
""")
elif mutation == "shared_label":
    rewrite("compose.yml",
            '    labels:\n      log_pipeline: "drill"\n',
            '    labels:\n      blog_logs: "drill"\n', 1)
elif mutation == "missing_dedupe":
    # 破坏映射字段集合，静态校验必须拒绝。
    rewrite_all("vector-shipper*.yaml",
                "        - container_id\n        - stream\n        - message\n        - timestamp\n",
                "        - message\n")
else:
    raise SystemExit(f"unknown mutation {mutation}")
PY
  local out rc=0
  out="$(LOG_PIPELINE_ROOT="$case_root" bash "$ROOT/scripts/check-log-pipeline-config.sh" 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    echo "FAIL [$name]: 负例应返回非零" >&2
    exit 1
  fi
  if ! grep -Fq "$expected" <<<"$out"; then
    echo "FAIL [$name]: 错误信息未包含预期片段：$expected" >&2
    echo "$out" >&2
    exit 1
  fi
  echo "ok [$name] rc=$rc: $expected"
}

run_case missing_label_filter "缺少 log_pipeline=drill 标签过滤" missing_label_filter
run_case non_loopback_port "端口绑定必须仅 127.0.0.1" non_loopback_port
run_case missing_retention "缺少 topic 保留参数" missing_retention
run_case shared_project "项目名必须为 blog-log-pipeline" shared_project
run_case shared_volume "卷必须独立命名" shared_volume
run_case latest_image "镜像不得使用 latest" latest_image
run_case docker_socket_writable "Docker socket 仅允许 vector-shipper 只读挂载" docker_socket_writable
run_case missing_acks_variant "缺少 acks 变体" missing_acks_variant
run_case high_cardinality_label "Loki 标签禁止高基数" high_cardinality_label
run_case wrong_loki_endpoint "Loki endpoint 必须为基地址" wrong_loki_endpoint
run_case loki_retention "Loki 保留期必须为 24–48h" loki_retention
run_case discover_service_name "必须关闭 Loki discover_service_name" discover_service_name
run_case shard_streams "必须关闭 Loki shard_streams" shard_streams
run_case vector_port "Vector 不得发布宿主端口" vector_port
run_case grafana_second_datasource "Grafana 数据源必须唯一" grafana_second_datasource
run_case shared_label "演练栈不得复用共享 blog_logs 标签" shared_label
run_case missing_dedupe "dedupe 必须按原始事件全字段匹配" missing_dedupe

echo "OK: 日志演练配置负例全部按预期非零退出（未改动工作区）"
