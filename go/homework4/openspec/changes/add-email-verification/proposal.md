# Proposal

## Why

`add-notification-pipeline` 交付后，注册只会收到一封欢迎信，邮箱是否真实属于用户没有验证。开放注册的站点需要证明用户能收到该邮箱的邮件，否则错误邮箱、恶意占用与后续找回密码都不可靠。

本 change 在已有投递链路上增加邮箱验证：注册改为发送一次性验证链接，未验证账号不能登录，验证成功后才能正常使用。它复用 `notification.email`、`notification_deliveries` 与 `mail-worker`，不重做队列。

## What Changes

- **BREAKING**：未验证邮箱的账号登录返回 403、`code=40301`，不再签发 JWT；401 仍只表示账号或密码错误。
- 注册事件从 `register_welcome` 改为 `register_verify`，注册响应仍为 201、八字段、无 JWT。
- 新增 `users.email_verified_at` 与 `email_verification_tokens` 表；存量用户回填为已验证，避免升级后全员被锁死。
- 新增 `GET /api/v1/auth/verify-email?token=...`：一次性 token 验证邮箱。
- 新增 `POST /api/v1/auth/resend-verification`：凭据正确才重发，60 秒冷却，统一响应避免账号枚举。
- 验证 token 由 `mail-worker` 发送时生成：明文只出现在邮件正文，数据库只存 SHA-256 哈希；重发作废旧 token。
- 访问日志与错误日志 MUST NOT 记录验证 token 或完整验证链接；新增 `40301` 错误码。

## Capabilities

### New Capabilities

- `email-verification`: 验证事件的登记与邮件切换、token 生命周期、验证接口、重发接口、未验证登录门禁。

### Modified Capabilities

- `user-auth`: 注册事件改为 `register_verify`；登录新增「凭据正确但邮箱未验证」的 403/`40301` 分支；注册响应固化「无 JWT」。
- `notification-delivery`: 注册邮件类型从欢迎信切换为验证信；验证邮件允许包含一次性 token/链接，但 token MUST NOT 进入 outbox、数据库明文或日志。
- `user-data-access`: `email_verified_at`、验证 token 哈希与明文 token MUST NOT 出现在任何 HTTP 响应或日志中。
- `production-baseline`: 新增迁移 000009；访问日志 MUST NOT 记录 `verify-email` 的 query token；结构化日志增加 token 脱敏要求。

## Impact

- 迁移：000009 增加 `users.email_verified_at`、`email_verification_tokens`，回填存量用户为已验证；down 有损。
- 接口：新增两个认证接口；登录新增 403 分支；注册响应字段不变。
- 测试：`registerAndLogin`、`registerAdmin`、smoke 辅助函数需改为「注册后标记已验证或调用验证接口」；新增未验证 403 用例。
- 依赖：复用 change 1 的 mail-worker、Mailpit、投递表；不新增外部服务。
- 非目标：邮箱验证码登录（另开 `add-email-otp`）、修改邮箱、退信处理、验证链接前端页面、多语言模板。
