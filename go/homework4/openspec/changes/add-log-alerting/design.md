# Design

## Context

参见 `proposal.md`。6b-1 已完成应用侧指标与心跳：`http_requests_total`、`http_request_duration_seconds`、`http_inflight_requests`、`access_log_dropped_total`、`db_pool_*`、`go_*`/`process_*` 由独立 `9091/metrics` 提供，`msg="heartbeat"` 每 5 分钟输出一次。当前仓库只有 dev/prod 应用 compose 与部署脚本，还没有日志采集、时序存储、展示和告警组件；`config.prod.yaml` 默认 `LOG_LEVEL=warn`，而 `deploy/runtime.env.example` 已写 `LOG_LEVEL=info`，需要把这一前提显式固化到观测栈部署流程中。

## Goals / Non-Goals

**Goals:**

- 根开发 compose 与部署 compose 复用同一份观测栈定义和同一套组件配置。
- 本地与生产都采用「容器 `api` 写 stdout → Alloy 从 Docker API 采集 → Loki」链路。
- 本地用 Mailpit 完成真实邮件通知演练；生产通过环境变量注入真实 SMTP 与 Grafana 密码。
- 观测栈可被静态校验和 CI 检查，不依赖人工 `curl` 猜配置是否正确。

**Non-Goals:**

- 不改 Go 代码、业务接口、数据库迁移、现有测试行为或心跳输出级别。
- 不引入云监控、云日志、Kubernetes、OpenTelemetry 追踪或多实例聚合。
- 不把 Mailpit 放入生产共享配置，不提交任何真实凭据，不自动开启部署。
- 不在 staging 默认启用观测栈（避免与 prod 抢宿主端口和内存）。

## Decisions

### 1. 共享 compose 与路径注入

- 新增 `deploy/observability/compose.observability.yml`，服务名固定为 `loki`、`alloy`、`grafana`、`prometheus`、`alertmanager`，均带 `profiles: ["observability"]`。
- 根 `docker-compose.yml` 与 `deploy/compose.base.yml` 都用长语法 `include`：
  - `path` 分别指向 `deploy/observability/compose.observability.yml` 与 `observability/compose.observability.yml`；
  - `env_file` 分别指向 `deploy/observability/dev.env` 与 `observability/deploy.env`，两者都把 `OBSERVABILITY_CONFIG_DIR` 设为 `.`。
- 已用最小占位服务在 Compose 5.3.1 上验证：`include` 内 bind mount 的相对来源以**被包含文件所在目录**为基准解析，因此两份 env 都填 `.` 时，根与 deploy 最终都解析到 `deploy/observability/<文件>`。共享 compose 内统一用长语法 bind：`source: ./${OBSERVABILITY_CONFIG_DIR}/<file>`（短语法把变量来源当成命名卷，会报 undefined volume）。
- 共享 compose 内所有配置 bind mount 的来源统一写成 `./${OBSERVABILITY_CONFIG_DIR}/...`。占位验证通过后再展开完整内容。
- 各服务使用命名卷 `loki_data`、`prom_data`、`grafana_data`、`alertmanager_data`，不固定 `container_name`，以支持不同 compose project 并存。

### 2. 网络拓扑

- 根 compose 新增普通桥接网络 `observability` 与 `egress`（或仅在需要时声明）；`deploy/compose.base.yml` 新增 `observability: { internal: true }`，已有 `egress`。
- 五个观测服务加入 `observability`；`alertmanager` 额外加入 `egress` 以访问外部 SMTP；根 `mailpit` 加入 `observability`，使本地 Alertmanager 可通过 `mailpit:1025` 投递。
- 根 compose 新增 profile `observability` 的 `api`：`build.context` 为仓库根、`target: api`，加入 `observability` 与默认网络（默认网络用于连 db/redis/kafka），并注入容器内地址：`DATABASE_URL=postgres://blog:blog@db:5432/blog?sslmode=disable`、`REDIS_ADDR=redis:6379`、`KAFKA_BROKERS=kafka:9092`、`CONFIG_ENV=dev`、`LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`；发布 `127.0.0.1:8081:8080` 与 `127.0.0.1:9091:9091`；加标签 `blog_logs=api`。
- deploy 的 `api` 加入 `observability` 网络并加 `blog_logs=api` 标签；不发布 `9091` 到宿主；`METRICS_BIND=0.0.0.0:9091` 由 `runtime.env` 提供（容器内监听，仅同项目观测网络可达）。
- 备选「放在默认网络」在部署环境不成立：deploy api 已有显式 `internal`/`egress` 网络，不会加入默认网络，且 db 只允许 `internal`；因此明确使用命名 `observability` 网络。

### 3. 日志采集配置（Alloy）

- Alloy 只读挂载 `${DOCKER_SOCK:-/var/run/docker.sock}`（`:ro`），通过 `discovery.docker` 发现容器，`discovery.relabel` 只保留标签 `blog_logs=api` 的容器；附加 `service="api"`、`project`（来自 compose project 标签）、`container`（容器名去掉 `/`）标签。Linux 与 macOS Colima 默认都挂载 `/var/run/docker.sock`：容器 bind 源由 Colima VM 内的 daemon 解析，填宿主 `$HOME/.colima/default/docker.sock` 会创建空目录导致 Alloy 报 `Cannot connect to the Docker daemon`（2026-12-14 演练实测）；仅 daemon socket 真正非默认时才设 `DOCKER_SOCK`。
- 使用 `loki.source.docker` 读取 stdout/stderr，经 `loki.write` 推送 `http://loki:3100/loki/api/v1/push`。
- 不按 compose project 名过滤，避免根目录名与 `COMPOSE_PROJECT_NAME` 不一致；自定义标签在 dev api 与 deploy api 上都显式设置。
- 风险：挂载 Docker socket 等价于较高宿主机权限；仅观测 profile/受信环境使用，文档明确此边界。备选挂载 `/var/lib/docker/containers` 在 macOS Docker Desktop 不可靠，且耦合日志驱动。

### 4. Loki、Prometheus、Grafana 配置

- Loki 使用单机配置：`auth_enabled: false`、filesystem 存储、`ruler`（本地规则目录 `loki-rules`、`enable_api: true`、`alertmanager_url: http://alertmanager:9093`）、`limits_config.retention_period: 168h`、`compactor.retention_enabled: true`，规则文件挂载到 ruler 目录。保留期 7 天；演练时可通过调整配置/时间验证清理逻辑，不要求等待 7 天。
- Prometheus 抓取 `job_name: blog-api`、`targets: ["api:9091"]`、`metrics_path: /metrics`、`scrape_interval` 15s；命令行 `--storage.tsdb.retention.time=15d`。维护 `prometheus.yml`（生产）与 `prometheus.dev.yml`（开发）两份抓取配置，共用相同 scrape 配置，仅 `rule_files` 指向不同规则文件；根通过 `OBSERVABILITY_CONFIG_DIR` 对应挂载 dev 文件，deploy 挂载生产文件。可把差异收敛为只挂载不同规则目录，减少重复。
- 告警规则精确表达式：
  - `ApiHigh5xxRatio`：`sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m])) > 0.05 and sum(rate(http_requests_total[5m])) > 0.1`；生产 `for: 5m`，dev `for: 10s`。
  - `ApiDown`：`up{job="blog-api"} == 0`；生产 `for: 1m`，dev `for: 10s`。
  - `AccessLogDropped`：`increase(access_log_dropped_total[5m]) > 0`；`for: 1m`。
  - 每条规则带 `labels: {severity: critical|warning, service: api}` 与 `annotations: {summary, description, runbook_url}`。
- Loki 规则：
  - `ApiPanic`：`count_over_time({service="api"} |= "panic recovered" [1m]) > 0`；`severity: critical`。
  - `ApiLogSilence`：`absent_over_time({service="api"} |= "heartbeat" [10m])`；`severity: critical`。
- Grafana：通过 provisioning 配置 Loki（`http://loki:3100`）与 Prometheus（`http://prometheus:9090`）数据源；看板 JSON 放 `grafana/dashboards/blog-api.json`，包含 QPS、5xx 比例、p95、inflight、DB 连接池、日志量、最近 5xx 日志面板。管理员密码只来自 `GRAFANA_ADMIN_PASSWORD`。
- 宿主端口全部回环且可变量化：`${GRAFANA_PORT:-3000}:3000` 等，并在映射左侧显式写 `127.0.0.1:`。

### 5. Alertmanager 与环境变量

- `alertmanager.yml` 不写密码，使用 `${ALERT_SMTP_HOST}`、`${ALERT_SMTP_PORT}`、`${ALERT_SMTP_USER}`、`${ALERT_SMTP_PASSWORD}`、`${ALERT_SMTP_FROM}`、`${ALERT_SMTP_REQUIRE_TLS}` 与 `${ALERT_EMAIL_TO}`。实测 `prom/alertmanager:v0.27.0` 不支持配置环境变量展开，且镜像内无 `envsubst`，因此改为只读挂载模板 + `alertmanager-entrypoint.sh`：启动时检查必填变量、用 `awk` 在容器内 `/tmp` 渲染权限 0600 的临时配置（不落盘到仓库、不打印值），再 `exec alertmanager --config.file=...`。校验方式为运行入口脚本 `--render-only` 后用 `amtool check-config` 检查渲染结果。
- 路由：单 receiver 邮件，`group_by: ["alertname"]`、`send_resolved: true`、`group_wait`/`group_interval`/`repeat_interval` 取短周期便于演练（如 10s/1m/4h）；抑制规则：`source_matchers: [alertname="ApiDown"]` 抑制 `target_matchers: [service="api", alertname=~"ApiHigh5xxRatio|ApiPanic"]`。
- 容器环境来源：
  - 根 compose 为 Alertmanager 直接设置本地非敏感默认：`ALERT_SMTP_HOST=mailpit`、`ALERT_SMTP_PORT=1025`、`ALERT_SMTP_USER=`、`ALERT_SMTP_PASSWORD=`、`ALERT_SMTP_FROM=alertmanager@blog.local`、`ALERT_EMAIL_TO=ops@blog.local`、`ALERT_SMTP_REQUIRE_TLS=false`、`GRAFANA_ADMIN_PASSWORD=${GRAFANA_ADMIN_PASSWORD:-blog-local-admin}`。
  - Alertmanager 的观测变量统一由共享 compose 的 `environment` 引用 `${ALERT_*}`/`${ALERT_EMAIL_TO}` 注入，根 compose 用本地 Mailpit 默认值覆盖；deploy compose 命令带 `--env-file .env --env-file runtime.env` 从 runtime.env 插值（已实测可得到 Grafana 密码与 Alertmanager 告警变量），不把整份 `runtime.env` 作为 `env_file` 注入 Alertmanager，避免把数据库/JWT 等无关密钥带进容器。`runtime.env.example` 只放空占位或示例说明，不放真实值。已实测 include 后主文件可覆盖服务 `environment` 并合并其余字段。

### 6. 部署脚本与校验脚本

- `deploy/scripts/deploy.sh`：仅 `prod` 的 `compose` 数组追加 `--profile observability`（`migrate_cmd` 不追加）；在 `up` 前检查启用观测栈所需变量（`GRAFANA_ADMIN_PASSWORD`、`ALERT_EMAIL_TO`、`ALERT_SMTP_HOST/PORT/FROM`；有认证时 USER/PASSWORD 成对）非空，只报告变量名，不打印值；失败退出且不影响已备份/迁移流程的可控回滚策略。
- 新增 `scripts/check-observability-config.sh`：解析根与 deploy 组合的 `docker compose config --format json`，校验：五服务存在、profile 正确、所有发布端口 `host_ip` 为 `127.0.0.1`、无观测服务暴露 `0.0.0.0`、Alertmanager 配置无密码字面量、告警名齐全、Loki 保留期 7 天/Prometheus 15 天、Grafana provisioning 数据源存在。CI 在根 `.github/workflows/ci.yml` 的 lint job 运行该脚本。脚本不依赖 jq，可用 python3 解析 JSON（工作流已有 python3）。
- `runtime.env.example` 增加 `METRICS_ENABLED`、`METRICS_BIND=0.0.0.0:9091`、`LOG_LEVEL=info` 注释（说明关闭会过滤心跳）、`GRAFANA_ADMIN_PASSWORD`、`ALERT_SMTP_*`、`ALERT_EMAIL_TO`。

## Risks / Trade-offs

- [prod `LOG_LEVEL=warn` 过滤心跳导致 `ApiLogSilence` 误报] → 启用观测栈的环境强制 `LOG_LEVEL=info`，部署脚本/文档校验；规则只基于 heartbeat，不把无日志直接等同宕机。
- [Docker socket 权限风险] → 只读挂载、仅受信环境启用、文档警示；不把观测栈默认加入 staging。
- [Compose include 路径/合并行为差异] → 先做最小 include 验证，用 `env_file` 注入路径并让 CI 用真实 `docker compose config` 守护，不靠约定。
- [低流量 5xx 误报] → 规则加入最小请求速率阈值；`for` 提供持续时间过滤。
- [同机 staging/prod 端口冲突] → 宿主端口支持环境变量覆盖；staging 默认不启用观测栈，文档说明。
- [Loki/Prometheus 磁盘增长] → 设置保留期与 compose 日志上限（已有 10m×3），部署 README 说明卷占用；后续按需调整。
- [SMTP 配置依赖镜像环境变量展开能力] → 在 tasks 中先用实际镜像验证参数；不支持时退化到只读模板 + envsubst 启动，仍不写密码进仓库。

## Migration Plan

1. 维护窗口内先完成静态校验与本地演练，不改生产业务代码。
2. 生产更新 `deploy/` 文件并 `rsync`；首次启用前备份数据库（沿用 `backup.sh`）并补齐 `runtime.env` 的观测变量。
3. `deploy.sh prod` 启动时带 `--profile observability`；观测栈仅绑定 `127.0.0.1`，不影响现有 Caddy/8080 流量。
4. 回滚：停止/移除观测 profile 服务或恢复旧 `deploy/` 文件；应用镜像回滚仍沿用现有 tag 切换，不影响数据库；Loki/Prometheus 卷默认保留以便排查。

## Open Questions

无阻塞问题；镜像具体小版本在实现时固定为已发布且经配置加载验证的版本。
