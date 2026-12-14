# Tasks

> 本变更只改 Compose、观测配置、部署脚本、校验脚本与文档，不改 Go 代码、业务接口或数据库迁移。产品配置文件由用户按 tasks 编写，助手配合校验脚本、测试与文档。`make migrate-version` 保持为 10。

## 1. 最小 Include 验证与网络骨架

- [x] 1.1 新增 `deploy/observability/compose.observability.yml` 最小占位服务与 `dev.env`/`deploy.env`（只定义 `OBSERVABILITY_CONFIG_DIR`）；在根 `docker-compose.yml` 与 `deploy/compose.base.yml` 用长语法 `include` 引入并分别提供 `env_file`。判据：`docker compose -f docker-compose.yml --profile observability config --quiet` 与 `(cd deploy && docker compose -f compose.base.yml -f compose.prod.yml --profile observability config --quiet)` 均退出 0，解析后的占位服务挂载路径指向实际文件。
- [x] 1.2 在根 compose 声明 `observability`/`egress` 网络，在 deploy base 声明 `observability: {internal: true}`；根增加 profile `observability` 的 `api`（`build.target=api`、容器内 db/redis/kafka 地址、`CONFIG_ENV=dev`、`LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`、`blog_logs=api` 标签、回环端口 `127.0.0.1:8081:8080` 与 `127.0.0.1:9091:9091`）；根 `mailpit` 改为回环端口并加入 `observability`；deploy `api` 加 `blog_logs=api` 标签与 `observability` 网络，不发布 9091。判据：两次 `docker compose config --format json` 检查网络成员与端口绑定符合上述约定。
- [x] 1.3 更新 `deploy/runtime.env.example`：补充 `METRICS_ENABLED`、`METRICS_BIND=0.0.0.0:9091`、`LOG_LEVEL=info`（说明 `warn` 会过滤心跳）、`GRAFANA_ADMIN_PASSWORD`、`ALERT_SMTP_*`、`ALERT_EMAIL_TO` 占位，并注明本地 Mailpit 与真实 SMTP 差异；更新 `docs/environment.md` 对应配置说明。判据：变量名与 Compose/观测配置中的引用逐一对应，示例中无真实密码。

## 2. 观测组件配置

- [x] 2.1 编写 `deploy/observability/loki.yml`：filesystem 存储、`auth_enabled: false`、ruler 指向本地规则目录与 `http://alertmanager:9093`、`retention_period: 168h`、compactor 开启保留清理。判据：用固定版本 Loki 镜像执行配置检查（如 `docker run --rm -v "$PWD/deploy/observability:/etc/loki:ro" grafana/loki:<pinned> -verify-config -config.file=/etc/loki/loki.yml`）通过。
- [x] 2.2 编写 `deploy/observability/alloy.alloy`：`discovery.docker`、按 `blog_logs=api` 过滤并附加 `service="api"`/`project`/`container` 标签的 `discovery.relabel`、`loki.source.docker`、`loki.write` 推送 `http://loki:3100/loki/api/v1/push`。判据：固定版本 Alloy 镜像执行配置格式校验通过；用配置检查确认只保留 `blog_logs=api` 规则。
- [x] 2.3 编写 `deploy/observability/prometheus.yml` 与 `prometheus.dev.yml`（抓取 `job_name: blog-api`、`api:9091`、间隔 15s；规则文件区分生产/dev）、`alerts.yml` 与 `alerts.dev.yml`（`ApiHigh5xxRatio`、`ApiDown`、`AccessLogDropped`，最小请求速率与 `severity`/`service` 标签、annotation `runbook_url`；dev 缩短 `for`）。判据：固定版本 Prometheus 镜像的 `promtool check config` 与 `promtool check rules` 对生产与 dev 文件均通过。
- [x] 2.4 编写 `deploy/observability/alertmanager.yml`：邮件 receiver、`send_resolved: true`、`group_by: ["alertname"]`、SMTP 变量只引用 `${ALERT_SMTP_*}`/`${ALERT_EMAIL_TO}`、`ApiDown` 抑制同服务 5xx/panic。判据：固定版本 Alertmanager 镜像在注入示例环境变量后通过 `amtool check-config`（或等价启动配置检查）；文件中无密码字面量。
- [x] 2.5 编写 `deploy/observability/loki-rules/rules.yml`：`ApiPanic`（只匹配 `panic recovered`）与 `ApiLogSilence`（10 分钟无 heartbeat），带标签与 `runbook_url`。判据：规则文件被 Loki 配置检查/加载验证通过（至少语法与结构校验通过，起栈后在 Loki 3.3.2 的 `/prometheus/api/v1/rules` 可见）。
- [x] 2.6 编写 `deploy/observability/grafana/provisioning/datasources/*.yaml`、`dashboards/*.yaml` 与 `grafana/dashboards/blog-api.json`：Loki/Prometheus 数据源、QPS/5xx 比例/p95/inflight/DB 连接池/日志量/最近 5xx 日志面板。判据：看板 JSON 可解析，数据源 provisioning 路径与 Compose 挂载一致。
- [x] 2.7 完善共享 `compose.observability.yml`：五服务、profile、部署挂载、命名卷、健康检查、资源限制、回环可变量化端口（`${GRAFANA_PORT:-3000}` 等）、Grafana 密码来自 `GRAFANA_ADMIN_PASSWORD`、Alertmanager 根本地默认 SMTP 指向 Mailpit、deploy 从 `runtime.env` 注入观测变量。判据：根与 deploy `docker compose config --format json` 可解析，五服务均带 profile `observability`，宿主端口均显式 `127.0.0.1`。

## 3. 静态校验脚本与 CI

- [x] 3.1 新增 `scripts/check-observability-config.sh`：解析根与 deploy 的 `docker compose config --format json`，检查五服务与 profile、所有发布端口 `host_ip=127.0.0.1` 且无 `0.0.0.0`、Alertmanager 无密码字面量、告警名齐全、Loki 7 天/Prometheus 15 天保留、Grafana 数据源存在；不依赖 jq（用 python3）。判据：正常配置下脚本退出 0；把临时副本中的某个端口改成 `0.0.0.0` 或删除一条告警名后脚本非零退出（不改工作区）。
- [x] 3.2 在 `Makefile` 增加 `observability-config` 目标调用 3.1 脚本；在根 `.github/workflows/ci.yml` 的 lint job 增加运行该脚本的步骤。判据：`make observability-config` 与脚本直接运行均退出 0；CI YAML 语法正确。

## 4. 部署集成与文档

- [x] 4.1 修改 `deploy/scripts/deploy.sh`：仅 prod 的 `compose` 命令追加 `--profile observability`；启用观测栈前检查 `GRAFANA_ADMIN_PASSWORD`、`ALERT_EMAIL_TO`、`ALERT_SMTP_HOST/PORT/FROM`（以及需要认证时的 USER/PASSWORD）非空，报错只含变量名不含值。判据：`bash -n deploy/scripts/deploy.sh` 通过；用缺失变量的临时环境跑检查分支返回非零且输出无密钥值。
- [x] 4.2 更新 `deploy/README.md`（目录布局加 `observability/`、prod 启用方式、staging 手动启用与端口冲突、内存要求、Docker socket 风险、如何查看日志/指标/告警与关闭观测栈）与 `docs/observability.md`（日志链路、组件地址、端口、保留期、本地起栈命令、排查）。判据：文档中的命令与实际 compose 服务名/端口/配置路径一致，按命令可复现。
- [x] 4.3 更新 `docs/runbook.md`：新增「告警处置」小节，逐条列出 `ApiHigh5xxRatio`、`ApiDown`、`AccessLogDropped`、`ApiPanic`、`ApiLogSilence` 的触发含义、排查命令、恢复步骤与 `LOG_LEVEL=info` 前提；`runbook_url` 注解锚点指向该小节。判据：五条告警名与运手册小节标题一一对应，链接锚点存在。
- [x] 4.4 更新 `docs/architecture.md`、`docs/testing.md` 的观测栈拓扑、端口、组件说明与测试/演练验证口径。判据：新增组件、端口、配置校验脚本和演练记录在文档中都有落点。

## 5. 本地端到端与告警演练

- [x] 5.1 启动本地观测栈：`docker compose --profile observability up -d --build api loki alloy grafana prometheus alertmanager`，验证 `127.0.0.1:9091/metrics` 可抓、`8081/healthz` 返回 200、Prometheus `/ready`、Grafana `/api/health` 与两个数据源健康、Loki 能查到 `{service="api"}` JSON 日志、看板面板有数据。判据：命令与输出摘要记录到演练文档。
- [x] 5.2 并发与基数验证：用 `xargs -P 50` 向 api 发 500 个请求，核对 Prometheus `http_requests_total` 增量与请求数一致、`http_inflight_requests` 回到 0、Loki 能查到对应日志条数；访问不存在路径验证标签不出现原始 ID/路径；检查日志中无密码/token 明文。判据：输出摘要记录到演练文档，断言均成立。
- [x] 5.3 故障演练：停 api 触发 `ApiDown` 并在恢复后确认 `resolved`；通过容器 stdout 注入一条 `panic recovered` 日志触发 `ApiPanic`（仅演练，不改代码）；以 `LOG_QUEUE_SIZE=1` 并发请求触发 `AccessLogDropped`；停 api/日志链路等待 10 分钟验证 `ApiLogSilence`。每步核对 Alertmanager `/api/v2/alerts` 与 Mailpit `/api/v1/messages` 邮件内容。判据：触发、邮件、恢复记录真实可复查。
- [x] 5.4 生命周期验证：`docker compose --profile observability down`（不带 `-v`）再 `up`，确认 Loki/Prometheus 数据卷与 Grafana provisioning 保留、规则重新加载；正常关闭 api 时日志中无 panic 噪音。判据：down/up 前后查询结果与规则列表符合预期。（若同项目还有不想停的共享服务，用 `docker compose --profile observability rm -f --stop api loki alloy grafana prometheus alertmanager` 显式删除本次服务代替整项目 `down`，保留共享容器与卷；演练文档按此执行。）
- [x] 5.5 数据量与保留验证：核对 Loki `retention_period=168h` 与 compactor 配置生效、Prometheus 启动参数 `retention.time=15d`、卷占用有上限；查询最近 24 小时日志/指标可返回。判据：配置文件、运行时参数与查询输出记录到演练文档。
- [x] 5.6 编写 `docs/drills/2026-12-14-observability-alerting.md`，记录 5.1–5.5 的命令、Alertmanager 告警摘要、Mailpit 收件文本、恢复与 resolved、失败/注意事项。判据：文档中的命令与结果与本次本地演练一致。

## 6. 门禁与收尾

- [x] 6.1 运行 `bash scripts/check-observability-config.sh`、`make observability-config`、`make check-matrix ALL=1`、`TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable make check-tests`、`openspec validate add-log-alerting --strict`、`openspec validate --specs`。判据：全部退出码为 0（Go 代码未改，现有测试不回归）。

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.1、2.1–2.7、5.1（compose config、组件配置检查、起栈后数据源/日志/看板验证） |
| 反例 | 覆盖 | 任务 3.1（端口 0.0.0.0/缺告警名脚本非零退出）、4.1（缺观测变量部署拒绝）、5.3（停 api 触发 ApiDown） |
| 并发 | 覆盖 | 任务 5.2（`xargs -P 50` 发 500 请求核对指标与 Loki 日志条数） |
| 异常故障 | 覆盖 | 任务 5.3（ApiDown、ApiPanic、AccessLogDropped、ApiLogSilence 与恢复 resolved） |
| 生命周期 | 覆盖 | 任务 5.4（`down`/`up` 后卷与 provisioning 保留、规则重载、优雅关闭无 panic 噪音） |
| 数据量 | 覆盖 | 任务 5.5（Loki 7 天/Prometheus 15 天保留配置、24h 查询、卷上限） |
| 安全 | 覆盖 | 任务 3.1（仅 127.0.0.1 端口、无密码字面量）、5.1/5.2（Loki 日志无敏感明文、Grafana 密码来自环境变量）、2.4/4.1（SMTP 仅环境变量且报错不打印值） |

## Workflow follow-up

- 用户确认提交后，按 `openspec-archive-change` 归档 `add-log-alerting`，同步 `log-pipeline`、`alerting` 两个主 spec。
- 归档后运行 `openspec validate --specs`，更新 `docs/roadmap.md` 与相关进度记录，再进入 6c `add-release-drill`。
