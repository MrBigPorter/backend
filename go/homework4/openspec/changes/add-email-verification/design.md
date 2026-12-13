# Design

## Context

`add-notification-pipeline` 已提供 `notification_deliveries`、`notification.email`、`mail-worker` 与 outbox 重试链路。本 change 在其上增加邮箱验证：注册发验证信、token 校验接口、重发接口与未验证登录门禁。依赖 change 1 先归档并落地迁移 000008。

现状约束：

- 注册响应固定为 201 + 八字段 + 无 JWT（`TestRegisterHandlerSuccess` 精确断言 key 集合）。
- 登录成功签 JWT，claims 固定 `user_id/username/ver/iat/exp`；401/`40100` 只表示凭据错误。
- 用户展示投影固定四字段，`models.User` 不能多序列化字段。
- 迁移最新为 000007，change 1 使用 000008。

## Goals / Non-Goals

**Goals**

- 注册后必须完成邮箱验证才能登录。
- 验证链接可点击、一次性、24 小时有效；重发有冷却且不泄露账号是否存在。
- token 明文不落库、不进 outbox、不进日志。
- 存量用户升级后不被锁死。

**Non-Goals**

- 验证码/OTP 登录、修改邮箱、退信处理、前端验证页面。
- 验证状态的对外展示（响应字段不变）。
- 多语言邮件、品牌模板。

## Decisions

### 1. 数据模型

`users` 增加：

```sql
ALTER TABLE users ADD COLUMN email_verified_at timestamptz NULL;
UPDATE users SET email_verified_at = now() WHERE email_verified_at IS NULL; -- 存量回填
```

`email_verification_tokens`：

| 列 | 类型 | 说明 |
|---|---|---|
| `id` | bigserial PK | |
| `user_id` | bigint NOT NULL FK users(id) ON DELETE CASCADE | |
| `token_hash` | char(64) NOT NULL UNIQUE | SHA-256 hex，不存明文 |
| `expires_at` | timestamptz NOT NULL | 签发 + 24h |
| `used_at` | timestamptz NULL | 单次使用标记 |
| `created_at` | timestamptz NOT NULL | 同时用于重发冷却判断 |

索引：

- `UNIQUE (token_hash)`
- `UNIQUE (user_id) WHERE used_at IS NULL`：每用户最多一个未使用 token；生成新 token 时先把旧的 `used_at=now()`。
- `(expires_at)` 供清理任务使用（清理不在本 change 实现，登记为后续任务）。
- `(user_id, created_at DESC)` 供重发冷却取最近一次签发时间；10 万 token 下必须走索引，不能全表扫描。

不存 `delivery_id`：token 生命周期与投递重试解耦，避免重试把已发送的链接状态搞乱；重试生成新 token，最新邮件为准。

### 2. token 生成与发送

- 在 `mail-worker` 渲染 `register_verify` 时生成：`crypto/rand` 32 字节 → base64url（43 字符）→ 明文只进邮件正文链接 `<mail_verify_base_url>/api/v1/auth/verify-email?token=<token>`。
- 链接基地址由配置 `mail_verify_base_url` 提供：dev 默认 `http://localhost:8080`，prod 由环境变量注入；worker 不硬编码主机名。
- 哈希：`sha256.Sum256([]byte(token))`，hex 后入库。
- token 签发在 repository 的 `CreateToken` 内完成，一个事务里两步：`UPDATE email_verification_tokens SET used_at=now() WHERE user_id=? AND used_at IS NULL`（作废旧 token）→ `INSERT` 新哈希。事务提交后再渲染并发送；SMTP 不在事务内，避免慢发送占住行锁。
- 发送失败按 change 1 的重试机制再来一次，每次尝试重新签发 token；旧 token 已被作废，只有最新链接有效。
- Message-ID 由 `delivery_id + token_hash` 派生，避免同一投递的两次尝试被收件端当成重复邮件丢弃；代价是极端情况下用户可能收到两封，只有最新链接有效，属于可接受行为并写入 `docs/mail-flow.md`。

### 3. 接口契约

#### `GET /api/v1/auth/verify-email?token=...`（公开组，挂 IP 限流）

| 情况 | HTTP | code | message |
|---|---|---|---|
| 成功 | 200 | 0 | `ok`，`data=null` |
| token 缺失/格式非法/过期/已用/不存在 | 400 | 40000 | `验证链接无效或已过期` |
| 数据库错误 | 500 | 50000 | 统一错误 |

执行流程（repository `ConsumeToken` 内一条 CTE）：

```sql
WITH consumed AS (
    UPDATE email_verification_tokens
    SET used_at = now()
    WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
    RETURNING user_id
), verified AS (
    UPDATE users
    SET email_verified_at = now()
    WHERE id IN (SELECT user_id FROM consumed)
)
SELECT user_id FROM consumed;
-- 0 行 -> 统一 400/40000
```

条件 UPDATE 是并发仲裁：两个请求同时验证，只有一个命中 1 行。消费与标记写在同一条语句里，天然原子，不会出现「token 被消费但用户未验证」的半成品。事务边界在 repository 内，service 只调用方法并按 `ok=false` 映射 400。

#### `POST /api/v1/auth/resend-verification`（公开组，挂 IP 限流）

请求：`{"email":"...","password":"..."}`；字段校验复用登录的 400/`40000`。

| 情况 | HTTP | code | 行为 |
|---|---|---|---|
| 凭据正确 + 未验证 + 冷却外 | 200 | 0 | 登记新投递 `register_verify:<user_id>:<UUID>`，返回 `data=null` |
| 凭据正确 + 已验证 | 200 | 0 | 不登记投递、不发信（统一响应防枚举） |
| 账号不存在 / 密码错误 | 401 | 40100 | 与登录一致，对不存在账号跑等价 bcrypt |
| 60 秒内重复 | 429 | 42900 | `Retry-After: 60` |
| 数据库错误 | 500 | 50000 | |

冷却判断分两层：

1. 查数据库：该用户最近一条 token 的 `created_at` 不足 60 秒 → 拒绝。放在数据库而非内存，重启后仍有效，是正确性兜底。
2. Redis 占位：`SET blog:v1:auth:verify-cooldown:<user_id> 1 NX EX 60`，抢占失败 → 同样 429。补「两个并发请求同时通过第 1 层」的缝隙。Redis 是可选加速层：未启用（`Noop`）或故障时放行，不能因为缓存不可用挡住重发。

重发与注册共用 `register_verify` 模板；事件 ID 不同，去重互不干扰。

### 4. 登录门禁

登录顺序：

1. 查账号（含 `password`、`token_version`、`email_verified_at`）。
2. bcrypt 校验；失败 → 401/`40100`（与不存在账号耗时等价）。
3. 密码正确但 `email_verified_at IS NULL` → 403/`40301`、message「邮箱未验证，请先完成邮箱验证」，不签 JWT、不递增 `token_version`、不登记 `login_alert`。
4. 已验证 → 原有签发流程 + `login_alert` 投递。

`40301` 为新错误码，与 `40300`（无权限）区分；错误响应仍走统一信封与 `request_id`。

### 5. 注册响应不变

注册 service 在用户写入后、同一事务内登记 `register_verify` 投递；响应 DTO 不变，`email_verified_at` 标记 `json:"-"`。

### 6. 日志与隐私

- 访问日志中间件本来就只记录 path，不记录 query；本 change 增加测试固化 `verify-email` 的行为。
- 验证与重发接口不得把 token、token_hash、验证链接写进日志或错误 message。
- 验证失败统一 message，不区分「过期」与「不存在」。

### 7. 测试影响

- `registerAndLogin`、`registerAdmin`、smoke 辅助：注册后直接把测试用户的 `email_verified_at` 置为 `now()`（repository 测试可直连测试库）；需要覆盖真实流程时调用验证接口。
- `TestRegisterHandlerSuccess` 八字段断言不变。
- 新增 handler/service/repository/迁移测试：见 `tasks.md`。

## Risks / Trade-offs

| 风险 | 处理 |
|---|---|
| 验证链接进浏览器历史、Referer 或被邮件安全扫描器预取 | 链接只做验证、无副作用；token 单次使用、24h；HTTPS 下 Referrer-Policy 由前端/网关控制，后端只收紧日志 |
| 邮件扫描器自动点击导致 token 被消耗 | 单次使用+重发可恢复；重发需密码，攻击者无法滥用 |
| 重发接口被用于探测账号 | 凭据正确才重发，响应统一；另有 IP 限流与 60 秒冷却 |
| worker 重试导致用户收到多封验证信 | Message-ID 含 token_hash；仅最新链接有效，文档说明 |
| 存量用户被门禁锁死 | 000009 回填 `email_verified_at=now()` |
| token 表增长 | `expires_at` 索引已建，清理任务登记为后续迭代；本 change 不做 |
| 并发验证同一 token | 条件 UPDATE 仲裁，只有一个请求命中 |
| 000009 down 丢失验证状态 | 明确标注有损；runbook 要求先备份 |

## Migration Plan

1. 部署 change 1（000008、relay、mail-worker）并确认邮件链路可用。
2. `up` 到 000009；确认存量用户 `email_verified_at` 非空。
3. 部署新 API（含门禁与两个接口）。
4. 回滚：先停新 API，再 `down 1`；验证状态与 token 丢失，已注册用户回到「未验证」语义，需要重新发信。

## Open Questions

- 无。验证 token 的清理任务与前端验证页明确留给后续 change。
