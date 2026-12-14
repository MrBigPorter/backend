# alerting Specification

## Purpose

根据应用指标与日志定义可执行的告警规则，通过 Alertmanager 以邮件通知并支持恢复通知、告警抑制与可复现演练，使运行异常能被及时发现和处理。

## Requirements

### Requirement: Prometheus 指标告警规则
系统 SHALL 配置以下 Prometheus 告警规则并标注 `severity`、`service`（或对应观测服务）标签及 `summary`、`description`、`runbook_url` 注解；本地开发规则可缩短 `for` 便于演练，但业务阈值保持一致：
- API 规则保持不变：
  - `ApiHigh5xxRatio`：5xx 请求速率占比大于 5% 且总请求速率大于 0.1，持续 5 分钟后触发；
  - `ApiDown`：`up{job="blog-api"} == 0` 持续 1 分钟后触发；
  - `AccessLogDropped`：5 分钟内 `access_log_dropped_total` 增长大于 0，持续 1 分钟后触发。
- worker 与消息链路规则：
  - `WorkerDown`：`up{service=~"relay|transcode-worker|mail-worker"} == 0` 持续 1 分钟后触发；
  - `WorkerHeartbeatStale`：`time() - worker_heartbeat_timestamp_seconds > 90` 持续 1 分钟后触发；
  - `WorkerBacklogSampleStale`：`time() - worker_backlog_sample_timestamp_seconds > 90` 持续 2 分钟后触发；
  - `OutboxBacklogStuck`：`outbox_due_count > 100` 或 `outbox_oldest_due_age_seconds > 60` 持续 5 分钟后触发；
  - `MailDeliveryBacklogStuck`：`mail_deliveries_due_count > 100` 或 `mail_deliveries_oldest_due_age_seconds > 120` 持续 5 分钟后触发；
  - `TranscodeBacklogStuck`：`transcode_jobs_due_count > 20` 或 `transcode_jobs_oldest_due_age_seconds > 600` 持续 10 分钟后触发；
  - `KafkaConsumerLagHigh`：`transcode-workers` 或 `mail-workers` 对应 topic 的 Kafka lag 超过 1000 持续 5 分钟后触发；
  - `KafkaExporterDown`：`up{job="kafka-exporter"} == 0` 持续 1 分钟后触发；
  - `WorkerDlqAdded`：10 分钟内 `increase(worker_processed_total{outcome="dlq"}[10m]) > 0` 触发；
  - `WorkerLoopErrors`：5 分钟内按 service/stage 的 `increase(worker_loop_errors_total[5m]) > 10` 持续 5 分钟后触发。

#### Scenario: 5xx 比例过高触发
- **WHEN** 持续向 api 发送使 5xx 比例超过 5% 且总请求速率超过阈值的流量并保持超过 `for`
- **THEN** Prometheus 产生 `ApiHigh5xxRatio` 告警并发送给 Alertmanager

#### Scenario: 低流量不误报
- **WHEN** 只有零星请求且总请求速率不高于 0.1
- **THEN** 即使其中出现 500，也不触发 `ApiHigh5xxRatio`

#### Scenario: api 不可达触发
- **WHEN** 停止 api 容器使 Prometheus 抓取失败超过 `for`
- **THEN** `ApiDown` 告警变为 firing

#### Scenario: worker 停止触发宕机与积压告警
- **WHEN** 在隔离环境停止 mail-worker 并产生待投递邮件超过 `for`
- **THEN** `WorkerDown{service="mail-worker"}`、`MailDeliveryBacklogStuck`、`KafkaConsumerLagHigh`（lag 超阈值时）变为 firing，告警带正确 `service` 与 `runbook_url`

#### Scenario: 采样过期与 exporter 故障触发
- **WHEN** 模拟 backlog 采样持续失败超过 90 秒，或停止 kafka_exporter 超过 `for`
- **THEN** 分别产生 `WorkerBacklogSampleStale` 与 `KafkaExporterDown` 告警

#### Scenario: DLQ 与循环错误触发
- **WHEN** 邮件达到最大尝试进入 DLQ，或 worker 在 5 分钟内累计超过阈值数量的循环错误并保持 `for`
- **THEN** 分别产生 `WorkerDlqAdded` 与 `WorkerLoopErrors` 告警

### Requirement: Loki 日志告警规则
系统 SHALL 启用 Loki ruler 并加载日志告警规则：
- `ApiPanic`：1 分钟内出现包含 `panic recovered` 的日志即触发，不匹配普通文本中的 `panic`。
- `ApiLogSilence`：10 分钟内没有 `{service="api"}` 且包含 `heartbeat` 的日志时触发。
Loki ruler MUST 将告警发送到 Alertmanager，规则同样带 `severity`、`service` 标签与 `runbook_url` 注解。

#### Scenario: 注入 panic 日志触发
- **WHEN** 应用日志出现一条 `panic recovered`
- **THEN** Loki 规则评估后产生 `ApiPanic` 告警

#### Scenario: 心跳断流触发
- **WHEN** api 停止或日志链路中断，导致 10 分钟内没有 heartbeat 日志
- **THEN** `ApiLogSilence` 告警变为 firing

#### Scenario: 普通 panic 文本不触发
- **WHEN** 日志只包含普通请求文本中的单词 `panic`，不包含 `panic recovered`
- **THEN** 不产生 `ApiPanic` 告警

### Requirement: 心跳日志级别前提
启用日志告警的环境 MUST 使用 `LOG_LEVEL=info`（或更详细级别），以保证 5 分钟一条的 `Info` 心跳不会被日志级别过滤。配置、部署文档与部署前校验 MUST 明确并要求该前提，部署脚本 MUST 在启用观测栈时检查相关环境变量非空且不打印其值。

#### Scenario: 心跳可见
- **WHEN** 以 `LOG_LEVEL=info` 运行容器化 api 超过 5 分钟
- **THEN** Loki 中能查到 `heartbeat` 日志，`ApiLogSilence` 保持正常

#### Scenario: 缺失告警配置时部署拒绝
- **WHEN** 启用观测栈的部署缺少 `GRAFANA_ADMIN_PASSWORD`、`ALERT_EMAIL_TO` 或任一 `ALERT_SMTP_*` 必填项
- **THEN** 部署脚本在启动前报错退出，输出不包含任何密钥值

### Requirement: Alertmanager 路由与邮件通知
Alertmanager MUST 将告警统一路由到邮件 receiver 并启用恢复通知；邮件 SMTP 配置 MUST 只通过环境变量 `ALERT_SMTP_HOST`、`ALERT_SMTP_PORT`、`ALERT_SMTP_USER`、`ALERT_SMTP_PASSWORD`、`ALERT_SMTP_FROM` 与 `ALERT_EMAIL_TO` 注入。本地开发 MUST 指向 Mailpit（无 TLS）演练；生产 MUST 从 `runtime.env` 注入真实 SMTP。邮件配置 MUST NOT 包含明文密码。

#### Scenario: 本地邮件送达
- **WHEN** 本地触发 `ApiDown` 且 Alertmanager 指向 Mailpit
- **THEN** Mailpit 的 `/api/v1/messages` 或 Web UI 收到对应告警邮件，内容含规则名、severity 与 runbook 链接

#### Scenario: 恢复发送 resolved
- **WHEN** 触发告警的条件解除并经过 Alertmanager 通知周期
- **THEN** Mailpit 收到同一告警的 resolved 通知，`/api/v2/alerts` 不再显示该告警

### Requirement: 告警分组与抑制
Alertmanager SHALL 按 `alertname` 分组发送通知，并配置抑制规则：当 `ApiDown` 对某服务处于 firing 时，抑制同一服务的 `ApiHigh5xxRatio` 与 `ApiPanic` 通知；当 `WorkerDown` 对某逻辑服务处于 firing 时，MUST 按相同 `service` 标签抑制该服务的 `WorkerHeartbeatStale`、`WorkerBacklogSampleStale` 以及该服务对应的 `OutboxBacklogStuck`/`MailDeliveryBacklogStuck`/`TranscodeBacklogStuck` 通知，避免同一故障重复刷屏。`KafkaConsumerLagHigh` 与 `KafkaExporterDown` MUST 不被 `WorkerDown` 抑制，以便观察下游积压影响。被抑制的告警仍 MUST 可在 Alertmanager API 查询。

#### Scenario: api 宕机抑制连带告警
- **WHEN** `ApiDown` 与 `ApiHigh5xxRatio` 同时处于 firing 且 service 标签相同
- **THEN** Alertmanager 只发送 `ApiDown` 的邮件通知，被抑制的告警仍可在 `/api/v2/alerts` 查看

#### Scenario: worker 宕机按服务抑制连带告警
- **WHEN** `WorkerDown{service="mail-worker"}` 与 `MailDeliveryBacklogStuck{service="mail-worker"}` 同时 firing
- **THEN** Alertmanager 只发送 `WorkerDown` 通知，被抑制告警仍可在 `/api/v2/alerts` 查看；其他服务的同类告警不被抑制

#### Scenario: Kafka lag 告警不被抑制
- **WHEN** `WorkerDown{service="mail-worker"}` 与 `KafkaConsumerLagHigh` 同时 firing
- **THEN** `KafkaConsumerLagHigh` 仍会通知，不被 `WorkerDown` 抑制

### Requirement: 告警演练与运行手册
系统 SHALL 提供本地告警演练记录，保存到 `docs/drills/YYYY-MM-DD-observability-alerting.md`，记录触发命令、Alertmanager `/api/v2/alerts` 摘要、Mailpit 收件文本、恢复与 resolved 结果以及失败或注意事项；worker 链路的演练记录保存到 `docs/drills/YYYY-MM-DD-worker-observability.md`，记录隔离环境（不触碰共享容器）、停机积压、Kafka lag、SMTP 故障 retry→DLQ、恢复与 Alertmanager/Mailpit 结果。`docs/runbook.md` MUST 包含每条告警的排查与恢复步骤，并通过 `runbook_url` 注解对应到具体小节；runbook MUST 增加 worker/Kafka/邮件链路处置小节（定位 service → 查 `up`/心跳/采样新鲜度 → 查积压与 lag → 查 worker 日志与 outcome/DLQ → 修复并验证恢复）。

#### Scenario: 演练记录可复查
- **WHEN** 按演练记录复跑本地观测栈与告警触发步骤
- **THEN** 能复现触发、收到邮件、恢复后收到 resolved，记录中的命令与结果与实际一致

#### Scenario: worker 告警处置步骤可执行
- **WHEN** 收到 `WorkerDown`、`OutboxBacklogStuck`、`MailDeliveryBacklogStuck`、`TranscodeBacklogStuck`、`KafkaConsumerLagHigh` 或 `WorkerDlqAdded`
- **THEN** `runbook_url` 指向的 `docs/runbook.md` 小节给出对应指标/日志查询命令、下一步定位动作与恢复验收条件，命令与当前 Compose 服务名和指标名一致
