# 可观测性：指标、日志与告警

API 指标由 Prometheus 抓取（迭代 6b-1 `add-metrics`），容器日志由 Alloy 送入 Loki、由 Loki ruler 和 Prometheus 规则产生告警、Alertmanager 发邮件（迭代 6b-2 `add-log-alerting`）。迭代 6d `add-worker-observability` 在同一套观测栈上补齐三个 worker（relay / transcode-worker / mail-worker）、Kafka 消费 lag 与邮件链路的指标、日志、告警、看板和处置手册。

## 1. 组件与拓扑

共享配置只有一份：`deploy/observability/compose.observability.yml`，根 `docker-compose.yml` 与部署用 `deploy/compose.base.yml` 都通过 `include` 引入它，因此本地与生产走同一套日志/指标/告警配置。

```text
api / outbox-relay / transcode-worker / mail-worker（stdout JSON，容器标签 blog_logs=<service>）
  └─ Alloy（Docker API 发现带 blog_logs 标签的容器，service 取标签值）──► Loki :3100
                                                                           │ ruler（API 日志规则）
                                                                           ▼
api / relay / transcode-worker / mail-worker :9091/metrics ◄── Prometheus :9090（15s 抓取）
kafka-exporter :9308/metrics                               ◄──┘（service=kafka）
  └─ Prometheus 规则（alerts.yml / alerts.dev.yml）──► Alertmanager :9093 ──► SMTP / Mailpit
Grafana :3000 ──► 数据源 Prometheus（uid=prometheus）与 Loki（uid=loki）
```

| 服务 | 镜像 | 作用 | 配置/挂载 |
|---|---|---|---|
| `loki` | `grafana/loki:3.3.2` | 日志存储、7 天保留、本地 ruler 规则 | `loki.yml`、`loki-rules/rules.yml` → `/etc/loki/rules/fake` |
| `alloy` | `grafana/alloy:v1.7.5` | 采集带 `blog_logs=<service>` 标签的容器日志；`service` 取标签值，值必须匹配 `^[a-z][a-z0-9-]*$` | `alloy.alloy`；只读挂载 Docker socket |
| `prometheus` | `prom/prometheus:v2.55.1` | 抓取 API、三个 worker 与 kafka-exporter，评估 13 条指标告警规则 | `prometheus.yml`（部署）/`prometheus.dev.yml`（根本地）、`alerts.yml`/`alerts.dev.yml` |
| `alertmanager` | `prom/alertmanager:v0.27.0` | 分组、抑制、发送告警与恢复邮件 | `alertmanager.yml` 模板 + 启动脚本渲染环境变量 |
| `grafana` | `grafana/grafana:11.4.0` | 预置 Loki/Prometheus 数据源；文件夹 Blog 下两张看板：API 总览与 worker 流水线 | `grafana/provisioning/`、`grafana/dashboards/blog-api.json`、`worker-pipeline.json` |
| `kafka-exporter` | `danielqsj/kafka-exporter:v1.7.0` | 采集 `transcode-workers`、`mail-workers` 两组消费 lag；只读过滤 group/topic；无宿主端口 | `compose.observability.yml`；根/deploy 分别通过覆盖接入 broker 网络 |
| `mailpit`（仅本地根 compose） | `axllent/mailpit:v1.21.8` | 接收本地邮件（含告警邮件），Web UI 查看 | `127.0.0.1:8025` |

- 六个观测服务都带 `profiles: ["observability"]`，共享文件里都只加入 `observability` 网络，且没有任何宿主端口发布。根 compose 的 `api` 也仅随该 profile 启动。
- 根 `docker-compose.yml`：三个 worker 默认启动并加入 `default` 与 `observability` 网络，带 `blog_logs` 标签与 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`；`kafka-exporter` 由根覆盖额外加入 `default` 以访问 `kafka:9092`；Kafka 不加入 `observability` 网络。
- `deploy/compose.base.yml`：`api`、`relay`、`worker`（逻辑服务名 `transcode-worker`）、`mail-worker` 带各自 `blog_logs` 标签并加入 `internal`、`egress`、`observability`；`kafka-exporter` 由 deploy 覆盖额外加入 `internal`；`observability` 网络设为 `internal: true`；不发布 worker/API 的 9091 到宿主。

## 2. 日志与指标链路

- **日志**：应用输出 JSON 到 stdout。Alloy 用 `discovery.docker` 读取容器，只保留带 `blog_logs` 标签且标签值匹配 `^[a-z][a-z0-9-]*$` 的容器，附加 `service`（取标签值）、`project`、`container` 后推送到 `http://loki:3100/loki/api/v1/push`。未打标签的容器不采集；本地与部署不会互相误采。
- **逻辑服务名与容器映射**：

| 逻辑 `service` | 根 compose 服务/容器 | deploy 服务 | Prometheus 任务 | Loki 查询 |
|---|---|---|---|---|
| `api` | `api` / `blog-api` | `api` | `blog-api` → `api:9091` | `{service="api"}` |
| `relay` | `outbox-relay` / `blog-outbox-relay` | `relay` | `relay` → `outbox-relay:9091`（dev）/ `relay:9091`（prod） | `{service="relay"}` |
| `transcode-worker` | `transcode-worker` / `blog-transcode-worker` | `worker` | `transcode-worker` → `transcode-worker:9091`（dev）/ `worker:9091`（prod） | `{service="transcode-worker"}` |
| `mail-worker` | `mail-worker` / `blog-mail-worker` | `mail-worker` | `mail-worker` → `mail-worker:9091` | `{service="mail-worker"}` |
| `kafka`（仅指标） | `kafka-exporter` | `kafka-exporter` | `kafka-exporter` → `kafka-exporter:9308` | —（无日志采集标签） |

- **worker 日志字段**：标准字段包括 `event`、`outcome`、`stage`、`kind`、`event_type`、`job_id`/`file_id`、`delivery_id`、`attempt`、`worker_id` 等；成功/失败/重试/跳过、sanitize 后的失败原因可查。日志不写 token/密码/正文，邮件原因中的邮箱已脱敏（如 `a***@example.com`）。
- **指标**：配置、指标清单与标签规则见下文第 5 节；Prometheus 抓取任务为 `blog-api`、`relay`、`transcode-worker`、`mail-worker`、`kafka-exporter`，统一注入 `service` 标签，抓取/评估间隔 15s。
- **日志级别前提**：API 与 worker 心跳 `msg="heartbeat"` 每 5 分钟一条，级别为 INFO。启用告警的环境必须设 `LOG_LEVEL=info`；`prod` 默认 `warn` 会过滤心跳，导致 `ApiLogSilence` 误报及 `WorkerHeartbeatStale` 指标不更新（`runtime.env.example` 已写 `LOG_LEVEL=info`）。
- **标签基数与敏感信息**：日志/指标不把原始 URL、文章 ID、账号、邮箱、token、请求体、消息体、payload 作为 Loki/Prometheus 标签；指标标签只允许固定低基数枚举（见第 5 节）。日志中不应出现密码、验证 token 或完整邮件内容。

## 3. 端口、保留期与数据卷

所有宿主发布端口都显式绑定 `127.0.0.1`，不会监听公网；宿主端口可用环境变量覆盖，避免同机 staging/prod 冲突。

| 变量 | 默认 | 服务 |
|---|---|---|
| `GRAFANA_PORT` | `3000` | Grafana Web（本地默认账号 `admin`，密码 `GRAFANA_ADMIN_PASSWORD`，根 compose 本地默认 `blog-local-admin`） |
| `PROMETHEUS_PORT` | `9090` | Prometheus Web/API |
| `LOKI_PORT` | `3100` | Loki HTTP API |
| `ALERTMANAGER_PORT` | `9093` | Alertmanager Web/API |
| `DOCKER_SOCK` | `/var/run/docker.sock` | Alloy 只读挂载的 Docker socket（容器内挂载源由 Docker daemon 解析） |

- 根 compose 本地 `api` 回环端口：`127.0.0.1:8081 → 8080`、`127.0.0.1:9091 → 9091`；Mailpit：`127.0.0.1:1025`（SMTP）、`127.0.0.1:8025`（Web UI）。三个 worker 与 `kafka-exporter` 的指标端口（9091/9308）**不发布到宿主**，本地通过 Prometheus/Grafana 或观测网络内访问。
- 保留期：Loki `limits_config.retention_period: 168h`（7 天）+ compactor 保留清理开启（`retention_enabled: true`）；Prometheus 启动参数 `--storage.tsdb.retention.time=15d`。
- 命名卷：`loki_data`、`prom_data`、`grafana_data`、`alertmanager_data`；`docker compose down`（不带 `-v`）后数据保留，`up` 后恢复。生产额外有 `pg_data` 等；Loki/Prometheus 卷容量由宿主磁盘上限兜底，需监控磁盘占用。
- **Docker socket 风险**：Alloy 挂载 `/var/run/docker.sock:ro` 读取容器元数据，能访问 Docker API，等价于宿主机较高权限；仅在受信宿主机启用，不把 socket 暴露到容器网络之外。macOS Colima 本机执行保持默认 `/var/run/docker.sock` 即可：`DOCKER_HOST`/CLI 用的 `$HOME/.colima/default/docker.sock` 是宿主机侧路径，容器 bind 源在 Colima VM 内解析，填宿主路径只会得到一个空目录（Alloy 报 `Cannot connect to the Docker daemon`）。只有 daemon 自身 socket 确实不在默认路径时才设 `DOCKER_SOCK`。

## 4. 本地起栈与验证

根 compose 已包含全部观测配置；`--profile observability` 只启动观测服务。本地需要同时显式带上 worker 与 `kafka-exporter`（`api` 依赖的 db/redis/kafka/mailpit 会按依赖一起启动）。

```bash
# 默认挂载 /var/run/docker.sock；Linux 与 macOS Colima 均可直接使用
docker compose --profile observability up -d --build \
  api outbox-relay transcode-worker mail-worker \
  loki alloy grafana prometheus alertmanager kafka-exporter
# 若宿主 3000/9090/3100/9093 已被占用，可用环境变量覆盖回环端口，例如：
# LOKI_PORT=13100 PROMETHEUS_PORT=19090 GRAFANA_PORT=13000 ALERTMANAGER_PORT=19093 docker compose ...

# 基础健康检查
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8081/healthz
curl -s http://127.0.0.1:9091/metrics | grep -E 'http_requests_total|access_log_dropped_total'
curl -s http://127.0.0.1:9090/-/ready
curl -s http://127.0.0.1:3000/api/health
curl -s http://127.0.0.1:9093/-/ready

# worker / exporter 指标在观测网络内验证（无宿主端口）
docker compose exec -T prometheus wget -qO- http://outbox-relay:9091/metrics | grep -E '^worker_processed_total|^outbox_'
docker compose exec -T prometheus wget -qO- http://transcode-worker:9091/metrics | grep -E '^worker_heartbeat|^transcode_jobs_'
docker compose exec -T prometheus wget -qO- http://mail-worker:9091/metrics | grep -E '^worker_backlog|^mail_deliveries_'
docker compose exec -T prometheus wget -qO- http://kafka-exporter:9308/metrics | grep -E '^kafka_consumergroup_lag'

# Prometheus 五个任务是否全部 up
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"job":"[^"]*"\|"health":"[^"]*"'

# 打一个业务请求，再查 Loki 日志与 Prometheus 规则
curl -s -o /dev/null 'http://127.0.0.1:8081/api/v1/posts?limit=1'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"}' --data-urlencode 'limit=5'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service=~"relay|transcode-worker|mail-worker"}' --data-urlencode 'limit=5'
curl -s http://127.0.0.1:3100/prometheus/api/v1/rules   # Loki ruler 规则：ApiPanic、ApiLogSilence
curl -s http://127.0.0.1:9090/api/v1/rules               # Prometheus 规则（13 条）
curl -s http://127.0.0.1:9093/api/v2/alerts
curl -s http://127.0.0.1:8025/api/v1/messages            # 本地 Mailpit 收件
```

Loki 3.3.2 的 ruler 规则接口是 `/prometheus/api/v1/rules`（Prometheus JSON 格式）或 `/loki/api/v1/rules`；`/api/v1/rules` 会返回 404。Grafana 数据源健康检查可通过 UI 或带本地账号的 API 验证；本地看板位于文件夹 Blog：`Blog API 总览`（uid `blog-api-overview`）与 `Blog Worker Pipeline`（uid `blog-worker-pipeline`，含 worker 存活/心跳/积压/耗时/错误/DLQ/Kafka lag/日志面板）。

关闭本地观测栈（保留数据卷）：

```bash
docker compose --profile observability down
# 若同项目还有不想停的共享服务，不要全项目 down：只停观测服务与 worker
# docker compose --profile observability stop api outbox-relay transcode-worker mail-worker loki alloy grafana prometheus alertmanager kafka-exporter
# 仅清空观测数据时再显式加 -v（会删掉所有命名卷数据，慎用）
```

### 配置静态校验

```bash
make observability-config
# 等价于：bash scripts/check-observability-config.sh
# 负面回归（在临时副本上改坏配置并断言非零退出，不改工作区）：
bash scripts/test-observability-config.sh
```

脚本解析根与 deploy 的 `docker compose config --format json`，检查六个观测服务与 profile、全部发布端口 `host_ip=127.0.0.1`、`kafka-exporter` 无宿主端口且同时接入观测/broker 网络、Kafka 不加入观测网络、worker 的 `blog_logs` 标签/观测网络/JSON 与指标环境、Prometheus 五任务目标与 `service` 映射、13 条告警名/级别/`runbook_url` 锚点、Alertmanager 无密码字面量且开启 resolved/API 与 WorkerDown 抑制、Loki 7 天/Prometheus 15 天保留、Grafana 数据源与两张看板、Alloy 通用标签规则。CI 的 lint job 也执行 `make observability-config`。`scripts/test-observability-config.sh` 用 14 个临时负例（缺失标签、目标错、告警缺失、端口 `0.0.0.0`、exporter 发布宿主端口等）验证脚本会在不修改工作区的情况下非零退出。

## 5. 指标清单

API 通过独立端口暴露 Prometheus 文本格式指标，主端口不提供 `/metrics`（迭代 6b-1）。三个 worker 复用同一套 `METRICS_ENABLED` / `METRICS_BIND` 配置与 `internal/metrics` 生命周期，在各自独立端口暴露指标（迭代 6d）。

### 配置

| 配置 / 环境变量 | 默认 | 说明 |
|---|---|---|
| `METRICS_ENABLED` / `metrics_enabled` | `true` | 是否启动指标 server；`false` 时完全不监听 |
| `METRICS_BIND` / `metrics_bind` | `127.0.0.1:9091` | 指标监听地址，必须是 `host:port`；不能带 `http://` 前缀，端口 1–65535；容器内使用 `0.0.0.0:9091` |

- 配置校验在启动阶段完成（`config/validate.go` 的 `validateMetrics`），非法值在连库前退出。
- `METRICS_ENABLED=false` 时跳过绑定地址校验，允许地址留空。
- 指标开启后监听失败（例如端口被占用）会使进程启动失败，不静默降级。
- 指标 server 只提供 `GET /metrics`：其它路径返回 404，其它方法返回 405；SIGTERM 时按超时关闭 server 与心跳/采样循环。

### API 指标（`service="api"`）

| 指标 | 类型 | 标签 | 来源 |
|---|---|---|---|
| `http_requests_total` | Counter | `method`, `route`, `status` | Gin 指标中间件 |
| `http_request_duration_seconds` | Histogram | `method`, `route` | 桶边界：5ms、10ms、25ms、50ms、100ms、250ms、500ms、1s、2.5s、5s、10s |
| `http_inflight_requests` | Gauge | 无 | 请求进入 +1，结束 -1 |
| `access_log_dropped_total` | CounterFunc | 无 | `logqueue.Queue.Dropped()`，抓取时读取累计值 |
| `db_pool_open_connections` | GaugeFunc | 无 | `sql.DB.Stats().OpenConnections` |
| `db_pool_in_use_connections` | GaugeFunc | 无 | `sql.DB.Stats().InUse` |
| `db_pool_idle_connections` | GaugeFunc | 无 | `sql.DB.Stats().Idle` |
| `db_pool_wait_count_total` | CounterFunc | 无 | `sql.DB.Stats().WaitCount` |
| `db_pool_wait_duration_seconds_total` | CounterFunc | 无 | `sql.DB.Stats().WaitDuration` |
| `go_*` / `process_*` | 标准 collectors | 无 | `client_golang` Go / Process collector |

- `route` 取 Gin 的 `c.FullPath()` 路由模板（如 `/api/v1/posts/:id`）；未匹配路由记 `unmatched`。
- 禁止使用原始 URL、文章 ID、查询参数、账号、邮箱、token 或请求体作为标签值，避免基数爆炸与敏感信息泄漏。
- 中间件顺序：`RequestID` → `Metrics` → `AccessLog` → `Recovery`；`Metrics` 在 `c.Next()` 返回后读取最终状态码（panic 按 500 记录）。
- 访问日志队列丢弃的 5 秒 `reportDroppedLogs` 日志上报仍保留，与指标并存。

### Worker 标准指标（共享 `internal/workerobs`）

所有 worker 都注册独立 registry（含 `go_*`/`process_*` 与 `db_pool_*`），并暴露以下标准指标：

| 指标 | 类型 | 标签 | 说明 |
|---|---|---|---|
| `worker_processed_total` | Counter | `outcome` | 处理结果计数；`outcome` 预置六值：`success`、`retry`、`dlq`、`duplicate`、`skipped`、`failed`，零值序列抓取时也完整存在 |
| `worker_processing_duration_seconds` | Histogram | 无 | 单条记录/任务处理耗时；桶：0.05、0.1、0.25、0.5、1、2.5、5、10、30、60、120、300、600、1800（覆盖长转码） |
| `worker_inflight` | Gauge | 无 | 当前在途处理数，结束时归零，计数不会为负 |
| `worker_loop_errors_total` | Counter | `stage` | 循环阶段错误；`stage` 白名单预置：`poll`、`parse`、`claim`、`process`、`send`、`publish`、`db`、`mark`、`commit`、`recover`、`cleanup` |
| `worker_stale_recovered_total` | Counter | `kind` | stale 回收数量；`kind`：`transcode`、`delivery` |
| `worker_heartbeat_timestamp_seconds` | Gauge | 无 | 最近心跳 unix 秒；同时每 5 分钟输出 `msg="heartbeat"` 的 INFO 日志 |
| `worker_backlog_sample_timestamp_seconds` | Gauge | `scope` | 最近一次成功积压采样时间；`scope`：`outbox`、`mail`、`transcode` |
| `worker_backlog_sample_errors_total` | Counter | `scope` | 积压采样失败/超时总数 |

**各 worker 的 outcome 映射**：

| Worker | 服务标签 | 映射 |
|---|---|---|
| outbox-relay | `relay` | 发布成功 `success`；发布失败记录 `worker_loop_errors_total{stage="publish"}` 并在日志记 `outcome="retry"`，行回滚待下轮重发；stale 转码回收计入 `worker_stale_recovered_total{kind="transcode"}` |
| transcode-worker | `transcode-worker` | `MarkReady` 成功 `success`；可重试失败安排重试 `retry`；重试耗尽或不可重试进入终态 `dlq`（可重试耗尽）/ `failed`（不可重试）；claim 抢不到（重复/退避未到/耗尽）`duplicate`；消息非法/缺字段跳过 `skipped` |
| mail-worker | `mail-worker` | `MarkSent` 成功 `success`；可重试 SMTP 失败 `retry`；达到上限 `dlq`，不可重试终态 `failed`；claim 抢不到 `duplicate`；消息非法/缺字段或模板不可恢复跳过 `skipped`；janitor stale 回收计入 `worker_stale_recovered_total{kind="delivery"}` |

**积压 gauge（后台采样，不在 scrape 时查库）**：

| 指标 | scope | 口径 |
|---|---|---|
| `outbox_pending_count` | `outbox` | 未发布 outbox 行总数 |
| `outbox_due_count` | `outbox` | `available_at <= now()` 的未发布行数 |
| `outbox_oldest_due_age_seconds` | `outbox` | 最老到期行等待秒数，无到期为 0 |
| `outbox_max_pending_attempts` | `outbox` | 未发布行最大 attempts，无 pending 为 0 |
| `mail_deliveries_pending_count` | `mail` | `status='pending'` 总数（含退避未到期） |
| `mail_deliveries_due_count` | `mail` | pending 且 `next_run_at <= now()` |
| `mail_deliveries_processing_count` | `mail` | `status='processing'` 总数 |
| `mail_deliveries_stale_count` | `mail` | processing 且 `locked_at` 超过 `mail_stale_lock` |
| `mail_deliveries_oldest_due_age_seconds` | `mail` | 最老到期 pending 等待秒数 |
| `transcode_jobs_queued_count` | `transcode` | `status='queued'` 总数 |
| `transcode_jobs_due_count` | `transcode` | queued 且 `next_run_at <= now()` |
| `transcode_jobs_processing_count` | `transcode` | `status='processing'` 总数 |
| `transcode_jobs_stale_count` | `transcode` | processing 且 `locked_at` 超过 `transcode_stale_lock` |
| `transcode_jobs_oldest_due_age_seconds` | `transcode` | 最老到期 queued 等待秒数 |

- 采样器启动立即采样，周期 15s，单次查询独立超时 2s，同步执行不重叠；查询失败时所有业务 gauge 置 NaN、递增 `worker_backlog_sample_errors_total{scope}`、不更新成功时间戳，错误日志每个 scope 最多每分钟一条且不打印 SQL/结果/敏感值。
- 采样 SQL 只用数据库 `now()` 与既有状态字段，不读取 `payload`、`last_error`、`recipient_email`、`template_data` 等敏感/大字段。
- 标签基数红线：worker 指标只允许 `outcome`、`stage`、`kind`、`scope` 四个白名单标签；身份由 Prometheus 的 `job`/`service`/`instance` 提供。禁止把 `event_id`、`delivery_id`、`file_id`、`job_id`、outbox id、邮箱、topic 消息体、token、密码放进指标标签。`kafka_consumergroup_lag` 的 `consumergroup`/`topic`/`partition` 来自 exporter 固定过滤集合，基数有界。

## 6. 告警规则与路由

Prometheus 指标规则共 13 条（API 3 条 + worker/Kafka 10 条），生产/本地 dev 只差 `for` 时长（本地 dev 缩短便于演练）：

| 告警 | 表达式摘要 | 生产/本地 `for` | 级别 | component / service |
|---|---|---|---|---|
| `ApiHigh5xxRatio` | `sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m])) > 0.05 and sum(rate(http_requests_total[5m])) > 0.1` | 5m / 10s | critical | service=api |
| `ApiDown` | `up{job="blog-api"} == 0` | 1m / 10s | critical | service=api |
| `AccessLogDropped` | `increase(access_log_dropped_total[5m]) > 0` | 1m / 10s | warning | service=api |
| `WorkerDown` | `up{service=~"relay\|transcode-worker\|mail-worker"} == 0` | 1m / 10s | critical | component=worker，service 取目标标签 |
| `WorkerHeartbeatStale` | `time() - worker_heartbeat_timestamp_seconds > 90` | 1m / 10s | warning | component=worker |
| `WorkerBacklogSampleStale` | `time() - worker_backlog_sample_timestamp_seconds > 90` | 2m / 20s | warning | component=worker |
| `OutboxBacklogStuck` | `outbox_due_count > 100 or outbox_oldest_due_age_seconds > 60` | 5m / 20s | warning | component=worker, service=relay |
| `MailDeliveryBacklogStuck` | `mail_deliveries_due_count > 100 or mail_deliveries_oldest_due_age_seconds > 120` | 5m / 20s | warning | component=worker, service=mail-worker |
| `TranscodeBacklogStuck` | `transcode_jobs_due_count > 20 or transcode_jobs_oldest_due_age_seconds > 600` | 10m / 20s | warning | component=worker, service=transcode-worker |
| `KafkaConsumerLagHigh` | `sum by (service, consumergroup, topic) (kafka_consumergroup_lag{过滤范围}) > 1000` | 5m / 20s | warning | component=kafka, service=kafka |
| `KafkaExporterDown` | `up{job="kafka-exporter"} == 0` | 1m / 10s | critical | component=kafka, service=kafka |
| `WorkerDlqAdded` | `sum by (service) (increase(worker_processed_total{outcome="dlq"}[10m])) > 0` | 无 / 无 | warning | component=worker, service 取目标标签 |
| `WorkerLoopErrors` | `sum by (service, stage) (increase(worker_loop_errors_total[5m])) > 10` | 5m / 20s | warning | component=worker, service 取目标标签 |

Loki ruler 规则（API 日志）：

| 告警 | 表达式 | 含义 |
|---|---|---|
| `ApiPanic` | `count_over_time({service="api"} |= "panic recovered" [1m]) > 0` | 1 分钟内出现 Recovery 的 panic 日志（避免普通用户内容含 panic 字样误报） |
| `ApiLogSilence` | `absent_over_time({service="api"} |= "heartbeat" [10m])` | 10 分钟无 heartbeat，进程或日志链路断流（需要 `LOG_LEVEL=info`） |

- API 规则带 `severity`、`service="api"` 标签，annotation 包含 `summary`、`description`、`runbook_url: "docs/runbook.md#告警处置"`；worker/Kafka 规则带 `severity`、`component`，`service` 来自 Prometheus 目标标签或聚合保留，`runbook_url` 指向 `docs/runbook.md` 对应小节锚点（如 `#workerdown`）。
- Alertmanager 统一路由到邮件 receiver：按 `alertname` 分组，`group_wait: 10s`、`group_interval: 1m`、`repeat_interval: 4h`，`send_resolved: true`。
- 抑制：`ApiDown` 按相同 `service` 抑制 `ApiHigh5xxRatio` 与 `ApiPanic`；`WorkerDown` 按相同 `service` 抑制 `WorkerHeartbeatStale`、`WorkerBacklogSampleStale`、`OutboxBacklogStuck`、`MailDeliveryBacklogStuck`、`TranscodeBacklogStuck`，避免根因告警被后果告警淹没；`KafkaConsumerLagHigh` / `KafkaExporterDown` 的 `service="kafka"`，不被 worker 抑制，worker 宕机时仍可见。
- SMTP 变量只从环境读取：`ALERT_SMTP_HOST`、`ALERT_SMTP_PORT`、`ALERT_SMTP_USER`、`ALERT_SMTP_PASSWORD`、`ALERT_SMTP_FROM`、`ALERT_EMAIL_TO`、`ALERT_SMTP_REQUIRE_TLS`；`alertmanager.yml` 模板不含密码字面量。官方镜像不支持配置内环境变量展开，启动脚本 `alertmanager-entrypoint.sh` 在容器内 `/tmp` 渲染权限 0600 的临时配置后 `exec alertmanager`（不落盘到仓库、不打印值）。
- 根 compose 注入 Mailpit 本地默认值（`mailpit:1025`、无 TLS、`ops@blog.local`）；deploy 通过 `runtime.env` 注入真实 SMTP。启用观测栈的环境必须填写 `GRAFANA_ADMIN_PASSWORD` 与告警 SMTP 必填变量；`deploy.sh prod` 启动前预检非空（仅报变量名，不输出值），需要认证时 `ALERT_SMTP_USER`/`ALERT_SMTP_PASSWORD` 成对填写。

## 7. 故障排查

| 现象 | 排查 |
|---|---|
| `make observability-config` 报端口 `host_ip` 非 `127.0.0.1` 或检查失败 | 检查 compose 端口是否写成短语法或 `0.0.0.0`（注意 exporter 不应有任何宿主端口）；按脚本报错定位缺失的标签/网络/目标/告警/看板配置 |
| Loki 查不到某个服务日志 | 确认容器有合法 `blog_logs=<service>` 标签且运行中（`docker ps --filter label=blog_logs`）；日志服务名用逻辑值（`api`/`relay`/`transcode-worker`/`mail-worker`），不是容器名或 deploy 服务名 `worker`；看 Alloy 日志；若报 `Cannot connect to the Docker daemon`，检查 `docker exec <alloy> ls -l /var/run/docker.sock` 必须是 socket 而非目录（macOS Colima 不要覆盖 `DOCKER_SOCK` 为宿主路径）；确认 `loki` 健康 |
| Grafana 面板为空 | 先查 Prometheus targets：`curl -s http://127.0.0.1:9090/api/v1/targets` 中 `blog-api`、`relay`、`transcode-worker`、`mail-worker`、`kafka-exporter` 是否 `up`；worker 指标在容器网络内抓 `http://<worker>:9091/metrics`（宿主没有 worker 端口），API 抓 `http://127.0.0.1:9091/metrics`；检查数据源 UID/URL 与 `datasources.yml` 挂载 |
| worker 的 `/metrics` 在宿主 curl 不通 | 预期：worker 不发布宿主端口；通过 Prometheus、Grafana 或 `docker compose exec -T prometheus wget -qO- http://outbox-relay:9091/metrics` 验证 |
| `WorkerDown` / Prometheus 抓不到 `relay` 或 `transcode-worker` | 本地根 compose 目标为 `outbox-relay:9091` / `transcode-worker:9091`，deploy 为 `relay:9091` / `worker:9091`；确认 worker 有 `METRICS_BIND=0.0.0.0:9091`、`METRICS_ENABLED=true` 且加入 `observability` 网络 |
| `WorkerHeartbeatStale` | 查 `LOG_LEVEL` 是否 `info`、worker 是否卡住/被 SIGSTOP，指标时间戳是否仍更新；若同时 `WorkerDown` 通知会被抑制但仍可在 `/api/v2/alerts` 看到 |
| `WorkerBacklogSampleStale` / 积压 gauge 为 NaN | 看 `worker_backlog_sample_errors_total{scope}` 与 worker 日志错误；检查数据库连通、连接池、锁等待与查询超时（2s）；查询恢复后 gauge 自动回填 |
| `KafkaConsumerLagHigh` / `KafkaExporterDown` | 查 exporter 是否在运行（无宿主端口，用 `docker compose exec -T prometheus wget -qO- http://kafka-exporter:9308/metrics`）；确认 exporter 同时接入观测网络与 broker 网络（根 `default` / deploy `internal`），Kafka 本身不应加入观测网络；再按 runbook 查消费组 lag 与 worker 处理速率 |
| 告警不触发 / 不到邮件 | 查 Prometheus 规则 `curl -s http://127.0.0.1:9090/api/v1/rules`、Loki 规则 `curl -s http://127.0.0.1:3100/prometheus/api/v1/rules`、Alertmanager `curl -s http://127.0.0.1:9093/api/v2/alerts`；核对邮件收件箱/Mailpit；看 alertmanager 日志是否缺环境变量；确认期望的 `for` 已满足且未被 `WorkerDown`/`ApiDown` 抑制 |
| `ApiLogSilence` 误报但服务正常 | 检查环境 `LOG_LEVEL` 是否为 `info`（`warn` 会过滤心跳）；检查 api 日志每 5 分钟是否有 heartbeat；检查 Alloy/Loki 链路 |
| 本地跑 `make check-tests` 时根包集成测试子进程报健康检查前退出 | 本地观测栈的 `homework4-api-1` 占用了宿主 `127.0.0.1:9091`，与测试子进程默认指标端口冲突；先停止/删除本地 api 容器释放 9091 后重跑（不是 Go 代码回归） |
| 告警邮件没有 `resolved` | 确认规则恢复后 Alertmanager 发送 resolved；检查 `send_resolved: true` 与 SMTP 连通性；`ApiDown`/`WorkerDown` 抑制解除后其它告警才恢复通知 |
| 本地端口冲突 | 用 `LOKI_PORT` / `PROMETHEUS_PORT` / `GRAFANA_PORT` / `ALERTMANAGER_PORT` / `GRAFANA_ADMIN_PASSWORD` 覆盖根 compose；同机 staging/prod 必须分配不同宿主端口 |
| 启动报 `监听指标地址 ... 失败` | 端口被占用：容器内 9091 被占用或宿主 `127.0.0.1:9091` 被本地 api/测试占用；停掉占用进程或改 `METRICS_BIND` |
| 启动报 `metrics_bind ...` 配置错误 | 检查格式必须是 `host:port`，不带 `http://`，端口 1–65535 |
| 主端口 `/metrics` 返回 404 | 预期行为；指标只在 `METRICS_BIND` 上 |
| `/metrics` 里没有 `http_requests_total` | 还没有请求进入中间件；先打一个业务请求 |
| `db_pool_*` 全为 0 | 连接池当前没有连接 / 没有等待，属于正常快照 |
| 关闭时出现 `指标服务优雅关闭超时` | 有慢客户端占着指标连接；进程仍会在超时后强制关闭退出 |
| Grafana 登录用默认密码失败（prod） | prod 没有默认密码；在 `runtime.env` 设置 `GRAFANA_ADMIN_PASSWORD` 并重新部署/重启 Grafana；部署预检会拒绝空值 |

## 8. 相关文件

- 全链路说明（谁拉谁、日志如何进 Loki、告警如何发邮件）：[observability-flow.md](observability-flow.md)
- 观测配置：`deploy/observability/`（共享 compose、Loki/Alloy/Prometheus/Alertmanager 配置与规则、Grafana provisioning/看板）
- 本地/部署接入：`docker-compose.yml`、`deploy/compose.base.yml`
- 部署预检与 profile：`deploy/scripts/deploy.sh`
- 运行时变量示例：`deploy/runtime.env.example`
- 静态校验：`scripts/check-observability-config.sh`（`make observability-config`）、负面回归 `scripts/test-observability-config.sh`
- 告警处置：`docs/runbook.md` 的「告警处置」与各 worker/Kafka 小节
- 指标实现：`internal/metrics/`、`internal/workerobs/`、`internal/app/metrics.go`、`middleware/metrics.go`、`config/config.go`、`config/validate.go`
- 演练记录：`docs/drills/`（含 worker 可观测性隔离演练）
