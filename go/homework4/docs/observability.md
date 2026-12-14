# 可观测性：指标、日志与告警

应用指标由 Prometheus 抓取（迭代 6b-1 `add-metrics`），容器日志由 Alloy 送入 Loki、由 Loki ruler 和 Prometheus 规则产生告警、Alertmanager 发邮件（迭代 6b-2 `add-log-alerting`）。本变更不改 Go 代码与数据库迁移。

## 1. 组件与拓扑

共享配置只有一份：`deploy/observability/compose.observability.yml`，根 `docker-compose.yml` 与部署用 `deploy/compose.base.yml` 都通过 `include` 引入它，因此本地与生产走同一套日志/指标/告警配置。

```text
api（容器 stdout JSON 日志）
  └─ Alloy（Docker API 发现 blog_logs=api 容器）──► Loki :3100
                                                      │ ruler（/prometheus/api/v1/rules）
                                                      ▼
api :9091/metrics ◄── Prometheus :9090（15s 抓取）──► Alertmanager :9093 ──► SMTP / Mailpit
  └─ Prometheus 规则（alerts.yml / alerts.dev.yml）──┘
Grafana :3000 ──► 数据源 Prometheus（uid=prometheus）与 Loki（uid=loki）
```

| 服务 | 镜像 | 作用 | 配置/挂载 |
|---|---|---|---|
| `loki` | `grafana/loki:3.3.2` | 日志存储、7 天保留、本地 ruler 规则 | `loki.yml`、`loki-rules/rules.yml` → `/etc/loki/rules/fake` |
| `alloy` | `grafana/alloy:v1.7.5` | 采集带 `blog_logs=api` 标签的容器日志并附加 `service="api"`/`project`/`container` | `alloy.alloy`；只读挂载 Docker socket |
| `prometheus` | `prom/prometheus:v2.55.1` | 抓取 `api:9091/metrics`，评估指标告警规则 | `prometheus.yml`（部署）/`prometheus.dev.yml`（根本地）、`alerts.yml`/`alerts.dev.yml` |
| `alertmanager` | `prom/alertmanager:v0.27.0` | 分组、抑制、发送告警与恢复邮件 | `alertmanager.yml` 模板 + 启动脚本渲染环境变量 |
| `grafana` | `grafana/grafana:11.4.0` | 预置 Loki/Prometheus 数据源与 7 面板 API 看板 | `grafana/provisioning/`、`grafana/dashboards/blog-api.json` |
| `mailpit`（仅本地根 compose） | `axllent/mailpit:v1.21.8` | 接收本地告警邮件，Web UI 查看 | `127.0.0.1:8025` |

所有观测服务都带 `profiles: ["observability"]`；根 compose 的 `api` 也仅随该 profile 启动。`deploy/compose.base.yml` 的 `api` 加 `blog_logs: api` 标签并加入 `observability` 网络；部署不发布 9091 到宿主。

## 2. 日志与指标链路

- **日志**：api 输出 JSON 到 stdout；Alloy 用 `discovery.docker` 读取容器，只保留带 `blog_logs=api` 标签的容器（不依赖 compose project 名，不采集其它项目），附加 `service="api"`、`project`、`container` 后推送到 `http://loki:3100/loki/api/v1/push`。
- **指标**：配置、指标清单与标签规则见下文第 5 节；Prometheus 抓取任务 `blog-api` 指向 `api:9091`，抓取/评估间隔 15s。
- **日志级别前提**：心跳 `msg="heartbeat"` 每 5 分钟一条，级别为 INFO。启用告警的环境必须设 `LOG_LEVEL=info`；`prod` 默认 `warn` 会过滤心跳，导致 `ApiLogSilence` 误报（`runtime.env.example` 已写 `LOG_LEVEL=info`）。
- **标签基数与敏感信息**：日志/指标不把原始 URL、文章 ID、账号、邮箱、token、请求体作为 Loki/Prometheus 标签；邮箱在日志中脱敏，日志中不应出现密码或验证 token 明文。

## 3. 端口、保留期与数据卷

所有宿主发布端口都显式绑定 `127.0.0.1`，不会监听公网；宿主端口可用环境变量覆盖，避免同机 staging/prod 冲突。

| 变量 | 默认 | 服务 |
|---|---|---|
| `GRAFANA_PORT` | `3000` | Grafana Web（本地默认账号 `admin`，密码 `GRAFANA_ADMIN_PASSWORD`，根 compose 本地默认 `blog-local-admin`） |
| `PROMETHEUS_PORT` | `9090` | Prometheus Web/API |
| `LOKI_PORT` | `3100` | Loki HTTP API |
| `ALERTMANAGER_PORT` | `9093` | Alertmanager Web/API |
| `DOCKER_SOCK` | `/var/run/docker.sock` | Alloy 只读挂载的 Docker socket（容器内挂载源由 Docker daemon 解析） |

- 根 compose 本地 `api` 回环端口：`127.0.0.1:8081 → 8080`、`127.0.0.1:9091 → 9091`；Mailpit：`127.0.0.1:1025`（SMTP）、`127.0.0.1:8025`（Web UI）。
- 保留期：Loki `limits_config.retention_period: 168h`（7 天）+ compactor 保留清理开启（`retention_enabled: true`）；Prometheus 启动参数 `--storage.tsdb.retention.time=15d`。
- 命名卷：`loki_data`、`prom_data`、`grafana_data`、`alertmanager_data`；`docker compose down`（不带 `-v`）后数据保留，`up` 后恢复。生产额外有 `pg_data` 等；Loki/Prometheus 卷容量由宿主磁盘上限兜底，需监控磁盘占用。
- **Docker socket 风险**：Alloy 挂载 `/var/run/docker.sock:ro` 读取容器元数据，能访问 Docker API，等价于宿主机较高权限；仅在受信宿主机启用，不把 socket 暴露到容器网络之外。macOS Colima 本机执行保持默认 `/var/run/docker.sock` 即可：`DOCKER_HOST`/CLI 用的 `$HOME/.colima/default/docker.sock` 是宿主机侧路径，容器 bind 源在 Colima VM 内解析，填宿主路径只会得到一个空目录（Alloy 报 `Cannot connect to the Docker daemon`）。只有 daemon 自身 socket 确实不在默认路径时才设 `DOCKER_SOCK`。

## 4. 本地起栈与验证

根 compose 已包含全部观测配置；`--profile observability` 只启动观测相关服务（`api` 依赖的 db/redis/kafka 会按健康检查一起启动）。

```bash
# 默认挂载 /var/run/docker.sock；Linux 与 macOS Colima 均可直接使用
docker compose --profile observability up -d --build \
  api loki alloy grafana prometheus alertmanager
# 若宿主 3000/9090/3100/9093 已被占用，可用环境变量覆盖回环端口，例如：
# LOKI_PORT=13100 PROMETHEUS_PORT=19090 GRAFANA_PORT=13000 ALERTMANAGER_PORT=19093 docker compose ...

# 基础健康检查
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8081/healthz
curl -s http://127.0.0.1:9091/metrics | grep -E 'http_requests_total|access_log_dropped_total'
curl -s http://127.0.0.1:9090/-/ready
curl -s http://127.0.0.1:3000/api/health
curl -s http://127.0.0.1:9093/-/ready

# 打一个业务请求，再查 Loki 日志与 Prometheus 规则
curl -s -o /dev/null 'http://127.0.0.1:8081/api/v1/posts?limit=1'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"}' --data-urlencode 'limit=5'
curl -s http://127.0.0.1:3100/prometheus/api/v1/rules   # Loki ruler 规则：ApiPanic、ApiLogSilence
curl -s http://127.0.0.1:9090/api/v1/rules               # Prometheus 规则
curl -s http://127.0.0.1:9093/api/v2/alerts
curl -s http://127.0.0.1:8025/api/v1/messages            # 本地 Mailpit 收件
```

Loki 3.3.2 的 ruler 规则接口是 `/prometheus/api/v1/rules`（Prometheus JSON 格式）或 `/loki/api/v1/rules`；`/api/v1/rules` 会返回 404。Grafana 数据源健康检查可通过 UI 或带本地账号的 API 验证；本地看板位于文件夹 Blog，标题为 API 总览。

关闭本地观测栈（保留数据卷）：

```bash
docker compose --profile observability down
# 若同项目还有不想停的共享服务，不要全项目 down：只停观测服务
# docker compose --profile observability stop api loki alloy grafana prometheus alertmanager
# 仅清空观测数据时再显式加 -v（会删掉所有命名卷数据，慎用）
```

### 配置静态校验

```bash
make observability-config
# 等价于：bash scripts/check-observability-config.sh
```

脚本解析根与 deploy 的 `docker compose config --format json`，检查五服务与 profile、全部发布端口 `host_ip=127.0.0.1`、观测挂载源存在、告警名齐全、`runbook_url` 锚点、Loki 7 天/Prometheus 15 天保留、Grafana 数据源与看板、Alertmanager 无密码字面量且开启 resolved/ApiDown 抑制。CI 的 lint job 也执行该检查。负面回归可用临时副本：把某个端口改成 `0.0.0.0` 或重命名一条告警，应非零退出并说明原因。

## 5. 指标清单（迭代 6b-1）

应用通过独立端口暴露 Prometheus 文本格式指标，主端口不提供 `/metrics`。

### 配置

| 配置 / 环境变量 | 默认 | 说明 |
|---|---|---|
| `METRICS_ENABLED` / `metrics_enabled` | `true` | 是否启动指标 server；`false` 时完全不监听 |
| `METRICS_BIND` / `metrics_bind` | `127.0.0.1:9091` | 指标监听地址，必须是 `host:port`；不能带 `http://` 前缀，端口 1–65535 |

- 配置校验在启动阶段完成（`config/validate.go` 的 `validateMetrics`），非法值在连库前退出。
- `METRICS_ENABLED=false` 时跳过绑定地址校验，允许地址留空。
- 指标开启后监听失败（例如端口被占用）会使进程启动失败，不静默降级。
- 指标 server 只提供 `GET /metrics`：其它路径返回 404，其它方法返回 405。

### 指标与标签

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

## 6. 告警规则与路由

指标规则生产/本地 dev 只差 `for` 时长（本地 dev 缩短便于演练）：

| 告警 | 表达式摘要 | 生产/本地 `for` | 级别 |
|---|---|---|---|
| `ApiHigh5xxRatio` | `sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m])) > 0.05 and sum(rate(http_requests_total[5m])) > 0.1` | 5m / 10s | critical |
| `ApiDown` | `up{job="blog-api"} == 0` | 1m / 10s | critical |
| `AccessLogDropped` | `increase(access_log_dropped_total[5m]) > 0` | 1m / 10s | warning |

Loki ruler 规则：

| 告警 | 表达式 | 含义 |
|---|---|---|
| `ApiPanic` | `count_over_time({service="api"} |= "panic recovered" [1m]) > 0` | 1 分钟内出现 Recovery 的 panic 日志（避免普通用户内容含 panic 字样误报） |
| `ApiLogSilence` | `absent_over_time({service="api"} |= "heartbeat" [10m])` | 10 分钟无 heartbeat，进程或日志链路断流（需要 `LOG_LEVEL=info`） |

所有规则带 `severity`、`service="api"` 标签，annotation 包含 `summary`、`description`、`runbook_url: "docs/runbook.md#告警处置"`。Alertmanager 统一路由到邮件 receiver：按 `alertname` 分组，`send_resolved: true`；`ApiDown` 抑制同服务的 `ApiHigh5xxRatio` 与 `ApiPanic` 以减少噪音。

- SMTP 变量只从环境读取：`ALERT_SMTP_HOST`、`ALERT_SMTP_PORT`、`ALERT_SMTP_USER`、`ALERT_SMTP_PASSWORD`、`ALERT_SMTP_FROM`、`ALERT_SMTP_REQUIRE_TLS`、`ALERT_EMAIL_TO`；`alertmanager.yml` 模板不含密码字面量。官方镜像不支持配置内环境变量展开，启动脚本 `alertmanager-entrypoint.sh` 在容器内 `/tmp` 渲染权限 0600 的临时配置后 `exec alertmanager`（不落盘到仓库、不打印值）。
- 根 compose 注入 Mailpit 本地默认值（`mailpit:1025`、无 TLS、`ops@blog.local`）；deploy 通过 `runtime.env` 注入真实 SMTP。启用观测栈的环境必须填写 `GRAFANA_ADMIN_PASSWORD` 与告警 SMTP 必填变量；`deploy.sh prod` 启动前预检非空（仅报变量名，不输出值），需要认证时 `ALERT_SMTP_USER`/`ALERT_SMTP_PASSWORD` 成对填写。

## 7. 故障排查

| 现象 | 排查 |
|---|---|
| `make observability-config` 报端口 `host_ip` 非 `127.0.0.1` | 检查 compose 端口是否写成短语法或 `0.0.0.0`；观测端口变量也需经 `127.0.0.1:` 绑定 |
| Loki 查不到 `{service="api"}` 日志 | 确认 api 容器有 `blog_logs=api` 标签且运行中；`docker compose ps`；看 Alloy 日志；若报 `Cannot connect to the Docker daemon`，检查 `docker exec <alloy> ls -l /var/run/docker.sock` 必须是 socket 而非目录（macOS Colima 不要覆盖 `DOCKER_SOCK` 为宿主路径）；确认 `loki` 健康 |
| Grafana 面板为空 | 先查 Prometheus target：`curl -s http://127.0.0.1:9090/api/v1/targets` 中 `blog-api` 为 `up`；抓 `curl -s http://127.0.0.1:9091/metrics`；检查数据源 UID/URL 与 `datasources.yml` 挂载 |
| 告警不触发 / 不到邮件 | 查 Prometheus 规则 `curl -s http://127.0.0.1:9090/api/v1/rules`、Loki 规则 `curl -s http://127.0.0.1:3100/prometheus/api/v1/rules`、Alertmanager `curl -s http://127.0.0.1:9093/api/v2/alerts`；核对邮件收件箱/Mailpit；看 alertmanager 日志是否缺环境变量 |
| `ApiLogSilence` 误报但服务正常 | 检查环境 `LOG_LEVEL` 是否为 `info`（`warn` 会过滤心跳）；检查 api 日志每 5 分钟是否有 heartbeat；检查 Alloy/Loki 链路 |
| 本地跑 `make check-tests` 时根包集成测试子进程报健康检查前退出 | 本地观测栈的 `homework4-api-1` 占用了宿主 `127.0.0.1:9091`，与测试子进程默认指标端口冲突；先停止/删除本地 api 容器释放 9091 后重跑（不是 Go 代码回归） |
| 告警邮件没有 `resolved` | 确认规则恢复后 Alertmanager 发送 resolved；检查 `send_resolved: true` 与 SMTP 连通性；`ApiDown` 抑制解除后其它告警才恢复通知 |
| 本地端口冲突 | 用 `LOKI_PORT` / `PROMETHEUS_PORT` / `GRAFANA_PORT` / `ALERTMANAGER_PORT` / `GRAFANA_ADMIN_PASSWORD` 覆盖根 compose；同机 staging/prod 必须分配不同宿主端口 |
| 启动报 `监听指标地址 ... 失败` | 端口被占用：`lsof -nP -iTCP:9091`，停掉占用进程或改 `METRICS_BIND` |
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
- 静态校验：`scripts/check-observability-config.sh`（`make observability-config`）
- 告警处置：`docs/runbook.md` 的「告警处置」小节
- 指标实现：`internal/metrics/metrics.go`、`middleware/metrics.go`、`internal/app/metrics.go`、`internal/app/heartbeat.go`、`config/config.go`、`config/validate.go`
