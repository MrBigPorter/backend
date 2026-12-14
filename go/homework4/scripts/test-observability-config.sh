#!/usr/bin/env bash
# 观测配置静态校验的临时副本负例：每个用例只修改 mktemp 副本，不触碰工作区。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

make_copy() {
  local dest="$1"
  mkdir -p "$dest/deploy" "$dest/docs" "$dest/scripts"
  cp "$ROOT/docker-compose.yml" "$dest/docker-compose.yml"
  cp "$ROOT/deploy/compose.base.yml" "$ROOT/deploy/compose.prod.yml" "$ROOT/deploy/compose.staging.yml" \
     "$ROOT/deploy/runtime.env.example" "$dest/deploy/"
  cp -R "$ROOT/deploy/observability" "$dest/deploy/observability"
  cp "$ROOT/docs/runbook.md" "$dest/docs/runbook.md"
  cp "$ROOT/scripts/check-observability-config.sh" "$dest/scripts/check-observability-config.sh"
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


def rewrite(rel, old, new, count=-1):
    path = root / rel
    text = path.read_text()
    if old not in text:
        raise SystemExit(f"mutation pattern missing in {rel}: {old!r}")
    path.write_text(text.replace(old, new, count))


if mutation == "missing_label":
    rewrite("docker-compose.yml", "blog_logs: mail-worker", "blog_logs: bad")
elif mutation == "worker_not_observability":
    rewrite("docker-compose.yml",
            "    labels:\n      blog_logs: relay\n    networks: [default, observability]",
            "    labels:\n      blog_logs: relay\n    networks: [default]")
elif mutation == "deploy_missing_label":
    rewrite("deploy/compose.base.yml", "blog_logs: transcode-worker", "blog_logs: worker")
elif mutation == "worker_metrics_bind_localhost":
    rewrite("docker-compose.yml", "METRICS_BIND: 0.0.0.0:9091", "METRICS_BIND: 127.0.0.1:9091", 1)
elif mutation == "worker_host_port":
    rewrite("docker-compose.yml",
            "    labels:\n      blog_logs: mail-worker\n",
            "    ports:\n      - \"127.0.0.1:19091:9091\"\n    labels:\n      blog_logs: mail-worker\n")
elif mutation == "worker_bind_all_interfaces":
    rewrite("docker-compose.yml",
            "    labels:\n      blog_logs: mail-worker\n",
            "    ports:\n      - \"0.0.0.0:19091:9091\"\n    labels:\n      blog_logs: mail-worker\n")
elif mutation == "prom_target_wrong":
    rewrite("deploy/observability/prometheus.dev.yml", "outbox-relay:9091", "outbox-relay:9999")
elif mutation == "missing_alert":
    rewrite("deploy/observability/alerts.yml", "alert: WorkerDlqAdded", "alert: WorkerDlqRemoved")
elif mutation == "alloy_hardcoded_api":
    rewrite("deploy/observability/alloy.alloy", 'values = ["blog_logs"]', 'values = ["blog_logs=api"]')
elif mutation == "dashboard_missing_panel_metric":
    rewrite("deploy/observability/grafana/dashboards/worker-pipeline.json", "worker_inflight", "worker_gone")
elif mutation == "exporter_host_port":
    rewrite("deploy/observability/compose.observability.yml",
            '  kafka-exporter:\n    image: danielqsj/kafka-exporter:v1.7.0\n',
            '  kafka-exporter:\n    image: danielqsj/kafka-exporter:v1.7.0\n    ports:\n      - "9308:9308"\n')
elif mutation == "kafka_on_observability":
    rewrite("docker-compose.yml", "    networks: [default, observability]", "    networks: [default, observability]")
    path = root / "docker-compose.yml"
    text = path.read_text().replace("  kafka:\n", "  kafka:\n    networks: [default, observability]\n", 1)
    path.write_text(text)
elif mutation == "missing_runbook_anchor":
    rewrite("docs/runbook.md", "### WorkerDown\n", "### WorkerDownGone\n")
elif mutation == "workerdown_inhibits_kafka":
    rewrite("deploy/observability/alertmanager.yml",
            '      - alertname=~"WorkerHeartbeatStale|WorkerBacklogSampleStale|OutboxBacklogStuck|MailDeliveryBacklogStuck|TranscodeBacklogStuck"',
            '      - alertname=~"WorkerHeartbeatStale|WorkerBacklogSampleStale|OutboxBacklogStuck|MailDeliveryBacklogStuck|TranscodeBacklogStuck|KafkaConsumerLagHigh"')
else:
    raise SystemExit(f"unknown mutation {mutation}")
PY
  local out rc=0
  out="$(OBSERVABILITY_ROOT="$case_root" bash "$ROOT/scripts/check-observability-config.sh" 2>&1)" || rc=$?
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

run_case missing_label "缺少 blog_logs=mail-worker 标签" missing_label
run_case worker_not_observability "worker outbox-relay 未加入 observability 网络" worker_not_observability
run_case deploy_missing_label "worker worker 缺少 blog_logs=transcode-worker 标签" deploy_missing_label
run_case worker_metrics_bind_localhost "未设置 METRICS_BIND=0.0.0.0:9091" worker_metrics_bind_localhost
run_case worker_host_port "不得发布宿主端口" worker_host_port
run_case worker_bind_all_interfaces "host_ip 必须为 127.0.0.1" worker_bind_all_interfaces
run_case prom_target_wrong "目标必须为 outbox-relay:9091" prom_target_wrong
run_case missing_alert "缺少告警规则 WorkerDlqAdded" missing_alert
run_case alloy_hardcoded_api "discovery filter 应为 blog_logs" alloy_hardcoded_api
run_case dashboard_missing_panel_metric "worker_inflight" dashboard_missing_panel_metric
run_case exporter_host_port "kafka-exporter 不得发布宿主端口" exporter_host_port
run_case kafka_on_observability "kafka 不得加入 observability 网络" kafka_on_observability
run_case missing_runbook_anchor "runbook 锚点不存在 #workerdown" missing_runbook_anchor
run_case workerdown_inhibits_kafka "不得抑制 Kafka lag/exporter 告警" workerdown_inhibits_kafka

echo "OK: 观测配置负例全部按预期非零退出（未改动工作区）"
