# 可观测性全链路：日志、指标与告警怎么流动

本页讲清 `deploy/observability/compose.observability.yml` 里各服务之间谁连谁、谁拉谁、日志如何进入 Loki、告警如何变成邮件。配置清单、端口矩阵与排查命令见 [observability.md](observability.md)。

## 1. 一张总图

```text
                         ┌──────────────── 日志链路（推） ────────────────┐
api 进程 stdout JSON ──► Docker json-file 日志 ──► Alloy ──push──► Loki :3100
                       （docker.sock 只读）        （loki.source.docker）（loki.write）
                                                                    │
                                              Loki ruler 查日志并告警 ──┐
                                                                      ▼
                         ┌──────────────── 指标链路（拉） ────────────────┐
api :9091/metrics ◄──pull── Prometheus :9090（每 15s）──规则评估──► Alertmanager :9093
                                                                ▲
                                               Loki ruler 告警 ──┘
                                                                    │ SMTP
                                                                    ▼
                                                           Mailpit（本地）/ 外部 SMTP
                                                                    │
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
| Prometheus | `api:9091/metrics` | 拉取，HTTP GET | 每 15s | 应用指标快照 |
| Prometheus | `alertmanager:9093` | 推送，HTTP API | 规则从 pending 变 firing/resolved 时 | 指标告警 |
| Loki ruler | `alertmanager:9093` | 推送，HTTP API | 日志规则触发/恢复时 | 日志告警 |
| Alertmanager | SMTP：本地 `mailpit:1025`，生产外部 SMTP | 推送，SMTP | 按分组/重复策略 | 告警与恢复邮件 |
| Alloy | Docker daemon socket | 拉取，Docker API | 持续监听 | 容器发现与日志流 |
| Alloy | `loki:3100/loki/api/v1/push` | 推送，HTTP POST | 持续 | 带标签的日志行 |
| 用户浏览器 | `grafana:3000` | HTTP | 按需 | 看板/探索查询 |
| Grafana 后端 | `prometheus:9090`、`loki:3100` | 拉取，HTTP（`access: proxy`） | 按需 | PromQL / LogQL 查询 |

网络隔离：

- 本地根 `docker-compose.yml`：`observability` 是普通桥接网络；`api`（仅 `observability` profile）同时接 `default` 和 `observability`，所以 Prometheus 能抓 `api:9091`；`mailpit` 也接 `observability` 供 Alertmanager 投递。
- 部署 `deploy/compose.base.yml`：`observability` 设为 `internal: true`，不直接进出外网；`api` 接 `internal` + `egress` + `observability`；`alertmanager` 额外接 `egress` 才能访问外部 SMTP；部署不把 `9091` 发布到宿主。
- 所有组件只在 `observability` profile 下启动（根 compose 的 `api` 也一样）。

## 3. 日志链路：stdout → Docker → Alloy → Loki

### 3.1 应用只写 stdout

Go 的 `slog` 把 JSON 写进容器主进程的 stdout（错误/某些输出到 stderr）。应用不直接连 Loki，也不把日志写到文件。

- 部署环境必须 `LOG_LEVEL=info`：`heartbeat` 是 INFO 级，每 5 分钟一条；生产默认 `warn` 会把它过滤掉，导致 Loki `ApiLogSilence` 误报。
- 日志不把账号、邮箱、token、原始 URL 等作为标签或明文输出；邮箱脱敏。

### 3.2 Docker 把 stdout 存成日志文件

Docker 默认日志驱动 `json-file` 会接走容器 stdout/stderr，按行写入宿主机 `/var/lib/docker/containers/<容器ID>/<容器ID>-json.log`。应用输出的 JSON 只是文本内容，Docker 再包一层自己的记录：

```json
{"log":"{\"level\":\"info\",\"msg\":\"heartbeat\"}\n","stream":"stdout","time":"2026-12-15T..."}
```

`docker logs`、`docker compose logs` 和 Alloy 从 Docker API 读到的都是这一份日志。部署业务容器（含 `api`）配了 `json-file` 轮转：单文件 10m、保留 3 个；本地根 compose 未显式配置，走 Docker 默认。

### 3.3 Alloy 发现容器并推送

[alloy.alloy](../deploy/observability/alloy.alloy) 只做三件事，配置都在观测容器里，不需要应用改动：

1. `discovery.docker` 只读挂载 `/var/run/docker.sock`，按容器标签 `blog_logs=api` 筛选（不依赖 compose project 名，因此不会误采同机其它项目）。根的本地 `api` 与部署 `api` 都有这个标签。
2. `discovery.relabel` 给日志流加标签：`project` 取自 compose project 标签，`container` 取容器名并去掉前导 `/`，`service` 固定写 `api`。
3. `loki.source.docker` 读取这些容器的日志流，交给 `loki.write` 推到 `http://loki:3100/loki/api/v1/push`。

Alloy 自身的 HTTP UI 只监听容器内 `127.0.0.1:12345`，没有发布到宿主。

### 3.4 Loki 存储与日志告警

- Loki 收到日志后按流标签（`service`、`project`、`container`）存到 `loki_data` 卷；保留期 7 天（`168h`），compactor 开启保留清理。
- Loki ruler 从挂载的 `/etc/loki/rules/fake/rules.yml`（宿主 `deploy/observability/loki-rules/rules.yml`）加载日志规则，按 LogQL 查询 Loki：
  - `ApiPanic`：1 分钟内出现 `panic recovered`
  - `ApiLogSilence`：10 分钟内没有 `heartbeat`
- 规则触发后由 Loki 推给 `alertmanager:9093`。

### 3.5 查询路径

Grafana 的 Loki 数据源地址是 `http://loki:3100`，`uid=loki`，`access: proxy`：浏览器只访问 Grafana，Grafana 后端再查 Loki。`{"service":"api"}` 等 LogQL 里的 `service` 标签来自 Alloy 第 2 步的重写。

## 4. 指标链路：api 暴露 → Prometheus 拉取

- `api` 的指标服务监听独立地址 `METRICS_BIND`：本地/部署 compose 内是 `0.0.0.0:9091`，路径 `/metrics`；主端口 `8080` 的 `/metrics` 返回 404。部署不把 9091 发布到宿主，只在 `observability` 网络内被抓取；本地为了调试发布 `127.0.0.1:9091`。
- Prometheus 配置（本地 `prometheus.dev.yml`、部署 `prometheus.yml` 内容一致）只有一个抓取任务 `blog-api`，目标 `api:9091`，`metrics_path: /metrics`，抓取和规则评估间隔都是 15s。
- 指标包括 HTTP 请求计数/耗时/进行中请求、DB 连接池、日志队列与 `access_log_dropped_total`、`heartbeat` 等；具体清单和标签规则见 [observability.md](observability.md) 第 5 节。
- Prometheus 把样本存进 `prom_data` 卷，保留 15 天。抓不到 `api:9091` 时 `up{job="blog-api"} == 0`，规则 `ApiDown` 触发。

## 5. 告警链路：两路规则 → Alertmanager → 邮件

```text
Prometheus 规则（alerts.yml / alerts.dev.yml）
  ApiHigh5xxRatio / ApiDown / AccessLogDropped ──┐
                                                 ├─► Alertmanager:9093 ─► SMTP ─► 收件箱
Loki ruler 规则（loki-rules/rules.yml）           │
  ApiPanic / ApiLogSilence ──────────────────────┘
```

- Prometheus 按 `rule_files` 加载规则，本地用 `alerts.dev.yml`（`for` 缩短为 10s，便于演练），部署用 `alerts.yml`。
- Alertmanager 配置由 `alertmanager-entrypoint.sh` 在启动时把环境变量（SMTP 主机/端口/账号/密码、发件人、收件人）渲染到 `/tmp` 下 0600 的临时配置，再 `exec alertmanager`；仓库里的模板不含密码字面量。
- 路由：全部告警进 `email` receiver，按 `alertname` 分组，`group_wait: 10s`、`group_interval: 1m`、`repeat_interval: 4h`，`send_resolved: true`（恢复后补发 resolved 邮件）。
- 抑制：`ApiDown` firing 时，同 `service="api"` 的 `ApiHigh5xxRatio` 和 `ApiPanic` 被抑制，避免服务整体挂掉时告警刷屏。
- 本地根 compose 把 Alertmanager 指向 `mailpit:1025`（无认证无 TLS），在 `http://127.0.0.1:8025` 看邮件；部署通过 `runtime.env` 提供真实 SMTP，走 `alertmanager` 的 `egress` 网络。

## 6. Grafana 的角色

- Grafana 只负责展示：预置数据源 `Prometheus`（`http://prometheus:9090`，默认）和 `Loki`（`http://loki:3100`），`access: proxy`。
- 看板 `grafana/dashboards/blog-api.json` 与 provisioning 目录以只读 bind 挂载；用户和仪表盘元数据存 `grafana_data` 卷。
- 浏览器不能直接访问 Prometheus/Loki/Alertmanager 的容器地址；本地排障时可直接访问宿主回环端口 `127.0.0.1:3000/9090/3100/9093`。

## 7. 本地与部署差异

| 项 | 本地根 compose | 部署 compose |
|---|---|---|
| 观测 profile | `--profile observability` | prod `--profile full --profile observability`；staging 默认不开 |
| api 日志标签/网络 | `blog_logs: api`，`default` + `observability` | `blog_logs: api`，`internal` + `egress` + `observability` |
| 9091 宿主端口 | 发布 `127.0.0.1:9091`，方便 curl | 不发布，仅网络内访问 |
| Prometheus 规则 | `prometheus.dev.yml` + `alerts.dev.yml` | `prometheus.yml` + `alerts.yml` |
| 告警邮件 | Mailpit `mailpit:1025`，Web UI `127.0.0.1:8025` | `runtime.env` 里的真实 SMTP，经 `egress` 出网 |
| 观测网络 | 普通桥接 | `internal: true` |
| 日志轮转 | 未显式配置，走 Docker 默认 | 业务容器 `json-file`，10m × 3（含 `api`） |

## 8. 验证链路的最短路径

完整启动与命令见 [observability.md](observability.md) 第 4 节；按链路逐段核对：

```bash
# 1) api 自身指标与日志（容器内）
curl -s http://127.0.0.1:9091/metrics | grep -E '^http_requests_total|^heartbeat'
docker compose --profile observability logs --tail=20 api

# 2) Prometheus 抓取是否成功
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"job":"blog-api"[^}]*'

# 3) Loki 是否收到带 service=api 的日志
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"}' --data-urlencode 'limit=5'

# 4) 规则与告警状态
curl -s http://127.0.0.1:9090/api/v1/rules
curl -s http://127.0.0.1:3100/prometheus/api/v1/rules
curl -s http://127.0.0.1:9093/api/v2/alerts
```

查不到日志时按链路顺序排查：`api` 是否在运行且打了 `blog_logs=api` → `docker logs` 有没有输出（检查 `LOG_LEVEL`）→ Alloy 日志是否连上 Docker socket → Loki 是否健康 → 查询的标签是否是 `{service="api"}`。告警不到邮件时先看 Prometheus/Loki 规则是否 firing，再看 Alertmanager `/api/v2/alerts` 与 Mailpit 或 SMTP 连通性。

## 9. 相关文件

- 共享 Compose：`deploy/observability/compose.observability.yml`
- 采集与存储：`deploy/observability/alloy.alloy`、`loki.yml`、`loki-rules/rules.yml`
- 抓取与告警：`prometheus.yml`、`prometheus.dev.yml`、`alerts.yml`、`alerts.dev.yml`、`alertmanager.yml`、`alertmanager-entrypoint.sh`
- 数据源与看板：`deploy/observability/grafana/provisioning/`、`grafana/dashboards/blog-api.json`
- 接入配置：`docker-compose.yml`、`deploy/compose.base.yml`
- 配置清单与排错：[observability.md](observability.md)
- 演练记录：[drills/2026-12-14-observability-alerting.md](drills/2026-12-14-observability-alerting.md)
