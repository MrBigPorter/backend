# Design

## Context

参见 `proposal.md`。现状事实：

- `internal/metrics/metrics.go` 提供独立 `prometheus.Registry`、Go/process、HTTP、访问日志丢弃与 DB 连接池指标；`internal/app/metrics.go` 负责独立 `GET /metrics` server 的启动、端口占用失败与优雅关闭（已有 `StartMetricsServerPortInUse` 等测试）。
- 三个 worker 已有配置字段 `metrics_enabled` / `metrics_bind`（默认 true / `127.0.0.1:9091`），容器内需要 `METRICS_BIND=0.0.0.0:9091`；deploy 的 `runtime.env.example` 已含 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND`，根 compose 的 worker 尚未设置这些环境、标签与观测网络。
- 根 compose worker 服务名 `outbox-relay`、`transcode-worker`、`mail-worker`；deploy 服务名 `relay`、`worker`、`mail-worker`。告警/日志使用统一逻辑服务名：`relay`、`transcode-worker`、`mail-worker`。
- `cmd/outbox-relay/main.go` 负责 outbox 发布、stale 恢复与清理；`cmd/mail-worker` 消费 `notification.email`（组 `mail-workers`，最多 4 次尝试，1m/5m/15m 退避，stale janitor）；`cmd/transcode-worker` 消费 `video.transcode.jobs`（组 `transcode-workers` 配置，转码 stale 由 relay 恢复）。
- `pkg/kafka` 使用 franz-go；`kadm` 不是现有依赖。`kafka_exporter` 独立进程通过 Kafka 协议即可采集全部消费组 lag，不要求修改消费者库。
- 现有表与索引：`outbox` 有 `idx_outbox_pending (available_at, id) WHERE published_at IS NULL`；`notification_deliveries` 有 claim `(next_run_at, id) WHERE status='pending'` 与 stale `(locked_at) WHERE status='processing'`；`video_transcodes` 有 `(status, updated_at)` 与 locked partial 索引（没有 `next_run_at` 索引，排队规模通常很小）。

## Goals / Non-Goals

**Goals:**

- 三个 worker 与未来新增 worker 使用同一套指标、日志、抓取、告警、看板、runbook 接入基线。
- worker 进程存活、队列积压与 Kafka lag 可独立观察；重复/跳过/重试/DLQ/stale 回收有可聚合的证据。
- 本地与 deploy 只维护一份共享观测配置；端口/网络/凭据边界不放宽；指标与日志不含敏感数据或高基数 ID。

**Non-Goals:**

- 不修改 outbox 重试策略、邮件退避/最大尝试、转码语义、数据库 schema 或迁移。
- 不实现跨消息严格顺序（`seq` / `pending_events`）或幂等重做；仅提供旁证指标和日志。
- 不引入 postgres_exporter/只读数据库角色、OpenTelemetry tracing、多副本聚合或新的云监控。
- 本规划包不实现上述代码/Compose/配置，只产出规格、设计与实施任务。

## Decisions

### 1. 共享指标库与生命周期

- 从 `internal/app/metrics.go` 抽离可复用的指标 HTTP server 生命周期（监听 `metrics_bind`、只挂 `GET /metrics`、启动监听失败即启动失败、优雅关闭不阻塞），API 与 worker 共用同一实现，保持现有 API 行为与测试语义不变。
- 新增 `internal/workerobs`：包装独立 registry，复用 Go/process 与 DB 连接池采集方式（从 `internal/metrics` 抽取/复用，标签 `db_pool_*` 保持一致），身份由 Prometheus 抓取目标决定，不在指标里加 worker 实例 ID 标签。
- 标准指标（所有 worker 相同命名，低基数）：
  - `worker_processed_total{outcome}`：CounterVec，启动时把六种 outcome 预置为 0：`success`、`retry`、`dlq`、`duplicate`、`skipped`、`failed`。
  - `worker_processing_duration_seconds`：无标签 Histogram，覆盖转码长耗时，桶建议 `[0.05,0.1,0.25,0.5,1,2.5,5,10,30,60,120,300,600,1800]`；每次实际处理尝试记录一次。
  - `worker_inflight`：Gauge，处理记录/任务前后加减，不得为负，退出后归零。
  - `worker_loop_errors_total{stage}`：CounterVec，`stage` 仅允许固定白名单（按 worker 映射：`poll`、`parse`、`claim`、`process`、`send`、`publish`、`db`、`mark`、`commit`、`recover`、`cleanup`）；禁止把错误文本、topic 外自由字符串作标签。
  - `worker_stale_recovered_total{kind}`：`kind` 仅 `transcode`（relay 恢复转码 stale）与 `delivery`（mail-worker janitor 恢复投递 stale）。
  - `worker_heartbeat_timestamp_seconds`：共享心跳循环每 15s 更新为当前 unix 秒；每 5 分钟输出一次 `msg="heartbeat"` 的 Info 日志（带 `uptime`，与 API 心跳约定一致），退出后循环停止。
- 每 worker outcome 映射写入实现任务并在测试中锁定：
  - relay：发布成功 `success`（按每条 outbox 行计数，确保与发布行数可核对），发布失败记 `worker_loop_errors_total{stage="publish"}`，不把可重试失败算终态；recover 成功记 stale 计数。
  - transcode：`MarkReady` `success`；`FailJob` 安排重试 `retry`；达到上限/DLQ `dlq`；`ClaimJob` 因已处理/重复竞争返回 nil 记 `duplicate`（不可区分原因时记 `skipped` 并在日志带 reason）；解析失败/坏消息 `skipped`；不可重试失败 `failed`。
  - mail：`MarkSent` `success`；`Fail` 安排重试 `retry`；达到上限/进入 DLQ `dlq`；`Claim` nil 且处于 pending 退避/重复竞争分别记 `duplicate` / `skipped`；格式/缺失字段跳过记 `skipped`；永久失败记 `failed`。
- 新 worker 接入基线（写入 spec）：实现 `workerobs` 注册、暴露 `/metrics`、提供积压采样（如适用）、JSON 日志与 `blog_logs=<service>` 标签、加入 `observability` 内网并可被抓取、添加告警与 runbook、更新看板/静态校验/测试。

### 2. 积压与状态后台采样

- 共享 `BacklogSampler`：每个 worker 只采自属队列；启动立即采一次，之后每 15s 采一次；每次查询使用独立 `context.WithTimeout(2s)`；同步循环执行，慢查询不并发堆叠；进程关闭时 ctx 取消并等待循环退出。scrape 只读取缓存后的 gauge，不访问 DB。
- 每个 scope 暴露 `worker_backlog_sample_timestamp_seconds{scope}`（成功采样时间）与 `worker_backlog_sample_errors_total{scope}`（失败/超时计数，scope ∈ `outbox`、`mail`、`transcode`）。采样失败时：该 scope 的业务 gauge 设为 `NaN`，递增错误计数，并以限频（每个 scope 至多 1 条/分钟）记录不含 SQL 结果的 error 日志；不得把旧值当新值继续展示。
- 指标口径（时间基准用数据库 `now()`，避免应用与 DB 时钟偏差）：
  - relay / outbox：
    - `outbox_pending_count`：`published_at IS NULL`；
    - `outbox_due_count`：`published_at IS NULL AND available_at <= now()`；
    - `outbox_oldest_due_age_seconds`：due 行中 `max(now() - available_at)`，无行为 0；
    - `outbox_max_pending_attempts`：pending 行 `max(attempts)`，无行为 0（用于观察 C2 每秒重试/毒消息）。
  - mail-worker / notification_deliveries：
    - `mail_deliveries_pending_count`：`status='pending'`（含尚未到 next_run_at 的退避行）；
    - `mail_deliveries_due_count`：`status='pending' AND next_run_at <= now()`；
    - `mail_deliveries_processing_count`：`status='processing'`；
    - `mail_deliveries_stale_count`：`status='processing' AND locked_at < now() - $mail_stale_lock`；
    - `mail_deliveries_oldest_due_age_seconds`：due 行中 `max(now() - next_run_at)`，无行为 0。
  - transcode-worker / video_transcodes：
    - `transcode_jobs_queued_count`：`status='queued'`；
    - `transcode_jobs_due_count`：`status='queued' AND next_run_at <= now()`；
    - `transcode_jobs_processing_count`：`status='processing'`；
    - `transcode_jobs_stale_count`：`status='processing' AND locked_at < now() - $transcode_stale_lock`；
    - `transcode_jobs_oldest_due_age_seconds`：due 行中 `max(now() - next_run_at)`，无行为 0。
- 查询使用既有索引：outbox 走 `idx_outbox_pending`；mail 走 claim/stale partial index；transcode 走 `(status, updated_at)` / locked partial index；不新增迁移。若未来单状态数据量增大，优先在后续 change 评估受控索引/独立 exporter，而不是在 worker 启动路径做重查询。

### 3. Kafka lag：独立 `kafka_exporter`

- 共享 `compose.observability.yml` 增加 `kafka-exporter` 服务（`profiles: ["observability"]`、无宿主端口、仅 `observability` 网络、固定镜像 `danielqsj/kafka-exporter:v1.7.0`、限制 CPU/内存、健康检查）。命令连接 `kafka:9092`，通过 group/topic filter 仅关注 `transcode-workers` / `mail-workers` 与 `video.transcode.jobs` / `notification.email`（可按需纳入 DLQ topic），不读取消息体。
- 已在本地临时容器对现有 Kafka 实测 v1.7.0：`--group.filter='^(transcode-workers|mail-workers)$'`、`--topic.filter='^(video\\.transcode\\.jobs|video\\.transcode\\.dlq|notification\\.email|notification\\.email\\.dlq)$'` 生效；暴露 `kafka_consumergroup_lag{consumergroup,topic,partition}` 与 `kafka_consumergroup_lag_sum{consumergroup,topic}`，无消息体/凭据；临时容器已停止，未触碰共享容器。
- 根 `docker-compose.yml`（broker 在默认网络）与 `deploy/compose.base.yml`（broker 在 `internal`）在各自包含后的服务覆盖中为 exporter 追加 broker 网络（`default` / `internal`）；不把 `kafka` 加入 `observability` 网络。实现时用 `docker compose config --format json` 验证网络合并为预期集合。
- Prometheus 增加 `kafka-exporter:9308` job（`service="kafka"` 或按导出标签），规则使用 v1.7.0 实测的 `kafka_consumergroup_lag{consumergroup,topic,partition}`（另有 `kafka_consumergroup_lag_sum{consumergroup,topic}` 可用于按 topic 聚合告警）。
- 取舍：不在 worker 内嵌 lag 查询，避免增加 Go admin 依赖和“worker 挂了 lag 也消失”的盲区；代价是多一个观测容器，但复用标准 exporter 且未来新消费组自动覆盖。

### 4. 顺序/重复旁证与日志

- 只记录旁证指标（outcome、stale、retry、dlq、最老积压年龄、最大 attempts），不改业务处理顺序或幂等实现。若后续引入 `seq` / `pending_events`，再增加缺口/未处理事件指标，本轮不预留空指标。
- 日志统一单行 JSON（`LOG_FORMAT=json`、`LOG_LEVEL=info`），worker 在关键状态迁移输出稳定字段：`event`、`outcome`、`worker_id`、对象键（`delivery_id`/`job_id`/`file_id`/`event_id` 等）、`attempt`、必要时 `partition`/`offset`；错误日志带 `stage` 和限频/摘要，不打印完整 payload、邮箱、验证 token、SMTP 密码或邮件正文。心跳 `msg="heartbeat"` + `uptime`。
- 指标与日志的敏感数据红线：指标标签只允许 `outcome`、`stage`、`kind`、`scope`、`topic`、`partition`、`consumergroup` 等低基数枚举/分区值；禁止 ID、邮箱、token、密码、文件路径、错误文本、自由 topic 高基数（topic 由部署固定）。HTTP `/metrics` 响应必须能被扫描断言不含这些敏感字符串。

### 5. 日志通用化、部署映射与抓取

- Compose 为每个需采集的容器设置 `labels: {blog_logs: <service>}`：根 `api`=`api`、`outbox-relay`=`relay`、`transcode-worker`=`transcode-worker`、`mail-worker`=`mail-worker`；deploy 同逻辑名（`api`、`relay`、`worker`、`mail-worker`）。根 worker 增加 `LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`、加入 `observability` 网络；deploy worker 加入 `observability` 网络（`runtime.env.example` 已提供 JSON/metrics/日志级别变量，实现时核对注释与必填说明）。
- Alloy 的 `discovery.relabel`：保留 Docker label `blog_logs` 存在且值匹配 `^[a-z][a-z0-9-]*$` 的容器，将标签值写入 Loki `service`，继续保留 `project`、`container`；不再硬编码 `api`。未标记或格式非法的容器不采集。日志采集通过 Docker socket，worker 无需因此加入观测网络。
- Prometheus 根/dev 与 deploy/prod 各自维护 `prometheus.dev.yml` / `prometheus.yml`，抓取目标映射：
  - `blog-api` → `api:9091`（保持原 job，增加 `service="api"` 标签）；
  - `relay` → 根 `outbox-relay:9091` / deploy `relay:9091`，`service="relay"`；
  - `transcode-worker` → 根 `transcode-worker:9091` / deploy `worker:9091`，`service="transcode-worker"`；
  - `mail-worker` → `mail-worker:9091`，`service="mail-worker"`；
  - `kafka-exporter` → `kafka-exporter:9308`。
  生产不发布 worker metrics 宿主端口；本地也不新增 worker 宿主端口，验证通过 Prometheus API/看板或容器网络内查询完成。
- 看板：新增 `deploy/observability/grafana/dashboards/worker-pipeline.json`，预置面板：worker `up`/心跳/采样新鲜度、处理速率按 outcome、处理耗时 p50/p95、inflight、loop errors、outbox/mail/transcode 积压数量与最老 due 年龄、stale processing、Kafka lag 按 group/topic/partition、DLQ/retry/duplicate/skipped 速率、Loki worker 日志量与最近错误日志（按 `service` 过滤）。保留 `blog-api.json` 不回归。

### 6. 告警、抑制和阈值

所有新增规则写入 `alerts.yml`（prod）与 `alerts.dev.yml`（dev 缩短 `for`，阈值一致），带 `severity`、`service`（或 exporter 的 service）、`summary`、`description`、`runbook_url`；anchor 加到 `docs/runbook.md` 的告警处置小节。初始阈值（后续按演练调整并写入 runbook）：

- `WorkerDown`：`up{service=~"relay|transcode-worker|mail-worker"} == 0`，`for: 1m`（dev 10s），critical。
- `WorkerHeartbeatStale`：`time() - worker_heartbeat_timestamp_seconds > 90`，`for: 1m`（dev 10s），warning。
- `WorkerBacklogSampleStale`：`time() - worker_backlog_sample_timestamp_seconds > 90`，`for: 2m`（dev 20s），warning。
- `OutboxBacklogStuck`：`(outbox_due_count > 100) or (outbox_oldest_due_age_seconds > 60)`，`for: 5m`（dev 20s），warning。
- `MailDeliveryBacklogStuck`：`(mail_deliveries_due_count > 100) or (mail_deliveries_oldest_due_age_seconds > 120)`，`for: 5m`（dev 20s），warning。
- `TranscodeBacklogStuck`：`(transcode_jobs_due_count > 20) or (transcode_jobs_oldest_due_age_seconds > 600)`，`for: 10m`（dev 20s），warning（转码单任务耗时长，阈值/持续时间更宽松）。
- `KafkaConsumerLagHigh`：两消费组按 topic 聚合 lag 超过 1000 且持续 5m（dev 20s），warning；`KafkaExporterDown`：`up{job="kafka-exporter"} == 0` 持续 1m，critical/warning；`WorkerDlqAdded`：10 分钟内 `increase(worker_processed_total{outcome="dlq"}[10m]) > 0`，warning；`WorkerLoopErrors`：5 分钟内按 service/stage 的 `increase(worker_loop_errors_total[5m]) > 10` 持续 5m，warning。
- 抑制：`WorkerDown` 按相同 `service` 抑制该服务的 `WorkerHeartbeatStale`、`WorkerBacklogSampleStale`、`OutboxBacklogStuck`/`MailDeliveryBacklogStuck`/`TranscodeBacklogStuck`（Alertmanager `equal: ["service"]`）；保留现有 `ApiDown` 抑制规则。Kafka lag 告警不被 WorkerDown 抑制，以便看到消费停滞影响。

### 7. 演练与验证

- 使用隔离 Compose 临时项目（临时目录/临时 project 名/临时 volume、非默认端口、临时假值 env，`CONFIG_ENV=dev`），不停止、不重建、不清理共享 `homework4` 容器；演练结束仅 `down -v` 临时项目并确认共享容器列表未变。为缩短演练可临时覆盖 worker 重试/退避间隔；不得改仓库默认值。
- 演练场景：
  1. 正常链路：注册/验证邮件经 outbox → Kafka → mail-worker → Mailpit；核对 `{service="relay"}`/`{service="mail-worker"}` 日志、`worker_processed_total{outcome="success"}`、积压回落、`up=1`。
  2. 停机积压：在隔离项目停止 mail-worker → WorkerDown、Kafka lag、pending/oldest age 告警；重启后 lag 回落、邮件送达、告警 resolved。
  3. SMTP 故障：隔离环境关闭 SMTP/Mailpit 或改错端口 → retry→DLQ 计数/告警触发，核对记录不含 token/密码/明文邮箱敏感内容。
  4. 采样/并发/生命周期：模拟慢/失败采样确认 NaN+错误计数+scrape 不阻塞；并发处理核对计数与 inflight 归零；SIGTERM 确认指标 server、采样与心跳退出；重启恢复。
  5. 数据量与索引：临时库注入批次积压，核对 gauge/阈值和查询计划走预期索引；检查未产生按 ID 的 series。
- 文档更新：`docs/runbook.md` 新增 worker/Kafka/邮件处置小节；`docs/observability.md`、`docs/observability-flow.md`、`docs/timing.md` E2 与 `deploy/README.md` 同步链路/命令说明；演练记录保存到 `docs/drills/YYYY-MM-DD-worker-observability.md`。

## Risks / Trade-offs

- [worker 自带积压指标在 worker 宕机时消失] → `WorkerDown`（`up==0`）作为根告警；runbook 指导直接查队列表/重启 worker；不把积压 gauge 缺失误判为健康。独立 DB exporter + 只读角色留作后续。
- [后台采样增加 DB 负载] → 15s 周期、2s 超时、单 worker 单聚合查询、走 partial 索引；后续数据量增大时再评估独立采样服务/索引。
- [kafka_exporter 额外容器与镜像维护] → 固定版本、无宿主端口、过滤 group/topic、资源限额与健康检查；先在临时环境验证 `/metrics` 指标名再写规则。
- [告警阈值在 dev/prod 或业务量变化后误报] → 阈值写入 design/runbook，dev 缩短 `for` 不缩短业务阈值；每轮演练与生产压测后校准。
- [新增日志可能泄露敏感数据] → 统一脱敏字段黑名单、日志测试、指标抓取敏感字符串扫描和静态检查；演练记录不写真实密钥。
- [新 worker 接入步骤多、容易漏] → 把接入基线写成 spec 要求与静态检查清单，未带标签/网络/告警/看板视为未完成。
