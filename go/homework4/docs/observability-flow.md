# 可观测性全链路：日志、指标与告警怎么流动

本页讲清 `deploy/observability/compose.observability.yml` 里各服务之间谁连谁、谁拉谁、日志如何进入 Loki、告警如何变成邮件。自迭代 6d（`add-worker-observability`）起，日志采集、指标抓取与告警覆盖 API、outbox-relay、transcode-worker、mail-worker 以及 Kafka 消费 lag。配置清单、端口矩阵与排查命令见 [observability.md](observability.md)。

## 1. 一张总图

```text
                    ┌──────────────── 日志链路（推） ─────────────────────┐
api / outbox-relay / transcode-worker / mail-worker 进程 stdout JSON
      │
      ▼
Docker json-file 日志（容器带 blog_logs=<service> 标签）
      │ docker.sock 只读
      ▼
Alloy（discovery.docker 按 blog_logs 标签筛选；service 取标签值）──push──► Loki :3100
                                                                             │
                                                           Loki ruler 查 API 日志并告警 ──┐
                                                                                            ▼
                    ┌──────────────── 指标链路（拉） ─────────────────────┐
api/relay/transcode-worker/mail-worker :9091/metrics ◄─pull─┐
kafka-exporter :9308/metrics                         ◄─pull─┤ Prometheus :9090（每 15s，评估 13 条规则）
                                                             ▼
                                                          Alertmanager :9093
                                                             ▲                │ SMTP
                                          Loki ruler 告警 ──┘                ▼
                                                                    Mailpit（本地）/ 外部 SMTP
                                                                       告警邮件（含 resolved）

用户浏览器 ──► Grafana :3000 ──pull──► Prometheus :9090（uid=prometheus）
                              └─pull──► Loki :3100（uid=loki）
```

两条主线的方向不同：

- **日志是推送**：应用只写 stdout，不连 Loki；Docker 保存日志，Alloy 读取后推给 Loki。
- **指标是拉取**：应用只暴露 `/metrics`，不推送；Prometheus 定时来抓。告警则由 Prometheus / Loki ruler 推给 Alertmanager。

## 2. 服务通讯表

服务名就是 `observability` 网络内的 Docker DNS 名称，例如 `loki:3100` 只在同一网络可解析。

| 发起方 | 目标 | 方向与协议 | 频率/触发 | 传什么 |
|---|---|---|---|---|
| Prometheus | `api:9091/metrics` | 拉取，HTTP GET | 每 15s | API + `db_pool_*` 指标 |
| Prometheus | `outbox-relay:9091` 或 `relay:9091`（`service=relay`） | 拉取，HTTP GET | 每 15s | relay 标准 worker 指标 + `outbox_*` 积压 |
| Prometheus | `transcode-worker:9091` 或 `worker:9091`（`service=transcode-worker`） | 拉取，HTTP GET | 每 15s | 转码 worker 指标 + `transcode_jobs_*` 积压 |
| Prometheus | `mail-worker:9091`（`service=mail-worker`） | 拉取，HTTP GET | 每 15s | 邮件 worker 指标 + `mail_deliveries_*` 积压 |
| Prometheus | `kafka-exporter:9308/metrics`（`service=kafka`） | 拉取，HTTP GET | 每 15s | 两组消费 lag |
| kafka-exporter | `kafka:9092` | 拉取，Kafka 协议 | 按抓取/内部刷新 | 消费组 offset 与 topic 分区信息（只读） |
| Prometheus | `alertmanager:9093` | 推送，HTTP API | 规则从 pending 变 firing/resolved 时 | 指标告警（API 3 条 + worker/Kafka 10 条） |
| Loki ruler | `alertmanager:9093` | 推送，HTTP API | 日志规则触发/恢复时 | `ApiPanic` / `ApiLogSilence` |
| Alertmanager | SMTP：本地 `mailpit:1025`，生产外部 SMTP | 推送，SMTP | 按分组/重复策略 | 告警与恢复邮件 |
| Alloy | Docker daemon socket | 拉取，Docker API | 持续监听 | 容器发现与日志流 |
| Alloy | `loki:3100/loki/api/v1/push` | 推送，HTTP POST | 持续 | 带 `service`/`project`/`container` 标签的日志行 |
| 用户浏览器 | `grafana:3000` | HTTP | 按需 | 看板/探索查询 |
| Grafana 后端 | `prometheus:9090`、`loki:3100` | 拉取，HTTP（`access: proxy`） | 按需 | PromQL / LogQL 查询 |

网络隔离：

- 本地根 `docker-compose.yml`：`observability` 是普通桥接网络；`api`（仅 `observability` profile）与三个 worker 同时接 `default` 和 `observability`，所以 Prometheus 能抓各服务 9091；`mailpit` 也接 `observability` 供 Alertmanager 投递。`kafka-exporter` 在共享文件里只接 `observability`，根 compose 覆盖为 `[observability, default]` 以连接 `kafka:9092`；`kafka` 本身只在 `default`，不加入观测网络。
- 部署 `deploy/compose.base.yml`：`observability` 设为 `internal: true`，不直接进出外网；`api`、`relay`、`worker`、`mail-worker` 接 `internal` + `egress` + `observability`；`alertmanager` 额外接 `egress` 才能访问外部 SMTP；`kafka-exporter` 由 deploy 覆盖为 `[observability, internal]`；部署不把 9091/9308 发布到宿主。
- 六个观测服务（loki/alloy/grafana/prometheus/alertmanager/kafka-exporter）只在 `observability` profile 下启动；根 compose 的 `api` 也一样，三个 worker 属于默认服务，本地起栈时显式带上它们。

## 3. 日志链路：stdout → Docker → Alloy → Loki

### 3.1 应用只写 stdout

Go 的 `slog` 把 JSON 写进容器主进程的 stdout（错误/某些输出到 stderr）。应用不直接连 Loki，也不把日志写到文件。

- 部署环境必须 `LOG_LEVEL=info`：`heartbeat` 是 INFO 级，每 5 分钟一条；生产默认 `warn` 会把它过滤掉，导致 Loki `ApiLogSilence` 误报、`worker_heartbeat_timestamp_seconds` 不更新。
- API 与 worker 日志不把账号、邮箱、token、原始 URL、消息体等作为标签或明文输出；邮箱脱敏（如 `a***@example.com`），邮件失败原因经 sanitize 后才写日志。
- worker 结构化日志字段包括 `event`、`outcome`、`stage`、`kind`、`event_type`、`job_id`/`file_id`、`delivery_id`、`attempt`、`worker_id`，便于按流程节点查询（如 `outbox_publish`、`transcode_failed`、`mail_failed`）。

### 3.2 Docker 把 stdout 存成日志文件

Docker 默认日志驱动 `json-file` 会接走容器 stdout/stderr，按行写入宿主机 `/var/lib/docker/containers/<容器ID>/<容器ID>-json.log`。应用输出的 JSON 只是文本内容，Docker 再包一层自己的记录：

```json
{"log":"{\"level\":\"info\",\"msg\":\"heartbeat\"}\n","stream":"stdout","time":"2026-12-15T..."}
```

`docker logs`、`docker compose logs` 和 Alloy 从 Docker API 读到的都是这一份日志。部署业务容器（含 api、relay、worker、mail-worker）配了 `json-file` 轮转：单文件 10m、保留 3 个；本地根 compose 未显式配置，走 Docker 默认。

### 3.3 Alloy 发现容器并推送

[alloy.alloy](../deploy/observability/alloy.alloy) 只做三件事，配置都在观测容器里，不需要应用改动：

1. `discovery.docker` 只读挂载 `/var/run/docker.sock`，按容器标签 `blog_logs` 筛选；`discovery.relabel` 只保留该标签值匹配 `^[a-z][a-z0-9-]*$` 的容器（不依赖 compose project 名，不采集未打标签的容器，也不误采同机其它项目）。
2. `discovery.relabel` 给日志流加标签：`project` 取自 compose project 标签，`container` 取容器名并去掉前导 `/`，`service` 直接取自 `blog_logs` 标签值。
3. `loki.source.docker` 读取这些容器的日志流，交给 `loki.write` 推到 `http://loki:3100/loki/api/v1/push`。

当前打标签的容器与逻辑服务名：根 `api`/deploy `api` → `api`；根 `outbox-relay`/deploy `relay` → `relay`；根 `transcode-worker`/deploy `worker` → `transcode-worker`；根/deploy `mail-worker` → `mail-worker`。`kafka-exporter` 无日志采集标签（其运行状态由 `up{job="kafka-exporter"}` 反映）。

Alloy 自身的 HTTP UI 只监听容器内 `127.0.0.1:12345`，没有发布到宿主。

### 3.4 Loki 存储与日志告警

- Loki 收到日志后按流标签（`service`、`project`、`container`）存到 `loki_data` 卷；保留期 7 天（`168h`），compactor 开启保留清理。
- Loki ruler 从挂载的 `/etc/loki/rules/fake/rules.yml`（宿主 `deploy/observability/loki-rules/rules.yml`）加载日志规则，按 LogQL 查询 Loki：
  - `ApiPanic`：1 分钟内 `service="api"` 出现 `panic recovered`
  - `ApiLogSilence`：10 分钟内 `service="api"` 没有 `heartbeat`
- worker 的存活/心跳/日志断流由 Prometheus 指标告警（`WorkerDown`、`WorkerHeartbeatStale`）覆盖，不需要额外 Loki ruler 规则；worker 日志用于定位具体 `event`/`stage`。
- 规则触发后由 Loki 推给 `alertmanager:9093`。

### 3.5 查询路径

Grafana 的 Loki 数据源地址是 `http://loki:3100`，`uid=loki`，`access: proxy`：浏览器只访问 Grafana，Grafana 后端再查 Loki。`{service="api"}`、`{service="relay"}`、`{service="transcode-worker"}`、`{service="mail-worker"}` 里的 `service` 标签来自 Alloy 第 2 步的重写。

## 4. 指标链路：进程暴露 → Prometheus 拉取

- API 与三个 worker 的指标服务都监听独立地址 `METRICS_BIND`：本地/部署 compose 内是 `0.0.0.0:9091`，路径 `/metrics`；API 主端口 `8080` 的 `/metrics` 返回 404。部署不把 9091 发布到宿主，只在 `observability` 网络内被抓取；本地仅发布 `api` 的 `127.0.0.1:9091` 以便调试，worker 不发布宿主端口。
- Prometheus 配置（本地 `prometheus.dev.yml` 与部署 `prometheus.yml` 仅目标名和规则文件不同）有五个抓取任务：
  - `blog-api` → `api:9091`，`service=api`
  - `relay` → 根 `outbox-relay:9091` / deploy `relay:9091`，`service=relay`
  - `transcode-worker` → 根 `transcode-worker:9091` / deploy `worker:9091`，`service=transcode-worker`
  - `mail-worker` → `mail-worker:9091`，`service=mail-worker`
  - `kafka-exporter` → `kafka-exporter:9308`，`service=kafka`
  - 抓取和规则评估间隔都是 15s。
- API 指标包括 HTTP 请求计数/耗时/进行中请求、DB 连接池、日志队列与 `access_log_dropped_total`；worker 指标包括 `worker_processed_total{outcome}`、处理耗时、inflight、循环错误、stale 回收、心跳、采样新鲜度/错误，以及各自队列积压 gauge；`kafka-exporter` 提供 `kafka_consumergroup_lag{consumergroup,topic,partition}` 与 lag_sum。具体清单和标签规则见 [observability.md](observability.md) 第 5 节。
- worker 积压 gauge 由进程内后台采样器每 15 秒查一次数据库（2 秒超时，失败置 NaN 并计数），**Prometheus 抓取 `/metrics` 本身不触发查库**。因此 scrape 快慢与数据库抖动解耦，陈旧数据由 `WorkerBacklogSampleStale` 暴露。
- Prometheus 把样本存进 `prom_data` 卷，保留 15 天。抓不到某个目标时 `up{...} == 0`，API 触发 `ApiDown`，worker 触发 `WorkerDown`，exporter 触发 `KafkaExporterDown`。

## 5. 告警链路：两路规则 → Alertmanager → 邮件

```text
Prometheus 规则（alerts.yml / alerts.dev.yml）
  API：ApiHigh5xxRatio / ApiDown / AccessLogDropped ──────────────┐
  Worker：WorkerDown / WorkerHeartbeatStale / WorkerBacklog...    │
          Outbox/Mail/TranscodeBacklogStuck / WorkerDlqAdded /    ├─► Alertmanager:9093 ─► SMTP ─► 收件箱
          WorkerLoopErrors                                        │
  Kafka：KafkaConsumerLagHigh / KafkaExporterDown ────────────────┤
Loki ruler 规则（loki-rules/rules.yml）                           │
  ApiPanic / ApiLogSilence ───────────────────────────────────────┘
```

- Prometheus 按 `rule_files` 加载规则，本地用 `alerts.dev.yml`（`for` 缩短为 10s/20s，便于演练），部署用 `alerts.yml`（1m–10m）。共 13 条指标规则，每条带 `severity`、`component`/`service` 与 `runbook_url`。
- Alertmanager 配置由 `alertmanager-entrypoint.sh` 在启动时把环境变量（SMTP 主机/端口/账号/密码、发件人、收件人）渲染到 `/tmp` 下 0600 的临时配置，再 `exec alertmanager`；仓库里的模板不含密码字面量。
- 路由：全部告警进 `email` receiver，按 `alertname` 分组，`group_wait: 10s`、`group_interval: 1m`、`repeat_interval: 4h`，`send_resolved: true`（恢复后补发 resolved 邮件）。
- 抑制：
  - `ApiDown` firing 时，同 `service="api"` 的 `ApiHigh5xxRatio` 和 `ApiPanic` 被抑制，避免服务整体挂掉时告警刷屏。
  - `WorkerDown` firing 时，同 `service` 的 `WorkerHeartbeatStale`、`WorkerBacklogSampleStale`、`OutboxBacklogStuck`、`MailDeliveryBacklogStuck`、`TranscodeBacklogStuck` 被抑制；告警本身仍可在 Alertmanager API 查到。
  - `KafkaConsumerLagHigh` / `KafkaExporterDown` 的 `service="kafka"`，不被 `WorkerDown` 抑制：worker 挂了导致的 lag 累积仍然可见。
- 本地根 compose 把 Alertmanager 指向 `mailpit:1025`（无认证无 TLS），在 `http://127.0.0.1:8025` 看邮件；部署通过 `runtime.env` 提供真实 SMTP，走 `alertmanager` 的 `egress` 网络。

## 6. Grafana 的角色

- Grafana 只负责展示：预置数据源 `Prometheus`（`http://prometheus:9090`，默认）和 `Loki`（`http://loki:3100`），`access: proxy`。
- 看板 `grafana/dashboards/blog-api.json`（`blog-api-overview`，API 总览）与 `worker-pipeline.json`（`blog-worker-pipeline`，Blog Worker Pipeline，18 个面板：存活、心跳/采样新鲜度、outcome 速率、DLQ/retry、耗时 p50/p95、inflight、循环错误、stale 回收、outbox/mail/transcode 积压与最老 due 年龄、Kafka lag、Loki worker 日志量与最近错误日志）与 provisioning 目录以只读 bind 挂载；用户和仪表盘元数据存 `grafana_data` 卷。
- 浏览器不能直接访问 Prometheus/Loki/Alertmanager 或 worker 指标的容器地址；本地排障时可直接访问宿主回环端口 `127.0.0.1:3000/9090/3100/9093`。

## 7. 本地与部署差异

| 项 | 本地根 compose | 部署 compose |
|---|---|---|
| 观测 profile | `--profile observability`（api + 六个观测服务 + 显式带上的三个默认 worker） | prod `--profile full --profile observability`；staging 默认不开 |
| 日志标签/网络 | api：`blog_logs: api`；worker：`relay`/`transcode-worker`/`mail-worker`；均接 `default` + `observability` | api：`blog_logs: api`；relay：`blog_logs: relay`；worker 服务：`blog_logs: transcode-worker`；mail-worker：`blog_logs: mail-worker`；均接 `internal` + `egress` + `observability` |
| 指标宿主端口 | 仅 api 发布 `127.0.0.1:9091`；worker 不发布 | 不发布（api 与 worker 都不发布） |
| 指标环境 | 根 compose 显式设置 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091` | `deploy/runtime.env` 的 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_ENABLED=true`、`METRICS_BIND=0.0.0.0:9091` |
| Prometheus 目标/规则 | 目标 `outbox-relay`/`transcode-worker`；`prometheus.dev.yml` + `alerts.dev.yml` | 目标 `relay`/`worker`；`prometheus.yml` + `alerts.yml` |
| Kafka exporter 网络 | `[observability, default]`（共享文件只写 `[observability]`，根覆盖补 broker 网络） | `[observability, internal]`；Kafka 只在 `internal`，不加入观测网络 |
| 告警邮件 | Mailpit `mailpit:1025`，Web UI `127.0.0.1:8025` | `runtime.env` 里的真实 SMTP，经 `egress` 出网 |
| 观测网络 | 普通桥接 | `internal: true` |
| 日志轮转 | 未显式配置，走 Docker 默认 | 业务容器 `json-file`，10m × 3（含 api 与三个 worker） |

## 8. 验证链路的最短路径

完整启动与命令见 [observability.md](observability.md) 第 4 节；按链路逐段核对（本地根 compose 示例）：

```bash
# 1) api 指标/日志 + worker 指标（worker 无宿主端口，通过观测网络内的 prometheus 容器访问）
curl -s http://127.0.0.1:9091/metrics | grep -E '^http_requests_total|^heartbeat'
docker compose --profile observability logs --tail=20 api
docker compose exec -T prometheus wget -qO- http://outbox-relay:9091/metrics | grep -E '^worker_|^outbox_'
docker compose exec -T prometheus wget -qO- http://mail-worker:9091/metrics | grep -E '^worker_|^mail_deliveries_'

# 2) Prometheus 抓取是否成功（五个 job 均应为 up）
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"job":"[^"]*"\|"health":"[^"]*"'

# 3) Loki 是否收到各逻辑服务的日志
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"}' --data-urlencode 'limit=5'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service=~"relay|transcode-worker|mail-worker"}' --data-urlencode 'limit=5'

# 4) 规则与告警状态
curl -s http://127.0.0.1:9090/api/v1/rules
curl -s http://127.0.0.1:3100/prometheus/api/v1/rules
curl -s http://127.0.0.1:9093/api/v2/alerts
```

查不到日志时按链路顺序排查：容器是否运行且打了合法 `blog_logs=<service>` 标签 → `docker logs` 有没有输出（检查 `LOG_LEVEL`）→ Alloy 日志是否连上 Docker socket → Loki 是否健康 → 查询的标签是否是逻辑服务名 `{service="relay"}` 等。查不到 worker 指标时先确认 Prometheus 目标与 compose 网络映射（本地 `outbox-relay`/`transcode-worker`，deploy `relay`/`worker`），再确认容器内 `METRICS_BIND=0.0.0.0:9091`。告警不到邮件时先看 Prometheus/Loki 规则是否 firing、是否被 `ApiDown`/`WorkerDown` 抑制，再看 Alertmanager `/api/v2/alerts` 与 Mailpit 或 SMTP 连通性。

## 9. 相关文件

- 共享 Compose：`deploy/observability/compose.observability.yml`
- 采集与存储：`deploy/observability/alloy.alloy`、`loki.yml`、`loki-rules/rules.yml`
- 抓取与告警：`prometheus.yml`、`prometheus.dev.yml`、`alerts.yml`、`alerts.dev.yml`、`alertmanager.yml`、`alertmanager-entrypoint.sh`
- 数据源与看板：`deploy/observability/grafana/provisioning/`、`grafana/dashboards/blog-api.json`、`grafana/dashboards/worker-pipeline.json`
- 接入配置：`docker-compose.yml`、`deploy/compose.base.yml`、`docs/runbook.md`
- 配置清单与排错：[observability.md](observability.md)
- 演练记录：`docs/drills/2026-12-14-observability-alerting.md`、`docs/drills/2026-12-15-worker-observability.md`
