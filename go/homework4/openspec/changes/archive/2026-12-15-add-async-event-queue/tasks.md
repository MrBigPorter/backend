# Tasks

## 1. 配置与事件队列包

- [x] 1.1 在 `config/config.go` 增加 `EventQueueSize`（yaml `event_queue_size`、env `EVENT_QUEUE_SIZE`，默认 256）与 `EventQueueWorkers`（yaml `event_queue_workers`、env `EVENT_QUEUE_WORKERS`，默认 4），校验必须大于 0；在 `config/config.dev.yaml`、`config/config.prod.yaml` 增加对应配置，更新 `docs/environment.md`；验证：`config/config_test.go` 覆盖默认值、环境变量覆盖与 0/负数报错，`go test ./config -count=1` 通过。
- [x] 1.2 新建 `pkg/eventqueue/eventqueue.go`：实现有界 `chan`、worker pool、`WaitGroup`、非阻塞 `Submit`、按原因拒绝、幂等键去重（TTL 10m、上限 10000 条、淘汰最早过期项）、指数退避最多 3 次重试、panic recover、`Stats()` 与 `Close(ctx)` 超时取消/放弃计数；验证：`go test -race ./pkg/eventqueue -count=1` 编译并通过基础测试。
- [x] 1.3 在 `pkg/eventqueue/eventqueue_test.go` 覆盖正常处理、重试成功、重试耗尽、panic 恢复、队列满/关闭拒绝、重复键跳过、去重表上限、正常关闭排空、关闭超时取消、重复/并发关闭与 `goleak.VerifyNone` 无残留 goroutine；验证：`go test -race ./pkg/eventqueue -count=1` 通过。

## 2. 审核审计事件与装配

- [x] 2.1 在 `service/comment.go` 增加可选事件提交接口字段与注入方法（未注入时保持现有行为），在 `ReviewComment` 成功加载审核后的评论后提交键为 `comment_moderation:<comment_id>:<status>` 的 `comment_moderation_audit` 事件，载荷只含 `comment_id/post_id/status`；提交失败不影响审核结果；验证：`service/comment_review_test.go` 或新增测试文件覆盖成功提交、409/404 不提交、提交失败仍返回 200。
- [x] 2.2 在 `internal/app/build.go` 用配置创建 `eventqueue.Queue`，handler 写含 `event=comment_moderation_audit`、`comment_id`、`post_id`、`status` 的结构化日志，并注入 `CommentService`；在关闭流程中于 HTTP 停止后、limiter/cache/DB 关闭前调用 `Close`（10 秒超时），构建失败路径关闭已创建队列；验证：`go test -race ./internal/app -count=1`（需要独立 `TEST_DATABASE_URL`）通过，既有 `TestServeWaitsForInFlightRequest` 等关闭测试不回归。
- [x] 2.3 在 `internal/metrics` 注册 `event_queue_enqueued_total`、`event_queue_processed_total`、`event_queue_retries_total`、`event_queue_failed_total`、`event_queue_duplicates_total`、`event_queue_abandoned_total`、`event_queue_rejected_total{reason}`、`event_queue_pending`、`event_queue_inflight` 指标并在 `internal/app/build.go` 传入队列 Stats 回调；验证：`internal/metrics` 测试断言指标名称与抓取值，`go test ./internal/metrics ./internal/app -count=1` 通过。

## 3. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 审核成功 | 一条 `comment_moderation_audit` 事件 | 进程内有界队列 | 审核 DB 事务提交并重新读取成功后提交；提交非阻塞 | 队列满/关闭/重复只计数，不影响 200 与 outbox 通知 | 内存事件丢失，审计日志少一条；审核状态与通知不受影响 |
| 事件 worker | 结构化审计日志 | stdout（slog） | worker 从队列取事件后执行；退避重试按 ctx 等待 | handler 失败重试 3 次后计 failed；panic 被 recover，worker 存活 | 未处理事件丢失，无持久化写入 |
| 应用关闭 | 关闭队列并等待排空 | 进程同步状态 | HTTP 停止 → 事件队列 Close（≤10s）→ limiter/cache/DB 关闭 | 超时取消 handler、计 abandoned、记录告警 | 进程退出由 OS 回收 goroutine，内存事件丢失 |

**三问结论**：

1. 谁先于谁：审核 DB 事务与 outbox 提交先于事件提交；HTTP 停止先于队列关闭，队列关闭先于数据库关闭；`Close` 返回发生在 worker 退出之前不会返回，超时则取消 runCtx 并 `wg.Wait` 后返回。
2. 一个成功一个失败：事件入队失败不影响审核成功；handler 失败按重试后计 failed 并告警，不阻塞其他事件；配置非法启动失败，不创建队列。
3. 中途被 kill：事件与去重表只在内存，无持久化副作用；审计日志可能缺失，可靠通知仍由 outbox 事务保证。

**不变量**：队列长度 ≤ `QueueSize`；去重表条目数 ≤ `DedupMax`；任何锁内变更后 `len(ch)` 不越界；`Close` 返回后无 worker goroutine；审核响应与 outbox 投递不依赖审计事件提交结果。

- [x] 3.1 补 `CommentService` 审核事件测试：`TestReviewEnqueuesModerationAuditEvent`、`TestReviewSkippedWhenInvalidOrDuplicate`、`TestReviewSucceedsWhenEventQueueRejects`、`TestModerationAuditLogNoSensitiveContent`（捕获 slog 输出断言字段与不含正文/邮箱）；验证：`go test -race ./service -run 'TestReview|TestModerationAudit' -count=1` 通过。
- [x] 3.2 补并发、数据量与生命周期测试到 `pkg/eventqueue/eventqueue_test.go`：`TestQueueConcurrentSubmit`（1000 并发提交无丢失/无 race）、`TestQueueConcurrentDuplicateKey`（同键并发只处理一次）、`TestQueueDedupMapBounded`、`TestQueueNoGoroutineLeak`；验证：`go test -race ./pkg/eventqueue -count=1` 通过。
- [x] 3.3 更新 `docs/testing.md` 迭代 7 第 5 项测试说明与命令，更新 `docs/roadmap.md` 第 5 项状态与方案；验证：文档中的测试名真实存在、`make check-matrix ALL=1` 本变更 `7/7`、`make check-tests` 通过。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.3、3.1：`TestQueueProcessesAcceptedEvents`、`TestQueueRetriesWithBackoff`、`TestReviewEnqueuesModerationAuditEvent` 验证入队事件全部处理、重试成功与审核提交事件 |
| 反例 | 覆盖 | 任务 1.3、3.1：`TestQueueRejectsWhenFull`、`TestQueueRejectsAfterClose`、`TestQueueDuplicateKeySkipped`、`TestQueueFailsAfterMaxAttempts`、`TestReviewSkippedWhenInvalidOrDuplicate`、`TestReviewSucceedsWhenEventQueueRejects` 验证满/关闭/重复/重试耗尽与审核不受影响 |
| 并发 | 覆盖 | 任务 3.2：`TestQueueConcurrentSubmit`、`TestQueueConcurrentDuplicateKey` 在 `-race` 下并发提交与重复键只处理一次 |
| 异常故障 | 覆盖 | 任务 1.3、3.1：`TestQueueRecoversHandlerPanic`、`TestQueueFailsAfterMaxAttempts`、`TestQueueCloseTimeoutCancels`、`TestReviewSucceedsWhenEventQueueRejects` 验证 panic、重试耗尽、关闭超时与提交失败降级 |
| 生命周期 | 覆盖 | 任务 1.3、3.2：`TestQueueCloseDrains`、`TestQueueCloseIdempotent`、`TestQueueNoGoroutineLeak`（goleak）与 `internal/app` 关闭顺序测试验证排空、重复关闭与无 goroutine 泄漏；`TestQueueCloseTimeoutCancels` 验证超时退出 |
| 数据量 | 覆盖 | 任务 3.2：`TestQueueConcurrentSubmit` 提交远超容量的 1000 条事件，`TestQueueDedupMapBounded` 提交超过 10000 个键验证去重表与队列均不越界 |
| 安全 | 覆盖 | 任务 1.3、3.1：`TestModerationAuditLogNoSensitiveContent` 与队列错误日志测试验证只记录事件类型/ID/状态，不含评论正文、邮箱、token 或密码 |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change 并同步新建的 `openspec/specs/async-event-queue/spec.md`。
