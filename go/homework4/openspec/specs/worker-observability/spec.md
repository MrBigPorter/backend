# worker-observability Specification

## Purpose

为后台 worker（outbox relay、转码、邮件投递）及未来新增 worker 定义统一、可复用、可生产的运行时观测标准：指标契约、队列积压采样、处理结果与顺序旁证、Kafka lag 采集、标签与敏感数据边界，以及接入交付清单。

## Requirements

### Requirement: 共享 worker 指标端点与生命周期
所有后台 worker MUST 复用 `metrics_enabled`（默认 true）与 `metrics_bind`（默认 `127.0.0.1:9091`）启动独立指标 HTTP server，只提供 `GET /metrics`；监听失败 MUST 使进程启动失败，关闭信号 MUST 与 worker 优雅退出一起关闭指标 server 且不阻塞退出。容器内 `METRICS_BIND` MUST 设为 `0.0.0.0:9091`；生产 MUST NOT 将 worker 指标端口发布到宿主。

#### Scenario: worker 指标端点可抓取
- **WHEN** 以容器内 `METRICS_BIND=0.0.0.0:9091` 启动任一 worker 并请求 `GET /metrics`
- **THEN** 返回 200 与 Prometheus 文本，包含标准 `worker_*` 指标、`db_pool_*` 与 Go/process 指标

#### Scenario: 关闭指标不监听
- **WHEN** 设置 `METRICS_ENABLED=false` 启动 worker
- **THEN** 指标端口不监听，worker 主循环仍正常运行

#### Scenario: 指标监听失败阻止启动
- **WHEN** 指标端口已被占用时启动 worker
- **THEN** 启动返回明确错误并以非零状态退出，不继续消费或发布消息

#### Scenario: 优雅关闭停止指标与心跳
- **WHEN** worker 收到 SIGTERM 并在关闭超时内退出
- **THEN** 指标 server、积压采样循环与心跳循环停止，端口不再接受连接

### Requirement: Worker 标准指标契约
worker MUST 通过共享 `internal/workerobs` 注册独立 Prometheus registry，并暴露：`worker_processed_total{outcome}`（outcome 仅 `success`、`retry`、`dlq`、`duplicate`、`skipped`、`failed`，启动时六种都要预置为 0）；`worker_processing_duration_seconds`（无标签直方图，桶覆盖 0.05 至 1800 秒）；`worker_inflight`（当前处理中数量，处理后归零且不得为负）；`worker_loop_errors_total{stage}`（stage 仅固定白名单，由生产者取 poll/parse/claim/process/send/publish/db/mark/commit/recover/cleanup 的适用子集）；`worker_stale_recovered_total{kind}`（kind 仅 `transcode`、`delivery`）。

#### Scenario: 标准指标与零值齐全
- **WHEN** 抓取任一 worker 的 `/metrics`
- **THEN** `worker_processed_total` 六种 outcome 均存在且初始值为 0，并包含 `worker_processing_duration_seconds`、`worker_inflight`、`worker_loop_errors_total`、`worker_stale_recovered_total`、`db_pool_*` 与 Go/process 指标

#### Scenario: 未知枚举不被接受
- **WHEN** 尝试用白名单之外的 outcome 或 stage 记录指标或构造测试用例
- **THEN** 共享库/测试约束只允许约定枚举，抓取结果不出现任意标签值

### Requirement: Worker 心跳与日志
worker MUST 启动共享心跳循环：每 15 秒更新 `worker_heartbeat_timestamp_seconds` 为当前 unix 秒，每 5 分钟输出一条 `msg="heartbeat"` 且带 `uptime` 字段的 Info 日志；收到停止信号后循环退出且不再输出。心跳日志 MUST NOT 包含账号、邮箱、token、密码或请求/消息内容。

#### Scenario: 按周期更新与输出心跳
- **WHEN** 心跳循环运行满一个日志周期并抓取 `/metrics`
- **THEN** 日志出现一条 `msg="heartbeat"` 的 Info 记录且带 `uptime`，`worker_heartbeat_timestamp_seconds` 在 15 秒内更新

#### Scenario: 停止后不再输出
- **WHEN** 关闭心跳停止信号或 worker 收到 SIGTERM
- **THEN** 心跳与指标更新循环退出，之后不再产生心跳日志或时间戳更新

### Requirement: Relay 处理结果与旁证映射
relay MUST 在每条 outbox 行成功发布后递增 `worker_processed_total{outcome="success"}`；发布失败 MUST 递增 `worker_loop_errors_total{stage="publish"}` 并保持既有待重试语义，不把可重试失败记成终态；恢复 stale 转码任务 MUST 递增 `worker_stale_recovered_total{kind="transcode"}`。每次发布尝试 MUST 记录处理耗时并维护 `worker_inflight`。

#### Scenario: relay 发布成功与失败可区分
- **WHEN** relay 成功发布 2 条 outbox 行，随后一次发布失败
- **THEN** `worker_processed_total{outcome="success"}` 递增 2，`worker_loop_errors_total{stage="publish"}` 递增 1，失败行仍保持未发布待重试

#### Scenario: stale 转码恢复计数
- **WHEN** relay 的恢复循环重置一条超时的转码任务
- **THEN** `worker_stale_recovered_total{kind="transcode"}` 递增 1，标签中不含任务或文件 ID

### Requirement: Transcode 处理结果与旁证映射
transcode-worker MUST 按以下映射计数：`MarkReady` 记 `success`；安排重试记 `retry`；达到上限或进入 DLQ 记 `dlq`；`ClaimJob` 竞争失败/已完成记 `duplicate`；坏消息或无法解析记 `skipped`；不可重试终态记 `failed`。每次处理 MUST 记录 `worker_processing_duration_seconds`、`worker_inflight` 与对应 stage 的循环错误。

#### Scenario: transcode 结果计数可区分
- **WHEN** 转码 worker 依次完成一条成功任务、安排一条重试并遇到一条格式错误消息
- **THEN** `worker_processed_total` 分别递增 `success`、`retry`、`skipped`，其他 outcome 不变

#### Scenario: transcode DLQ 有计数
- **WHEN** 任务达到最大尝试并进入 DLQ 或不可重试终态
- **THEN** 分别递增 `worker_processed_total{outcome="dlq"}` 或 `{outcome="failed"}`，并保留既有失败记录语义

### Requirement: Mail 处理结果与旁证映射
mail-worker MUST 按以下映射计数：`MarkSent` 记 `success`；安排退避重试记 `retry`；达到上限或进入 DLQ 记 `dlq`；`Claim` 竞争失败记 `duplicate`；格式/字段校验跳过记 `skipped`；不可重试终态记 `failed`；janitor 恢复 stale 投递记 `worker_stale_recovered_total{kind="delivery"}`。每次处理 MUST 记录 `worker_processing_duration_seconds`、`worker_inflight` 与对应 stage 循环错误。

#### Scenario: 成功、重试与重复计数可区分
- **WHEN** 邮件 worker 成功发送一条、安排一次重试、并因 `Claim` 竞争跳过一条重复投递
- **THEN** `worker_processed_total` 分别递增 `success`、`retry`、`duplicate`，其他 outcome 不变

#### Scenario: 邮件 DLQ 与 stale 回收有计数
- **WHEN** 邮件达到最大尝试次数进入 DLQ，且 janitor 回收一条超时 processing 投递
- **THEN** `worker_processed_total{outcome="dlq"}` 与 `worker_stale_recovered_total{kind="delivery"}` 各递增，stale 计数不含用户或事件 ID 标签

### Requirement: 结构化日志与顺序语义中立
worker MUST 输出单行 JSON 日志，关键状态迁移带 `event`、`outcome`、`worker_id`、必要的非敏感对象 ID（如 `delivery_id`、`job_id`、`file_id`、`event_id`）、`attempt`，适用时带 `partition`/`offset`。观测 MUST NOT 改变 outbox、转码或邮件重试/幂等/顺序语义，本变更 MUST NOT 引入 `seq` 或 `pending_events`。

#### Scenario: 顺序语义不被观测改变
- **WHEN** 同一 outbox 事件被重复投递或被 stale 回收后重放
- **THEN** 处理仍遵循既有幂等与重试规则，结果只体现为额外 outcome/stale 计数和结构化日志，不产生新的顺序保证

#### Scenario: 状态迁移日志字段可查询
- **WHEN** worker 完成一次成功或重试的状态迁移
- **THEN** Loki 对应 `service` 日志含 `event`、`outcome`、`attempt` 与对应对象 ID，可用于按事件排查

### Requirement: 队列积压后台采样机制
worker MUST 使用共享后台采样器（启动立即采样，之后每 15 秒一次）通过带 2 秒超时的独立 `context` 查询自属队列；MUST NOT 在 `/metrics` scrape 路径查询数据库，慢查询 MUST NOT 与下一次采样重叠。每个 scope（`outbox`、`mail`、`transcode`）MUST 暴露 `worker_backlog_sample_timestamp_seconds{scope}` 与 `worker_backlog_sample_errors_total{scope}`；查询失败或超时 MUST 把该 scope 业务 gauge 置为 `NaN`、递增错误计数并限频记录不含 SQL 结果或敏感值的错误日志。

#### Scenario: 采样查询失败不阻塞抓取
- **WHEN** 模拟采样 SQL 超时或数据库返回错误并抓取 `/metrics`
- **THEN** 响应在正常 scrape 超时内返回，该 scope 业务 gauge 为 `NaN`、错误计数递增、采样时间戳不更新，错误日志不含 SQL 结果或敏感值

#### Scenario: 慢查询不堆叠
- **WHEN** 一次采样耗时超过采样周期但小于超时上限
- **THEN** 同一 payload 至多一个采样在途，下一周期在前一次结束后才执行，不并发累积查询

#### Scenario: 关闭时采样循环退出
- **WHEN** worker 收到 SIGTERM
- **THEN** 采样上下文被取消，在途查询中止且循环退出，不阻塞 worker 关闭超时

### Requirement: Outbox 积压指标口径
relay MUST 使用数据库 `now()` 暴露：`outbox_pending_count`（`published_at IS NULL` 总数）、`outbox_due_count`（`published_at IS NULL AND available_at <= now()`）、`outbox_oldest_due_age_seconds`（due 行中 `max(now() - available_at)`，无行为 0）与 `outbox_max_pending_attempts`（pending 行 `max(attempts)`，无行为 0）。查询 MUST 走既有 `idx_outbox_pending` 且 MUST NOT 读取 `payload` 或 `last_error`。

#### Scenario: outbox 积压数量与最老年龄
- **WHEN** 临时库写入 3 条已到期且超过 2 分钟未发布的 outbox 行
- **THEN** 抓取 relay `/metrics` 得到 `outbox_due_count=3`、`outbox_oldest_due_age_seconds` 约 120 秒，`outbox_pending_count >= 3`

#### Scenario: 未到期 outbox 行不计 due
- **WHEN** outbox 行 `available_at` 在未来
- **THEN** 计入 `outbox_pending_count` 但不计入 `outbox_due_count` 与最老 due 年龄

### Requirement: Mail 积压指标口径
mail-worker MUST 使用数据库 `now()` 暴露：`mail_deliveries_pending_count`（全部 `status='pending'`，含退避未到期）、`mail_deliveries_due_count`（`status='pending' AND next_run_at <= now()`）、`mail_deliveries_processing_count`、`mail_deliveries_stale_count`（processing 且按配置 `mail_stale_lock` 判定超时）、`mail_deliveries_oldest_due_age_seconds`（due 中 `max(now() - next_run_at)`，无行为 0）。查询 MUST 使用 claim/stale partial index 且 MUST NOT 读取 `recipient_email`、`template_data` 或 `last_error`。

#### Scenario: 邮件积压区分退避与到期
- **WHEN** 某投递 `status='pending'` 且 `next_run_at` 在未来
- **THEN** 计入 `mail_deliveries_pending_count`，但不计入 `mail_deliveries_due_count` 与最老 due 年龄

#### Scenario: 邮件 stale processing 可观察
- **WHEN** 一条 `status='processing'` 行的 `locked_at` 早于 `now() - mail_stale_lock`
- **THEN** `mail_deliveries_processing_count` 与 `mail_deliveries_stale_count` 均计入该行

### Requirement: Transcode 积压指标口径
transcode-worker MUST 使用数据库 `now()` 暴露：`transcode_jobs_queued_count`（`status='queued'`）、`transcode_jobs_due_count`（`status='queued' AND next_run_at <= now()`）、`transcode_jobs_processing_count`、`transcode_jobs_stale_count`（processing 且按配置 `transcode_stale_lock` 判定超时）、`transcode_jobs_oldest_due_age_seconds`（due 中 `max(now() - next_run_at)`，无行为 0）。查询 MUST 使用既有状态/locked 索引并 MUST NOT 新增迁移或读取大字段。

#### Scenario: 转码积压与 stale 可观察
- **WHEN** 临时库有 2 条已到期 queued、1 条未到期 queued 与 1 条超时 processing 转码任务
- **THEN** `transcode_jobs_queued_count=3`、`transcode_jobs_due_count=2`、`transcode_jobs_processing_count=1`、`transcode_jobs_stale_count=1`，最老 due 年龄按 due 行计算

### Requirement: Kafka 消费 lag 采集
共享观测栈 MUST 新增 profile 为 `observability` 的 `kafka_exporter` 服务，固定镜像版本、无宿主端口、仅通过 `observability` 网络供 Prometheus 抓取；broker 网络（根 `default` / deploy `internal`）由包含方通过服务网络覆盖补充，MUST NOT 把 Kafka 加入 `observability` 网络。exporter MUST 仅查询 `transcode-workers`、`mail-workers` 消费组及对应业务 topic/DLQ，不读取消息体、不写业务数据。Prometheus MUST 抓取 exporter 并暴露按消费组、topic、partition 的 lag 指标（以固定版本实测指标名为准，约定 `kafka_consumergroup_lag`）；worker 停止时 MUST 仍能观察到该消费组 lag。

#### Scenario: 正常消费 lag 可见
- **WHEN** mail-worker 消费 `notification.email` 至最新后抓取 Prometheus
- **THEN** 查询存在 `consumergroup="mail-workers"` 的 lag 序列，数值为 0 或随新消息增加

#### Scenario: worker 宕机仍观察 lag
- **WHEN** 停止 mail-worker 后向 `notification.email` 产生新事件
- **THEN** Prometheus 仍能抓到 `mail-workers` 的 lag 增长，同时 worker 的 `up` 为 0

#### Scenario: exporter 不暴露宿主端口
- **WHEN** 解析根 compose 与 deploy base 组合配置
- **THEN** `kafka-exporter` 服务只有内部网络端口 9308，没有任何宿主机端口发布，共享配置中无敏感凭据字面量

### Requirement: 指标标签与敏感数据边界
worker 指标标签 MUST 仅使用规范列出的低基数名称与值（`outcome`、`stage`、`kind`、`scope`、Kafka 的 `topic`/`partition`/`consumergroup` 等）；worker 身份 MUST 由 Prometheus 抓取目标注入的 `service`/`job`/`instance` 表达，MUST NOT 把 `worker_id` 加入指标标签。指标与日志 MUST NOT 包含账号、邮箱、验证 token、SMTP 密码、Authorization、邮件正文、payload 内容、文件路径或自由错误文本。

#### Scenario: 高基数 ID 不进入指标
- **WHEN** 多封不同收件人/不同 `event_id` 的邮件被处理并抓取 `/metrics`
- **THEN** 响应标签值中没有邮箱、`event_id`、`delivery_id`、`job_id`、`file_id` 或密码字段，仅出现允许的枚举值与部署级标签

#### Scenario: 日志脱敏
- **WHEN** 记录邮件投递失败与 token 相关流程
- **THEN** Loki 中的 worker 日志不含明文验证 token、邮箱完整地址（按现有脱敏约定）、SMTP 密码或邮件正文

### Requirement: 新 worker 接入与标准交付物
每个长驻 worker（含未来新增）MUST 按同一基线交付：注册 `workerobs` 并暴露标准指标；按需提供 backlog 采样 SQL；输出单行 JSON 日志并带 `blog_logs=<service>` Compose 标签；容器内设置 `METRICS_BIND=0.0.0.0:9091` 并加入 `observability` 网络供抓取；在根与 deploy 的 Prometheus 配置中增加对应目标并设置统一 `service` 标签；为可故障场景提供告警规则与 runbook 条目；在看板加入吞吐、延迟、积压/lag 与日志面板；扩展静态校验脚本与测试。

#### Scenario: 新 worker 缺交付物时校验失败
- **WHEN** 新增一个未设置 `blog_logs` 标签、未加入观测网络或缺少 Prometheus 目标/告警/runbook 的 worker 服务
- **THEN** `scripts/check-observability-config.sh` 或对应测试失败并指出缺失项，不视为已完成接入

#### Scenario: 现有三个 worker 全部接入
- **WHEN** 对完成后的根 compose 与 deploy 配置执行静态校验
- **THEN** `relay`、`transcode-worker`、`mail-worker` 三者均有指标目标、日志标签、告警规则、runbook 链接与看板面板，且 `api` 既有抓取与告警不回归
