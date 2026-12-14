#!/usr/bin/env bash
# 观测配置静态校验：解析根与 deploy 的 compose，检查配置约束与规则文件。
# 不依赖 jq，仅用 docker compose 与 python3；不启动任何容器。
set -euo pipefail

ROOT="${OBSERVABILITY_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
OBS_DIR="$ROOT/deploy/observability"

if [ ! -f "$ROOT/docker-compose.yml" ] || [ ! -f "$ROOT/deploy/compose.base.yml" ] || [ ! -d "$OBS_DIR" ]; then
  echo "找不到观测配置：检查 $ROOT（可用 OBSERVABILITY_ROOT 指向副本）" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

docker compose -f "$ROOT/docker-compose.yml" --profile observability config --format json > "$TMP_DIR/root.json"
(
  cd "$ROOT/deploy"
  docker compose -f compose.base.yml -f compose.prod.yml --profile full --profile observability config --format json
) > "$TMP_DIR/deploy.json"

python3 - "$ROOT" "$TMP_DIR/root.json" "$TMP_DIR/deploy.json" <<'PY'
import json
import os
import re
import sys

root, root_json, deploy_json = sys.argv[1:]
obs_dir = os.path.join(root, "deploy", "observability")
errors = []


def fail(message):
    errors.append(message)


def read(rel_path):
    path = os.path.join(root, rel_path)
    try:
        with open(path, encoding="utf-8") as f:
            return f.read()
    except OSError as exc:
        fail(f"读取失败 {rel_path}: {exc}")
        return ""


def require(condition, message):
    if not condition:
        fail(message)


OBS_SERVICES = ["loki", "alloy", "grafana", "prometheus", "alertmanager", "kafka-exporter"]
OBS_VOLUMES = ["loki_data", "prom_data", "grafana_data", "alertmanager_data"]
WORKER_LOGICAL = {
    "root": {
        "outbox-relay": "relay",
        "transcode-worker": "transcode-worker",
        "mail-worker": "mail-worker",
    },
    "deploy": {
        "relay": "relay",
        "worker": "transcode-worker",
        "mail-worker": "mail-worker",
    },
}
WORKER_SERVICES = ["relay", "transcode-worker", "mail-worker"]


def bind_targets(service):
    targets = {}
    for vol in service.get("volumes") or []:
        if vol.get("type") == "bind":
            targets[vol.get("target")] = vol.get("source")
    return targets


def default_label(service):
    labels = service.get("labels") or {}
    if isinstance(labels, list):
        for item in labels:
            if isinstance(item, str) and item.startswith("blog_logs="):
                return item.split("=", 1)[1]
        return None
    return labels.get("blog_logs")


def env_value(service, key):
    env = service.get("environment") or {}
    if isinstance(env, list):
        for item in env:
            if isinstance(item, str) and item.startswith(key + "="):
                return item.split("=", 1)[1]
        return None
    return env.get(key)


for label, json_path in (("root", root_json), ("deploy", deploy_json)):
    with open(json_path, encoding="utf-8") as f:
        config = json.load(f)
    services = config.get("services") or {}

    for name in OBS_SERVICES:
        svc = services.get(name)
        if svc is None:
            fail(f"{label}: 缺少服务 {name}")
            continue
        profiles = svc.get("profiles") or []
        require("observability" in profiles, f"{label}: 服务 {name} 未启用 profile observability")

    for name in OBS_VOLUMES:
        require(name in (config.get("volumes") or {}), f"{label}: 缺少命名卷 {name}")

    # 所有宿主发布端口都必须显式只绑回环地址。
    for name, svc in services.items():
        for port in svc.get("ports") or []:
            host_ip = port.get("host_ip")
            if host_ip != "127.0.0.1":
                fail(
                    f"{label}: 服务 {name} 端口 {port.get('published')}:{port.get('target')} "
                    f"host_ip 必须为 127.0.0.1（实际 {host_ip!r}）"
                )

    # 观测服务之间/外向网络连通。
    for name in OBS_SERVICES:
        svc = services.get(name) or {}
        nets = svc.get("networks") or {}
        require("observability" in nets, f"{label}: 服务 {name} 未加入 observability 网络")

    am_nets = (services.get("alertmanager") or {}).get("networks") or {}
    require("egress" in am_nets, f"{label}: alertmanager 未加入 egress 网络（无法发 SMTP）")

    # kafka-exporter：固定版本、无宿主端口、仅观测网络 + broker 网络，过滤消费组/topic。
    exporter = services.get("kafka-exporter") or {}
    broker_net = "default" if label == "root" else "internal"
    exporter_nets = set((exporter.get("networks") or {}).keys())
    require(
        exporter_nets == {"observability", broker_net},
        f"{label}: kafka-exporter 网络必须为 observability+{broker_net}（实际 {sorted(exporter_nets)}）",
    )
    require(
        (exporter.get("image") or "").startswith("danielqsj/kafka-exporter:v1.7.0"),
        f"{label}: kafka-exporter 镜像必须固定为 danielqsj/kafka-exporter:v1.7.0",
    )
    require(not (exporter.get("ports") or []), f"{label}: kafka-exporter 不得发布宿主端口")
    exporter_cmd = exporter.get("command") or []
    if isinstance(exporter_cmd, str):
        exporter_cmd = exporter_cmd.split()
    cmd_text = " ".join(str(item) for item in exporter_cmd)
    require("--kafka.server=kafka:9092" in cmd_text, f"{label}: kafka-exporter 未连接 kafka:9092")
    require(
        re.search(r"--group\.filter=.*transcode-workers.*mail-workers", cmd_text) is not None,
        f"{label}: kafka-exporter 缺少 group filter",
    )
    require(
        re.search(r"--topic\.filter=.*notification\\\\?\.email", cmd_text) is not None,
        f"{label}: kafka-exporter 缺少 topic filter",
    )
    require(bool(exporter.get("healthcheck")), f"{label}: kafka-exporter 缺少健康检查")
    require(bool(exporter.get("cpus")) and bool(exporter.get("mem_limit")), f"{label}: kafka-exporter 缺少 CPU/内存限额")

    kafka = services.get("kafka") or {}
    require(
        "observability" not in (kafka.get("networks") or {}),
        f"{label}: kafka 不得加入 observability 网络",
    )

    networks = config.get("networks") or {}
    require("observability" in networks, f"{label}: 未声明 observability 网络")
    if label == "deploy":
        require(
            (networks.get("observability") or {}).get("internal") is True,
            "deploy: observability 网络必须 internal: true",
        )
    else:
        require("egress" in networks, "root: 未声明 egress 网络")
        api = services.get("api") or {}
        require("observability" in (api.get("profiles") or []), "root: api 未启用 profile observability")
        api_nets = api.get("networks") or {}
        require("observability" in api_nets, "root: api 未加入 observability 网络")
        require(default_label(api) == "api", "root: api 缺少 blog_logs=api 标签")
        mailpit_nets = (services.get("mailpit") or {}).get("networks") or {}
        require("observability" in mailpit_nets, "root: mailpit 未加入 observability 网络")
    if label == "deploy":
        api = services.get("api") or {}
        require(
            default_label(api) == "api",
            "deploy: api 缺少 blog_logs=api 标签",
        )
        api_nets = api.get("networks") or {}
        require("observability" in api_nets, "deploy: api 未加入 observability 网络")

    # worker 标签、观测网络、根环境变量、不发布宿主端口。
    for svc_name, logical in WORKER_LOGICAL[label].items():
        svc = services.get(svc_name)
        if svc is None:
            fail(f"{label}: 缺少 worker 服务 {svc_name}")
            continue
        require(
            default_label(svc) == logical,
            f"{label}: worker {svc_name} 缺少 blog_logs={logical} 标签",
        )
        require(
            "observability" in (svc.get("networks") or {}),
            f"{label}: worker {svc_name} 未加入 observability 网络",
        )
        require(not (svc.get("ports") or []), f"{label}: worker {svc_name} 不得发布宿主端口")
        if label == "root":
            require(env_value(svc, "LOG_FORMAT") == "json", f"{label}: worker {svc_name} 未设置 LOG_FORMAT=json")
            require(env_value(svc, "LOG_LEVEL") == "info", f"{label}: worker {svc_name} 未设置 LOG_LEVEL=info")
            require(
                env_value(svc, "METRICS_BIND") == "0.0.0.0:9091",
                f"{label}: worker {svc_name} 未设置 METRICS_BIND=0.0.0.0:9091",
            )

    # Prometheus 保留期写在启动参数里。
    prom = services.get("prometheus") or {}
    command = prom.get("command") or []
    if isinstance(command, str):
        command = command.split()
    require(
        "--storage.tsdb.retention.time=15d" in command,
        f"{label}: prometheus 未设置 --storage.tsdb.retention.time=15d",
    )

    # 观测服务的只读 bind 挂载源路径必须真实存在（Docker socket 除外）。
    for name in OBS_SERVICES:
        svc = services.get(name) or {}
        for vol in svc.get("volumes") or []:
            if vol.get("type") != "bind":
                continue
            source = vol.get("source") or ""
            if "docker.sock" in source:
                continue
            require(os.path.exists(source), f"{label}: 服务 {name} 挂载源不存在 {source}")

    # 配置挂载必须对得上。
    require(
        "/etc/loki/loki.yml" in bind_targets(services.get("loki") or {}),
        f"{label}: loki 未挂载 /etc/loki/loki.yml",
    )
    require(
        "/etc/loki/rules/fake" in bind_targets(services.get("loki") or {}),
        f"{label}: loki 未挂载 /etc/loki/rules/fake",
    )
    require(
        "/etc/alloy/config.alloy" in bind_targets(services.get("alloy") or {}),
        f"{label}: alloy 未挂载 /etc/alloy/config.alloy",
    )
    prom_mounts = bind_targets(prom)
    require(
        "/etc/prometheus/prometheus.yml" in prom_mounts,
        f"{label}: prometheus 未挂载 /etc/prometheus/prometheus.yml",
    )
    require(
        "/etc/prometheus/alerts.yml" in prom_mounts or "/etc/prometheus/alerts.dev.yml" in prom_mounts,
        f"{label}: prometheus 未挂载告警规则文件",
    )
    expected_alerts = "alerts.dev.yml" if label == "root" else "alerts.yml"
    require(
        expected_alerts in (prom_mounts.get("/etc/prometheus/" + expected_alerts) or ""),
        f"{label}: prometheus 告警规则挂载不是 {expected_alerts}",
    )
    grafana_mounts = bind_targets(services.get("grafana") or {})
    require(
        "/etc/grafana/provisioning" in grafana_mounts,
        f"{label}: grafana 未挂载 /etc/grafana/provisioning",
    )
    require(
        "/var/lib/grafana/dashboards" in grafana_mounts,
        f"{label}: grafana 未挂载 /var/lib/grafana/dashboards",
    )
    am_mounts = bind_targets(services.get("alertmanager") or {})
    require(
        "/etc/alertmanager/alertmanager.yml.tmpl" in am_mounts,
        f"{label}: alertmanager 未挂载配置模板",
    )
    require(
        "/etc/alertmanager/entrypoint.sh" in am_mounts,
        f"{label}: alertmanager 未挂载启动脚本",
    )

# runtime.env.example 提供 worker 日志与指标默认变量。
runtime_env = read("deploy/runtime.env.example")
for needle in ("LOG_FORMAT=json", "LOG_LEVEL=info", "METRICS_ENABLED=true", "METRICS_BIND=0.0.0.0:9091"):
    require(needle in runtime_env, f"deploy/runtime.env.example: 缺少 {needle}")

# 告警规则名必须齐全，且每条规则带标签/注解和可解析的 runbook 锚点。
WORKER_ALERTS = {
    "WorkerDown": ("up{service=~\"relay|transcode-worker|mail-worker\"} == 0", "1m", "10s"),
    "WorkerHeartbeatStale": ("time() - worker_heartbeat_timestamp_seconds > 90", "1m", "10s"),
    "WorkerBacklogSampleStale": ("time() - worker_backlog_sample_timestamp_seconds > 90", "2m", "20s"),
    "OutboxBacklogStuck": ("outbox_due_count > 100", "5m", "20s"),
    "MailDeliveryBacklogStuck": ("mail_deliveries_due_count > 100", "5m", "20s"),
    "TranscodeBacklogStuck": ("transcode_jobs_due_count > 20", "10m", "20s"),
    "KafkaConsumerLagHigh": ("kafka_consumergroup_lag", "5m", "20s"),
    "KafkaExporterDown": ("up{job=\"kafka-exporter\"} == 0", "1m", "10s"),
    "WorkerDlqAdded": ("worker_processed_total{outcome=\"dlq\"}", None, None),
    "WorkerLoopErrors": ("worker_loop_errors_total", "5m", "20s"),
}
API_ALERTS = {"ApiHigh5xxRatio", "ApiDown", "AccessLogDropped"}


def headings_anchors(text):
    anchors = set()
    for line in text.splitlines():
        m = re.match(r"^#{1,6}\s+(.*?)\s*$", line)
        if not m:
            continue
        title = m.group(1).strip().lower()
        title = re.sub(r"[^\w一-鿿 \-]", "", title)
        title = title.replace(" ", "-")
        anchors.add(title)
    return anchors


runbook_anchors = headings_anchors(read("docs/runbook.md"))


def split_alerts(text):
    blocks = {}
    parts = re.split(r"(?m)^\s*-\s*alert:\s*([A-Za-z0-9_]+)\s*$", text)
    for i in range(1, len(parts), 2):
        blocks[parts[i]] = parts[i + 1]
    return blocks


alert_files = {
    "deploy/observability/alerts.yml": ("prod", {"ApiHigh5xxRatio", "ApiDown", "AccessLogDropped"} | set(WORKER_ALERTS)),
    "deploy/observability/alerts.dev.yml": ("dev", {"ApiHigh5xxRatio", "ApiDown", "AccessLogDropped"} | set(WORKER_ALERTS)),
    "deploy/observability/loki-rules/rules.yml": ("loki", {"ApiPanic", "ApiLogSilence"}),
}
for rel_path, (mode, expected_names) in alert_files.items():
    text = read(rel_path)
    names = set(re.findall(r"(?m)^\s*-\s*alert:\s*([A-Za-z0-9_]+)\s*$", text))
    missing = sorted(expected_names - names)
    if missing:
        fail(f"{rel_path}: 缺少告警规则 {', '.join(missing)}")
    if mode == "loki":
        require("runbook_url" in text and "docs/runbook.md#告警处置" in text,
                f"{rel_path}: 缺少指向 docs/runbook.md#告警处置 的 runbook_url")
        continue
    blocks = split_alerts(text)
    for alert_name, (needle, prod_for, dev_for) in WORKER_ALERTS.items():
        block = blocks.get(alert_name)
        if block is None:
            continue
        require(needle in block, f"{rel_path}: {alert_name} 缺少预期表达式特征 {needle!r}")
        require("severity:" in block, f"{rel_path}: {alert_name} 缺少 severity 标签")
        require(("component:" in block or "service:" in block), f"{rel_path}: {alert_name} 缺少 component/service 标签")
        require("summary:" in block and "description:" in block, f"{rel_path}: {alert_name} 缺少 summary/description")
        m = re.search(r'runbook_url:\s*"([^"]*)"', block)
        require(m is not None, f"{rel_path}: {alert_name} 缺少 runbook_url")
        if m:
            require(m.group(1).startswith("docs/runbook.md#"), f"{rel_path}: {alert_name} runbook_url 格式错误")
            anchor = m.group(1).split("#", 1)[1].lower()
            require(anchor in runbook_anchors, f"{rel_path}: {alert_name} runbook 锚点不存在 #{anchor}")
        expected_for = prod_for if mode == "prod" else dev_for
        if expected_for is None:
            require(not re.search(r"(?m)^\s*for:", block), f"{rel_path}: {alert_name} 不应配置 for")
        else:
            require(re.search(rf"(?m)^\s*for:\s*{re.escape(expected_for)}\s*$", block) is not None,
                    f"{rel_path}: {alert_name} for 应为 {expected_for}")
    for api_name in API_ALERTS:
        block = blocks.get(api_name)
        if block is None:
            continue
        require("runbook_url" in block and "docs/runbook.md#告警处置" in block,
                f"{rel_path}: {api_name} runbook_url 回归")
    # 阈值完整性检查（prod 与 dev 数值一致）。
    for snippet in ("outbox_oldest_due_age_seconds > 60", "mail_deliveries_oldest_due_age_seconds > 120",
                    "transcode_jobs_oldest_due_age_seconds > 600", ") > 1000",
                    "worker_processed_total{outcome=\"dlq\"}[10m])) > 0",
                    "worker_loop_errors_total[5m])) > 10"):
        require(snippet in text, f"{rel_path}: 缺少告警阈值表达式 {snippet!r}")

# Loki 保留期、ruler 与 Prometheus 抓取/规则文件。
loki_text = read("deploy/observability/loki.yml")
require(re.search(r"(?m)^\s*retention_period:\s*168h\s*$", loki_text), "loki.yml: retention_period 必须为 168h（7 天）")
require(re.search(r"(?m)^\s*retention_enabled:\s*true\s*$", loki_text), "loki.yml: compactor 必须开启 retention_enabled")
require(re.search(r"alertmanager_url:\s*http://alertmanager:9093", loki_text), "loki.yml: ruler 未指向 http://alertmanager:9093")
require(re.search(r"(?m)^\s*directory:\s*/etc/loki/rules\s*$", loki_text), "loki.yml: ruler 规则目录必须为 /etc/loki/rules")

# Prometheus 抓取目标映射与 service 标签。
PROD_TARGETS = {
    "blog-api": ("api:9091", "api"),
    "relay": ("relay:9091", "relay"),
    "transcode-worker": ("worker:9091", "transcode-worker"),
    "mail-worker": ("mail-worker:9091", "mail-worker"),
    "kafka-exporter": ("kafka-exporter:9308", "kafka"),
}
DEV_TARGETS = dict(PROD_TARGETS)
DEV_TARGETS["relay"] = ("outbox-relay:9091", "relay")
DEV_TARGETS["transcode-worker"] = ("transcode-worker:9091", "transcode-worker")


def job_blocks(text):
    parts = re.split(r"(?m)^\s*-\s*job_name:\s*([A-Za-z0-9_-]+)\s*$", text)
    return {parts[i]: parts[i + 1] for i in range(1, len(parts), 2)}


for rel_path, expected, rule_file in (
    ("deploy/observability/prometheus.yml", PROD_TARGETS, "/etc/prometheus/alerts.yml"),
    ("deploy/observability/prometheus.dev.yml", DEV_TARGETS, "/etc/prometheus/alerts.dev.yml"),
):
    text = read(rel_path)
    require(rule_file in text, f"{rel_path}: rule_files 必须包含 {rule_file}")
    require("alertmanager:9093" in text, f"{rel_path}: 未配置 alertmanager:9093")
    jobs = job_blocks(text)
    for job, (target, service) in expected.items():
        block = jobs.get(job)
        if block is None:
            fail(f"{rel_path}: 缺少抓取任务 {job}")
            continue
        require(f"- {target}" in block, f"{rel_path}: {job} 目标必须为 {target}")
        require(re.search(rf"(?m)^\s*service:\s*{re.escape(service)}\s*$", block) is not None,
                f"{rel_path}: {job} 缺少 service={service} 标签")

# Alloy：按 blog_logs 标签通用采集、正则校验、service 取自标签值。
alloy_text = read("deploy/observability/alloy.alloy")
require("__meta_docker_container_label_blog_logs" in alloy_text, "alloy.alloy: 未读取 blog_logs 标签")
require(re.search(r'values\s*=\s*\["blog_logs"\]', alloy_text) is not None, "alloy.alloy: discovery filter 应为 blog_logs")
require(re.search(r'regex\s*=\s*"\^\[a-z\]\[a-z0-9-\]\*\$"', alloy_text) is not None,
        "alloy.alloy: 缺少合法服务名正则 ^[a-z][a-z0-9-]*$")
require("action        = \"keep\"" in alloy_text or 'action = "keep"' in alloy_text,
        "alloy.alloy: 缺少 keep 规则丢弃非法标签")
require(re.search(r'source_labels\s*=\s*\["__meta_docker_container_label_blog_logs"\]\s*\n\s*target_label\s*=\s*"service"',
                  alloy_text) is not None, "alloy.alloy: service 必须取自 blog_logs 标签值")
require('target_label  = "project"' in alloy_text and 'target_label  = "container"' in alloy_text,
        "alloy.alloy: 必须保留 project/container 标签")
require("blog_logs=api" not in alloy_text and 'replacement  = "api"' not in alloy_text,
        "alloy.alloy: 不允许硬编码 api 服务")

# Alertmanager：密码只能引用环境变量，且开启 resolved、ApiDown 与 WorkerDown 抑制。
am_text = read("deploy/observability/alertmanager.yml")
require("${ALERT_SMTP_PASSWORD}" in am_text, "alertmanager.yml: 缺少 ${ALERT_SMTP_PASSWORD} 引用")
for var in ("ALERT_SMTP_HOST", "ALERT_SMTP_PORT", "ALERT_SMTP_FROM", "ALERT_SMTP_USER", "ALERT_SMTP_REQUIRE_TLS", "ALERT_EMAIL_TO"):
    require("${" + var + "}" in am_text, f"alertmanager.yml: 缺少 ${{{var}}} 引用")
password_line = re.search(r"(?m)^\s*smtp_auth_password:\s*(.+?)\s*$", am_text)
if not password_line or not password_line.group(1).strip().strip("\"'").startswith("${ALERT_SMTP_PASSWORD"):
    fail("alertmanager.yml: smtp_auth_password 只能是 ${ALERT_SMTP_PASSWORD}，禁止字面量")
require(re.search(r"send_resolved:\s*true", am_text), "alertmanager.yml: 必须设置 send_resolved: true")
require('group_by: ["alertname"]' in am_text, "alertmanager.yml: group_by 必须为 alertname")
require('alertname="ApiDown"' in am_text, "alertmanager.yml: 缺少 ApiDown 抑制规则")
require('alertname=~"ApiHigh5xxRatio|ApiPanic"' in am_text, "alertmanager.yml: ApiDown 抑制目标缺失")
require('alertname="WorkerDown"' in am_text, "alertmanager.yml: 缺少 WorkerDown 抑制规则")
worker_inhibit = re.search(r"alertname=\"WorkerDown\"(.*?)(?=\n\s*-?\s*source_matchers:|\n\s*receivers:)", am_text, re.S)
require(worker_inhibit is not None, "alertmanager.yml: 无法解析 WorkerDown 抑制规则")
if worker_inhibit:
    block = worker_inhibit.group(1)
    for target in ("WorkerHeartbeatStale", "WorkerBacklogSampleStale", "OutboxBacklogStuck",
                   "MailDeliveryBacklogStuck", "TranscodeBacklogStuck"):
        require(target in block, f"alertmanager.yml: WorkerDown 抑制缺少目标 {target}")
    require("KafkaConsumerLagHigh" not in block and "KafkaExporterDown" not in block,
            "alertmanager.yml: WorkerDown 不得抑制 Kafka lag/exporter 告警")
    require('equal: ["service"]' in block, "alertmanager.yml: WorkerDown 抑制必须按 service 相等")

# Grafana 数据源与看板。
ds_text = read("deploy/observability/grafana/provisioning/datasources/datasources.yml")
for needle in (
    "name: Prometheus",
    "type: prometheus",
    "uid: prometheus",
    "url: http://prometheus:9090",
    "name: Loki",
    "type: loki",
    "uid: loki",
    "url: http://loki:3100",
):
    require(needle in ds_text, f"datasources.yml: 缺少 {needle}")

dash_dir = os.path.join(root, "deploy/observability/grafana/dashboards")
try:
    with open(os.path.join(dash_dir, "blog-api.json"), encoding="utf-8") as f:
        api_dash = json.load(f)
    require(len(api_dash.get("panels") or []) >= 7, "blog-api.json: 面板数量不足 7")
    require(api_dash.get("uid") == "blog-api-overview", "blog-api.json: uid 回归")
except (OSError, ValueError) as exc:
    fail(f"blog-api.json: 无法解析: {exc}")

try:
    with open(os.path.join(dash_dir, "worker-pipeline.json"), encoding="utf-8") as f:
        worker_dash = json.load(f)
    panels = worker_dash.get("panels") or []
    require(len(panels) >= 12, f"worker-pipeline.json: 面板数量不足（实际 {len(panels)}）")
    all_exprs = []
    for panel in panels:
        ds = panel.get("datasource") or {}
        require(ds.get("uid") in ("prometheus", "loki"), f"worker-pipeline.json: 面板 {panel.get('title')} 数据源异常")
        for target in panel.get("targets") or []:
            all_exprs.append(target.get("expr") or "")
    joined = "\n".join(all_exprs)
    for needle, desc in (
        ('up{service=~"relay|transcode-worker|mail-worker"}', "worker up"),
        ("worker_heartbeat_timestamp_seconds", "心跳新鲜度"),
        ("worker_backlog_sample_timestamp_seconds", "采样新鲜度"),
        ("worker_processed_total", "outcome 处理速率"),
        ('outcome=~"dlq|retry|duplicate|skipped"', "DLQ/retry/duplicate/skipped"),
        ("worker_processing_duration_seconds_bucket", "处理耗时 p50/p95"),
        ("worker_inflight", "inflight"),
        ("worker_loop_errors_total", "loop errors"),
        ("outbox_due_count", "outbox due"),
        ("outbox_oldest_due_age_seconds", "outbox oldest age"),
        ("mail_deliveries_due_count", "mail due"),
        ("mail_deliveries_oldest_due_age_seconds", "mail oldest age"),
        ("mail_deliveries_stale_count", "mail stale"),
        ("transcode_jobs_due_count", "transcode due"),
        ("transcode_jobs_oldest_due_age_seconds", "transcode oldest age"),
        ("transcode_jobs_stale_count", "transcode stale"),
        ("kafka_consumergroup_lag", "Kafka lag"),
        ('{service=~"relay|transcode-worker|mail-worker"}', "Loki worker service 过滤"),
    ):
        require(needle in joined, f"worker-pipeline.json: 缺少 {desc} 面板查询（{needle}）")
    require(any(p.get("type") == "logs" for p in panels), "worker-pipeline.json: 缺少日志面板")
except (OSError, ValueError) as exc:
    fail(f"worker-pipeline.json: 无法解析: {exc}")

# 共享观测配置不得出现明文敏感凭据字面量。
for rel_path in (
    "deploy/observability/alertmanager.yml",
    "deploy/observability/compose.observability.yml",
    "deploy/observability/prometheus.yml",
    "deploy/observability/prometheus.dev.yml",
    "deploy/observability/alloy.alloy",
):
    text = read(rel_path)
    if re.search(r"(?i)(password|secret|token)\s*[:=]\s*[\"']?[A-Za-z0-9._/-]{6,}", text) and "${" not in text:
        fail(f"{rel_path}: 疑似包含明文凭据")

if errors:
    print("观测配置校验失败：", file=sys.stderr)
    for item in errors:
        print(f"  - {item}", file=sys.stderr)
    sys.exit(1)

print("OK: 观测配置校验通过（root/deploy compose、六观测服务与 profile、回环端口、"
      "kafka-exporter 网络/过滤/无宿主端口、worker 标签/网络/指标环境、Prometheus 目标、"
      "告警规则与抑制、worker 看板、Alloy 通用标签规则、无明文凭据）")
PY
