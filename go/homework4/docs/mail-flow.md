# 邮件通知全链路：业务事务 → outbox → relay → Kafka → mail-worker → SMTP

以「用户 7 注册成功」为例，把一封验证信从数据库走到 Mailpit 的每一步拆开（迭代 4.5b 起注册信改为 `register_verify`；重发走同一条链路，只是 `event_id` 带随机后缀）。
配套阅读：[architecture.md](architecture.md) §4.3（架构边界）、[runbook.md](runbook.md) §1.12（排障命令）、[testing.md](testing.md)（测试清单）。

## 30 秒版：先记住两件事

1. **API 不发邮件**。注册/登录/改密/审核只在业务事务里做两件事：按 `event_id` 插一行 `notification_deliveries`（唯一索引去重），新插入才再写一行 `outbox`。事务提交后请求就结束，SMTP 慢不慢与响应无关。
2. **Kafka 里没有邮件内容**。消息体只有 `{"delivery_id":7}`，收件人、模板数据都在投递表；worker 领取后回表读取。这样日志、DLQ、消息积压都不会泄漏邮箱和正文。

## 一、角色速览

| 角色 | 负责 | 不负责 |
|---|---|---|
| API（`service/auth.go`、`service/comment.go`） | 业务变更 + 登记投递 + 写 outbox，同一事务 | 不连 Kafka，不连 SMTP |
| `outbox-relay`（`cmd/outbox-relay`） | 扫未发布 outbox，按 `available_at` 发 Kafka，标 `published_at` | 不读投递表，不知道邮件内容 |
| Kafka | `notification.email`（3 分区，key=`user_id`）缓冲 `delivery_id` | 不存正文；不保证只投一次 |
| `mail-worker`（`cmd/mail-worker`） | 领取 → 回表读数据 → 渲染 → SMTP → 写状态；失败重试/ DLQ；stale 回收与清理 | 不写业务表，不改 `users`/`comments` |
| `pkg/mailer` | `Mailer` 接口、SMTP 实现、四类模板、`mailertest.Fake` | 不碰数据库 |
| Mailpit（开发） | 收信 UI `:8025`，SMTP `:1025` | 生产可换成任意外部 SMTP |

## 二、全景图

```mermaid
sequenceDiagram
    participant C as 客户端
    participant A as API
    participant DB as PostgreSQL
    participant R as outbox-relay
    participant K as Kafka
    participant W as mail-worker
    participant S as SMTP/Mailpit

    C->>A: POST /api/v1/register
    A->>DB: BEGIN
    A->>DB: INSERT users
    A->>DB: INSERT notification_deliveries<br/>ON CONFLICT(event_id) DO NOTHING
    A->>DB: INSERT outbox(topic=notification.email,<br/>payload={delivery_id})
    A->>DB: COMMIT
    A-->>C: 201（与邮件无关，立即返回）
    R->>DB: SELECT ... FOR UPDATE SKIP LOCKED WHERE published_at IS NULL
    R->>K: Produce key=user_id, value={delivery_id}
    R->>DB: UPDATE outbox SET published_at=now()
    W->>K: PollFetches
    W->>DB: Claim: UPDATE ... WHERE status='pending'<br/>AND attempts<max RETURNING
    W->>DB: SELECT recipient_email, template_data
    W->>S: SMTP Send
    W->>DB: MarkSent（独立 persistCtx）
    W->>K: Commit offset
```

## 三、一条数据走完全程（用户 7，`register_verify`）

### 1. 业务事务（`service/auth.go:67`）

注册 service 在创建用户的同一事务里调用 `users.CreateWithEvent`（内部 `createDeliveryWithOutbox`）：

```sql
INSERT INTO notification_deliveries
  (event_id, event_type, user_id, recipient_email, template_data,
   status, attempts, max_attempts, next_run_at)
VALUES ('register_verify:7', 'register_verify', 7, 'u7@example.com',
        '{}', 'pending', 0, 4, now())
ON CONFLICT (event_id) DO NOTHING
RETURNING id;
```

- 返回 `id=7`：新投递，继续写 outbox。
- 返回 0 行：重复事件（重试、并发重复调用），**不写 outbox**，worker 不会重复发信。
- `recipient_email` 是事件发生时的快照；用户以后改邮箱不影响已经排队的信。

outbox 同一事务插入：

```sql
INSERT INTO outbox (topic, partition_key, payload, available_at)
VALUES ('notification.email', '7', '{"delivery_id":7}', now());
```

业务事务提交 = 这封信「一定会尝试发送」；事务回滚 = 投递和 outbox 一起消失，不会出现半条链路。

### 2. relay 发 Kafka

`outbox-relay` 每批领取 `published_at IS NULL AND available_at <= now()` 的行，`ProduceSync` 成功后标 `published_at`。key 用 `user_id`，同一用户的通知进同一分区，保持相对顺序。

### 3. worker 领取（`repository/notification.go` `Claim`）

```sql
UPDATE notification_deliveries
SET status='processing', attempts=attempts+1,
    locked_at=now(), worker_id='host-1-0', updated_at=now()
WHERE id=7 AND status='pending'
  AND attempts < max_attempts AND next_run_at <= now()
RETURNING ...;
```

- 0 行：重复消息、退避未到、已被别的 worker 领走，或已终态 → 直接 Commit offset，不报错。
- `attempts` 在**领取时** +1，不是失败时 +1；这样进程崩溃也占用一次机会，不会无限重试。

### 4. 渲染（`pkg/mailer` `Render`）

回表读 `event_type`、`recipient_email`、`template_data`，选模板：

| `event_type` | 主题 | 数据字段 |
|---|---|---|
| `register_welcome` | 欢迎加入 | `nickname` |
| `register_verify` | 验证你的邮箱 | `verify_url`（worker 渲染前现场生成） |
| `login_alert` | 新设备登录提醒 | 登录时间 |
| `password_changed` | 密码已修改 | 无 |
| `comment_moderation` | 评论审核结果 | `post_id`、`status`（approved/rejected） |

模板只渲染白名单字段；密码和评论正文永远不会进入邮件。

`register_verify` 在渲染前多一步：worker 调 `token.New()` 生成 32 字节随机 token，明文拼成 `<mail_verify_base_url>/api/v1/auth/verify-email?token=...` 放进 `verify_url`；SHA-256 哈希交给 `CreateToken` 存库，同一事务里把该用户旧 token 置为已使用。明文只出现在这封邮件里，日志和数据库都不留。**每次重试都会重新签发 token**，用户手上只有最新一封邮件的链接有效。

`Message-ID`：其余事件由 `delivery_id` 确定性生成，便于邮件系统去重；`register_verify` 由 `delivery_id + token_hash` 派生——重试换了 token，Message-ID 随之变化，收件端才不会把重试邮件当成重复静默丢弃。

### 5. 发送

`mail.Send` 在 `context.WithTimeout(shutdownCtx, mail_send_timeout)` 内执行。SMTP 返回：

- 成功 → `MarkSent`：`status='sent'`、`sent_at=now()`，清 `locked_at/worker_id`。
- 5xx / 收件人非法 / 模板错误 → 不可重试，直接 `Fail`。
- 连接失败、超时、4xx → 可重试，按剩余次数决定回 `pending` 还是终态。

### 6. 状态写回与 Commit

`MarkSent`/`Fail` 使用独立 `persistCtx`（Background + `persistTimeout`），不随停机 ctx 取消；写完状态才 Commit Kafka offset。顺序保证「先落库、后确认消息」：即使 Commit 失败导致消息重投，下一次 Claim 也会因状态已变而领不到。

## 四、两张表的状态机

### notification_deliveries

```text
pending ──Claim(attempts+1)──► processing ──SMTP ok──► sent
   ▲                              │
   │                              ├─可重试且还有次数──► pending（next_run_at=now+backoff）
   │                              └─耗尽/不可重试────► failed（+ DLQ）
   └──── janitor stale 回收（未耗尽）───┘
```

| 状态 | 关键列 | 说明 |
|---|---|---|
| `pending` | `next_run_at` | 到点才可领；`attempts` 已包含当前轮 |
| `processing` | `locked_at`、`worker_id` | 超 `mail_stale_lock` 由 janitor 接管 |
| `sent` | `sent_at` | 保留 `mail_retention` 后清理 |
| `failed` | `last_error` | DLQ 留档；人工按 runbook 重放 |

### outbox

| 列 | 作用 |
|---|---|
| `topic` | `notification.email` 或 `notification.email.dlq` |
| `partition_key` | `user_id`，保证同用户顺序 |
| `payload` | `{"delivery_id":N}` |
| `available_at` | 首次立即；重试时等于 `next_run_at`，实现延迟投递 |
| `published_at` | relay 发布成功后标记；为 NULL 才会被再次领取 |

## 五、失败与重试对照表

| 场景 | 判定 | 结果 | 下一次尝试 |
|---|---|---|---|
| SMTP 连不上 / 超时 | 可重试 | `pending`，`attempts+1` | +1m |
| SMTP 4xx | 可重试 | 同上 | +5m（第 2 次失败后） |
| SMTP 5xx / 收件人非法 | 永久失败 | `failed` + DLQ | 人工重放 |
| 验证 token 签发/存库失败 | 可重试 | `pending`，`attempts+1` | 按退避重试，下次重新签发 |
| 模板渲染失败 | 永久失败 | `failed` + DLQ | 修代码/数据后重放 |
| 次数耗尽（4 次） | 终态 | `failed` + DLQ | 人工重放 |
| worker 被 `kill -9` | stale | 未耗尽回 `pending` + 补 outbox；耗尽 `failed` + DLQ | janitor 下一分钟 |
| 停机宽限期到 | 取消发送 | 留在 `processing`，不算失败 | janitor 回收 |
| 重复 Kafka 消息 | Claim 0 行 | 直接 Commit | 无影响 |

重试退避由 `mail_retry_backoff`（默认 `1m,5m,15m`）按 `attempts` 取第 N 个；`attempts=4` 时不再回队列。

## 六、最容易混的五点

1. **`event_id` 去重发生在写投递时，不在发信时**。重复注册事件不会产生第二行投递，也就不会产生第二条 outbox。
2. **`attempts` 在 Claim 时 +1**。看到 `attempts=1` 不代表已经失败过一次，只代表被领取过一次。
3. **停机取消发送不是失败**。`shutdownCtx` 取消后 worker 直接返回，不调 `Fail`；否则一次正常重启会白白消耗重试次数。
4. **DLQ 消息只是 `delivery_id`**。排查要先回投递表看 `last_error`；重放也是改投递表 + 补 outbox，不要改 DLQ 消息。
5. **邮件失败永远不改变 HTTP 响应**。注册已经成功，邮件晚到或进 DLQ 都不影响客户端拿到 201。

## 七、自测（先答，再展开）

1. 注册接口返回 201 时，邮件一定已经发出去了吗？
   <details><summary>答案</summary>不一定。201 只代表业务事务提交，投递和 outbox 已落库；真正发信要等 relay + worker，通常在 1–2 秒内，但 SMTP 故障时会延后或进 DLQ。</details>
2. 同一条 Kafka 消息被投递两次，会发两封邮件吗？
   <details><summary>答案</summary>不会。第一次 Claim 把状态改成 `processing` 并 `attempts+1`；第二次 Claim 条件不满足返回 0 行，直接 Commit。</details>
3. worker 在 SMTP 发送成功后、`MarkSent` 之前被 kill，会怎样？
   <details><summary>答案</summary>行停在 `processing`。janitor 超时后回 `pending` 并补 outbox，可能再发一次（至少一次语义）；`Message-ID` 固定，收件端可去重。</details>
4. 为什么 outbox 的 `available_at` 要等于 `next_run_at`？
   <details><summary>答案</summary>relay 只发到点的行；如果 outbox 立即到期，worker 会被立刻唤醒，但 Claim 因 `next_run_at` 未到而 0 行，形成空转。两者对齐才是真正的延迟重试。</details>
5. 用户改邮箱后，已经排队的欢迎信会发到新邮箱吗？
   <details><summary>答案</summary>不会。`recipient_email` 是事件发生时的快照，后续资料修改不影响已登记的投递。</details>

## 八、错误怎么走（本链路约定）

| 层 | 错误处理 | 是否影响 API |
|---|---|---|
| 业务事务内登记投递 | 失败随事务回滚，按数据库错误映射 500/503 | 是（本次请求失败） |
| relay 发布 | 记 `outbox.attempts/last_error`，下一轮重试 | 否 |
| worker 发送 | 按上表重试/终态；日志只记 `delivery_id`、`event_type`、脱敏邮箱 | 否 |
| janitor | 记 warn/error；stale 与清理失败不阻塞主流程 | 否 |

不新增 API 错误码，详见 [errors.md](errors.md) §9.1。

## 九、代码与配置锚点

| 关注点 | 位置 |
|---|---|
| 事件构造函数与 `event_id` 规则 | `repository/notification_event.go` |
| 去重 + 写 outbox | `repository/notification_event.go` `createDeliveryWithOutbox` |
| 触发点 | `service/auth.go:67`（注册）、`:147`（登录）、`:243`（改密）、`service/comment.go:155`（审核） |
| Claim / MarkSent / Fail / RecoverStale / 清理 | `repository/notification.go` |
| 消息体 `{"delivery_id":N}` | `repository/notification.go` `marshalDeliveryID` |
| worker 主循环与失败分流 | `cmd/mail-worker/worker.go`、`main.go`、`janitor.go` |
| 模板与 `Message-ID` | `pkg/mailer/template.go` |
| 配置字段与校验 | `config/config.go` `Mail*`/`SMTP*`、`config/validate.go` `validateMail` |
| 迁移 | `migrations/000008_notification_deliveries.{up,down}.sql`、`migrations/000009_email_verification.{up,down}.sql` |

## 十、手工演练记录（迭代 4.5b，2026-12-13）

环境：本机 Compose 起 `blog-mailpit`（SMTP `:1025`，UI `:8025`）、`blog-kafka`（宿主 `:19092`）、PostgreSQL `:5433`，开发库 `blog` 已迁到版本 9；API `go run .`、`mail-worker` 走默认 SMTP（`localhost:1025`）与 `KAFKA_BROKERS=localhost:19092`。

### 10.1 Mailpit 收信 → 点链接 → 登录（任务 8.3）

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | `POST /api/v1/register` 注册 `drill_...@example.com` | 201，返回八字段用户，无 token |
| 2 | Mailpit API `GET /api/v1/messages` 取最新一封「验证你的邮箱」 | 收到，正文含 `http://localhost:8080/api/v1/auth/verify-email?token=...` |
| 3 | 浏览器/curl 打开邮件里的 `verify_url` | 200，`data:null`；`notification_deliveries` 对应行 `sent` |
| 4 | 用同一账号密码 `POST /api/v1/auth/login` | 200，返回 JWT；不再走 403 门禁 |

结论：真实 SMTP 路径（Mailpit）下注册 → 收信 → 验证 → 登录闭环成立；邮件里的 token 是唯一出现明文的位置。

### 10.2 SMTP 停机：注册仍 201，恢复后重试可达（任务 8.4）

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | `docker stop blog-mailpit`（本次演练启动的容器） | 端口 1025 拒绝连接 |
| 2 | 注册 `fault_smtp_...@example.com`（user 38） | **201**；`notification_deliveries` id=13 `pending` |
| 3 | worker 首次领取并发送失败 | `attempts=1`，`last_error` 为 SMTP 连接拒绝，按 1m 退避回 `pending` |
| 4 | `docker start blog-mailpit`，把 id=13 的 `next_run_at` 与对应 outbox `available_at` 置为 `now()` 加速验证 | worker 重试 |
| 5 | 再查投递与 Mailpit | id=13 `sent`、`attempts=2`；Mailpit 收到「验证你的邮箱」 |

结论：SMTP 不可用时业务事务照常提交，请求不阻塞；恢复后按退避重试成功，未丢信。

### 10.3 消费端停机：注册不阻塞，恢复后补发（任务 8.4）

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | 停掉本机 `mail-worker`（确认无残留进程） | 消费端下线 |
| 2 | 注册 `fault_worker_...@example.com`（user 39） | **201**；delivery id=14 `pending/attempts=0` |
| 3 | 查 outbox | 对应行 `published_at` 已置（relay 正常发布），消息留在 Kafka 分区 1 |
| 4 | 重启 worker（`KAFKA_BROKERS=localhost:19092`） | consumer group 追上 lag，id=14 领取后 `sent`、`attempts=1`；Mailpit 收到信 |

说明：本次只停了消费端，未停共享 Kafka 容器。API 代码路径不连 Kafka（只写 outbox），因此注册在「broker 不可达 / 消费端下线」两种情况下都不受影响；本演练用消费端下线验证了 API 与投递链路的故障隔离。

### 10.4 10 万行下的索引实测（任务 8.5）

在事务里插入 10 万用户 + 10 万 token，`EXPLAIN (ANALYZE, BUFFERS)` 后回滚：

| 查询 | 计划 | 耗时 |
|---|---|---|
| `ConsumeToken`（按 `token_hash` 条件 UPDATE + 标记用户） | `Index Scan using email_verification_tokens_token_hash_key` | 3.638 ms（含外键触发器） |
| 冷却 `FindLatestTokenByUser`（`user_id` 最新一条） | 加 `(user_id, created_at DESC)` 索引后：`Index Only Scan using email_verification_tokens_user_created_idx` | 0.170 ms |
| 同上，加索引前 | `Seq Scan`，过滤掉 99999 行 | 3.852 ms |

结论：`ConsumeToken` 命中 token 哈希唯一索引；冷却查询依赖 `000009` 新增的 `email_verification_tokens_user_created_idx`，避免随 token 总量线性退化。
