# 通知链路速查表（忘了就翻这页）

完整版本见 [mail-flow.md](mail-flow.md)；本页只放"背什么、查什么"。

## 一、只背四个字

> **信 → 本 → 车 → 人**

| 字 | 是什么 | 对应 |
|---|---|---|
| **信** | 一封信：收件人、模板、发送状态 | `notification_deliveries` 表 |
| **本** | 驿站寄件登记本：哪封信该上路了 | `outbox` 表 |
| **车** | 传送带，只传 `delivery_id` | Kafka topic `notification.email` |
| **人** | 快递员：取信、渲染、发 SMTP、改状态 | `cmd/mail-worker` |

一句话：**API 写信记本，relay 送信上车，worker 送信到人。**

生活类比：寄快递。面单（信）先填好，驿站登记本（本）写上，揽件小哥（relay）装车（Kafka），目的地派件员（worker）送到收件人。

## 二、三个进程、两张表

| 进程 | 干什么 | 代码 |
|---|---|---|
| API | 业务变更 + 写信 + 记本，**同一事务** | `service/`、`handlers/` |
| outbox-relay | 扫本上未打勾的行 → 发 Kafka → 打勾 `published_at` | `cmd/outbox-relay`、`repository/outbox.go` |
| mail-worker | 从 Kafka 拿 `delivery_id` → 查信 → 渲染 → SMTP → 改状态 | `cmd/mail-worker` |

| 表 | 一行代表 | 谁写 |
|---|---|---|
| `notification_deliveries` | 一封信（`event_id` 唯一去重） | API 建行，worker 改状态 |
| `outbox` | 一张"该上路了"的号票 | API 写，relay 打勾 |

## 三、容易混的名字

| 名字 | 一句话 |
|---|---|
| `event_id` | 业务去重键，字符串，如 `register_verify:42` |
| `delivery_id` | deliveries 表自增主键，如 `1001`；outbox payload 只装它 |
| Kafka topic | 传送带的名字（`notification.email`），不是表 |
| token | 验证邮件里的随机串；**worker 发信时才生成**，库里只存哈希 |
| Message-ID | 邮件头里的唯一标识；验证邮件每次重试换新 token 时也换新 Message-ID |

## 四、注册验证邮件走一遍（用户 42，alice@example.com）

1. **API**（一个事务）：插 `users`（`email_verified_at=NULL`）→ 插 deliveries（`event_id=register_verify:42`）→ 拿到 `delivery_id=1001` → 插 outbox（`payload={"delivery_id":1001}`）。返回 201，不碰 SMTP。
2. **relay**：`FOR UPDATE SKIP LOCKED` 领一批 outbox → 发 Kafka（key=42）→ 标 `published_at`。
3. **worker**：领消息 → `token.New()` 生成明文+哈希 → 插 `email_verification_tokens`（只存哈希）→ 拼验证链接放进邮件 → 发送 → `MarkSent`。
4. **用户点链接**（任务组 5）：`ConsumeToken` 一条 CTE，同时写 token `used_at` 和 `users.email_verified_at`。
5. **登录**（任务组 4）：密码对但 `email_verified_at` 为空 → 403/`40301`。

## 五、失败时记住三句

- 业务回滚 → 信和本一起没了（同一事务）。
- Kafka 挂了 → 本上的行不动，relay 下轮再搬。
- 发信失败 → 状态回 `pending`，按 1m/5m/15m 重试，每次重新签发 token（旧链接失效）。

## 六、当前迭代（4.5b）还要写的三处

| 位置 | 做什么 |
|---|---|
| `service/auth.go` 注册 | `NewRegisterWelcomeEvent` → `NewRegisterVerifyEvent` |
| `repository/notification_event.go` | 新增 `NewRegisterVerifyEvent`（`template_data` 为空） |
| `handlers/auth.go` 登录 | 新增 `ErrEmailNotVerified` → 403/`40301` |

worker 侧签 token 的代码已在组 3 完成，不需要重写。

## 七、安全红线（任何时候不许破）

- 明文 token 只进邮件；库、outbox、日志里都不出现。
- 日志里邮箱脱敏；不打印 SMTP 密码。
- 邮件模板不放密码、token（验证链接里的 token 除外）、评论正文。
