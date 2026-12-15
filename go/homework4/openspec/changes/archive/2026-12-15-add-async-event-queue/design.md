# Design: add-async-event-queue

## Context

现有可靠异步链路已经覆盖通知：审核在事务内写 `notification_deliveries` + `outbox`，`outbox-relay` 发 Kafka，`mail-worker` 消费并退避重试、去重、写 DLQ；转码同理。这条链路不能改成进程内队列，否则会破坏事务一致性与崩溃恢复。

第 5 项要练的是另一类问题：进程内有界队列的背压、worker pool、事件幂等、失败重试与停机 drain。当前唯一类似实现是 `pkg/logqueue`（单 worker、只执行日志函数、满则丢弃、无重试/幂等），不能直接承载通用事件。因此新增可复用的 `pkg/eventqueue`，并以「评论审核审计事件」作为真实的非关键异步副作用接入：审核仍同步改库并写 outbox，审计事件只负责异步写一条结构化审计日志，丢失不影响业务正确性。

## Approaches

1. **新增通用有界事件队列 + 审核审计日志接入（选用）**
   - `pkg/eventqueue` 用有界 `chan Event`、N 个 worker、`WaitGroup` 实现；支持幂等键、退避重试、panic 恢复、统计与超时关闭。
   - `CommentService.ReviewComment` 成功后非阻塞提交审计事件；handler 写结构化日志。
   - 优点：覆盖 roadmap 全部原语；与 outbox/Kafka 职责清晰分离；不改 HTTP 契约、数据库与迁移。
   - 取舍：进程崩溃或关闭超时会丢审计事件；幂等只在单进程内有效，符合单实例边界。
2. **把审核审计也写入 outbox/Kafka（放弃）**
   - 复用现有可靠链路，但要新增表/迁移/topic 或滥用通知表，超出「不新增业务结构」范围，也不是进程内队列练习。
3. **扩展 `pkg/logqueue` 支持 worker pool 与重试（放弃）**
   - 访问日志语义是单 worker 保序、满了就丢、不重试；混入事件幂等与重试会让日志路径承担不必要复杂度，也改变现有日志队列的契约。

## Detailed Design

### 队列模型

```go
type Event struct {
    Kind    string
    Payload any
}

type Handler func(ctx context.Context, ev Event) error

type Options struct {
    Name        string
    QueueSize   int           // 默认 256
    Workers     int           // 默认 4
    MaxAttempts int           // 默认 3
    RetryBase   time.Duration // 默认 100ms，指数退避上限 1s
    DedupTTL    time.Duration // 默认 10m
    DedupMax    int           // 默认 10000
    Logger      *slog.Logger
    Now         func() time.Time // 测试注入时钟；nil 用 time.Now
}
```

- `Queue` 持有 `ch chan Event`、context、`cancel`、`wg sync.WaitGroup`、handler、统计计数（atomic）、去重 map 及其 mutex、关闭状态 mutex。
- `Submit(key string, ev Event) error`：
  1. 锁内检查是否已关闭；是则 `rejected_closed++`，返回 `ErrClosed`（不关闭 channel 后发送，避免 panic）。
  2. 锁内检查去重表：key 存在且未过期则 `duplicates++`，返回 `ErrDuplicate`。
  3. 锁内 `select { case ch <- queuedEvent{key, ev}: 记录去重项（过期时间 now+TTL，必要时淘汰最早过期项）；enqueued++ ; default: rejected_full++ ; 返回 ErrFull }`。channel 发送是非阻塞的，锁内完成保证去重记录与入队原子。
  4. 去重表超过 `DedupMax` 时先清理过期项，仍超限则删除过期时间最早的一项。
- 去重 TTL 过期后相同 key 可再次提交；这是有意的进程内近似幂等，不替代数据库唯一键。

### Worker 与重试

- `New` 启动 `Workers` 个 goroutine，每个循环 `select` 读取 `ch` 或 `runCtx.Done()`；`runCtx` 由 `context.WithCancel(context.Background())` 创建，正常时只随关闭超时取消。
- 每个事件执行 `attempt` 循环：
  - 用 `panic` recover 包装 handler；panic 转为 error 并计入失败尝试。
  - 成功：`processed++`。
  - 失败且还有尝试次数：`retries++`，等待退避 `min(RetryBase*2^(attempt-1), 1s)`，等待使用 `select { case <-timer.C: case <-runCtx.Done(): }`；ctx 取消时放弃。
  - 尝试耗尽：`failed++`，写 error 日志（只含 Kind、幂等键和非敏感 ID，不打印 Payload）。
- handler 收到的 ctx 来自 `runCtx`，因此关闭超时可以取消阻塞中的 handler。

### 关闭流程

```go
func (q *Queue) Close(ctx context.Context) error
```

1. 用 `sync.Once` 标记关闭并 `close(ch)`；此后 `Submit` 返回 `ErrClosed`。重复或并发 `Close` 等待同一个完成信号，不重复关闭 channel。
2. runner goroutine 等 `q.wg.Wait()` 后关闭 `done` channel。
3. `Close` 在 `select` 中等待 `<-done` 或 `<-ctx.Done()`：
   - 先完成：返回 nil，所有已接受事件已成功或重试耗尽。
   - ctx 先到期：调用 `q.cancel()`，worker 退出循环/中止重试与阻塞 handler；统计未完成事件（队列中剩余 + 正在处理未成功的）到 `abandoned`，再 `wg.Wait()` 确保无残留 goroutine，返回 `ctx.Err()`。
4. `Stats()` 返回各计数的快照供指标与测试读取。

### 审核事件接入

- `service/comment_moderation_event.go` 定义 `ModerationAuditEvent`（`EventID`、`CommentID`、`PostID`、`Status`）与提交接口（例如 `EventSubmitter` 的 `Submit(key string, ev eventqueue.Event) error`）。
- `CommentService` 增加可选字段与 `WithEventQueue`/`SetEventSubmitter` 注入方法，未注入时跳过提交（保持大量现有测试构造方式兼容）。
- `ReviewComment` 在 `FindByID` 成功得到 `reviewed` 后提交事件；只记录评论审核成功的状态（不提交重复/失败审核）。提交错误只由队列侧计数/告警，不影响返回值。
- handler 在 `internal/app/build.go` 中构造：写 `slog` Info 日志，字段为 `event=comment_moderation_audit`、`comment_id`、`post_id`、`status`，不写评论内容或作者邮箱。

### 配置、指标与装配

- `config.Config` 增加 `EventQueueSize int`（`event_queue_size`，默认 256）与 `EventQueueWorkers int`（`event_queue_workers`，默认 4）；`validate` 拒绝 `<=0`；dev/prod yaml 与 `docs/environment.md` 同步。
- `internal/metrics` 增加从队列 `Stats()` 读取的指标：`event_queue_enqueued_total`、`event_queue_processed_total`、`event_queue_retries_total`、`event_queue_failed_total`、`event_queue_duplicates_total`、`event_queue_abandoned_total`、`event_queue_rejected_total{reason="full|closed"}`、`event_queue_pending`、`event_queue_inflight`。实现可用 Collector 在抓取时读取 Stats 快照，避免业务代码到处 `Inc`。
- `internal/app/build.go` 创建队列并注入 `CommentService`；把队列挂到 `deps.eventQueue`。`deps.close`（或 `Run` 的关闭 defer）在 HTTP Shutdown 之后、关闭 limiter/cache/sqlDB 之前调用 `Close`，超时 10 秒；超时记告警。`build` 中途失败路径也要关闭已创建的队列，避免测试/启动失败泄漏 goroutine。

### 边界与取舍

- 内存队列不持久化：进程被 kill -9 或关闭超时放弃的审计事件丢失；通知仍由 outbox/Kafka 保证。
- 去重与 TTL 是单进程内存状态；多实例各自去重，不跨实例。
- 审计事件 handler 只写 stdout 日志，不访问数据库，所以关闭顺序只需在进程退出前完成；关闭超时不会阻塞数据库连接释放。
- 不新增 HTTP 路由、数据库表、Kafka topic 或第三方依赖。
