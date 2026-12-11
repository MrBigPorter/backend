# Design

## Context

迭代 3.5 已交付通用 `outbox`（`topic`、`partition_key`、`payload`、`available_at`、`published_at`、`attempts`、`last_error`）与 `outbox-relay`；relay 按每行的 `topic` 发布，发布失败只记 `attempts/last_error`，由下一轮轮询重试。`transcode-worker` 已跑通「消息只带 ID → 数据库条件领取 → 失败写延迟 outbox → 耗尽写 DLQ」的完整模式，可直接作为 `mail-worker` 的模板。

当前没有任何 SMTP 或邮件代码；`docker-compose.yml` 只有 Kafka，`kafka-init` 只建转码 topic；配置只有 Kafka 与转码项。`docs/database.md` 已声明 outbox 由 4.5 邮件复用、不新开表。迁移最新为 000007，文档里 tags 的占位编号 000008 尚未落地。

## Goals / Non-Goals

**Goals:**

- 四类业务事件在业务事务内原子登记，投递与 outbox 要么一起成功，要么一起回滚。
- 至少一次投递，配合 `event_id` 去重与条件领取实现「同一业务事件最多发一封」。
- SMTP、Kafka、worker 任一故障都不影响业务接口成功返回。
- 失败可按 1m/5m/15m 重试，耗尽进死信；停机与崩溃不误标失败。
- 本地可复现（Mailpit），测试不依赖真实 SMTP。

**Non-Goals:**

- 邮箱验证 token、验证接口、未验证登录门禁（归 `add-email-verification`）。
- Kafka 事务/exactly-once、多副本、SASL/TLS。
- 营销邮件、退订、退信处理、附件、打开追踪。
- 多实例下的邮件发送配额协调；本迭代只保证单实例内并发正确。

## Decisions

### 1. 复用 outbox，不新增队列

业务事务只写一行 outbox，relay 按 `topic` 发布到 `notification.email`。备选是请求内同步发 SMTP 或新建一张待发队列表；同步发信会把 SMTP 延迟带进请求，新队列表则重复已有机制。outbox 已有 `available_at`，天然支持延迟重试。

### 2. 投递是一等记录

新表 `notification_deliveries` 保存事件语义与投递状态，Kafka 消息只带 `delivery_id`：

| 列 | 说明 |
|---|---|
| `id bigserial PK` | 即 `delivery_id` |
| `event_id text NOT NULL UNIQUE` | 业务事件键，去重依据 |
| `event_type varchar(40) NOT NULL` | `register_welcome` / `login_alert` / `password_changed` / `comment_moderation` |
| `user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE` | 收件用户 |
| `recipient_email varchar(255) NOT NULL` | 事件发生时的邮箱快照，避免用户改邮箱后投递到新地址 |
| `template_data jsonb NOT NULL DEFAULT '{}'` | 渲染所需的最小字段 |
| `status varchar(20) NOT NULL DEFAULT 'pending'` | `pending/processing/sent/failed`，CHECK 约束 |
| `attempts int NOT NULL DEFAULT 0` | 领取时加 1 |
| `max_attempts int NOT NULL DEFAULT 4` | 首次 + 三次重试 |
| `next_run_at timestamptz NOT NULL DEFAULT now()` | 下次可领取时间 |
| `locked_at timestamptz`、`worker_id text` | 领取持有者，防并发写回 |
| `last_error text`、`sent_at timestamptz` | 排障与终态时间 |
| `created_at/updated_at timestamptz NOT NULL DEFAULT now()` | 审计 |

索引：`event_id` 唯一；`(next_run_at, id) WHERE status='pending'` 支撑领取；`(locked_at) WHERE status='processing'` 支撑 stale 回收；`(user_id, created_at DESC, id DESC)` 支撑按用户排查。

备选是「outbox 直接带邮箱与正文」或「不建投递表，用 outbox 状态机」；前者把 PII 带进 Kafka，后者无法表达重试次数与终态，均不采用。

### 3. `event_id` 约定

- `register_welcome:<user_id>`
- `password_changed:<user_id>:<new_token_version>`
- `comment_moderation:<comment_id>:<status>`
- `login_alert:<user_id>:<UUID>`：每次登录都是独立事件，用随机 UUID 保证唯一。

登记用 `INSERT ... ON CONFLICT (event_id) DO NOTHING RETURNING id`；没有返回行说明是重复事件，不写 outbox。业务事务回滚时两者一起消失。

### 4. 事务边界

四类事件都在业务变更的同一事务内写「业务行 + 投递行 + outbox 行」：

| 事件 | 同事务内容 | 失败语义 |
|---|---|---|
| 注册 | `INSERT users` + 欢迎投递 + outbox | 任一写失败整体回滚，接口 500 |
| 登录 | 登录相关的数据库写 + 提醒投递 + outbox；JWT 在事务提交后签发 | 登记失败整体回滚，接口 500；发信失败不影响 200 |
| 改密 | `UPDATE users SET password, token_version+1, password_updated_at` + 改密投递 + outbox | 同上 |
| 审核 | `UPDATE comments ... WHERE status='pending'` 命中 1 行 + 审核投递 + outbox | 未命中（404/409）不登记 |

#### 4.1 事务接入定稿（2026-12-11）

**选择：在业务 repository 上增加 `...WithEvent` 方法，不把 `*gorm.DB` 暴露给 service。**

理由：

1. 现有分层里 service 只持有 repository 接口，不持有 `*gorm.DB`；`fileRepository.WithTx` 是包内用法。若改成「service 开事务、传 tx 给多个 repository」，四个 service 的构造函数、全部 handler 装配和测试都要改，改动面远大于新增四个方法。
2. 事务边界本来就归 repository（`UpdateProfile`/`BindAvatar`/`ClearAvatar` 都是 `r.db.Transaction`）；通知登记放进同一个 `Transaction` 闭包，可直接复用 `insertOutboxAt`。
3. 事件 ID 依赖写入后才产生的值（`user.ID`、新 `token_version`、条件更新是否命中），只有 repository 在事务内能拿到。

接口形态：

```go
type NotificationEvent struct {
    EventID        string
    EventType      string
    UserID         uint
    RecipientEmail string
    TemplateData   map[string]any
}

// 业务写与通知登记同事务；fn 只在业务写成功后调用。
CreateWithEvent(ctx, user *models.User, fn func(userID uint) NotificationEvent) error
IncrementTokenVersionWithEvent(ctx, userID uint, fn func(version uint) NotificationEvent) (uint, error)
ChangePasswordWithEvent(ctx, userID uint, oldHash, newHash string, fn func(newVersion uint) NotificationEvent) (int64, error)
ReviewWithEvent(ctx, commentID uint, from, to string, fn func(comment models.Comment, email string) NotificationEvent) (int64, error)
```

- `fn` 由 service 提供，内部调用 `repository.NewRegisterWelcomeEvent` 等构造函数；`event_id` 格式只在 `repository/notification_event.go` 维护一份。
- 审核的收件邮箱由 `ReviewWithEvent` 在同一事务内查 `users.email` 得到：service 没有用户仓库，也不该为了一个邮箱跨事务读库；回调签名因此多带一个 `email` 参数。
- 条件更新 `RowsAffected=0`（未命中）时不调用 `fn`、不写投递，保持现有 404/409/401 分支。
- `createDeliveryWithOutbox(tx, event)` 是包内 helper：`INSERT ... ON CONFLICT (event_id) DO NOTHING RETURNING id`，没有返回行就不写 outbox。
- 登录的 `token_version` 自增也并进 `IncrementTokenVersionWithEvent`，JWT 在事务提交后签发；不再另开独立事务。

事件构造函数（`event_id` 格式的唯一来源）：

```go
func NewRegisterWelcomeEvent(userID uint, email, nickname string) NotificationEvent
func NewLoginAlertEvent(userID uint, email string) NotificationEvent            // event_id 用随机 UUID
func NewPasswordChangedEvent(userID uint, email string, newVersion uint) NotificationEvent
func NewCommentModerationEvent(commentID, userID uint, email string, postID uint, status string) NotificationEvent
```

worker 侧仓库接口：

```go
type NotificationRepository interface {
    Claim(ctx, deliveryID uint, workerID string) (*models.NotificationDelivery, error)
    MarkSent(ctx, deliveryID uint, workerID string) error
    Fail(ctx, deliveryID uint, workerID, reason string, retryable bool, backoff time.Duration) (bool, error)
    RecoverStale(ctx, staleAfter time.Duration, limit int) (NotificationStaleResult, error)
    DeleteTerminalBefore(ctx, cutoff time.Time, batch int) (int, error)
}

func NewNotificationRepository(db *gorm.DB, mailTopic, dlqTopic string) NotificationRepository
```

`Claim` 未命中返回 `(nil, nil)`；`Fail` 在行已被接管时返回 `(false, nil)`；stale 回收结果 `NotificationStaleResult{Requeued, Failed int}`。测试见 `repository/notification_test.go`、`repository/notification_event_test.go`。

### 5. outbox 与 Kafka 契约

- 主 topic `notification.email`，3 分区；`partition_key = strconv.FormatUint(userID, 10)`；payload `{"delivery_id":123}`。
- 死信 topic `notification.email.dlq`，1 分区；payload `{"delivery_id":123,"reason":"..."}`，不含邮箱与正文。
- relay 不新增业务分支，继续按 `row.Topic` 发布；重试写 outbox 时 `available_at` 必须等于投递的 `next_run_at`，不能写 `now()`。
- `kafka-init` 在本地与部署 compose 中都创建主 topic 与死信 topic。

### 6. worker 领取、重试、死信、stale

领取 SQL（单条条件 UPDATE）：

```sql
UPDATE notification_deliveries
SET status='processing', attempts=attempts+1,
    locked_at=now(), worker_id=?, updated_at=now()
WHERE id=? AND status='pending'
  AND attempts < max_attempts AND next_run_at <= now()
RETURNING ...;
```

- 命中 0 行：重复消息或不可领取，直接 commit，不发信。
- 发送成功：`UPDATE ... SET status='sent', sent_at=now() WHERE id=? AND status='processing' AND worker_id=?`。
- 可重试失败：事务内锁行；`attempts < max_attempts` 时回 `pending`、`next_run_at=now()+backoff`，并写一条同 `available_at` 的 outbox 行；否则 `failed` 并写 DLQ。
- 不可重试失败（模板缺失、未知事件类型、收件人非法）：直接 `failed` + DLQ。
- `backoffFor(attempts)` 取 `retryBackoff` 的 `attempts-1` 下标，数组为 `1m,5m,15m`；`max_attempts=4` 确保第三次重试用满 15m。
- stale 回收：定期扫描 `processing AND locked_at < now()-stale`，未耗尽则回 `pending` 并补 outbox，耗尽则 `failed` + DLQ。
- 停机：停止 Poll → 等待在途发送宽限期 → 取消。取消导致的失败不写 `attempts`、不标 `failed`，交给 stale。
- 备选是 worker 内 sleep 重试（阻塞消费者、重启即丢）或纯数据库轮询调度（多一条摄入路径）；都劣于「延迟 outbox 重投」。

### 7. mailer 抽象与模板

`pkg/mailer` 定义 `Mailer.Send(ctx, Message) error`、`Message{To, Subject, Text, HTML, MessageID, Headers}`，错误分为可重试与不可重试。SMTP 实现用标准库 `net/smtp`，支持 `none/starttls/tls` 三种模式与发送 deadline；本地连 Mailpit（无认证）。`pkg/mailer/mailertest` 提供记录调用的 fake，worker/模板测试一律用它。

四类模板用 `text/template` 内嵌常量，主题固定、正文纯文本 + 简单 HTML。`Message-ID` 根据 `delivery_id` 确定性生成，重复投递时客户端可去重。模板数据最小化：审核邮件只带 `comment_id`、`post_id`、`status`；登录提醒不带 IP/UA。

### 8. 配置

新增：`mail_enabled`、`kafka_mail_topic`、`kafka_mail_dlq_topic`、`kafka_mail_consumer_group=mail-workers`、`mail_workers`、`mail_max_attempts`、`mail_retry_backoff=1m,5m,15m`、`mail_send_timeout`、`mail_stale_lock`、`mail_shutdown_timeout`、`smtp_host/port/username/password/from/from_name/tls_mode`。

校验：端口 1–65535；workers 1–8；max attempts 1–10；backoff 可解析；`mail_stale_lock > mail_send_timeout`；`mail_enabled=true` 时 host 与 from 必填。`mail_enabled=false` 时 worker 正常退出，不建立 SMTP 连接。

### 9. 安全与隐私

- outbox payload 只有 `delivery_id`，PII 不进入 Kafka。
- 收件邮箱只存在于投递表与 mailer 参数；日志统一脱敏。
- 模板不出现密码、密码哈希、token、评论正文。
- SMTP 密码只从配置/环境变量读取，永不打印。
- Mailpit 只用于本地与联调，生产 compose 不启动。

### 10. 日志与可观测

worker 每条投递日志带 `delivery_id`、`event_type`、`user_id`、`attempt`；成功 info、可重试失败 warn、耗尽 error。死信、stale 回收、停机 drain 都输出计数或单条日志，便于按 `delivery_id` 追踪。

## Risks / Trade-offs

- **至少一次投递可能重复发信** → 确定性 `Message-ID` + 客户端去重；`event_id` 唯一约束挡住业务层重复登记。
- **业务事务写放大** → 每次业务写多两行；与转码链路一致，可接受。
- **`net/smtp` 功能有限** → 当前无附件、复杂认证需求；若后续需要，替换 `Mailer` 实现即可，不动 worker。
- **投递表持续增长** → 增加终端记录按批清理（如 `sent` 30 天、`failed` 90 天），清理任务纳入 tasks。
- **000008 与 tags 占位冲突** → 本 change 占用 000008，把 `docs/database.md` 的 tags 顺延为 000010，归档前检查三处文档编号一致。
- **登录提醒高频** → 每次登录一封，可能刷屏；本迭代接受，后续可加「仅新设备/IP」策略。
- **stale 回收与正常发送竞争** → 回收只处理超过 `mail_stale_lock` 的 `processing`，且回收后重新走条件领取；正常发送的宽限期小于 stale 阈值。

## Migration Plan

1. 执行 `000008_notification_deliveries.up.sql`，确认版本 8。
2. 确认 relay 已运行并创建 `notification.email` / `notification.email.dlq`。
3. 启动 `mail-worker`，确认 consumer group `mail-workers` 就绪。
4. 发布 API；API 不依赖 worker，先发 API 也安全。
5. 回滚：停 `mail-worker` → `migrate down 1` → 回滚应用。down 会删除投递记录，属有损回退；outbox 中未发布的邮件消息保留但无消费者，按 runbook 清理。

## Open Questions

无。repository 事务接入方式已在 §4.1 定稿为 `...WithEvent` 方法，不改变规格。
