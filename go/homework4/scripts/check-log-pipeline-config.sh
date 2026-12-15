#!/usr/bin/env bash
# 日志缓冲演练栈静态校验：解析 deploy/log-pipeline 配置，不启动任何容器。
# 可用 LOG_PIPELINE_ROOT 指向临时副本做负例测试；只读工作区。
set -euo pipefail

ROOT="${LOG_PIPELINE_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
LP_DIR="$ROOT/deploy/log-pipeline"

if [ ! -f "$LP_DIR/compose.yml" ] || [ ! -f "$LP_DIR/.env.example" ]; then
  echo "找不到日志演练配置：检查 $ROOT/deploy/log-pipeline（可用 LOG_PIPELINE_ROOT 指向副本）" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

docker compose -f "$LP_DIR/compose.yml" --env-file "$LP_DIR/.env.example" --profile noise \
  config --format json > "$TMP_DIR/compose.json"

python3 - "$ROOT" "$TMP_DIR/compose.json" <<'PY'
import json
import os
import re
import sys
from pathlib import Path

import yaml

root = Path(sys.argv[1]).resolve()
lp_dir = root / "deploy" / "log-pipeline"
compose_json = Path(sys.argv[2])
errors: list[str] = []


def fail(message: str) -> None:
    errors.append(message)


def require(condition: bool, message: str) -> None:
    if not condition:
        fail(message)


def load_yaml(path: Path):
    try:
        return yaml.safe_load(path.read_text(encoding="utf-8"))
    except OSError as exc:
        fail(f"读取失败 {path}: {exc}")
        return None
    except yaml.YAMLError as exc:
        fail(f"YAML 解析失败 {path}: {exc}")
        return None


def read_text(path: Path) -> str:
    try:
        return path.read_text(encoding="utf-8")
    except OSError as exc:
        fail(f"读取失败 {path}: {exc}")
        return ""


try:
    compose = json.loads(compose_json.read_text(encoding="utf-8"))
except (OSError, json.JSONDecodeError) as exc:
    print(f"FAIL: 无法解析 compose config 输出: {exc}", file=sys.stderr)
    raise SystemExit(1)

services = compose.get("services") or {}

# 1. 项目、原始 compose 与独立网络/卷。
raw_compose = load_yaml(lp_dir / "compose.yml") or {}
if isinstance(raw_compose, dict):
    require("include" not in raw_compose, "compose 不得 include 根或共享 compose")
    require(raw_compose.get("name") == "blog-log-pipeline",
            f"项目名必须为 blog-log-pipeline，实际 {raw_compose.get('name')!r}")

require(compose.get("name") == "blog-log-pipeline",
        f"解析后的项目名必须为 blog-log-pipeline，实际 {compose.get('name')!r}")

expected_services = {"kafka", "kafka-init", "vector-shipper", "vector-consumer",
                     "loki", "grafana", "log-generator", "unlabeled-noise"}
require(set(services) == expected_services,
        f"服务集合必须独立且固定，实际 {sorted(services)}")

networks = compose.get("networks") or {}
require(set(networks) == {"log_pipeline"}, f"网络必须只有独立网络 log_pipeline，实际 {sorted(networks)}")
require((networks.get("log_pipeline") or {}).get("name") == "blog-log-pipeline-net",
        "网络名必须为 blog-log-pipeline-net")

expected_volumes = {"log_pipeline_kafka", "log_pipeline_loki", "log_pipeline_vector",
                    "log_pipeline_consumer", "log_pipeline_grafana", "log_pipeline_manifests"}
volumes = compose.get("volumes") or {}
require(set(volumes) == expected_volumes, f"缺少或多余命名卷：实际 {sorted(volumes)}")
for key in expected_volumes:
    vol = volumes.get(key) or {}
    require(vol.get("name") == key, f"卷必须独立命名：{key} 实际 {vol.get('name')!r}")
    require(not vol.get("external"), f"卷 {key} 不得 external 复用共享卷")

for name, svc in services.items():
    svc_networks = set((svc.get("networks") or {}).keys())
    require(svc_networks == {"log_pipeline"},
            f"服务 {name} 必须只加入独立网络 log_pipeline，实际 {sorted(svc_networks)}")
    require(not svc.get("network_mode"), f"服务 {name} 不得使用 network_mode")
    require(not svc.get("pid") and not svc.get("privileged"), f"服务 {name} 不得 privileged/共享 pid")

# 2. 端口只绑回环；Vector 不发布端口。
published_hosts: dict[str, set[str]] = {}
for name, svc in services.items():
    ports = svc.get("ports") or []
    if name in ("vector-shipper", "vector-consumer") and ports:
        fail(f"Vector 不得发布宿主端口：{name}")
    for port in ports:
        host_ip = port.get("host_ip")
        if host_ip != "127.0.0.1":
            fail(f"端口绑定必须仅 127.0.0.1：{name} {port.get('published')}:{port.get('target')} host_ip={host_ip!r}")
        published_hosts.setdefault(name, set()).add(str(port.get("published")))
expected_ports = {
    "kafka": {"29092"},
    "loki": {"13100"},
    "grafana": {"13000"},
}
require(published_hosts == expected_ports,
        f"宿主端口必须仅为回环 kafka/loki/grafana 默认端口，实际 {published_hosts}")

# 3. 固定镜像 tag，禁止 latest；资源上限与 Kafka heap。
expected_images = {
    "kafka": "apache/kafka:3.9.1",
    "kafka-init": "apache/kafka:3.9.1",
    "vector-shipper": "timberio/vector:0.64.0-debian",
    "vector-consumer": "timberio/vector:0.64.0-debian",
    "loki": "grafana/loki:3.3.2",
    "grafana": "grafana/grafana:11.4.0",
    "log-generator": "python:3.12-alpine3.22",
    "unlabeled-noise": "python:3.12-alpine3.22",
}
for name, svc in services.items():
    image = svc.get("image") or ""
    if image.endswith(":latest") or ":latest" in image:
        fail(f"镜像不得使用 latest：{name} {image!r}")
    elif ":" not in image:
        fail(f"镜像必须固定 tag：{name} {image!r}")
    elif image != expected_images.get(name):
        fail(f"镜像版本不符：{name} 期望 {expected_images.get(name)} 实际 {image!r}")
    mem_raw = svc.get("mem_limit")
    try:
        mem = int(mem_raw)
    except (TypeError, ValueError):
        mem = 0
    require(mem > 0, f"服务 {name} 必须设置正整数 mem_limit")
    if name == "kafka":
        require(mem <= 2 * 1024 ** 3, "Kafka mem_limit 过高")

kafka_env = services.get("kafka", {}).get("environment") or {}
if isinstance(kafka_env, list):
    kafka_env = dict(item.split("=", 1) for item in kafka_env if "=" in item)
require("-Xmx512m" in str(kafka_env.get("KAFKA_HEAP_OPTS", "")),
        "Kafka 必须设置 KAFKA_HEAP_OPTS=-Xmx512m")
require("-Xms256m" in str(kafka_env.get("KAFKA_HEAP_OPTS", "")),
        "Kafka 必须设置 KAFKA_HEAP_OPTS=-Xms256m")
require("KAFKA_LOG_RETENTION_CHECK_INTERVAL_MS" in kafka_env,
        "Kafka 必须暴露 KAFKA_LOG_RETENTION_CHECK_INTERVAL_MS 供短 TTL 演练")

# 4. 标签过滤、无共享标签、噪声 profile 与 Docker socket。
gen_labels = services.get("log-generator", {}).get("labels") or {}
if isinstance(gen_labels, list):
    gen_labels = dict(item.split("=", 1) for item in gen_labels if "=" in item)
require(gen_labels.get("log_pipeline") == "drill",
        "log-generator 必须带 log_pipeline=drill 标签")
noise = services.get("unlabeled-noise", {})
noise_labels = noise.get("labels") or {}
if isinstance(noise_labels, list):
    noise_labels = dict(item.split("=", 1) for item in noise_labels if "=" in item)
require(not noise_labels, "unlabeled-noise 不得带演练或共享标签")
require("noise" in (noise.get("profiles") or []), "unlabeled-noise 必须在 noise profile 下")
for name, svc in services.items():
    labels = svc.get("labels") or {}
    if isinstance(labels, list):
        labels = dict(item.split("=", 1) for item in labels if "=" in item)
    require("blog_logs" not in labels, f"演练栈不得复用共享 blog_logs 标签：{name}")
    require(not svc.get("ports") or name in ("kafka", "loki", "grafana"),
            f"演练日志源/生成器不得发布宿主端口：{name}")

docker_socket_users = []
for name, svc in services.items():
    for vol in svc.get("volumes") or []:
        if vol.get("type") != "bind":
            continue
        source = vol.get("source") or ""
        target = vol.get("target") or ""
        if source == "/var/run/docker.sock" or target == "/var/run/docker.sock":
            docker_socket_users.append((name, bool(vol.get("read_only"))))
        else:
            resolved_source = os.path.realpath(source)
            require(resolved_source.startswith(str(lp_dir) + os.sep),
                    f"服务 {name} bind 挂载越界到演练目录外：{source}")
            if os.path.exists(resolved_source) and os.path.isfile(resolved_source):
                require(bool(vol.get("read_only")),
                        f"服务 {name} 配置文件建议只读挂载：{source}")
require(docker_socket_users == [("vector-shipper", True)],
        f"Docker socket 仅允许 vector-shipper 只读挂载，实际 {docker_socket_users}")

# 5. kafka-init topic 参数常量。
init_text = read_text(lp_dir / "kafka-init.sh")
for expected in ("app-logs", "--partitions 3", "--replication-factor 1"):
    require(expected in init_text, f"kafka-init.sh 缺少 topic 参数：{expected}")
for expected in ("min.insync.replicas=1", "retention.ms=3600000",
                 "retention.bytes=1073741824", "segment.bytes=134217728",
                 "cleanup.policy=delete"):
    require(f"--config {expected}" in init_text,
            f"kafka-init.sh 缺少 topic 保留参数：{expected}")

# 6. Vector shipper 配置与 acks 变体。
shipper_files = {
    "0": lp_dir / "vector-shipper.acks-0.yaml",
    "1": lp_dir / "vector-shipper.acks-1.yaml",
    "all": lp_dir / "vector-shipper.acks-all.yaml",
}
base_shipper_path = lp_dir / "vector-shipper.yaml"
for label, path in [("base", base_shipper_path)] + list(shipper_files.items()):
    if not path.is_file():
        fail(f"缺少 acks 变体配置文件：{path.name}")
        continue
    cfg = load_yaml(path)
    if not isinstance(cfg, dict):
        fail(f"Vector shipper 配置不是对象：{path.name}")
        continue
    sources = cfg.get("sources") or {}
    docker_logs = sources.get("docker_logs") or {}
    require(docker_logs.get("type") == "docker_logs",
            f"{path.name} 缺少 docker_logs source")
    require(docker_logs.get("include_labels") == ["log_pipeline=drill"],
            f"{path.name} 缺少 log_pipeline=drill 标签过滤")
    excludes = docker_logs.get("exclude_containers") or []
    require("blog-log-pipeline-vector-shipper" in excludes,
            f"{path.name} docker_logs 必须排除 shipper 自身")
    require("blog-log-pipeline-noise" in excludes,
            f"{path.name} docker_logs 必须排除 unlabeled-noise")
    transforms = cfg.get("transforms") or {}
    dedupe = transforms.get("dedupe") or {}
    require(dedupe.get("type") == "dedupe",
            f"{path.name} 缺少 dedupe transform（抑制 docker_logs 容器退出时重复末行）")
    require(dedupe.get("inputs") == ["docker_logs"],
            f"{path.name} dedupe transform 必须直接接在 docker_logs 之后")
    match_fields = set((dedupe.get("fields") or {}).get("match") or [])
    require(match_fields == {"container_id", "stream", "message", "timestamp"},
            f"{path.name} dedupe 必须按原始事件全字段匹配，实际 {sorted(match_fields)}")
    require(isinstance((dedupe.get("cache") or {}).get("num_events"), int)
            and (dedupe.get("cache") or {}).get("num_events") > 0,
            f"{path.name} dedupe 必须显式设置 cache.num_events")
    parse_cfg = transforms.get("parse") or {}
    require("dedupe" in (parse_cfg.get("inputs") or []),
            f"{path.name} parse transform 必须消费 dedupe 输出")
    sinks = cfg.get("sinks") or {}
    kafka_sinks = [s for s in sinks.values() if isinstance(s, dict) and s.get("type") == "kafka"]
    require(len(kafka_sinks) == 1, f"{path.name} 必须且只能有一个 Kafka sink")
    if kafka_sinks:
        sink = kafka_sinks[0]
        require(sink.get("topic") == "app-logs", f"{path.name} Kafka topic 必须为 app-logs")
        require(sink.get("key_field") == ".request_id", f"{path.name} Kafka key_field 必须为 .request_id")
        require((sink.get("acknowledgements") or {}).get("enabled") is True,
                f"{path.name} Kafka sink 必须开启 acknowledgements")
        buffer = sink.get("buffer") or {}
        require(buffer.get("type") == "disk", f"{path.name} Kafka sink 必须使用磁盘 buffer")
        max_size = buffer.get("max_size")
        require(isinstance(max_size, int) and 0 < max_size <= 512 * 1024 * 1024,
                f"{path.name} 磁盘 buffer max_size 必须有界且 <=512MB")
        require(buffer.get("when_full") == "block", f"{path.name} buffer when_full 必须为 block")
        require(isinstance((sink.get("batch") or {}).get("max_events"), int),
                f"{path.name} Kafka sink 必须显式 batch.max_events")
        librdkafka = sink.get("librdkafka_options") or {}
        require(str(librdkafka.get("enable.idempotence")) == "false",
                f"{path.name} 必须显式 enable.idempotence=false")
        if label != "base":
            require(str(librdkafka.get("acks")) == label,
                    f"{path.name} acks 必须为 {label!r}，实际 {librdkafka.get('acks')!r}")

if base_shipper_path.is_file():
    base_cfg = load_yaml(base_shipper_path)
    all_cfg = load_yaml(shipper_files["all"]) if shipper_files["all"].is_file() else None
    require(base_cfg == all_cfg, "vector-shipper.yaml 基线必须与 acks-all 变体一致")

variants = {}
for label, path in shipper_files.items():
    if not path.is_file():
        continue
    cfg = load_yaml(path)
    try:
        librdkafka = cfg["sinks"]["kafka"]["librdkafka_options"]
        acks_value = librdkafka.pop("acks")
    except (KeyError, TypeError, AttributeError):
        fail(f"{path.name} 缺少 sinks.kafka.librdkafka_options.acks")
        continue
    variants[label] = (acks_value, cfg)
require(set(variants) == {"0", "1", "all"}, f"缺少 acks 变体：实际 {sorted(variants)}")
if len(variants) == 3:
    configs = [entry[1] for entry in variants.values()]
    require(configs[0] == configs[1] == configs[2],
            "三份 acks 变体除 librdkafka_options.acks 外必须完全一致")
    require({str(entry[0]) for entry in variants.values()} == {"0", "1", "all"},
            "acks 变体取值必须覆盖 0/1/all")

# 7. Vector consumer 与 Loki 标签契约。
consumer_path = lp_dir / "vector-consumer.yaml"
consumer = load_yaml(consumer_path)
if not isinstance(consumer, dict):
    fail("vector-consumer.yaml 无法解析")
else:
    kafka_source = (consumer.get("sources") or {}).get("kafka") or {}
    require(kafka_source.get("type") == "kafka", "consumer 缺少 Kafka source")
    require(kafka_source.get("topics") == ["app-logs"], "consumer Kafka topics 必须为 app-logs")
    require(bool(kafka_source.get("group_id")), "consumer 必须固定 group_id")
    require(kafka_source.get("auto_offset_reset") == "earliest",
            "consumer auto_offset_reset 必须为 earliest")
    for key in ("key_field", "topic_key", "partition_key", "offset_key", "headers_key"):
        require(kafka_source.get(key) == "", f"consumer Kafka source {key} 必须清空为 ''")
    transforms = consumer.get("transforms") or {}
    remap_sources = "\n".join(str(t.get("source", "")) for t in transforms.values()
                              if isinstance(t, dict))
    require("del(.source_type)" in remap_sources, "consumer VRL 必须清理 source_type")
    loki_sinks = [s for s in (consumer.get("sinks") or {}).values()
                  if isinstance(s, dict) and s.get("type") == "loki"]
    require(len(loki_sinks) == 1, "consumer 必须且只能有一个 Loki sink")
    if loki_sinks:
        loki_sink = loki_sinks[0]
        require(loki_sink.get("endpoint") == "http://loki:3100",
                f"Loki endpoint 必须为基地址 http://loki:3100，实际 {loki_sink.get('endpoint')!r}")
        require((loki_sink.get("acknowledgements") or {}).get("enabled") is True,
                "Loki sink 必须开启 acknowledgements")
        require(loki_sink.get("remove_label_fields") is True,
                "Loki sink 必须设置 remove_label_fields: true")
        labels = loki_sink.get("labels") or {}
        forbidden = {"request_id", "user_id", "email", "trace_id", "message", "body", "seq"}
        bad_labels = set(labels) & forbidden
        require(not bad_labels, f"Loki 标签禁止高基数：{sorted(bad_labels)}")
        require(set(labels) == {"job", "service"},
                f"Loki 标签只能为 job/service，实际 {sorted(labels)}")
        require(labels.get("job") == "blog", "Loki job 标签必须固定为 blog")
        require(labels.get("service") == "{{ service }}",
                "Loki service 标签必须来自白名单 service 字段模板")
        for key, value in labels.items():
            rendered = str(value)
            for forbidden_token in ("request_id", "user_id", "email", "trace_id", "message", "body"):
                require(forbidden_token not in str(key) and forbidden_token not in rendered,
                        f"Loki 标签禁止高基数：{key}={rendered}")

# 8. Loki 配置与 Grafana 唯一数据源。
loki_cfg = load_yaml(lp_dir / "loki.yml")
if not isinstance(loki_cfg, dict):
    fail("loki.yml 无法解析")
else:
    limits = loki_cfg.get("limits_config") or {}
    require(limits.get("discover_service_name") == [],
            "必须关闭 Loki discover_service_name：limits_config.discover_service_name 必须为空列表")
    require((limits.get("shard_streams") or {}).get("enabled") is False,
            "必须关闭 Loki shard_streams：limits_config.shard_streams.enabled 必须为 false，避免追加 __stream_shard__ 标签")
    retention = str(limits.get("retention_period", ""))
    match = re.fullmatch(r"(\d+)h", retention)
    if not match or not (24 <= int(match.group(1)) <= 48):
        fail(f"Loki 保留期必须为 24–48h，实际 {retention!r}")
    compactor = loki_cfg.get("compactor") or {}
    require(compactor.get("retention_enabled") is True,
            "Loki compactor 必须启用 retention_enabled")
    schema = (loki_cfg.get("schema_config") or {}).get("configs") or []
    require(any(isinstance(item, dict) and item.get("store") == "tsdb"
                and item.get("object_store") == "filesystem" for item in schema),
            "Loki 必须使用 tsdb + filesystem")
    storage = ((loki_cfg.get("common") or {}).get("storage") or {})
    require("filesystem" in storage, "Loki 必须使用 filesystem 存储")

ds_cfg = load_yaml(lp_dir / "grafana" / "provisioning" / "datasources" / "loki.yml")
if not isinstance(ds_cfg, dict):
    fail("Grafana 数据源配置无法解析")
else:
    datasources = ds_cfg.get("datasources") or []
    require(len(datasources) == 1, f"Grafana 数据源必须唯一，实际 {len(datasources)} 个")
    if len(datasources) == 1:
        ds = datasources[0] or {}
        require(ds.get("type") == "loki", "Grafana 数据源类型必须为 loki")
        require(ds.get("uid") == "loki", "Grafana 数据源 uid 必须为 loki")
        require(ds.get("url") == "http://loki:3100", "Grafana 数据源 URL 必须指向演练 Loki")
        require(ds.get("isDefault") is True, "Grafana 数据源必须设为默认")
        require(ds.get("editable") is False, "Grafana 数据源必须不可编辑")

# 9. 凭据与敏感信息扫描（仅允许 .env.example 中标注的本地假值）。
env_example = read_text(lp_dir / ".env.example")
require("GRAFANA_ADMIN_PASSWORD=drill-local-fake-only" in env_example,
        ".env.example 密码示例必须为标注的本地假值")
secret_patterns = [
    re.compile(r"BEGIN [A-Z ]*PRIVATE KEY"),
    re.compile(r"AKIA[0-9A-Z]{16}"),
    re.compile(r"ghp_[A-Za-z0-9]{20,}"),
    re.compile(r"sk-[A-Za-z0-9]{20,}"),
]
scan_paths = [p for p in lp_dir.rglob("*") if p.is_file()]
for path in scan_paths:
    if path.name == ".env":
        fail(f"不得在仓库放置 deploy/log-pipeline/.env：{path}")
        continue
    try:
        text = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        continue
    for pattern in secret_patterns:
        if pattern.search(text):
            fail(f"发现疑似真实凭据：{path.relative_to(root)}")

if errors:
    for message in errors:
        print(f"FAIL: {message}", file=sys.stderr)
    raise SystemExit(1)

print("OK: 日志演练配置静态校验通过（项目/网络/卷/端口/镜像/标签/Vector/Kafka/Loki/Grafana/凭据）")
PY
