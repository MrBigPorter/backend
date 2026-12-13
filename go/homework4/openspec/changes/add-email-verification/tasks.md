# Tasks

## 1. 前置检查与迁移 000009

- [x] 1.1 确认 `add-notification-pipeline` 已归档落地，`make migrate-version` 为 8，`notification_deliveries` 存在；验证：命令输出 8，`migrations/` 有 000008 且无 000009
- [x] 1.2 更新 `docs/database.md` 的 Schema 演进表：登记 000009 为 `email_verification_tokens` 与 `users.email_verified_at`；验证：编号与 `docs/roadmap.md`、`docs/requirements.md` 一致
- [x] 1.3 新增 `migrations/000009_email_verification.up.sql`：加 `users.email_verified_at`、回填存量用户为 `now()`、建 token 表、`token_hash` 唯一、用户外键、未使用 token 部分唯一索引、`expires_at` 索引；验证：空库 `up` 到 9 后 `\d users` 与 `\d email_verification_tokens` 显示全部列与索引
- [x] 1.4 新增 `migrations/000009_email_verification.down.sql`：先删 token 表与索引，再删 `email_verified_at`；验证：`down 1` 后表与列不存在、版本回到 8
- [x] 1.5 更新 `migrations/migrate_test.go`：8→9、up/down/up、存量回填、部分唯一索引约束、`notification_deliveries` 数据不变；验证：`go test ./migrations` 通过
- [x] 1.6 迁移演练：空库、有存量用户的测试库；记录耗时与 down 后结果；验证：演练记录写入 `docs/runbook.md` 的 000009 段
- [x] 1.7 更新 `docs/database.md` 的 ER 图、新表说明与 down 有损警告；验证：文档列名与迁移文件逐项一致

## 2. token 模型与 repository

- [x] 2.1 在 `models` 新增 `EmailVerificationToken` 与 `User.EmailVerifiedAt`；`email_verified_at` 标记 `json:"-"`；验证：模型序列化测试断言不出现该字段
- [x] 2.2 新增 `repository/verification.go`：`CreateToken`（事务内先失效旧 token 再插入）、`ConsumeToken`（一条 CTE 同时消费 token、标记用户已验证并返回 user_id）、`FindLatestTokenByUser`（冷却判断）；事务边界在 repository 内，service 不再包事务；验证：repository 测试覆盖每个方法
- [x] 2.3 token 过期判断放在 SQL 条件 `expires_at > now()`，不依赖应用时钟；验证：测试用过期行断言 `ConsumeToken` 返回 0 行
- [x] 2.4 并发测试：两个 goroutine 同时消费同一 token，断言最多一个成功、`email_verified_at` 只写一次；验证：`go test ./repository -run Verification -race` 通过
- [x] 2.5 约束测试：同一用户已有未使用 token 时插入第二条触发部分唯一索引；验证：测试断言冲突错误

## 3. worker 端验证 token 生成与发送

- [x] 3.1 `register_verify` 模板与 `event_type` 接入 mail-worker；正文验证链接由配置 `mail_verify_base_url` 拼接，不含密码；验证：`TestRenderRegisterVerify`、`TestRenderRegisterVerifyRejectsMissingURL` 断言完整链接前缀、必含字段与禁止字段
- [x] 3.2 渲染前生成 32 字节随机 token，存 SHA-256 哈希并失效旧 token；明文只传给模板；验证：`TestWorkerRegisterVerifyIssuesToken` 断言明文哈希后与库中值一致、哈希长度 64
- [x] 3.3 Message-ID 由 `delivery_id + token_hash` 派生，避免重试被收件端去重；验证：`TestMessageIDForVerifyChangesWithToken`、`TestWorkerRegisterVerifyRetryRenewsTokenAndMessageID`
- [x] 3.4 发送失败沿用 change 1 的 1m/5m/15m 重试；每次重试替换 token；验证：`TestWorkerRegisterVerifyRetryRenewsTokenAndMessageID`，旧 token 失效由 `TestVerificationCreateTokenInvalidatesOld` 覆盖
- [x] 3.5 日志断言：`register_verify` 处理日志不含明文 token、验证链接或完整邮箱；验证：`TestWorkerRegisterVerifyLogsDoNotLeakToken`
- [x] 3.6 更新 `docs/mail-flow.md` 的验证邮件段与重试链接轮换说明；验证：文档描述与 worker 行为一致

## 4. 注册事件切换与登录门禁

- [x] 4.1 注册改为登记 `register_verify:<user_id>`，删除 `register_welcome` 登记；注册响应 201/八字段/无 JWT 不变；验证：`TestRegisterRegistersVerifyDelivery`、`TestNotificationEventConstructors`
- [x] 4.2 登录查询补 `email_verified_at`；密码正确但为空时返回 403/`40301`；验证：`TestLoginRejectsUnverifiedEmail`、`TestLoginHandlerRejectsUnverifiedEmail`
- [x] 4.3 未验证登录不递增 `token_version`、不登记 `login_alert`；验证：`TestLoginRejectsUnverifiedEmail` 查库断言 `token_version` 不变、投递行数不变
- [x] 4.4 密码错误仍返回 401/`40100`，与不存在账号耗时等价；验证：`TestLoginFail`、`TestLoginHandlerIndistinguishableFailures` 保持通过
- [x] 4.5 已验证用户登录行为不变，仍登记 `login_alert`；验证：`TestLoginSuccess`、`TestLoginRegistersAlertDelivery` 通过
- [x] 4.6 辅助函数改造后，回归 `TestRegisterHandlerSuccess` 的八字段断言与登录 JWT claims 断言；验证：`TestRegisterHandlerSuccess` 零修改通过，`registerAndLogin` 相关断言保持不变

## 5. 邮箱验证接口

- [x] 5.1 路由注册 `GET /api/v1/auth/verify-email`，挂公开组与 IP 限流；验证：`TestVerifyEmailHandlerSuccess`
- [x] 5.2 handler/service：解析 token → `ConsumeToken` 单条 CTE 原子完成消费与标记；成功 200/`code=0`；验证：`TestVerifyEmailHandlerSuccess`、`TestVerifyEmailSuccess`
- [x] 5.3 失败统一 400/`40000`、message「验证链接无效或已过期」，覆盖缺失、乱码、过期、已用、不存在；验证：`TestVerifyEmailHandlerRejectsInvalidTokens`、`TestVerifyEmailRejectsInvalidTokens`
- [x] 5.4 响应与错误信息不回显 token；并发验证只成功一次；验证：`TestVerifyEmailHandlerSuccess`、`TestVerifyEmailConcurrentOnlyOneSucceeds`
- [x] 5.5 访问日志只记录 path；验证：`TestVerifyEmailHandlerLogsDoNotLeakToken`
- [x] 5.6 atomicity：单条 CTE 同时消费 token 与标记用户；失败 token 不产生部分写入；验证：`TestVerifyEmailRejectsInvalidTokens`（用户仍未验证、token 未消费）、`TestVerifyEmailSingleUse`

## 6. 重发验证邮件接口

- [x] 6.0 仓库能力：`CreateEvent`（只登记投递与 outbox，同事务）与 `NewRegisterVerifyResendEvent`（`event_id` 带随机 UUID）；验证：`TestUserRepositoryCreateEvent`、`TestNotificationEventConstructors/重发验证每次唯一`
- [x] 6.1 路由注册 `POST /api/v1/auth/resend-verification`，挂公开组与 IP 限流；验证：`TestResendVerificationHandlerSuccess`、`TestResendVerificationHandlerRequiresPOST`（GET 返回 405）
- [x] 6.2 凭据校验复用登录逻辑（含不存在账号的等价 bcrypt）；错误返回 401/`40100`；验证：`TestResendVerificationRejectsBadInput`、`TestResendVerificationHandlerRejectsBadInput`
- [x] 6.3 未验证且冷却外：登记 `register_verify:<user_id>:<UUID>`，返回 200/`code=0`；验证：`TestResendVerificationSuccess`、`TestResendVerificationHandlerSuccess`
- [x] 6.4 已验证账号：返回 200/`code=0`，不登记投递；验证：`TestResendVerificationVerifiedUserNoop`、`TestResendVerificationHandlerVerifiedUserNoop`
- [x] 6.5 60 秒冷却：读最近 token `created_at`，不足 60 秒返回 429/`42900` + `Retry-After`；验证：`TestResendVerificationCooldown`、`TestResendVerificationHandlerCooldown`、`TestResendVerificationConcurrentOnlyOneAllowed`
- [x] 6.6 重发使旧 token 失效；验证：`TestResendVerificationOldTokenInvalidAfterWorkerSend`（重发后模拟 worker 签发，旧失败新成功）

## 7. 错误码、配置与文档

- [x] 7.1 `docs/errors.md` 新增 `40301`（403，「邮箱未验证」）与验证/重发接口的错误映射；验证：总表与接口表覆盖 40000/40100/40301/42900/50000
- [x] 7.2 `docs/api.md` 新增两个接口的请求、响应、错误码与限流说明；验证：示例与 handler 测试一致
- [x] 7.3 `docs/environment.md` 与 `.env.example` 新增 `mail_verify_base_url`（dev 默认 `http://localhost:8080`，prod 必填）；确认无需新增 SMTP 变量；验证：变量名与 config 字段、模板测试一致
- [x] 7.4 `docs/architecture.md` 的并发表与安全风险加入验证 token 生命周期与门禁；验证：文档与 `design.md` 一致
- [x] 7.5 `docs/requirements.md`、`docs/roadmap.md`、`README.md` 更新 4.5b 状态与能力清单；验证：三处描述一致
- [x] 7.6 `docs/runbook.md` 增加 token 表清理建议（如 `DELETE FROM email_verification_tokens WHERE expires_at < now() - interval '7 days';`）、000009 回滚、全员未验证的应急处理；验证：命令可在本地测试库执行

## 8. 测试影响与集成验收

- [x] 8.1 更新 `registerAndLogin`、`registerAdmin` 与 smoke 辅助：注册后直连测试库置 `email_verified_at=now()`；验证：既有集成与 smoke 测试恢复通过
- [x] 8.2 新增真实链路辅助：注册 → 用 `mailertest.Fake` 捕获 `register_verify` 渲染结果并解析出验证链接 → 调用验证接口 → 登录成功；验证：端到端测试通过，断言链接 token 与库中哈希匹配
- [x] 8.3 集成：compose 起 Mailpit，注册后在 Mailpit 取验证链接并完成验证、登录；镜像不可达时沿用 4.5a 做法，用 `go install` 的 Mailpit 二进制在宿主机补验；验证：手工演练记录写入 `docs/mail-flow.md`
- [x] 8.4 故障：SMTP 停机时注册仍 201，验证信重试后可达；Kafka 停机不阻塞注册；验证：演练记录
- [x] 8.5 数据量：10 万 token 行下 `ConsumeToken` 走 `token_hash` 唯一索引、冷却查询走 `user_id` 索引；验证：`EXPLAIN (ANALYZE, BUFFERS)` 记录
- [x] 8.6 安全：日志无 token、响应无 token/哈希、重发不泄露账号、40301 不泄露密码对错之外的信息；验证：日志抽查与测试断言
- [x] 8.7 运行 `make check-matrix`、`make check-tests`、`make check-report TEST_LOG=<log>`；验证：三条命令全部通过
- [x] 8.8 `openspec validate add-email-verification --strict` 通过，MODIFIED 场景与 change 1 归档后的主 spec 对齐；验证：命令输出 valid
- [x] 8.9 修复 GORM `Raw().Scan` 绕过参数过滤导致的 SQL 日志泄漏：`db/db.go` 的 `ctxLogger.Trace` 统一过 `redactSQL`，邮箱脱敏为 `a***@example.com`、bcrypt 保留 `$2a$10$` 前缀；回灌 `TestWithSlogLoggerRedactsEmailInRawSQL`、`TestWithSlogLoggerRedactsBcryptHash`，记录见 `docs/bugs.md` 2026-12-13 条目；验证：两个测试通过、`make check-report` 一致

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 3.1–3.2、4.1、4.5、5.1–5.2、6.3、6.6、8.2–8.3 |
| 反例 | 覆盖 | 任务 2.3、4.2、4.4、5.3、5.6、6.2、6.4–6.5 |
| 并发 | 覆盖 | 任务 2.4、5.4、8.5 |
| 异常故障 | 覆盖 | 任务 3.4、8.4 |
| 生命周期 | 覆盖 | 任务 1.3–1.6、2.5、3.2–3.4、5.3、6.6 |
| 数据量 | 覆盖 | 任务 1.6、8.5 |
| 安全 | 覆盖 | 任务 2.1、3.5、5.4–5.5、6.2、8.6、8.9 |

## Workflow follow-up

- 实现完成并通过评审后，按 `openspec-archive-change` 归档，同步主 specs；change 1 必须先归档。
- 归档后运行 `openspec validate --specs`，并更新 `docs/test-report.md` 的最终统计。
