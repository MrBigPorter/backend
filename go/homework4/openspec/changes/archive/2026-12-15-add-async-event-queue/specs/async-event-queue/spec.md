# async-event-queue Specification

## Purpose

提供一个进程内有界事件队列，为审核等非关键异步副作用提供背压、幂等、退避重试和优雅排空；它与事务性 outbox/Kafka 通知链路并存，不替代可靠投递，也不阻塞业务请求。

## ADDED Requirements

### Requirement: 审核审计事件入队

管理员成功审核评论（`pending` 变为 `approved` 或 `rejected`，条件更新命中 1 行）后，系统 MUST 向进程内事件队列提交一条 `comment_moderation_audit` 事件，幂等键 MUST 为 `comment_moderation:<comment_id>:<status>`，载荷 MUST 只包含 `comment_id`、`post_id`、`status`。提交 MUST 非阻塞；队列满、已关闭、重复或提交返回错误 MUST NOT 改变审核 HTTP 响应、数据库事务结果、审核状态机或既有 `comment_moderation` 通知投递。提交失败的审计事件 MUST 通过指标和告警日志可见，不得静默吞掉。事件 handler 成功执行时 MUST 写入一条结构化审计日志，日志 MUST NOT 包含评论正文、邮箱、密码、token 或请求体。

#### Scenario: 审核成功提交审计事件

- **WHEN** 管理员把一条 `pending` 评论审核为 `approved`
- **THEN** 向事件队列提交一条键为 `comment_moderation:<comment_id>:approved` 的 `comment_moderation_audit` 事件，handler 写出一条含 `comment_id`、`post_id`、`status` 的审计日志

#### Scenario: 审核拒绝也提交审计事件

- **WHEN** 管理员把一条 `pending` 评论审核为 `rejected`
- **THEN** 提交一条键为 `comment_moderation:<comment_id>:rejected` 的事件，状态仍为 `rejected`

#### Scenario: 重复审核或失败不提交事件

- **WHEN** 审核返回 409、404 或 400
- **THEN** 不提交任何审计事件

#### Scenario: 审计队列不可用时审核仍成功

- **WHEN** 事件队列已满、已关闭或提交返回错误，管理员审核一条 `pending` 评论
- **THEN** 审核仍返回 200，数据库状态与通知投递不变，拒绝计数增加

#### Scenario: 审计日志不含敏感信息

- **WHEN** 审计事件 handler 执行
- **THEN** 日志只含事件类型、评论 ID、文章 ID 和审核状态，不含评论正文、邮箱、token 或密码

### Requirement: 有界队列与背压

事件队列 MUST 使用有界缓冲和固定数量 worker；配置项 `event_queue_size`（`EVENT_QUEUE_SIZE`）默认 256、`event_queue_workers`（`EVENT_QUEUE_WORKERS`）默认 4，二者 MUST 大于 0，非法配置 MUST 在启动时失败。提交 MUST 非阻塞；队列满时 MUST 立即返回明确错误、增加按原因分类的拒绝计数并记录告警日志。已接受事件 MUST 被处理或重试；重试耗尽 MUST 计入失败并记录日志。

#### Scenario: 队列未满时事件全部处理

- **WHEN** 队列容量充足，提交 N 个不同幂等键的事件
- **THEN** 每个事件被 handler 执行一次，`event_queue_enqueued_total` 与 `event_queue_processed_total` 各增加 N

#### Scenario: 队列满时立即拒绝

- **WHEN** worker 被阻塞且缓冲区已满，再提交新事件
- **THEN** 提交立即返回队列已满错误，`event_queue_rejected_total{reason="full"}` 增加，调用方不阻塞

#### Scenario: 队列关闭后拒绝提交

- **WHEN** `Close` 已开始后提交事件
- **THEN** 提交立即返回已关闭错误，`event_queue_rejected_total{reason="closed"}` 增加，不向已关闭 channel 发送

#### Scenario: 非法配置启动失败

- **WHEN** `event_queue_size` 或 `event_queue_workers` 为 0 或负数
- **THEN** 配置加载返回错误，进程不启动

#### Scenario: 默认队长与 worker 数

- **WHEN** 未设置 `EVENT_QUEUE_SIZE` 与 `EVENT_QUEUE_WORKERS`
- **THEN** 队列容量为 256、worker 数为 4

### Requirement: 队列可观测性

事件队列 MUST 通过 Prometheus 指标暴露：`event_queue_enqueued_total`、`event_queue_processed_total`、`event_queue_retries_total`、`event_queue_failed_total`、`event_queue_duplicates_total`、`event_queue_rejected_total{reason}`、`event_queue_abandoned_total`、`event_queue_pending`、`event_queue_inflight`。指标 MUST 在事件提交、处理、重试、失败、重复、拒绝、放弃时反映累计变化，积压在途 MUST 反映抓取时刻的队列长度与正在执行数。

#### Scenario: 指标反映处理结果

- **WHEN** 一个事件被提交并成功处理，另一个事件重试后失败
- **THEN** `event_queue_enqueued_total` 增加 2、`event_queue_processed_total` 增加 1、`event_queue_retries_total` 与 `event_queue_failed_total` 按实际次数增加

#### Scenario: 指标反映拒绝原因

- **WHEN** 一次提交因队列满被拒、一次因队列关闭被拒
- **THEN** `event_queue_rejected_total{reason="full"}` 与 `event_queue_rejected_total{reason="closed"}` 各增加 1

### Requirement: 重试、幂等与故障隔离

事件 handler 返回错误时 MUST 按指数退避重试，最多尝试 3 次（退避从 100ms 起、每次翻倍、上限 1s）；第 3 次仍失败 MUST 计入失败并保留可观测日志，不无限重试。handler panic MUST 被恢复，按失败计入并保证 worker 不退出。相同幂等键在去重 TTL 10 分钟内且去重表未满时 MUST 只被接受和处理一次，重复提交 MUST 计入重复计数；去重表 MUST 有最大 10000 条上限，满时淘汰最早过期记录，不得无限增长。事件载荷 MUST NOT 被写入错误日志或指标标签。

#### Scenario: 失败后重试成功

- **WHEN** handler 前两次返回错误、第三次成功
- **THEN** 事件最终处理成功，`event_queue_retries_total` 增加 2，`event_queue_failed_total` 不增加

#### Scenario: 重试耗尽

- **WHEN** handler 每次调用都返回错误
- **THEN** handler 共执行 3 次，之后 `event_queue_failed_total` 增加 1，不再重试

#### Scenario: handler panic 不杀死 worker

- **WHEN** handler 第一次 panic、之后返回成功
- **THEN** panic 被恢复，随后重试成功，后续事件仍能被同一 worker 处理

#### Scenario: 重复幂等键只处理一次

- **WHEN** 相同幂等键被提交两次（TTL 内）
- **THEN** 只有第一次进入执行，handler 只执行一次，`event_queue_duplicates_total` 增加 1

#### Scenario: 去重表有上限

- **WHEN** 提交超过 10000 个不同幂等键的事件
- **THEN** 去重表条目数始终不超过 10000，最早过期记录被淘汰

#### Scenario: 日志与指标不含载荷内容

- **WHEN** handler 失败、重试或事件被拒绝
- **THEN** 日志和指标标签只包含事件类型、幂等键或评论/文章 ID 等非敏感字段，不包含评论正文、邮箱或凭据

### Requirement: 优雅退出与生命周期

`Close(ctx)` MUST 停止接收新事件并排空已接受的事件；在 context 截止前所有已接受事件成功执行或被重试耗尽后，Close MUST 返回 nil；若 context 先到期，Close MUST 取消 handler 所用的 context、等待 worker 退出、把未完成事件计入 `event_queue_abandoned_total` 并返回 context 错误。`Close` MUST 可重复调用且并发安全，返回后 MUST 无残留 worker goroutine。应用关闭时 MUST 在 HTTP 服务停止接收新请求之后、关闭限流器/缓存/数据库之前关闭事件队列，等待上限为 10 秒。进程被强杀或关闭超时放弃的未处理审计事件会丢失，这是与可靠通知链路区分开的已记录边界。

#### Scenario: 正常关闭排空

- **WHEN** 队列中已有 10 个已接受事件，调用 `Close(ctx)` 且 handler 很快完成
- **THEN** Close 返回 nil 前 10 个事件全部执行，之后提交返回已关闭错误

#### Scenario: 关闭超时取消并退出

- **WHEN** handler 阻塞并遵守 context，`Close(ctx)` 的 context 很快到期
- **THEN** Close 取消 handler context，等待 worker 退出，返回 context 错误，剩余未完成事件计入放弃计数，无 goroutine 泄漏

#### Scenario: 重复关闭安全

- **WHEN** 对同一队列多次或并发调用 `Close`
- **THEN** 不 panic、不死锁，每次调用正常返回

#### Scenario: 应用停机顺序

- **WHEN** API 进程收到 SIGTERM 且审核审计事件仍在处理
- **THEN** HTTP 停止接收新请求后，事件队列最多等待 10 秒排空，再关闭限流器、缓存与数据库
