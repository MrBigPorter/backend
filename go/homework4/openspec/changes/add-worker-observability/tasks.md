# Tasks

> 本变更规划 worker / Kafka / 邮件链路的可复用可观测标准。实施时 Go 产品代码由用户按 tasks 编写，助手配合观测配置、静态校验、测试与文档。不要新增数据库迁移，不改变 `outbox`、邮件或转码处理语义，不触碰共享 `homework4` 容器。

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 2.1–2.3、3.1–3.3、4.1–4.7、5.1–5.3、6.1（worker `/metrics` 标准指标、Prometheus `up=1`、outbox→mail 成功计数/积压回落、日志可查、看板/告警配置检查） |
| 反例 | 覆盖 | 任务 1.1–1.3、2.4、3.4、4.8、6.2（监听失败/指标关闭、采样失败置 NaN 与错误计数、非法/缺失日志标签不采集、指标/日志敏感数据扫描、脚本对缺失接入项非零退出） |
| 并发 | 覆盖 | 任务 1.3、2.2、3.4、4.8、6.3（并发处理计数与 inflight 归零、慢采样不堆叠、多 worker 实例按 job/instance 区分、脚本负例） |
| 异常故障 | 覆盖 | 任务 3.4、4.5–4.8、6.2–6.3（隔离环境停 mail-worker 触发 WorkerDown/lag/积压并可复位、SMTP 故障 retry→DLQ、采样 SQL 失败不拖垮 scrape/worker、exporter 停止触发告警） |
| 生命周期 | 覆盖 | 任务 1.2–1.3、2.2、3.4、4.1、6.4（SIGTERM 关闭指标 server/采样/心跳、重启恢复、Compose config 与既有 API 告警/看板不回归） |
| 数据量 | 覆盖 | 任务 3.2、3.4、6.5（临时库注入批量积压与多分区 lag，核对 due/最老年龄/阈值和查询计划使用既有索引，无按 ID 的 series） |
| 安全 | 覆盖 | 任务 2.4、4.1、4.8、5.3、6.6（标签白名单与日志脱敏、exporter 无宿主端口且 Kafka 不进观测网络、静态检查无真实凭据、仅用隔离项目/临时假值清理） |

### 实施顺序与门禁

1. 共享指标库与服务端生命周期 → 2. worker 接入指标/日志 → 3. 积压采样 → 4. Compose/观测配置/脚本 → 5. 告警/看板/runbook → 6. 隔离演练 → 7. 门禁与提交。实施完成时运行：`make check-matrix ALL=1`、`TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make check-tests`、`bash scripts/check-observability-config.sh`、`openspec validate add-worker-observability --strict`、`openspec validate --specs`、`git diff --check`。规划阶段只完成任务 0.1 并运行 OpenSpec/差异校验。

## 0. 规划与前置摸底

- [x] 0.1 完成 `add-worker-observability` 的 `proposal.md`、`design.md`、`specs/` 与 `tasks.md`，更新 `docs/roadmap.md` 并运行 `openspec validate add-worker-observability --strict`、`openspec validate --specs`、`git diff --check`。判据：规格校验通过，工作区只有规划包与 roadmap 改动。
- [x] 0.2 在临时目录用固定版本 `kafka_exporter` 镜像连接隔离 Kafka（或本地临时 Kafka），记录 `/metrics` 中真实 lag 指标名、标签与 group/topic 过滤参数，回填到 `design.md` 与任务 4.4 的规则；若镜像/参数不可用，先换可达的固定版本并记录。判据：输出摘要可复查，规则使用的指标名与实测一致。（2026-12-15 实际镜像为 `danielqsj/kafka-exporter:v1.7.0`；实测 `kafka_consumergroup_lag{consumergroup,topic,partition}` 与 `kafka_consumergroup_lag_sum{consumergroup,topic}`，group/topic filter 生效；临时容器已停止。）

## 1. 共享指标库与生命周期

- [x] 1.1 从 `internal/app/metrics.go` 抽离可复用指标 HTTP server 生命周期（绑定校验、仅 `GET /metrics`、监听失败返回错误、Shutdown 超时），让 API 与 worker 共用；保留并扩展既有 `StartMetricsServerPortInUse` 等测试。判据：现有 API 指标/404/关闭行为测试通过，无行为回归。
- [x] 1.2 新增 `internal/workerobs` 与测试：独立 registry、Go/process、复用 `db_pool_*` 采集；`worker_processed_total{outcome}` 六值预置为 0、长桶 Histogram、`worker_inflight`、`worker_loop_errors_total{stage}`、`worker_stale_recovered_total{kind}`、`worker_heartbeat_timestamp_seconds` 与 5 分钟 `msg="heartbeat"` Info 日志循环；参数/依赖注入时钟或间隔便于测试。判据：`go test ./internal/workerobs ./internal/metrics ./internal/app` 通过，含 -race。
- [x] 1.3 覆盖生命周期与并发边界：启动/关闭指标 server 与心跳循环、SIGTERM 上下文取消、心跳停止后不再输出、并发处理下计数精确与 inflight 归零。判据：新增测试断言全部成立且无 goroutine 泄漏。

## 2. Worker 标准指标与日志接入

- [x] 2.1 按设计映射在 `cmd/outbox-relay` 接入 `workerobs`：每条发布成功/失败计数、`stage` 白名单循环错误、stale 转码恢复 `kind="transcode"`、心跳、处理耗时/inflight 与标准 `/metrics` server。判据：单测/集成测试模拟 publish 成功、publish 错误与 recover 分支，断言指标增量与 404/主端口行为。
- [x] 2.2 在 `cmd/transcode-worker` 接入：`MarkReady`、重试、DLQ、claim 重复/跳过、不可重试终态映射与 stale/处理耗时/inflight/loop errors；日志含 `event`、`outcome`、`job_id`/`file_id`、`attempt`、`worker_id` 等安全字段。判据：现有 worker 行为测试不回归，新指标映射测试覆盖各 outcome 与 inflight 归零。
- [x] 2.3 在 `cmd/mail-worker` 接入：`MarkSent`、退避重试、DLQ、claim 重复/跳过、格式跳过、永久失败、janitor `kind="delivery"`、循环错误与处理耗时/inflight；确保日志不含 token/密码/完整敏感邮件内容。判据：新测试覆盖各 outcome、stale 回收与日志脱敏断言。
- [x] 2.4 新增安全/契约测试：抓取 `/metrics` 并扫描禁止的 ID/邮箱/token/password/错误文本字段，校验所有标签名与值属于允许集合；验证 `METRICS_ENABLED=false` 不监听、非法/占用 `metrics_bind` 启动失败。判据：测试可稳定复现失败/拒绝且不依赖真实外部服务。

## 3. 队列积压后台采样

- [x] 3.1 实现 `workerobs.BacklogSampler`：启动立即采样、15s 周期、2s 独立超时、单循环不重叠、失败置 NaN 并递增 `worker_backlog_sample_errors_total{scope}`、成功更新 `worker_backlog_sample_timestamp_seconds{scope}`、错误日志限频且不含结果/SQL 敏感值、关闭可取消；参数可注入周期/超时。判据：单元测试模拟成功/超时/错误/慢查询/取消。
- [x] 3.2 为 relay 实现 outbox 聚合查询：pending、due、oldest due age、max pending attempts；为 mail-worker 实现 pending/due/processing/stale/oldest due age（stale 用配置 `mail_stale_lock`）；为 transcode-worker 实现 queued/due/processing/stale/oldest due age（用配置 `transcode_stale_lock`）。判据：使用独立测试库验证边界（无行=0、含未来 next_run_at 不计 due、stale 阈值边界、使用数据库 now()），不读取 payload 列。
- [x] 3.3 三个 worker 启动/关闭采样器并注册业务 gauge；确认 scrape 不触发 DB 查询（可用测试 stub/计数断言）；暴露 scope 为 `outbox`、`mail`、`transcode`。判据：worker 测试断言启动后采样完成、关闭后循环退出、scrape 期间查询计数不增加。
- [x] 3.4 数据量与失败场景测试：临时库批量写入积压行（建议 ≥100 条跨状态），核对聚合值与告警阈值；用 `EXPLAIN` 核对查询走既有索引或小规模队列可接受路径并记录；模拟 DB 故障确认 scrape 仍返回且 gauge 为 NaN/错误计数递增。判据：测试记录与断言纳入测试报告，无新增迁移。

## 4. Compose、观测配置与静态校验

- [x] 4.1 修改根 `docker-compose.yml` 与 `deploy/compose.base.yml`：所有 worker 加 `blog_logs` 标签、`observability` 网络；根 worker 补 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`；deploy 核对 `runtime.env.example`/文档已有对应变量与注释；不发布 worker 指标宿主端口。判据：根与 deploy `docker compose config --format json` 可解析，网络/环境/标签/端口断言通过。
- [x] 4.2 修改 `deploy/observability/alloy.alloy`：`blog_logs` 标签存在且值匹配 `^[a-z][a-z0-9-]*$` 才采集，`service` 取自标签值，保留 `project`/`container`；去掉硬编码 `api`。判据：固定 Alloy 镜像配置校验通过；脚本/负例验证非法标签丢弃、未标记不采集、四个逻辑服务名均可查询。
- [x] 4.3 修改 `prometheus.dev.yml` 与 `prometheus.yml`：保留 `blog-api` 并加 `service="api"`；新增 `relay`（根 `outbox-relay:9091` / deploy `relay:9091`）、`transcode-worker`（根 `transcode-worker:9091` / deploy `worker:9091`）、`mail-worker:9091` 与 `kafka-exporter:9308` 目标，统一 `service` 标签。判据：`promtool check config` 两份配置通过，`docker compose config` 网络可达性核对通过。
- [x] 4.4 修改共享 `compose.observability.yml` 增加 `kafka-exporter`（`profiles: ["observability"]`、无宿主端口、仅观测网络、固定 `danielqsj/kafka-exporter:v1.7.0`、group/topic filter、资源限额/健康检查）；在根与 deploy 覆盖其 broker 网络（`default` / `internal`）。判据：两份 `docker compose config --format json` 显示 exporter 同时具备观测与 broker 网络且无宿主端口，Kafka 未加入观测网络；exporter 日志无敏感信息。
- [x] 4.5 修改 `alerts.yml` 与 `alerts.dev.yml` 增加设计中的 worker 告警规则与 `runbook_url` 注解（阈值与 design 一致，dev 缩短 `for`）；确保原有 API 告警保持不变。判据：`promtool check rules` 两份规则通过，告警名/标签/注解齐全。
- [x] 4.6 修改 `alertmanager.yml`/入口渲染：新增 `WorkerDown` 按 `service` 抑制同类心跳/采样/积压告警的规则，保留 API 抑制且不抑制 Kafka lag/exporter 告警。判据：Alertmanager 配置检查通过；用测试告警（或 `amtool`/隔离演练）验证抑制与不抑制分支。
- [x] 4.7 新增 `deploy/observability/grafana/dashboards/worker-pipeline.json`（面板覆盖 design 列表，数据源与 UID 与现有 provisioning 一致），保留 `blog-api.json` 不回归。判据：JSON 可解析，起栈后 provisioning 加载且面板可查到数据/显示无数据态。
- [x] 4.8 扩展 `scripts/check-observability-config.sh`（及 CI/Makefile 如需要）：检查六个观测服务与 profile、exporter 无宿主端口/网络合并、worker 标签/网络/指标环境、Prometheus 目标映射、告警规则与抑制、worker 看板、Alloy 通用标签规则、无真实凭据；为缺失标签/目标/告警/端口 0.0.0.0 等提供临时副本负例。判据：正常配置退出 0，负例非零退出且不改工作区。

## 5. Runbook 与文档

- [x] 5.1 更新 `docs/runbook.md`：新增 worker/Kafka/邮件处置小节，覆盖 `WorkerDown`、`WorkerHeartbeatStale`、`WorkerBacklogSampleStale`、`OutboxBacklogStuck`、`MailDeliveryBacklogStuck`、`TranscodeBacklogStuck`、`KafkaConsumerLagHigh`、`KafkaExporterDown`、`WorkerDlqAdded`、`WorkerLoopErrors` 的含义、查询命令（Prometheus/Grafana/Loki/DB 只读检查）、恢复与验收；`runbook_url` 锚点一一对应。判据：每条告警名与章节对应，命令使用当前服务名/指标名。
- [x] 5.2 更新 `docs/observability.md`、`docs/observability-flow.md`、`deploy/README.md`、`docs/environment.md`（如变量说明变化）、`docs/timing.md` E2（lag/积压/顺序旁证已具备，注明仍未改顺序语义）。判据：链路、端口、服务名映射、部署启用与本地验证命令与实际配置一致。
- [x] 5.3 更新 `docs/architecture.md`/`docs/testing.md` 的观测拓扑、接入基线与测试/演练口径；检查文档不含真实凭据。判据：新 worker 接入清单、校验脚本与演练记录均有落点。

## 6. 隔离环境演练与收尾

- [x] 6.1 准备隔离 Compose 临时项目（临时目录/临时 project 名/临时卷/非默认端口/临时假值 env，`CONFIG_ENV=dev`），起栈并验证四个服务的 `/metrics`、Prometheus `up=1`、Loki 按 `service` 查询日志、worker 看板有数据；记录共享容器列表前后对照。判据：不触碰共享 `homework4` 容器，输出摘要记录到演练记录草稿。
- [x] 6.2 正常链路演练：经 API 触发注册/验证邮件走 outbox → Kafka → mail-worker → Mailpit，核对 outcome 计数、积压回落、lag=0、日志可查询且脱敏。判据：Mailpit 收到邮件，Prometheus/Loki 查询结果与预期一致。
- [x] 6.3 故障演练：隔离项目停止 mail-worker 并产生事件，验证 `WorkerDown`、`MailDeliveryBacklogStuck`、Kafka lag 及 Alertmanager 抑制行为；重启后验证恢复、resolved、lag 回落与邮件送达。再用隔离环境临时缩短退避并阻断 SMTP，验证 retry→DLQ、`WorkerDlqAdded`、日志无敏感数据；随后恢复并确认清理。判据：触发/通知/恢复记录可复查，Mailpit 或 Alertmanager API 摘要入记录。
- [x] 6.4 并发、采样失败与生命周期演练：并发触发若干事件核对计数与 inflight；模拟采样 SQL 失败/超时确认 NaN+错误计数+低延迟 scrape；发送 SIGTERM 验证指标 server/采样/心跳退出和重启恢复；核对 API 原有告警/看板不回归。判据：结果写入演练记录并保留必要日志摘要。
- [x] 6.5 数据量与安全核对：在临时库批量注入积压/多分区 lag，核对 gauge、阈值、`EXPLAIN` 与无按 ID 的 series；运行指标/日志敏感扫描与静态检查。判据：输出摘要入记录，发现问题修复后重跑。
- [x] 6.6 编写 `docs/drills/YYYY-MM-DD-worker-observability.md`（实际日期）记录命令、结果、告警/Mailpit 摘要、失败与注意事项；仅清理临时项目并确认共享容器/卷未变、git 状态仅预期改动；运行门禁（任务顶部实施顺序列出命令）并按需更新 `docs/test-report.md`（统计只用 `scripts/test-report-stats.sh` 生成、提交前 `make check-report TEST_LOG=...`）。判据：所有门禁通过、记录可复现、无真实密钥或临时文件。
