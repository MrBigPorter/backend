# Proposal

## Why

迭代 4 已经产生注册、登录、改密、评论审核四类用户生命周期事件，但目前没有任何异步通知。若在注册、登录、改密、审核的请求路径里同步调用 SMTP，慢 SMTP 会拖长甚至拖垮请求，SMTP 故障也会让业务操作失败或被迫吞掉错误。

迭代 3.5 已建好通用 `outbox`、`outbox-relay`、Kafka 与 `transcode-worker`，`docs/database.md` 明确 outbox 由后续邮件通知复用。4.5 先把投递链路做稳，后续邮箱验证只替换事件类型和模板，不重做队列。

## What Changes

- 新建 `notification_deliveries` 表：四类邮件事件各一行，`event_id` 唯一去重，记录状态、尝试次数与下次重试时间。
- 复用 outbox：topic `notification.email`（3 分区，key=`user_id`），消息体只带 `delivery_id`；失败重试同样写延迟 outbox，耗尽进 `notification.email.dlq`。
- 新增 `mail-worker` 独立进程：条件领取、SMTP 发送、1m/5m/15m 退避重试、死信、重复消息幂等、stale 回收、优雅停机。
- 四类事件接入：注册欢迎、登录提醒、改密通知、评论审核结果；都在各自业务事务内登记，发信失败不影响 API。
- 新增 `pkg/mailer` 抽象：SMTP 实现 + 测试 fake；本地 compose 增加 Mailpit，生产通过环境变量注入 SMTP 配置。
- 新增迁移 `000008_notification_deliveries`；同步把 `docs/database.md` 里 tags 的占位编号从 000008 顺延为 000010。

## Capabilities

### New Capabilities

- `notification-delivery`: 邮件事件的登记与去重、outbox/Kafka 消息契约、mail-worker 的领取与幂等、失败重试与死信、邮件内容与隐私边界、运行配置与故障隔离。

### Modified Capabilities

- `user-auth`: 注册成功时在同一事务登记 `register_welcome` 投递；登录成功时登记 `login_alert` 投递。响应、错误码与 JWT 契约不变。
- `user-profile`: 修改密码成功时在同一事务登记 `password_changed` 投递；改密响应与 `token_version` 语义不变。
- `comment-moderation`: 审核条件更新命中时在同一事务登记 `comment_moderation` 投递；并发审核只有赢家登记，邮件模板不含评论正文。
- `production-baseline`: 新增迁移 000008；`mail-worker` 独立进程的优雅关闭、结构化日志与依赖故障隔离纳入基线要求。

## Impact

- 新增代码：`cmd/mail-worker`、`pkg/mailer`、`pkg/mailer/mailertest`、`repository/notification.go`、`models` 中的投递模型。
- 修改代码：注册/登录/改密/审核的 service 与 repository 事务；`config` 新增 SMTP 与 worker 配置；`Dockerfile`、`docker-compose.yml`、`deploy/compose.base.yml`、`Makefile`。
- 迁移：000008 新建 `notification_deliveries`，不改现有表；down 删除新表，属有损回退。
- 运行依赖：本地 Mailpit（SMTP 1025 / UI 8025）；生产 SMTP 服务；Kafka 新增两个 topic。
- 非目标：邮箱验证 token、验证接口、未验证登录门禁、注册响应变更（归后续 `add-email-verification`）；tags、生产化、并发专项；Kafka 事务/exactly-once；营销邮件、退订、退信处理、附件、打开追踪。
