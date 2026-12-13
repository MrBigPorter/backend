# email-verification Specification

## Purpose

让注册用户证明自己拥有所填邮箱：注册后通过一次性验证链接完成验证，未验证账号不能登录；验证 token 只以哈希形式落库，明文只出现在邮件正文，重发有冷却且不泄露账号是否存在。

## Requirements

### Requirement: 注册验证邮件与发送

注册成功时 MUST 在业务事务内登记一条 `register_verify` 邮件投递（详见 `notification-delivery`），不再登记 `register_welcome`，`event_id` 为 `register_verify:<user_id>`；重发使用 `register_verify:<user_id>:<UUID>`。注册响应 MUST 保持 201、八字段用户信息且不含 JWT。验证 token MUST 由 `mail-worker` 在发送时用密码学安全随机数生成：明文只允许出现在邮件正文链接，MUST NOT 写入投递表、outbox、数据库明文列或日志；worker MUST 在同一事务内写入 token 的 SHA-256 哈希并使该用户旧 token 失效。

#### Scenario: 注册登记验证投递

- **WHEN** 新用户注册成功
- **THEN** 同一事务内写入一条 `register_verify` 投递与对应 outbox 行，`event_id` 为 `register_verify:<user_id>`，不写入 `register_welcome`

#### Scenario: 注册响应不变

- **WHEN** 注册成功
- **THEN** 返回 HTTP 201 与八字段 data，不出现 token、验证 token 或 `email_verified_at`

#### Scenario: 明文 token 不落库

- **WHEN** worker 完成一次验证邮件发送
- **THEN** `notification_deliveries`、outbox payload、日志与 token 表中都不出现明文 token，token 表只有 SHA-256 哈希

#### Scenario: 发送失败重试生成新链接

- **WHEN** 邮件已发出但标记 `sent` 失败，投递被重新领取
- **THEN** worker 生成新 token，旧 token 失效，新邮件携带可用链接

#### Scenario: 重试邮件不被收件端去重

- **WHEN** 同一投递因重试生成新 token 并再次发送
- **THEN** 邮件 Message-ID 因 token 哈希不同而不同，收件端不会把新邮件当作重复邮件丢弃

#### Scenario: 注册事务回滚

- **WHEN** 注册在登记验证投递后因数据库错误回滚
- **THEN** 投递行与 outbox 行均不存在

### Requirement: 验证 token 生命周期

验证 token MUST 为至少 32 字节密码学安全随机数，使用 URL 安全编码；数据库 MUST 只保存其 SHA-256 哈希，并对哈希建唯一约束。token 有效期 MUST 为 24 小时，MUST 单次使用：验证成功后 MUST 记录 `used_at`，再次使用同一 token MUST 失败。每个用户 MUST 最多只有一个未使用 token，由部分唯一索引保证；生成新 token 时 MUST 在同一事务内把该用户其他未使用 token 标记为失效。过期、已使用或未知 token MUST 被视为同一种无效结果，不得区分原因。

#### Scenario: 有效期内验证成功

- **WHEN** 用户在 24 小时内使用未使用的有效 token
- **THEN** 验证成功，token 记录 `used_at`，用户 `email_verified_at` 被写入

#### Scenario: token 过期

- **WHEN** 用户在签发 24 小时后使用 token
- **THEN** 验证失败，返回 400/`40000`，用户仍未验证，token 不被标记为已使用以外的任何状态

#### Scenario: token 单次使用

- **WHEN** 同一 token 第一次验证成功后再次提交
- **THEN** 第二次返回 400/`40000`，用户验证状态不变

#### Scenario: 新 token 使旧 token 失效

- **WHEN** 同一用户重发验证邮件并生成新 token
- **THEN** 旧 token 立即失效，只有新 token 能完成验证，未使用 token 始终最多一条

### Requirement: 邮箱验证接口

系统 MUST 提供免鉴权的 `GET /api/v1/auth/verify-email?token=<token>`。token 有效时 MUST 以一次原子条件更新把 token 标记为已使用并写入用户 `email_verified_at`，并发提交同一 token 时 MUST 最多一个请求成功。成功 MUST 返回 200、`code=0`，响应 MUST NOT 回显 token。token 缺失、格式非法、过期、已使用或不存在时 MUST 统一返回 400、`code=40000` 与统一 message「验证链接无效或已过期」。接口 MUST 受公开组 IP 限流约束；访问日志 MUST 只记录 path，MUST NOT 记录 query 中的 token。

#### Scenario: 验证成功

- **WHEN** 提交未过期、未使用的有效 token
- **THEN** 返回 200、`code=0`，用户 `email_verified_at` 非空，响应不含 token

#### Scenario: 非法或过期 token

- **WHEN** 提交缺失、乱码、过期或已使用的 token
- **THEN** 统一返回 400、`code=40000`，message 为「验证链接无效或已过期」

#### Scenario: 并发验证同一 token

- **WHEN** 两个请求同时提交同一个有效 token
- **THEN** 只有一个请求返回 200，另一个返回 400/`40000`，用户只被写入一次验证时间

#### Scenario: 访问日志不记录 token

- **WHEN** 请求 `GET /api/v1/auth/verify-email?token=...`
- **THEN** 访问日志只有 path，查询参数中的 token 不出现在日志或错误信息中

### Requirement: 验证邮件重发

系统 MUST 提供免鉴权的 `POST /api/v1/auth/resend-verification`，请求体为 `{email,password}`。仅当账号存在、密码正确且邮箱未验证时才 MUST 登记新的 `register_verify` 投递；账号不存在或密码错误 MUST 返回与登录一致的 401、`code=40100`，并对不存在的账号执行等价 bcrypt 计算。账号已验证且凭据正确时，响应 MUST 与重发成功一致（200、`code=0`），MUST NOT 登记投递或发送邮件。同一用户 60 秒内重复重发 MUST 返回 429、`code=42900` 并带 `Retry-After`；重发 MUST 使旧 token 失效。

#### Scenario: 未验证用户重发成功

- **WHEN** 未验证用户提交正确邮箱与密码
- **THEN** 返回 200、`code=0`，登记新的 `register_verify` 投递，旧 token 失效

#### Scenario: 凭据错误

- **WHEN** 邮箱不存在或密码错误
- **THEN** 返回 401、`code=40100`、message「用户名或密码错误」

#### Scenario: 已验证用户重发

- **WHEN** 已验证用户提交正确凭据
- **THEN** 返回 200、`code=0`，不登记新投递，不发送邮件

#### Scenario: 重发冷却

- **WHEN** 同一用户在 60 秒内第二次重发
- **THEN** 返回 429、`code=42900`，`Retry-After` 不小于 1 秒

#### Scenario: 重发不产生重复事件

- **WHEN** 同一用户多次重发
- **THEN** 每次生成不同 `event_id` 的投递，不触发 `event_id` 唯一冲突

### Requirement: 未验证登录门禁

登录时若账号存在且密码正确，但 `email_verified_at` 为空，MUST 返回 403、`code=40301` 与 message「邮箱未验证」，MUST NOT 签发 JWT、MUST NOT 递增 `token_version`、MUST NOT 登记 `login_alert` 投递。密码错误仍 MUST 返回 401/`40100`，不得用 403 区分账号是否存在。已验证账号登录行为与登录提醒保持不变。存量用户在迁移时 MUST 回填为已验证，避免升级后无法登录。

#### Scenario: 未验证用户登录被拒

- **WHEN** 密码正确但 `email_verified_at` 为空的用户登录
- **THEN** 返回 403、`code=40301`、message「邮箱未验证」，响应不含 token

#### Scenario: 未验证登录不产生副作用

- **WHEN** 未验证用户登录被拒
- **THEN** `token_version` 不变，不登记 `login_alert` 投递，不写登录成功日志

#### Scenario: 验证后可登录

- **WHEN** 用户完成邮箱验证后再次登录
- **THEN** 返回 200 与 JWT，行为与普通登录一致

#### Scenario: 密码错误仍为 401

- **WHEN** 未验证用户提交错误密码
- **THEN** 返回 401、`code=40100`，不返回 403
