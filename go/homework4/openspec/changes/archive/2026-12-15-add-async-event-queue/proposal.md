# Proposal: add-async-event-queue

## Why

迭代 7 第 5 项要求补齐「异步事件与审核队列」的进程内并发模式：有界队列、worker pool、背压、重试、幂等与优雅退出。项目已有的可靠通知链路（事务性 outbox → Kafka → `mail-worker` / `transcode-worker`）保持不变，但还缺一个可复用的进程内有界事件队列，也缺审核成功后的异步、非关键副作用：目前管理员审核评论只同步改库并登记 outbox，没有异步审计事件。

审计事件与通知不同：它不参与事务、不需要 `notification_deliveries` 表或 Kafka，丢了只影响审计记录，适合放在进程内有界队列里演示并验证背压、重试、幂等和停机排空。

## What Changes

- 新增 `pkg/eventqueue`：有界 `chan` + 固定 worker pool + `WaitGroup`；提交非阻塞，队列满或已关闭立即拒绝并计数；每次事件带幂等键，重复键在 TTL 和条目上限内只处理一次；handler 失败按指数退避最多重试 3 次，panic 被 recover 并计入失败；`Close(ctx)` 停止接收并等待已接受事件排空，超时通过 context 取消 handler 并放弃剩余事件，可重复调用。
- 配置新增 `event_queue_size`（默认 256，>0）与 `event_queue_workers`（默认 4，>0），支持环境变量覆盖并写入 dev/prod 示例配置与文档。
- `CommentService.ReviewComment` 成功（条件更新命中 1 行）后提交一条 `comment_moderation_audit` 事件，键为 `comment_moderation:<comment_id>:<status>`，载荷只含 `comment_id`、`post_id`、`status`；handler 写一条结构化审计日志。入队失败（满/关闭/重复）不影响审核响应、数据库事务或既有通知投递；崩溃/强制关闭时未处理审计事件会丢失（尽力而为边界）。
- 新增 `event_queue_*` Prometheus 指标（入队、处理、重试、失败、重复、按原因拒绝、积压、在途、停机放弃）并通过 `internal/app` 装配与关闭：HTTP 停止后关闭事件队列，等待上限 10 秒，之后才关闭限流器、缓存与数据库。
- 补齐配置、队列、service、metrics 与生命周期测试；更新 `docs/testing.md`、`docs/environment.md`、`docs/roadmap.md`。

## Capabilities

### New Capabilities

- `async-event-queue`: 进程内有界事件队列的行为、审核审计事件接入、可观测性与优雅关闭边界。

## Impact

- 代码：新增 `pkg/eventqueue/`（含测试）；修改 `config/`、`service/comment.go`（新增可选提交接口与测试）、`internal/app/build.go`、`internal/app/app.go` 或 `internal/metrics/`、`handlers` 无需改响应契约。
- 配置与文档：`config/config.dev.yaml`、`config/config.prod.yaml`、`docs/environment.md`、`docs/testing.md`、`docs/roadmap.md`。
- 不改数据库迁移、HTTP 路由与响应字段、审核状态机、outbox/Kafka 通知链路、限流、缓存与日志队列语义；新增结构只有进程内队列及其指标。
