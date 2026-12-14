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
  docker compose -f compose.base.yml -f compose.prod.yml --profile observability config --format json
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


OBS_SERVICES = ["loki", "alloy", "grafana", "prometheus", "alertmanager"]
OBS_VOLUMES = ["loki_data", "prom_data", "grafana_data", "alertmanager_data"]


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


# 告警规则名必须齐全，且 runbook_url 指向运手册锚点。
alert_files = {
    "deploy/observability/alerts.yml": {"ApiHigh5xxRatio", "ApiDown", "AccessLogDropped"},
    "deploy/observability/alerts.dev.yml": {"ApiHigh5xxRatio", "ApiDown", "AccessLogDropped"},
    "deploy/observability/loki-rules/rules.yml": {"ApiPanic", "ApiLogSilence"},
}
for rel_path, expected_names in alert_files.items():
    text = read(rel_path)
    names = set(re.findall(r"(?m)^\s*-\s*alert:\s*([A-Za-z0-9_]+)\s*$", text))
    missing = sorted(expected_names - names)
    if missing:
        fail(f"{rel_path}: 缺少告警规则 {', '.join(missing)}")
    if "runbook_url" not in text or "docs/runbook.md#告警处置" not in text:
        fail(f"{rel_path}: 缺少指向 docs/runbook.md#告警处置 的 runbook_url")

# Loki 保留期、ruler 与 Prometheus 抓取/规则文件。
loki_text = read("deploy/observability/loki.yml")
require(re.search(r"(?m)^\s*retention_period:\s*168h\s*$", loki_text), "loki.yml: retention_period 必须为 168h（7 天）")
require(re.search(r"(?m)^\s*retention_enabled:\s*true\s*$", loki_text), "loki.yml: compactor 必须开启 retention_enabled")
require(re.search(r"alertmanager_url:\s*http://alertmanager:9093", loki_text), "loki.yml: ruler 未指向 http://alertmanager:9093")
require(re.search(r"(?m)^\s*directory:\s*/etc/loki/rules\s*$", loki_text), "loki.yml: ruler 规则目录必须为 /etc/loki/rules")

prom_text = read("deploy/observability/prometheus.yml")
prom_dev_text = read("deploy/observability/prometheus.dev.yml")
for rel_path, text, rule_file in (
    ("deploy/observability/prometheus.yml", prom_text, "/etc/prometheus/alerts.yml"),
    ("deploy/observability/prometheus.dev.yml", prom_dev_text, "/etc/prometheus/alerts.dev.yml"),
):
    require("job_name: blog-api" in text, f"{rel_path}: 缺少 blog-api 抓取任务")
    require("api:9091" in text, f"{rel_path}: 抓取目标必须为 api:9091")
    require(rule_file in text, f"{rel_path}: rule_files 必须包含 {rule_file}")
    require("alertmanager:9093" in text, f"{rel_path}: 未配置 alertmanager:9093")

# Alertmanager：密码只能引用环境变量，且开启 resolved 与 ApiDown 抑制。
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

# Grafana 数据源与看板。
ds_text = read("deploy/observability/grafana/provisioning/datasources/datasources.yml")
for needle in (
    "name: Prometheus",
    "type: prometheus",
    "url: http://prometheus:9090",
    "name: Loki",
    "type: loki",
    "url: http://loki:3100",
):
    require(needle in ds_text, f"datasources.yml: 缺少 {needle}")

dash_path = os.path.join(root, "deploy/observability/grafana/dashboards/blog-api.json")
try:
    with open(dash_path, encoding="utf-8") as f:
        dash = json.load(f)
    panels = dash.get("panels") or []
    require(len(panels) >= 7, f"blog-api.json: 面板数量不足 7（实际 {len(panels)}）")
except (OSError, ValueError) as exc:
    fail(f"blog-api.json: 无法解析: {exc}")

if errors:
    print("观测配置校验失败：", file=sys.stderr)
    for item in errors:
        print(f"  - {item}", file=sys.stderr)
    sys.exit(1)

print("OK: 观测配置校验通过（root/deploy compose、服务与 profile、回环端口、规则名、保留期、数据源）")
PY
