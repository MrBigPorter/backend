# 博客后端测试报告（2026-12-14 至 2026-12-15 全量运行）

本报告只记录下面这一次全量自动化运行，所有结果都来自本次执行留下的日志；复现命令见第 7 节。迭代 6a 的手工冒烟与新增用例见第 18 节，迭代 6b 指标用例见第 20 节，迭代 6c 发布升级/回滚演练见第 21 节，迭代 6d worker/消息链路可观测实现与演练见第 22 节及 `docs/drills/2026-12-15-worker-observability.md`；迭代 7 第 0–5 项（限流器上限与竞态测试、详情并发聚合、缓存击穿与回填一致性、进程内有界异步事件队列、文章点赞分片计数、压测基线）新增验收用例见第 23 节。

## 1. 运行信息

| 项 | 值 |
|---|---|
| 运行时间 | 2026-12-15 23:36 至 23:40（本机日志时间） |
| 代码基线 | `043f53d` + 本次工作区改动（迭代 7 验收 + CI 修复：Go 1.27.5、`golang.org/x/net v0.64.0`、lint 修复、测试稳定性修复；迁移版本 11） |
| 操作系统 | macOS 26.7.2（arm64） |
| Go | 1.27.5 |
| 数据库 | PostgreSQL 18.7，隔离临时容器宿主端口 55443（仅本次验证用，不触碰共享库） |
| 测试库 | `blog_test`，迁移版本 11；不使用开发库 `blog` |
| 全量命令 | `TEST_DATABASE_URL='postgres://blog:blog@localhost:55443/blog_test?sslmode=disable' DATABASE_URL='postgres://blog:blog@localhost:55443/blog_test?sslmode=disable' make test TEST_FLAGS=-v`（等价于 `go test -race -count=1 -v ./...`） |
| 冒烟命令 | 手工 curl（开发配置，见 §18.2）；发布升级/回滚演练见 `docs/drills/2026-12-14-release-upgrade-rollback.md`；6d worker 观测演练见 `docs/drills/2026-12-15-worker-observability.md`；自动化 smoke 见 §4.13 |
| 全量日志 | `/tmp/hw4-ci-fix.log`（不提交） |
| 冒烟日志 | `/tmp/h4-6a-smoke.log` 与 `/tmp/h4-6a-app.log`（历史 6a 手工冒烟，不提交）；6c/6d 演练输出摘要见各自演练记录 |

第 2–4 节只使用全量与冒烟日志作为执行证据。没有日志支撑的手工操作不写成 PASS。第 8 节的补充实测另有日志，逐项列在对应小节。

## 2. 结果总览

下面的统计块由 `./scripts/test-report-stats.sh /tmp/hw4-ci-fix.log` 生成；`make check-report TEST_LOG=<log>` 会逐字核对，不要手工改数字。

<!-- stats:begin -->
| 口径 | 数量 |
|---|---:|
| 顶层测试 | 859 |
| 子测试 | 998 |
| 合计 RUN | 1857 |
| PASS | 1838 |
| FAIL | 0 |
| SKIP | 0 |

| 包 | 顶层用例 | 结果 |
|---|---:|---|
| `blog` | 2 | ok |
| `blog/cmd/mail-worker` | 21 | ok |
| `blog/cmd/migrate` | 2 | ok |
| `blog/cmd/outbox-relay` | 10 | ok |
| `blog/cmd/transcode-worker` | 18 | ok |
| `blog/config` | 30 | ok |
| `blog/db` | 11 | ok |
| `blog/docs/swagger` | 0 | no test files |
| `blog/handlers` | 161 | ok |
| `blog/internal/app` | 34 | ok |
| `blog/internal/metrics` | 10 | ok |
| `blog/internal/workerobs` | 24 | ok |
| `blog/middleware` | 50 | ok |
| `blog/migrations` | 15 | ok |
| `blog/models` | 9 | ok |
| `blog/pkg/bloom` | 4 | ok |
| `blog/pkg/cache` | 3 | ok |
| `blog/pkg/counter` | 9 | ok |
| `blog/pkg/eventqueue` | 14 | ok |
| `blog/pkg/kafka` | 4 | ok |
| `blog/pkg/kafka/kafkatest` | 4 | ok |
| `blog/pkg/logger` | 10 | ok |
| `blog/pkg/logqueue` | 5 | ok |
| `blog/pkg/mailer` | 22 | ok |
| `blog/pkg/mailer/mailertest` | 4 | ok |
| `blog/pkg/pagination` | 3 | ok |
| `blog/pkg/requestid` | 3 | ok |
| `blog/pkg/response` | 5 | ok |
| `blog/pkg/storage` | 7 | ok |
| `blog/pkg/token` | 5 | ok |
| `blog/repository` | 121 | ok |
| `blog/router` | 18 | ok |
| `blog/service` | 221 | ok |
| `blog/smoke` | 0 | no test files |
<!-- stats:end -->

说明：

- 本次全量 0 失败：859 个顶层用例 + 998 个子测试，共 1857 次 RUN；日志中 `--- FAIL` 为 0，34 个包均无失败（32 个有测试的包 `ok`，`blog/smoke` 与 `blog/docs/swagger` 按约定无测试文件）。
- 统计块的 PASS 是 1838，比 RUN 少 19：这 19 条是三级嵌套子测试（如 `TestUpdateNicknameService/非法昵称.../空字符串`），`go test` 的 PASS 行缩进 8 个空格，`scripts/test-report-stats.sh` 的 PASS 正则只匹配顶层与一级子测试；这不影响结果判定，以 0 FAIL、0 SKIP 与包级 `ok` 为准。
- `blog/smoke` 只在 `smoke` 构建标签下编译，不参与全量。
- 6a 新增的 20 个顶层用例见 §18；6b-1 新增的 19 个指标用例（配置、指标注册、中间件、`/metrics` 生命周期）见 §20；6c 不新增 Go 测试，只做一次性隔离环境的发布升级/回滚演练，见 §21 与演练记录；6d 新增的 36 个顶层用例（共享指标 server、`internal/workerobs`、三个 worker 观测/日志/脱敏）见 §22；迭代 7 新增的 69 个顶层用例（限流器上限/并发、迁移 000011、点赞分片计数与接口、详情并发聚合、缓存 epoch 与回填一致性、有界事件队列、压测基线、评论审核审计事件）见 §23，全部在全量日志中 PASS。
- 本轮所有参与 `./...` 的包都有测试文件；`blog/smoke` 只在 `smoke` 构建标签下编译，`blog/docs/swagger` 是 swag 生成物，二者由 `check-package-tests.sh` 豁免；Swagger 生成物由 `router/swagger_test.go` 间接覆盖。

## 3. 失败项

本次全量运行 0 失败，无失败原文可记录。

修复前的失败基线 `TestFileRepositoryDeleteIfUnused/rejected_不可删` 属于 3.7，已于同日修复并针对性复测通过，命令与日志见 §9。

## 4. 按功能场景的用例

### 4.1 阅读约定

- 用例 ID 格式 `TC-<域>-<三位序号>`。
- 默认前置条件：`blog_test` 已迁移到版本 11；纯单元测试不依赖数据库。
- “输入/步骤”只写额外命令；没有写命令的行表示“包含在全量运行中”，测试函数名就是自动化入口。
- 每个顶层测试至少在本节出现一次，且只在用例清单中出现一次。
- 失败用例保留实际值；其余写 PASS。

### 4.2 注册与登录

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-REG-001 | 注册成功 | 用户名、邮箱未被占用 | `POST /api/v1/register`，合法字段 | 201；用户落库；响应不含密码 | `TestRegisterSuccess`、`TestRegisterHandlerSuccess` | PASS | PASS |
| TC-REG-002 | 重复用户名或邮箱 | 已存在同名用户/同邮箱 | 相同 username、相同 email 各注册一次 | 409；不新增第二行 | `TestRegisterDuplicateUsername`、`TestRegisterDuplicateEmail`、`TestRegisterHandlerDuplicate` | PASS | PASS |
| TC-REG-003 | 大小写与首尾空白归一化 | 已存在 `Alice` | 用 `alice`、` Alice ` 注册 | 视为重复，返回冲突 | `TestRegisterCaseInsensitive`、`TestRegisterTrimmedVariant` | PASS | PASS |
| TC-REG-004 | 注册输入校验 | 无 | 短/长用户名、中文、空格、尖括号、错误邮箱、5/73 字节密码 | 400 或 `ErrInvalidInput`；不落库 | `TestRegisterInvalidInput`、`TestValidateRegisterInput`、`TestRegisterHandlerBadRequest` | PASS | PASS |
| TC-REG-005 | 并发注册同一用户名 | 空表 | 多个 goroutine 同时注册 | 只有 1 个成功，其余冲突；无 500 | `TestRegisterConcurrent` | PASS | PASS |
| TC-REG-006 | 唯一约束错误映射 | 注入 PG 23505 | 用户名冲突、邮箱冲突、未知约束、非 23505 | 前两者映射为重复；其余原样/不误判 | `TestMapUniqueViolation` | PASS | PASS |
| TC-REG-007 | 注册查询错误 | 仓储返回错误 | 调用注册 | 错误上抛，handler 返回 500 信封 | `TestRegisterQueryError`、`TestRegisterHandlerInternalError` | PASS | PASS |
| TC-LOGIN-001 | username/邮箱登录成功 | 用户已注册 | 正确账号密码；含大小写与空白变体 | 200；返回 token；`Cache-Control: no-store` | `TestLoginSuccess`、`TestLoginSuccessVariants`、`TestLoginHandlerSuccess` | PASS | PASS |
| TC-LOGIN-002 | 登录失败不可区分 | 用户存在/不存在 | 错密码、不存在账号、邮箱变体 | 统一 401/同一错误码；不泄露账号是否存在 | `TestLoginFail`、`TestLoginHandlerIndistinguishableFailures` | PASS | PASS |
| TC-LOGIN-003 | 登录输入校验 | 无 | 空账号、空密码、超 72 字节密码、非法 JSON | 400 或 `ErrInvalidInput` | `TestLoginInvalidInput`、`TestLoginHandlerBadRequest` | PASS | PASS |
| TC-LOGIN-004 | 72 字节密码边界 | 密码恰为 72 字节 | 登录 | 允许登录，不因 bcrypt 上限报错 | `TestLoginPassword72` | PASS | PASS |
| TC-LOGIN-005 | 登录使旧 token 失效 | 已有旧 token | 连续登录两次 | `token_version` 自增；旧 token 版本过旧 | `TestLoginVersionIncrement` | PASS | PASS |
| TC-LOGIN-006 | 登录数据库错误 | 仓储返回错误 | 调用登录 | 错误上抛；handler 返回 500 | `TestLoginDatabaseError`、`TestLoginHandlerInternalError` | PASS | PASS |
| TC-TOKEN-001 | token 签发与解析 | 固定密钥 | Sign 后 Parse | 往返得到同一 user_id/版本，未过期 | `TestSignParseRoundTrip` | PASS | PASS |
| TC-TOKEN-002 | 非法 token 拒绝 | 固定密钥 | 错误密钥、篡改、过期、issuer 不符、缺 exp/iat、user_id=0、`alg=none`、非法格式 | 全部返回解析错误 | `TestParseRejectsInvalid` | PASS | PASS |
| TC-USER-001 | 敏感字段不外泄 | 用户表含密码哈希 | JSON 序列化、公开列查询、文章/评论作者 Preload、公开响应 | 响应与查询都不含 `password` 等敏感列 | `TestUserJSONOmitsSensitiveFields`、`TestUserPublicTableName`、`TestDisplayModelsOnlyExposePublicAuthor`、`TestUserQueryOnlySelectsPublicColumns` | PASS | PASS |
| TC-USER-002 | 按账号查询用户 | 用户已存在 | username、email、不存在、SQL 注入串、取消 context | 命中返回用户；不存在返回未找到；注入不生效 | `TestUserRepositoryFindByAccount`、`TestUserRepositoryFindByUsernameOrEmail` | PASS | PASS |
| TC-USER-003 | 创建用户 | 空表 | 合法用户、唯一冲突、取消 context | 成功回填 ID；冲突原样返回；取消上抛 | `TestUserRepositoryCreate` | PASS | PASS |
| TC-USER-004 | token_version 自增 | 用户已存在 | 连续自增；并发自增 | 每次 +1；并发无丢失；用户不存在返回未找到 | `TestUserRepositoryIncrementTokenVersion`、`TestUserRepositoryIncrementTokenVersionConcurrent` | PASS | PASS |
| TC-USER-005 | 用户库不可用 | 关闭连接池 | 查询/创建/自增 | 返回数据库错误，不 panic | `TestUserRepositoryDatabaseUnavailable` | PASS | PASS |

### 4.3 鉴权、请求治理与日志

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-MW-001 | 分页信封序列化 | 空结果 | 构造 PageResponse 并转 JSON | `items` 为 `[]` 而不是 `null`；字段名正确 | `TestNewPageResponseJSON` | PASS | PASS |
| TC-MW-002 | 超时错误映射 | 请求 context 超时/取消 | 调用统一错误响应 | `DeadlineExceeded` 映射 504；普通错误保持 500 | `TestRespondInternalMapsDeadlineFromRequestContext`、`TestRespondInternalMapsDeadlineExceeded` | PASS | PASS |
| TC-MW-003 | 公开读忽略坏 token | 公开路由带坏 `Authorization` | 请求公开列表/详情 | 正常 200，不因坏 token 401 | `TestPublicReadIgnoresBadToken` | PASS | PASS |
| TC-MW-004 | 评论创建忽略伪造字段 | 请求体带 `user_id` 等字段 | 创建评论 | 只使用鉴权用户，忽略客户端伪造字段 | `TestCreateCommentIgnoresForgedFields` | PASS | PASS |
| TC-MW-005 | 旧 token 访问写接口 | token 版本已过期 | 创建评论/文章 | 401，不写库 | `TestCommentHandlerOldToken` | PASS | PASS |
| TC-MW-006 | handler 内部错误统一信封 | 仓储返回错误 | 评论列表、评论创建、文章写入 | 500 统一 JSON，不泄漏内部错误 | `TestCommentHandlerInternalError`、`TestListCommentsHandlerInternalError`、`TestPostWriteInternalError` | PASS | PASS |
| TC-MW-007 | 访问日志级别 | 请求返回 200/404/500 | 经过访问日志中间件 | 200→Info，404→Warn，500→Error | `TestAccessLogLevels` | PASS | PASS |
| TC-MW-008 | 访问日志异步入队 | 队列有空位 | 请求完成 | 日志异步入队，不阻塞响应 | `TestAccessLogAsyncEnqueued` | PASS | PASS |
| TC-MW-009 | 队列满时丢弃低级别日志 | 队列容量已满 | 普通请求完成 | 丢弃并计数，不阻塞 | `TestAccessLogDroppedWhenQueueFull` | PASS | PASS |
| TC-MW-010 | 队列满时 5xx 同步写 | 队列容量已满 | 请求返回 5xx | 服务端错误日志同步写出，不丢 | `TestAccessLogServerErrorSyncWhenQueueFull` | PASS | PASS |
| TC-MW-011 | 访问日志复用请求 logger | 请求 context 带 logger | 写访问日志 | 使用同一 logger 实例 | `TestAccessLogHandlerUsesSameLogger` | PASS | PASS |
| TC-MW-012 | 鉴权通过 | 有效 token，用户存在且版本一致 | 访问受保护路由 | 放行，context 注入用户 | `TestRequireAuthPass` | PASS | PASS |
| TC-MW-013 | 鉴权拒绝 | 缺头、非 Bearer、空 token、篡改、错密钥、过期、版本旧、用户删除 | 访问受保护路由 | 全部 401；不进入业务 handler | `TestRequireAuthRejects` | PASS | PASS |
| TC-MW-014 | 鉴权 SQL 日志带 request_id | 有效 token | 查询用户 | SQL 日志携带同一 request_id | `TestRequireAuthSQLLogCarriesRequestID` | PASS | PASS |
| TC-MW-015 | 鉴权延迟 | 有效 token | 基准/多次请求 | 单次开销在既定阈值内 | `TestRequireAuthLatency` | PASS | PASS |
| TC-MW-016 | 鉴权数据库错误 | 关闭连接池 | 访问受保护路由 | 500，不误判为 401 | `TestRequireAuthDatabaseError` | PASS | PASS |
| TC-MW-017 | 请求体大小限制 | 1 MiB 上限 | 正常体、超限体、超限后恢复 | 正常放行；超限 413；后续请求仍正常 | `TestBodyLimit` | PASS | PASS |
| TC-MW-018 | 限流器空闲回收与并发 | 多 key、并发 Allow | 并发调用并等待回收 | 无数据竞争；空闲桶被清理 | `TestRateLimiterCleanupRemovesIdle`、`TestRateLimiterConcurrentAllow` | PASS | PASS |
| TC-MW-019 | 按用户维度限流 | 上传组使用 `user:<id>` | 不同用户、不同 IP、同一用户跨 IP | 用户间独立；同一用户跨 IP 共享；不影响 IP 限流器 | `TestRateLimiterMiddlewareWithKeyUsersIndependent`、`TestRateLimiterMiddlewareWithKeySharedAcrossIPs`、`TestRateLimiterMiddlewareWithKeyDoesNotAffectIPLimiter`、`TestRateLimiterMiddlewareWithKeyExactMatch` | PASS | PASS |
| TC-MW-020 | 令牌桶限流行为 | 固定 RPS/桶容量 | 突发+1、不同 IP、重复 Close、并发突发、等待后恢复 | 超限 429；IP 独立；Close 幂等；恢复后放行 | `TestRateLimiterBurstPlusOne`、`TestRateLimiterDifferentIPsIndependent`、`TestRateLimiterCloseTwice`、`TestRateLimiterBurstPlusManyConcurrent`、`TestRateLimiterRecoversAfterRetryAfter` | PASS | PASS |
| TC-MW-021 | panic 恢复 | handler panic | 经过 Recovery 中间件 | 500 统一 JSON；已写响应不重复写；后续 handler 不执行 | `TestRecoveryReturnsUnifiedJSON`、`TestRecoveryAfterResponseWritten`、`TestRecoveryAbortsFollowingHandlers` | PASS | PASS |
| TC-MW-022 | Request ID 生成与校验 | 无/合法/非法/重复请求头 | 请求经过中间件 | 合法沿用；缺失生成；非法替换；重复取一个 | `TestRequestIDUsesValidHeader`、`TestRequestIDGeneratesWhenMissing`、`TestRequestIDReplacesInvalid`、`TestRequestIDReplacesDuplicateHeaders` | PASS | PASS |
| TC-MW-023 | 请求超时中间件 | 慢/快 handler | 超过预算、先写响应、504 已写 | 慢请求 504；快请求不受影响；先写保留；不重复写 | `TestTimeoutSlowHandlerReturns504`、`TestTimeoutFastHandlerUnaffected`、`TestTimeoutKeepsHandlerFirstWrite`、`TestTimeoutHandlerWritten504NotDuplicated` | PASS | PASS |
| TC-MW-024 | 日志级别与格式解析 | 无 | 解析大小写、非法值、空值 | 合法值归一化；非法/空走默认或报错 | `TestParseFormat`、`TestParseLevel` | PASS | PASS |
| TC-MW-025 | 日志构造 | 无 | text/json、非法格式、级别过滤 | 输出格式正确；非法格式报错；低于级别不输出 | `TestNewText`、`TestNewJSON`、`TestNewInvalidFormat`、`TestNewLevelFilter` | PASS | PASS |
| TC-MW-026 | logger 上下文 | 无/有 logger | 存取、缺失回退、Discard | 往返一致；缺失回退默认；Discard 不 panic | `TestContextRoundTrip`、`TestFromContextFallback`、`TestFromContextIfPresent`、`TestDiscard` | PASS | PASS |
| TC-MW-027 | 日志队列投递与关闭 | 不同队列容量/消费者状态 | 全量投递、满队列、关闭排空、消费者卡住、并发入队 | 不丢已接收日志；满时丢弃；关闭有超时；并发安全 | `TestQueueDeliversAll`、`TestQueueDropsWhenFull`、`TestQueueCloseTimeoutDrains`、`TestQueueCloseTimeoutReturnsFalseWhenWorkerStuck`、`TestQueueConcurrentEnqueue` | PASS | PASS |
| TC-MW-028 | 统一响应写出 | 无 | 超时、业务 400、重复写、429、Retry-After 边界 | 状态码/错误码正确；第二次写被忽略；Retry-After 被夹取 | `TestTimeoutWrites504`、`TestBusinessBadRequestWrites40001`、`TestWriteSkipsSecondWrite`、`TestTooManyRequestsWrites429`、`TestTooManyRequestsClampsRetryAfter` | PASS | PASS |
| TC-MW-029 | 路由兜底与客户端 IP | 无 | 未知路由、错误方法、panic、伪造代理头 | 404/405/500 统一 JSON；忽略 `X-Forwarded-For`/`X-Real-IP` | `TestRouterNoRoute`、`TestRouterMethodNotAllowed`、`TestRouterPanicIsUnifiedJSON`、`TestRouterClientIPIgnoresForwardedHeaders` | PASS | PASS |
| TC-MW-030 | 路由限流范围 | 限流开/关 | 公开路由、受保护路由 | 只对公开路由限流；关闭后不限流 | `TestRouterRateLimitOnlyPublic`、`TestRouterRateLimitDisabled` | PASS | PASS |
| TC-MW-031 | 路由组超时预算 | 各组超时已配置 | 公开/受保护/上传/healthz 分别慢请求 | 公开 50ms、受保护 50ms、上传 300ms 超时；healthz 不受超时；上传组先鉴权 | `TestRouterGroupTimeouts` | PASS | PASS |
| TC-MW-032 | Request-ID 上下文存取 | gin.Context | 写入后读取、未写入读取、覆盖写入 | 往返一致；缺失返回空串不 panic；覆盖以最后一次为准 | `TestSetGinThenFromGin`、`TestFromGinWithoutMiddleware`、`TestSetGinOverwrites` | PASS | PASS |
| TC-MW-033 | 管理员角色鉴权 | 普通用户/管理员/无 token；角色变更 | 访问 `RequireAdmin` 路由 | 普通用户 403/`40300`；管理员放行；无 token 401；改库后下一个请求立即生效；单独使用时无身份来源也 403 | `TestRequireAdmin`、`TestRequireAdminWithoutRole` | PASS | PASS |
| TC-MW-034 | 用户资料路由挂载 | 无 token | 请求 `GET/PUT /users/me`、`PUT /users/me/password` | 三个路由挂在受保护组：未带 token 返回 401 而非 404（证明已注册） | `TestRouterUserRoutes` | PASS | PASS |

### 4.4 文章 CRUD 与生命周期

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-POST-001 | 创建文章成功 | 已登录 | `POST /api/v1/posts` | 201；返回文章；作者为当前用户 | `TestCreatePostHandler` | PASS | PASS |
| TC-POST-002 | 创建文章校验 | 已登录 | 非法 JSON、缺 title/content、空白、201 字符 title、未登录、旧 token | 400/401；不落库；错误码统一 | `TestCreatePostHandlerBadRequest`、`TestCreatePostHandlerStatus`、`TestCreatePostHandlerUnauthorized`、`TestCreatePostHandlerOldToken` | PASS | PASS |
| TC-POST-003 | 公开列表、详情与搜索 | 已有 published/draft | 分页、搜索、非法参数、空列表 | 只返回 published；十二字段（摘要十一字段）且无 content；分页信封正确；非法参数不查库 | `TestListPostHandler`、`TestGetPostHandler`、`TestPublicDetailNineFields`、`TestPublicListEnvelopeAndPaging`、`TestPublicListSearch`、`TestPublicListInvalidParamsWithoutDB` | PASS | PASS |
| TC-POST-004 | 更新文章 | 作者已登录 | `PUT /api/v1/posts/:id`，部分字段 | 200；只改传入字段；非作者 403/404 | `TestUpdatePostHandler` | PASS | PASS |
| TC-POST-005 | 删除文章 | 作者已登录 | `DELETE /api/v1/posts/:id` | 204/200；软删除；重复删除幂等 | `TestDeletePostHandler` | PASS | PASS |
| TC-POST-006 | 文章读写内部错误 | 仓储/鉴权库不可用 | 创建、更新、发布、作者列表/详情、创建评论 | 500 统一信封；不 panic；不误判为 401 | `TestPostHandlerReadInternalError`、`TestPostHandlerAuthDBUnavailable` | PASS | PASS |
| TC-POST-007 | 发布文章 handler | 作者草稿 | `POST /api/v1/posts/:id/publish`；无/坏 token；非法 id | 200 并转 published；重复发布幂等；未授权 401；非法 id 不查库 | `TestPublishPostHandlerSuccess`、`TestPublishPostHandlerVisibility`、`TestPublishPostHandlerAuth`、`TestPublishPostHandlerInvalidIDNoQuery` | PASS | PASS |
| TC-POST-008 | 作者列表与详情 | 作者有多篇草稿/已发布 | 作者列表、分页、非法参数、无/坏 token、作者详情 | 只返回本人文章；分页正确；未授权 401；他人文章 404 | `TestListMineHandler`、`TestListMineHandlerInvalidParams`、`TestListMineHandlerRequiresAuth`、`TestGetMineHandler`、`TestGetMineHandlerRequiresAuth` | PASS | PASS |
| TC-POST-009 | 作者路由鉴权与 ID 校验 | 无/坏 token；id 为 0/-1/abc/超大数 | 作者详情、更新、删除、发布、公开详情 | 未授权 401；非法 id 直接 400，不查库 | `TestPostHandlerInvalidIDNoQuery`、`TestAuthorRoutesRequireAuth`、`TestPublicPostRoutesIgnoreBadToken` | PASS | PASS |
| TC-POST-010 | 热门文章 | 已有不同浏览量文章 | 默认 limit、截断/上限、非法 limit、空表 | 按浏览量倒序；只返回 published；十一字段无 content；非法 limit 400 | `TestHotPostsHandler`、`TestHotPostsHandlerInvalidLimit`、`TestHotPostsHandlerEmpty` | PASS | PASS |
| TC-POST-011 | 仓储创建与读取 | 测试库 | 创建后查作者、标题含 SQL、查不存在、公开详情 | 作者正确；SQL 按文本处理；草稿/软删视为不存在 | `TestPostRepositoryCreateAndFindByID`、`TestPostRepositoryFindPublishedByID`、`TestPostRepositoryListPublished` | PASS | PASS |
| TC-POST-012 | 仓储公开分页与搜索 | 多篇 published/draft | 第一页、第二页、末页、越界、搜索命中/大小写/特殊字符/注入 | 只返回 published；total 与分页条件一致；特殊字符按字面量 | `TestPostRepositoryListPublishedPaged`、`TestPostRepositoryListPublishedSearch` | PASS | PASS |
| TC-POST-013 | 仓储作者查询 | 多作者、多状态 | 作者列表、作者详情、鉴权查询 | 只返回本人；他人/软删视为不存在；鉴权查询只取 id/user_id/status | `TestPostRepositoryListByAuthor`、`TestPostRepositoryFindByIDForAuthor`、`TestPostRepositoryFindForAuth` | PASS | PASS |
| TC-POST-014 | 仓储更新与并发更新 | 文章已存在 | 只改传入字段；两个请求并发更新不同字段 | 不丢更新；非作者更新不到 | `TestPostRepositoryUpdateFields`、`TestPostRepositoryConcurrentUpdate` | PASS | PASS |
| TC-POST-015 | 仓储发布与并发发布 | 草稿已存在 | 发布、重复发布、非作者、软删、并发发布 | 首次成功；重复幂等；并发只有一个生效；非法状态不发布 | `TestPostRepositoryPublish`、`TestPostRepositoryPublishConcurrent` | PASS | PASS |
| TC-POST-016 | 仓储删除 | 文章已存在 | 作者删除、非作者、删除后更新、重复删除 | 软删除；非作者删不掉；删除后更新失败；重复删除幂等 | `TestPostRepositoryDelete` | PASS | PASS |
| TC-POST-017 | 浏览量批量写回 | 多篇文章 | 三个 ID 各自增量、第二批累加、软删/不存在、空 map | 各自增加；累加不覆盖；软删不加；空 map 不发 SQL | `TestPostRepositoryBatchIncrementViewCount` | PASS | PASS |
| TC-POST-018 | 仓储取消与库不可用 | 取消 context / 关闭连接池 | 查询、创建、更新、删除 | 取消/断库返回错误，不 panic | `TestPostRepositoryContextCanceled`、`TestPostRepositoryDatabaseUnavailable` | PASS | PASS |
| TC-POST-019 | LIKE 转义 | 无 | 空串、普通文本、`%`、`_`、反斜杠、混合 | 特殊字符按字面量匹配，不扩大结果集 | `TestEscapeLikePattern` | PASS | PASS |
| TC-POST-020 | 仓储热门列表 | 不同浏览量、草稿、软删 | 默认排序、limit 截断、空表 | 按浏览量倒序；排除草稿/软删；空表返回空列表 | `TestPostRepositoryListHot`、`TestPostRepositoryListHotEmpty` | PASS | PASS |
| TC-POST-021 | 服务层创建文章 | 已登录 | 合法、非法标题/内容、状态缺省/显式/非法 | 合法落库；非法拒绝；状态只接受 draft/published | `TestCreatePost`、`TestCreatePostInvalid`、`TestCreatePostStatus` | PASS | PASS |
| TC-POST-022 | 服务层列表与作者列表 | 多篇文章 | 公开列表、作者列表、作者分页 | 公开只返回 published；作者只返回本人；分页正确 | `TestListPosts`、`TestListMine`、`TestListMinePaged` | PASS | PASS |
| TC-POST-023 | 服务层详情与作者详情 | 多状态文章 | 公开详情、作者详情、他人/不存在 | 公开只见 published；作者可见本人草稿；他人 404 | `TestGetMine`、`TestGetPost` | PASS | PASS |
| TC-POST-024 | 服务层更新 | 作者/非作者 | 部分更新、非法输入、并发更新、可见性 | 只改传入字段；非法拒绝；并发不丢更新；非作者按可见性 403/404 | `TestUpdatePostPartial`、`TestUpdatePostConcurrent`、`TestUpdatePostInvalid`、`TestUpdatePostForbidden`、`TestUpdatePostNotFound`、`TestUpdatePostVisibility` | PASS | PASS |
| TC-POST-025 | 服务层删除 | 作者/非作者 | 删除、可见性、并发删除 | 软删除；非作者 403/404；并发只删一次 | `TestDeletePost`、`TestDeletePostVisibility`、`TestDeletePostConcurrentDelete` | PASS | PASS |
| TC-POST-026 | 服务层错误路径 | 注入仓储错误 | 创建后重查失败/不存在、更新保存失败、删除失败、库不可用 | 错误上抛；不返回成功；不写半成品 | `TestCreatePostRequeryError`、`TestCreatePostRequeryNotFound`、`TestUpdatePostSaveError`、`TestDeletePostDeleteError`、`TestPostDatabaseError` | PASS | PASS |
| TC-POST-027 | 服务层发布 | 草稿/已发布/不存在/软删 | 发布、重复发布、并发发布、取消 context | 首次转为 published；重复幂等；并发只有一个生效 | `TestPublishPost`、`TestPublishPostConcurrent` | PASS | PASS |
| TC-POST-028 | 发布/删除交叉并发 | 同一草稿/文章 | 50 轮并发发布、删除、更新与删除 | 每轮状态自洽；不出现已删又发布；无数据竞争 | `TestConcurrentPublishSameDraft50Rounds`、`TestConcurrentDeleteSamePost50Rounds`、`TestPublishAndDeleteConcurrent50Rounds`、`TestUpdateAndDeleteConcurrent50Rounds` | PASS | PASS |
| TC-POST-029 | 布隆过滤器联动 | 过滤器已加载 | 缺失 ID、陈旧正例、发布、创建 published、创建 draft | 缺失 ID 直接 404；陈旧正例回源；发布/创建 published 加入；draft 不加入 | `TestGetFilterRejectsMissingID`、`TestGetFilterStalePositiveFallsThrough`、`TestPublishAddsToFilter`、`TestCreatePublishedAddsToFilter`、`TestDraftCreateDoesNotAddToFilter` | PASS | PASS |
| TC-POST-030 | 服务层分页与搜索 | 多篇 published/draft | 空表、第一页、末页、越界、搜索 trim/无结果/非法词 | 分页正确；搜索排除草稿；非法搜索词返回 `ErrInvalidInput` | `TestListPagedAndSearch` | PASS | PASS |
| TC-POST-031 | 分页与写入并发 | 同时分页和写入 | 并发请求 | 分页结果稳定；无数据竞争；total 不因写入错乱 | `TestConcurrentPaginationAndWrites` | PASS | PASS |
| TC-POST-032 | 浏览量计数与 flush | 计数器有 pending | 公开读计数、100 并发、未找到、无计数器、flush 各种路径 | 每次公开读 +1；不存在不计；flush 写回/失败重排/批量/跳过软删/取消重排 | `TestPublicGetCountsViewAndIncludesPending`、`TestPublicGetConcurrent100CountsExactly`、`TestPublicGetNotFoundDoesNotCount`、`TestPublicGetWithoutCounterDoesNotPanic`、`TestFlushViewsWritesPendingToDB`、`TestFlushViewsNoPending`、`TestFlushViewsFailureRequeuesBatch`、`TestFlushViewsBatchLimit`、`TestFlushAllViewsDrainsEverything`、`TestFlushViewsSkipsDeletedPosts`、`TestFlushViewsContextCanceledRequeues` | PASS | PASS |
| TC-POST-033 | Preload 只取公开列 | 文章/评论带作者 | 查询后检查 SQL | 只 SELECT 公开作者列，不含密码 | `TestPreloadUserSelectsPublicColumns` | PASS | PASS |
| TC-POST-034 | 搜索词校验 | 无 | 空串、空白、单字符、200/201 字符、NUL、非法 UTF-8 | 空/空白不过滤；200 可搜索；201/NUL/非法 UTF-8 拒绝 | `TestValidateSearchQuery` | PASS | PASS |
| TC-POST-035 | 管理员改删文章（仓储） | 文章属于他人/不存在/已软删 | 管理员更新/删除任意文章；重复删除 | 可改他人文章且作者不变；可删他人文章；重复删除与不存在返回 0 行；已删文章不能再更新 | `TestPostRepositoryAdminOps` | PASS | PASS |
| TC-POST-036 | 管理员改删文章（服务层） | 文章属于他人/草稿/已软删 | `Update/Delete(..., isAdmin=true, ...)`；普通用户对照 | 管理员可改删他人已发布与草稿；已软删/不存在仍 404；普通非作者已发布 403、草稿 404 | `TestPostUpdateDeleteAsAdmin`、`TestUpdatePostForbidden`、`TestUpdatePostVisibility`、`TestDeletePostVisibility` | PASS | PASS |
| TC-POST-037 | 文章 DTO 字段与作者资料 | 作者改过昵称并绑定头像 | 公开详情/列表、作者详情/列表、热门 | 详情恰好 12 字段（含 tags）、摘要恰好 11 字段；nickname/avatar_url 为新值；列表无 content；无 email/role/avatar_file_id/deleted_at/password | `TestPostDTOAuthorNicknameAndAvatar`、`TestCreatePostHandler`、`TestPublicListEnvelopeAndPaging`、`TestGetMineHandler`、`TestHotPostsHandler` | PASS | PASS |
| TC-POST-038 | 管理员写后缓存失效 | 公开详情已写缓存 | 管理员更新、再读、再写缓存、管理员删除 | 更新后公开详情读到新标题；删除后公开详情 404 | `TestAdminWriteInvalidatesCache` | PASS | PASS |
| TC-POST-039 | 权限伪造与并发管理员更新 | 普通用户/作者携带伪造字段；50 轮并发 | 请求体伪造 `user_id`/`role` 更新、删除；两路管理员并发更新不同字段 | 伪造字段被忽略、归属不变；伪造 role 仍 403；50 轮不丢字段、`-race` 无竞争 | `TestUpdatePostForgeFieldsIgnored`、`TestAdminUpdateConcurrent50Rounds` | PASS | PASS |
| TC-POST-040 | 迭代 4 权限矩阵 | 普通用户、管理员；他人已发布/草稿/不存在/已软删文章 | 普通用户改删他人文章；管理员改删他人草稿与已发布；响应字段检查 | 普通用户已发布 403/`40300`、草稿 404（不暴露存在性）；管理员改删成功且 `status`/`user_id` 不变；不存在与已软删 404；不泄露 email/role/password/avatar_file_id | `TestPostPermissionMatrix` | PASS | PASS |

### 4.5 评论

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-CMT-001 | 创建评论成功 | 已登录，文章 published | `POST /api/v1/posts/:id/comments` | 201；评论落库；作者为当前用户；九字段含昵称头像；未审核前公开列表不可见 | `TestCreateCommentHandler`、`TestCommentDTOAuthorProfile` | PASS | PASS |
| TC-CMT-002 | 创建评论失败路径 | 未登录/文章不存在 | 非法 id、缺 content、空白、超 1000 字、非法 JSON、空体、草稿/软删/不存在文章 | 统一 400/401/404；不落库 | `TestCreateCommentHandlerBadRequest`、`TestCreateCommentHandlerUnauthorized`、`TestCreateCommentHandlerPostNotFound` | PASS | PASS |
| TC-CMT-003 | 评论列表与分页 | 文章有 approved 评论 | 默认列表、分页、空列表 | 只返回 approved；分页信封正确；空列表 `items=[]` | `TestListCommentsHandler`、`TestListCommentsHandlerPaged`、`TestListCommentsEmptyHandler` | PASS | PASS |
| TC-CMT-004 | 评论列表参数与文章状态 | 文章草稿/软删/不存在 | page/size 非整数、越界、非法 id | 400；不查库；文章不可见返回 404 | `TestListCommentsHandlerBadRequest`、`TestListCommentsHandlerInvalidParams`、`TestListCommentsHandlerPostNotFound` | PASS | PASS |
| TC-CMT-005 | 删除评论 | 作者/非作者 | `DELETE /api/v1/comments/:id` | 作者软删除；非作者 404/403；重复删除幂等 | `TestDeleteCommentHandler` | PASS | PASS |
| TC-CMT-006 | 仓储创建、鉴权查询与列表 | 文章/评论已存在 | 创建后查作者、SQL 文本、不存在、作者鉴权查询、approved 列表 | 作者正确；SQL 不执行；列表只返回 approved 且 count 同条件 | `TestCommentRepositoryCreateAndFindByID`、`TestCommentRepositoryFindForAuth`、`TestCommentRepositoryListApprovedByPost` | PASS | PASS |
| TC-CMT-007 | 仓储删除、并发与故障 | 评论已存在 | 作者/非作者删除、并发删除、取消 context、断库 | 软删除；非作者删不掉；并发只删一次；错误上抛 | `TestCommentRepositoryDelete`、`TestCommentRepositoryConcurrentDelete`、`TestCommentRepositoryContextCanceled`、`TestCommentRepositoryDatabaseUnavailable` | PASS | PASS |
| TC-CMT-008 | 评论外键错误映射 | 注入 PG 外键错误 | post 外键、约束名含 post_id、user 外键、唯一约束、非 PG、包装错误 | 只把文章外键映射为文章不存在；其余不误判 | `TestMapCommentCreateError`、`TestMapCommentCreateErrorWithRealForeignKey`、`TestCreateCommentMapsForeignKeyRace` | PASS | PASS |
| TC-CMT-009 | 服务层创建评论 | published 文章 | 合法内容 | 落库并返回评论 | `TestCreateComment` | PASS | PASS |
| TC-CMT-010 | 评论内容校验 | 无 | 空串、空格、换行/制表符、1000/1001 字符 | 空白拒绝；1000 允许；超长拒绝 | `TestCreateCommentInvalidContent`、`TestCreateCommentLengthBoundary` | PASS | PASS |
| TC-CMT-011 | 评论文章不可见 | 文章草稿/软删/不存在 | 创建评论 | 返回文章不存在；不落库 | `TestCreateCommentPostNotFound` | PASS | PASS |
| TC-CMT-012 | 服务层评论列表 | 多评论 | 按文章列表、排序、相同创建时间、空、分页、文章不可见 | 只返回 approved；时间/id 排序稳定；空列表；分页正确；文章不可见 404 | `TestListCommentsByPost`、`TestListCommentsOrder`、`TestListCommentsSameCreatedAtOrder`、`TestListCommentsEmpty`、`TestListCommentsPaged`、`TestListCommentsPostNotFound` | PASS | PASS |
| TC-CMT-013 | 评论文章查询失败 | 注入文章查询错误 | 创建/列表评论 | 错误上抛，不写库 | `TestCommentPostQueryDatabaseError` | PASS | PASS |
| TC-CMT-014 | 服务层删除评论 | 作者/非作者 | 删除、并发删除 | 作者软删；非作者删不掉；并发只删一次 | `TestDeleteComment`、`TestDeleteCommentConcurrent` | PASS | PASS |
| TC-CMT-015 | 删除文章级联评论 | 文章有评论 | 删除文章 | 评论随之软删除，不再出现在列表 | `TestDeletePostCascadesComments` | PASS | PASS |
| TC-CMT-016 | 检查后文章状态变化 | 文章在检查后被软删/删除 | 创建评论 | 返回文章不存在；不落库 | `TestCreateCommentPostSoftDeletedAfterCheck`、`TestCreateCommentPostGoneBeforeInsert` | PASS | PASS |
| TC-CMT-017 | 评论审核队列（仓储） | pending/approved/rejected；文章或评论已删 | 按状态分页查询；pending→approved/rejected；重复审核 | 只返回指定状态，排除死文章与已删评论；按提交顺序；分页正确；空结果为空切片；重复审核 0 行 | `TestCommentRepositoryListByStatus`、`TestCommentRepositoryReview` | PASS | PASS |
| TC-CMT-018 | 待审核队列 handler 与鉴权 | pending/approved/rejected、软删评论、软删文章；user/admin/未登录 | `GET /api/v1/admin/comments/pending` 分页、空队列、非法 page | 只含 pending 且两级未删，按 `created_at,id` 升序；六字段信封 + 九字段项；空队列 `[]`；401/403/400 | `TestAdminCommentQueue`、`TestAdminCommentQueueEmpty`、`TestAdminCommentRoutesRequireAdmin` | PASS | PASS |
| TC-CMT-019 | 审核 handler 状态机 | 评论 pending/已终态/不存在/文章已删；user/admin | `PATCH /api/v1/admin/comments/:id/status`，approve/reject/重复/非法值 | 通过后公开可见、拒绝不可见；重复与终态互转 409；非法 id/status 400；不存在 404；user 403 先于 404 | `TestAdminCommentReview`、`TestAdminCommentRoutesRequireAdmin` | PASS | PASS |
| TC-CMT-020 | 审核并发与生命周期（服务层） | 同一 pending 评论；评论/文章先软删 | 20 goroutine × 50 轮并发审核；先删再审核；队列复查 | 每轮恰好 1 个成功、其余 `ErrCommentAlreadyReviewed`；落库只变一次；已删评论/文章审核 404 且队列排除；无 500、`-race` 通过 | `TestReviewCommentConcurrent`、`TestReviewCommentLifecycle`、`TestReviewComment` | PASS | PASS |
| TC-CMT-021 | 审核并发混合状态（服务层与 handler） | 同一 pending 评论；approve/reject 同时提交 | 20 goroutine × 50 轮混合审核（service 直调；handler 走真实路由） | 每轮恰好 1 个成功，其余 `ErrCommentAlreadyReviewed`；handler 每轮 1 个 200 + 19 个 409；落库终态等于赢家，反向再审仍 409 | `TestReviewCommentConcurrentMixed`、`TestAdminCommentReviewConcurrentMixed` | PASS | PASS |
| TC-CMT-022 | 普通用户访问已存在评论的审核接口 | 评论存在且为 pending | 普通用户 `PATCH /api/v1/admin/comments/{id}/status` | 403/`40300`，评论状态仍 pending（鉴权先于资源查询） | `TestAdminCommentRoutesForbiddenOnExistingComment` | PASS | PASS |

### 4.6 缓存、分页、布隆与计数

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-CACHE-001 | 布隆过滤器基本行为 | 已构建过滤器 | 已加入/未加入 ID、并发 Test、空过滤器 | 无假阴性；误判率在阈值内；并发安全；空过滤器不 panic | `TestBloomNoFalseNegative`、`TestBloomFalsePositiveRate`、`TestBloomConcurrent`、`TestBloomEmpty` | PASS | PASS |
| TC-CACHE-002 | 缓存接口与 key | 无 | Noop 读写、文章 key 生成 | 不 panic；key 含文章/列表维度且稳定 | `TestNoop`、`TestPostKeys` | PASS | PASS |
| TC-CACHE-003 | Redis 不可用降级 | Redis 未启动 | 连接/读写 | 返回错误并由上层降级，不 panic | `TestRedisUnavailable` | PASS | PASS |
| TC-CACHE-004 | 计数器基本增减 | 无 | Inc/Pending、并发 Inc | 计数准确；并发无丢失 | `TestCounterIncAndPending`、`TestCounterConcurrentInc` | PASS | PASS |
| TC-CACHE-005 | 批量取走与归还 | 有 pending | TakeBatch、limit 边界、非正 limit、Add 归还、非正 Add、并发取走 | 取走量正确；归还恢复；非正值不生效；并发不丢不重 | `TestCounterTakeBatch`、`TestCounterTakeBatchLimit`、`TestCounterTakeBatchNonPositiveLimit`、`TestCounterAddRestoresTakenBatch`、`TestCounterAddIgnoresNonPositive`、`TestCounterConcurrentTakeBatchNoLoss` | PASS | PASS |
| TC-CACHE-006 | 分页参数解析 | 无 | 空参数、合法、非整数、小数、溢出 | 空/非法走默认或拒绝；合法值生效 | `TestParse` | PASS | PASS |
| TC-CACHE-007 | 分页总数计算 | 不同总数/页大小 | 空、不足一页、刚好、多一条、第二页、越界、整十页 | `has_next` 与 `total` 正确；越界页为空 | `TestPageTotals` | PASS | PASS |
| TC-CACHE-008 | 分页参数归一化 | 无 | 0、负数、超上限 | 归一化到默认/上下界 | `TestNormalize` | PASS | PASS |
| TC-CACHE-009 | 缓存与更新并发 | 缓存预热 | 并发读与更新 | 无数据竞争；不返回半个对象 | `TestCacheConcurrentReadsAndUpdate` | PASS | PASS |
| TC-CACHE-010 | 缓存故障降级 | 缓存返回错误/坏 JSON/连接失败 | Get/Set/Del | 回源数据库；更新不因 Del 失败而失败；warn 不含正文 | `TestCacheErrorNotFoundStillNotFound`、`TestCacheDelErrorDoesNotFailUpdate`、`TestCacheDownDegradesToDatabase`、`TestCacheWarnHasNoContent`、`TestCacheErrorDegradesToDatabase`、`TestCacheCorruptJSONFallsBackToDatabase` | PASS | PASS |
| TC-CACHE-011 | 缓存失效与 TTL | 缓存已写入 | 更新/删除/发布、负缓存、详情 TTL、双 key 失效、创建 | 更新/删除/发布后旧值不可见；负缓存和详情会过期；创建不碰缓存 | `TestCacheStaleAfterUpdate`、`TestCacheMissKeyBlocksPublish`、`TestNegativeCacheExpires`、`TestDetailCacheExpires`、`TestInvalidationDeletesBothKeys`、`TestCreateDoesNotTouchCache`、`TestDetailTTLRange`、`TestWithCacheTTL` | PASS | PASS |
| TC-CACHE-012 | 穿透与布隆联动 | 缓存空、布隆已加载 | 顺序穿透、1000 个不同 ID、同 ID 并发、带布隆的不同 ID | 同 ID 并发只回源一次；布隆拦截已知不存在；不同 ID 仍穿透 | `TestCachePenetration`、`TestCachePenetrationManyDistinctIDs`、`TestCachePenetrationManyDistinctIDsWithFilter`、`TestCachePenetrationConcurrentSameID`、`TestPostCacheMissThenHit`、`TestGetMineBypassesCache`、`TestCacheHitDeletedPostReturnsNotFound` | PASS | PASS |
| TC-CACHE-013 | 缓存元数据实时补齐 | 详情已写缓存；作者改昵称/头像 | 命中缓存后用 `posts JOIN users` 取 `view_count` 与作者资料；改资料后再读 | 命中仍是 1 次 DB 查询；改昵称/头像后详情、列表、热门、评论立即新值，无需删缓存；草稿/软删/不存在返回 `ErrNotFound` | `TestPostRepositoryFindPublishedMeta`、`TestProfileUpdateVisibleInPostReads` | PASS | PASS |

### 4.7 健康检查、启动装配与优雅关闭

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-HEALTH-001 | 健康检查 | 数据库正常/关闭 | `GET /healthz`，带/不带 Authorization | 正常 200；库关闭 503；不要求鉴权 | `TestHealthHandlerOK`、`TestHealthHandlerDatabaseDown`、`TestHealthHandlerIgnoresAuthorization` | PASS | PASS |
| TC-HEALTH-002 | 启动配置与 logger | 配置缺失/非法 | 调用 `Run`、构造 logger | 配置错误返回；非法 logger 设置被拒绝 | `TestRunReturnsConfigError`、`TestNewLoggerRejectsBadSettings` | PASS | PASS |
| TC-HEALTH-003 | 缓存装配降级 | 无 Redis 地址/Ping 失败 | 构建依赖 | 缓存关闭并降级；不影响启动 | `TestBuildCacheDisabledWithoutAddr`、`TestBuildCacheDisabledWhenPingFails` | PASS | PASS |
| TC-HEALTH-004 | 缓存关闭 | 缓存已构建/关闭报错 | `Deps.Close` | 关闭缓存；关闭错误被记录；重复关闭不 panic | `TestDepsCloseClosesCache`、`TestDepsCloseLogsCacheError`、`TestDepsCloseTwiceNoPanic` | PASS | PASS |
| TC-HEALTH-005 | 限流装配 | 限流开/关 | 构建依赖 | 开启时挂中间件；关闭时不挂 | `TestBuildRateLimitEnabled`、`TestBuildRateLimitDisabled` | PASS | PASS |
| TC-HEALTH-006 | 依赖装配与退出 | 完整配置/缺表 | 构建依赖、关闭、检查后台 goroutine | 依赖齐全；关闭后后台 goroutine 停止；缺表启动失败 | `TestBuildWiresDependencies`、`TestDepsCloseStopsBackgroundGoroutines`、`TestBuildFailsWhenSchemaMissing` | PASS | PASS |
| TC-HEALTH-007 | schema 检查 | 表/列齐全或缺失 | 检查 users/posts/files/video_transcodes/outbox、posts.status/view_count/deleted_at | 齐全通过；缺任一表/列报错并指出名称 | `TestCheckSchemaOK`、`TestCheckSchemaMissingTables`、`TestCheckSchemaMissingUploadTables`、`TestCheckSchemaMissingPostColumn` | PASS | PASS |
| TC-HEALTH-008 | janitor 与日志丢弃上报 | 有 janitor/无 janitor、有/无日志队列 | 启动 janitor、收到 SIGTERM、上报丢弃数 | 信号后停止；nil 立即返回；丢弃数正确上报，nil 队列不 panic | `TestRunFileJanitorStopsOnSignal`、`TestRunFileJanitorNilReturnsImmediately`、`TestReportDroppedLogs`、`TestReportDroppedLogsNilQueue` | PASS | PASS |
| TC-HEALTH-009 | HTTP 服务生命周期 | 端口可用/不可用、有在途请求 | 启动、关闭、监听失败、在途请求 | 超时保留；SIGTERM 优雅关闭；等待在途请求；`ErrServerClosed` 视为正常；监听错误返回 | `TestNewServerPreservesTimeouts`、`TestServeGracefulShutdown`、`TestServeWaitsForInFlightRequest`、`TestServeErrServerClosedIsNormal`、`TestServeReturnsListenerError` | PASS | PASS |
| TC-HEALTH-010 | 入口启动失败退出码 | 配置环境名不存在 | 子进程执行 `run()` | 打印「启动失败」并以退出码 1 结束 | `TestRunExitsOneOnStartupFailure` | PASS | PASS |
| TC-HEALTH-011 | 在途资料写请求的优雅关闭 | 独立 schema；`users` 行被 `FOR UPDATE` 锁住；并发三个资料写请求 | 子进程跑真实 `run()`，SIGTERM 后释放锁 | 三个在途改密/改昵称/绑头像请求全部 200；进程退出码 0；日志有退出信号；无 panic；goroutine 差值 ≤3 | `TestRunGracefulShutdownWithInFlightProfileWrites` | PASS | PASS |

### 4.8 配置、数据库与迁移

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-INFRA-001 | 配置整体校验 | 无/合法/非法配置 | 合法 dev/test/prod、非法环境、端口 0/超界、空 DSN、prod 默认密钥、连接池/超时/批量/队列/TTL/限流边界 | 合法配置通过；每类非法值都报对应错误；prod 不允许默认密钥 | `TestLoadValidation` | PASS | PASS |
| TC-INFRA-002 | 配置文件缺失 | 文件不存在 | 加载配置 | 返回明确错误，不 panic | `TestLoadMissingConfigFile` | PASS | PASS |
| TC-INFRA-003 | 连接池配置 | 默认值/环境变量 | 加载配置 | 默认值正确；环境变量覆盖生效 | `TestLoadPoolDefaults`、`TestLoadPoolEnvOverride` | PASS | PASS |
| TC-INFRA-004 | 后台任务配置 | 默认值/环境变量 | 加载配置 | 浏览量 flush 等默认值正确；覆盖生效 | `TestLoadTaskDefaults`、`TestLoadTaskEnvOverride` | PASS | PASS |
| TC-INFRA-005 | 缓存配置 | 默认值/环境变量 | 加载配置 | 默认地址/TTL 正确；覆盖生效 | `TestLoadCacheDefaults`、`TestLoadCacheEnvOverride` | PASS | PASS |
| TC-INFRA-006 | 限流配置 | 默认值/环境变量 | 加载配置 | RPS/桶容量/空闲回收默认值正确；覆盖生效 | `TestLoadRateLimitDefaults`、`TestLoadRateLimitEnvOverride` | PASS | PASS |
| TC-INFRA-007 | 上传配置 | 默认值/环境变量/非法组合 | 加载配置；TTL、大小上限、配额、限流、公开桶域名非法 | 默认值与覆盖正确；一次报告全部错误；非法组合拒绝 | `TestLoadUploadDefaults`、`TestLoadUploadEnvOverride`、`TestLoadUploadValidation`、`TestLoadUploadReportsAllErrors` | PASS | PASS |
| TC-INFRA-008 | 转码配置 | 默认值/环境变量/非法组合 | 加载配置；worker 数、重试、超时、宽限、时长、高度、线程、路径、group、退避、stale lock | 默认值与覆盖正确；越界/交叉校验拒绝 | `TestLoadTranscodeDefaults`、`TestLoadTranscodeEnvOverride`、`TestLoadTranscodeValidation` | PASS | PASS |
| TC-INFRA-009 | SQL 日志 | 慢查询/错误/参数化 SQL | 执行查询 | 参数化 SQL 不拼接明文；慢查询和错误带耗时/错误；不泄漏敏感值 | `TestWithSlogLoggerParameterizedSQL`、`TestWithSlogLoggerSlowQuery`、`TestWithSlogLoggerError` | PASS | PASS |
| TC-INFRA-010 | SQL logger 绑定 | 有/无请求 logger | 执行查询 | 有则复用请求 logger；无则回退默认 logger | `TestSQLLogUsesRequestLogger`、`TestSQLLogFallsBackWithoutRequestLogger` | PASS | PASS |
| TC-INFRA-011 | 查询取消与连接池 | 取消/超时/并发查询 | 取消 context；设置上限；并发查询；读取池统计 | 取消/超时映射正确；池上限生效；并发排队不超限；统计可读 | `TestQueryCanceledByContext`、`TestWithPoolSetsLimit`、`TestWithPoolStatsTrace`、`TestWithPoolQueuesConcurrentQueries` | PASS | PASS |
| TC-INFRA-012 | 迁移升降级 | 空库/已有数据 | up→down→up、000004 回填、status CHECK、000005 down | 升降级可重复；回填正确；非法 status 被拒绝；000004 down 有损、000005 down 保留数据 | `TestMigrationUpDownUp`、`TestMigration000004Backfill`、`TestPostsStatusCheck`、`TestMigration000004DownIsLossy`、`TestMigration000005DownKeepsData` | PASS | PASS |
| TC-INFRA-013 | 迁移 CLI 参数与退出码 | 无参数/未知命令 | 子进程执行 `migrate` | 打印用法并以退出码 2 结束 | `TestMainUsageExitCode`、`TestUnknownCommandExitCode` | PASS | PASS |
| TC-INFRA-014 | 000007 用户资料迁移 | 版本 6 的旧库 | 先 down 1 再 up；插入旧用户；检查列与约束 | down 后资料列消失；up 后 `nickname=username`、`role=user`、可选列为空；`nickname` NOT NULL；新用户默认 role=user；role 只允许 user/admin；邮箱按 `lower(email)` 唯一 | `TestMigration000007Backfill`、`TestUsersRoleCheck`、`TestUsersEmailLowerUnique` | PASS | PASS |

### 4.9 文件上传、存储与清理

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-UPL-001 | presign 正常申请 | 已登录；存储可用 | 头像、图片附件、视频附件、文档附件 | 200；返回上传 URL、key、过期时间；key 按用户隔离 | `TestUploadHandlerPresignValid` | PASS | PASS |
| TC-UPL-002 | presign 失败路径 | 已登录/未登录 | 空 JSON、缺字段、size=0、未知 purpose、类型不支持、超限、配额满、存储关闭、无用户、内部错误 | 400/401/429/503/500 对应错误码；不创建 pending | `TestUploadHandlerPresignBadRequest`、`TestUploadHandlerPresignUnsupportedType`、`TestUploadHandlerPresignTooLarge`、`TestUploadHandlerPresignQuota`、`TestUploadHandlerPresignStorageDisabled`、`TestUploadHandlerPresignMissingUser`、`TestUploadHandlerPresignInternalError` | PASS | PASS |
| TC-UPL-003 | 图片、视频完成上传 | 已 presign；对象已上传 | `POST /api/v1/files/:id/complete` | 200；文件转 ready；视频创建转码工单并入 outbox | `TestUploadHandlerCompleteImage`、`TestUploadHandlerCompleteVideo` | PASS | PASS |
| TC-UPL-004 | 重复 complete | 文件已 ready | 再次 complete | 幂等，不重复建工单 | `TestUploadHandlerCompleteIdempotent` | PASS | PASS |
| TC-UPL-005 | complete 失败路径 | 不同文件状态/对象 | 非法 id、非本人、过期、对象不存在、超限、类型不符、魔法字节不符、存储不可用、数据库错误、无用户 | 对应 400/404/409/500；不误转 ready | `TestUploadHandlerCompleteErrors`、`TestUploadHandlerCompleteMissingUser` | PASS | PASS |
| TC-UPL-006 | 删除文件 | 文件 ready/pending/video | 删除附件、pending 用 incoming key、视频删 HLS 前缀 | 204；对象与记录清理；视频 HLS 前缀删除 | `TestUploadHandlerDeleteReadyAttachment`、`TestUploadHandlerDeletePendingUsesIncomingKey`、`TestUploadHandlerDeleteVideoDeletesHLSPrefix` | PASS | PASS |
| TC-UPL-007 | 重复删除 | 文件已删除 | 再次删除 | 幂等成功 | `TestUploadHandlerDeleteIdempotent` | PASS | PASS |
| TC-UPL-008 | 删除失败路径 | 不同文件状态 | 非法 id、他人文件、不存在、已绑定头像、转码中、数据库错误、无用户 | 400/403/404/409/500；不误删 | `TestUploadHandlerDeleteErrors`、`TestUploadHandlerDeleteMissingUser` | PASS | PASS |
| TC-UPL-009 | 下载与在线播放 | 文件 ready | 文档下载、视频 stream、pending、他人、不存在、无用户 | 文档附件下载；视频 206/流式；pending 不可下载/播放；越权 404 | `TestUploadHandlerDownloadDocument`、`TestUploadHandlerStreamVideo`、`TestUploadHandlerDownloadStreamErrors`、`TestUploadHandlerDownloadStreamMissingUser` | PASS | PASS |
| TC-UPL-010 | HLS manifest | 视频 ready 且有 HLS | 获取 manifest；queued/processing/failed/无工单；恶意行 | ready 返回改写后的签名 URL；转码中/失败 409；非法行拒绝 | `TestUploadHandlerHLSManifest`、`TestUploadHandlerHLSManifestErrors`、`TestUploadHandlerHLSManifestIllegalLine` | PASS | PASS |
| TC-UPL-011 | 文件元信息 | 头像/附件/视频/pending | `GET /api/v1/files/:id` | 返回状态、URL 或 HLS；pending 无 URL；非视频不建转码；错误路径正确 | `TestUploadHandlerMetaAvatar`、`TestUploadHandlerMetaAttachment`、`TestUploadHandlerMetaVideoHLS`、`TestUploadHandlerMetaPendingHasNoURL`、`TestUploadHandlerMetaNonVideoSkipsTranscode`、`TestUploadHandlerMetaErrors`、`TestUploadHandlerMetaMissingUser` | PASS | PASS |
| TC-UPL-012 | R2 presign 与对象操作 | 配置完整/关闭 | 预签名、Put/Head/Get/Delete、工厂校验 | 预签名可验证；对象操作成功；关闭返回 `ErrDisabled`；配置缺失明确报错 | `TestR2Presign`、`TestR2Operations`、`TestDisabledReturnsErrDisabled`、`TestNewFactory`、`TestNewR2Validation` | PASS | PASS |
| TC-UPL-014 | 仓储删除文件 | 文件不同状态 | 删除附件/视频、他人、不存在、已绑定、转码中、重复、并发 | 可删的软删；视频清转码行；不可删返回 `ErrFileInUse`；重复/并发只删一次 | `TestFileRepositoryDeleteFile` | PASS | PASS |
| TC-UPL-015 | 配额内创建 pending | 用户在配额边界 | 数量上限、字节配额边界、50 并发 | 不超配额；并发下仍原子，不超卖 | `TestFileRepositoryCreatePendingWithinQuota`、`TestFileRepositoryPresignQuotaConcurrent` | PASS | PASS |
| TC-UPL-016 | pending 创建、查询与完成 | 测试库 | 创建后查询、complete 条件更新、并发 complete | 创建成功；complete 只成功一次；并发只有一个赢家 | `TestFileRepositoryCreatePendingAndFind`、`TestFileRepositoryCompleteIfPending`、`TestFileRepositoryCompleteIfPendingConcurrent` | PASS | PASS |
| TC-UPL-017 | 未使用文件删除 | pending/已绑定/转码中/rejected | 调用 `DeleteIfUnused` | pending 未绑定可删；已绑定/转码中不可删；rejected 不可删 | `TestFileRepositoryDeleteIfUnused` | PASS（3.7 修复后，§9 复测） | PASS |
| TC-UPL-018 | 配额统计与过期领取 | pending 过期/未过期 | 统计、`ClaimExpiredPending`（1 万条）、`RejectIfPending` | 统计准确；领取只取过期且 batch 固定；reject 只影响 pending | `TestFileRepositoryQuotaAndPendingCount`、`TestFileRepositoryClaimExpiredPending`、`TestFileRepositoryClaimExpiredPendingConcurrent`、`TestFileRepositoryClaimExpiredPendingTenThousand`、`TestFileRepositoryRejectIfPending` | PASS | PASS |
| TC-UPL-019 | outbox 与视频完成事务 | 视频文件 pending | 创建 outbox、视频 complete、回滚、竞态、查转码行 | outbox 与状态同事务；回滚不留半成品；竞态按赢家结果补偿 | `TestFileRepositoryCreateOutbox`、`TestFileRepositoryCompleteVideoIfPending`、`TestFileRepositoryCompleteVideoRollback`、`TestFileRepositoryCompleteVideoRaceLost`、`TestFileRepositoryFindTranscodeByFileID` | PASS | PASS |
| TC-UPL-020 | presign 头像与类型矩阵 | 已登录 | avatar jpeg/png/webp、图片、mp4/webm、pdf、zip | 支持类型返回 URL；key 前缀正确 | `TestFileServicePresignAvatar`、`TestFileServicePresignContentTypes` | PASS | PASS |
| TC-UPL-021 | presign 非法输入 | 已登录 | 未知 purpose、头像视频、text/plain、大小写/参数、size 0/负、空文件名/`..`、超限 | 全部拒绝并给出 `ErrInvalidInput` | `TestFileServicePresignRejectsInvalidInput` | PASS | PASS |
| TC-UPL-022 | 文件名清洗 | 已登录 | 路径、反斜杠、控制字符、`..`、空、空白、超长 ASCII/中文 | 取 basename、去控制符、截断到 255 字节且不截断 rune | `TestFileServicePresignSanitizesFilename` | PASS | PASS |
| TC-UPL-023 | presign 配额 | 用户有 pending | 数量上限前/后、字节恰好/超 1 字节 | 边界内成功；超限 `ErrQuotaExceeded` | `TestFileServicePresignQuota` | PASS | PASS |
| TC-UPL-024 | presign 依赖失败 | 注入仓储/存储错误 | Count/Sum/Create/Presign 失败、key 条件更新 0 行 | 错误上抛；不留下无效 pending | `TestFileServicePresignFailures`、`TestFileServicePresignScopesKeysPerUser` | PASS | PASS |
| TC-UPL-025 | 图片 complete | 对象已上传 | 合法图片、重复 complete | 转 ready；重复幂等 | `TestFileServiceCompleteImage`、`TestFileServiceCompleteIdempotent` | PASS | PASS |
| TC-UPL-026 | complete 状态与对象校验 | 文件 rejected/deleted/过期/对象不存在 | 调用 complete | 对应 `ErrInvalidStatus`/`ErrExpired`/对象不存在；不转 ready | `TestFileServiceCompleteInvalidStatus`、`TestFileServiceCompleteExpired`、`TestFileServiceCompleteObjectMissing` | PASS | PASS |
| TC-UPL-027 | complete 大小校验 | 声明/实际大小不同 | 实际 0、超类型上限、超声明值 | 拒绝，不转 ready | `TestFileServiceCompleteSize` | PASS | PASS |
| TC-UPL-028 | complete 类型校验 | Content-Type/魔法字节不符 | 调用 complete；m4a 冒充 mp4、HEIC 冒充 png | 拒绝并返回类型错误；后者 415、不入队、不复制正式对象 | `TestFileServiceCompleteContentTypeMismatch`、`TestFileServiceCompleteMagicMismatch`、`TestFileServiceCompleteRejectsAudioOnlyContainer`（5.9） | PASS | PASS |
| TC-UPL-029 | 图片尺寸上限 | 头像 2048×2048、图片 9000×1 | 调用 complete | 超限拒绝 | `TestFileServiceCompleteImageDimension` | PASS | PASS |
| TC-UPL-030 | complete 复制/数据库失败 | 注入存储/数据库错误 | 复制失败、数据库失败 | 回滚；源对象清理；不转 ready | `TestFileServiceCompleteCopyFailure`、`TestFileServiceCompleteDBFailureRollback` | PASS | PASS |
| TC-UPL-031 | complete 竞态 | 并发 complete/delete/janitor | 三个竞态场景 | 按赢家结果保留或补偿；不留下孤儿 final | `TestFileServiceCompleteRaceLostToComplete`、`TestFileServiceCompleteRaceLostToDelete`、`TestFileServiceCompleteRaceLostToJanitor` | PASS | PASS |
| TC-UPL-032 | complete 非本人 | 他人文件 | 调用 complete | 返回不存在/无权，不转 ready | `TestFileServiceCompleteNotOwner` | PASS | PASS |
| TC-UPL-033 | MIME 检测 | 各类文件头 | jpeg/png/webp/mp4(isom/mp42/avc1)/m4a/m4b/HEIC/AVIF/未知 brand/webm/pdf/zip/空 zip/分卷 zip/html/svg | 按 major brand 区分：m4a→`audio/mp4`、HEIC→`image/heic`、AVIF→`image/avif`；未知 brand 仍按视频；html/svg 不当作图片 | `TestDetectMIME`（5.9） | PASS | PASS |
| TC-UPL-034 | 视频 complete 入队 | 视频对象已上传 | 调用 complete | 同事务写 `video_transcodes` 与 outbox；数据库失败回滚 | `TestFileServiceCompleteVideoEnqueues`、`TestFileServiceCompleteVideoDBFailure`、`TestFileServiceCompleteVideoRaceLostToDelete` | PASS | PASS |
| TC-UPL-035 | HLS manifest 读取与改写 | 视频 ready 且有 manifest | 正常 manifest、各状态、非法行、读取/签名失败 | 只改写 `seg_NNNNN.ts`；拒绝绝对 URL/`../`/`URI=`；失败明确报错 | `TestFileServiceHLSManifest`、`TestFileServiceHLSManifestStatus`、`TestFileServiceHLSManifestRejectsIllegalLines`、`TestFileServiceHLSManifestFailures` | PASS | PASS |
| TC-UPL-036 | HEAD 重试 | 对象暂时 404/5xx/取消 | 调用 `headWithRetry` | 404 重试后成功；5xx 立即返回；取消中止 | `TestHeadWithRetry` | PASS | PASS |
| TC-UPL-037 | janitor 基本运行 | 有过期 pending | 默认 batch、RunOnce 清理、batch 限制 | 默认 batch 正确；过期 pending 被 reject；不超 batch | `TestNewFileJanitorDefaultBatch`、`TestFileJanitorRunOnceCleansExpiredPending`、`TestFileJanitorRunOnceRespectsBatchLimit` | PASS | PASS |
| TC-UPL-038 | janitor 失败处理 | 注入删除/领取/reject 错误 | 删除失败、claim 失败、reject 失败 | 删除失败仍 reject；claim 失败返回错误；reject 失败不计数 | `TestFileJanitorDeleteFailureStillRejects`、`TestFileJanitorClaimFailureReturnsError`、`TestFileJanitorRejectFailureDoesNotCount` | PASS | PASS |
| TC-UPL-040 | R2 错误映射 | SDK 返回 404/500/连接中断 | Head、GetObject、GetObjectText、Copy | 404 → `storage.ErrNotFound`；5xx 与连接中断不误判 | `TestR2ErrorMapping`（5.11） | PASS | PASS |

> 说明（2026-12-10）：原 TC-UPL-013（仓储 `AttachAvatar`/`DetachAvatar`）与 TC-UPL-039（`FileService.BindAvatar`/`UnbindAvatar`）随本次提交删除。这两层是 `add-file-upload` 6.4 留下的单条 UPDATE 占位实现，生产代码零调用，且无法与 `users` 更新同事务；头像绑定的正确实现是 `repository.UserRepository.BindAvatar` 四步事务，覆盖见 TC-PROFILE-010（`TestUserRepositoryBindAvatar`、`TestUserRepositoryBindAvatarConcurrent`、`TestUserRepositoryClearAvatar`）。

### 4.10 转码 worker

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-TRANS-001 | 转码成功写回 | fake ffmpeg/storage/仓储 | 处理一条视频任务 | 生成 HLS；`MarkReady` 写回；attempt/状态正确 | `TestWorkerTranscodesAndMarksReady` | PASS | PASS |
| TC-TRANS-002 | 写库超时不被转码耗时吃掉 | 慢转码 | 转码超过持久化超时 | 写库使用转码后的新 context，仍能写回 | `TestProcessPersistOutlivesTranscode` | PASS | PASS |
| TC-TRANS-003 | H.264/AAC 重封装 | 已编码源 | 处理任务 | 走 copy 模式重封装，不重新编码 | `TestWorkerRemuxesH264AAC` | PASS | PASS |
| TC-TRANS-004 | 重复/毒消息 | 同一消息重复、非法 JSON | 消费 | 重复消息跳过；毒消息不阻塞后续 | `TestWorkerSkipsDuplicateMessage`、`TestWorkerSkipsPoisonMessage` | PASS | PASS |
| TC-TRANS-005 | 非视频/超长视频 | 非视频文件、超时长视频 | 处理任务 | 标记永久失败，不重试 | `TestWorkerRejectsNonVideoFile`、`TestWorkerRejectsTooLongVideo` | PASS | PASS |
| TC-TRANS-006 | ffmpeg 失败重试 | ffmpeg 返回失败 | 处理任务 | 记录失败并按退避重试 | `TestWorkerRetriesFFmpegFailure` | PASS | PASS |
| TC-TRANS-007 | 无视频流 | 文件无视频流 | 处理任务 | 标记永久失败，不重试 | `TestWorkerMarksNoVideoStreamPermanent` | PASS | PASS |
| TC-TRANS-008 | HLS 上传失败清理 | 存储写失败 | 处理任务 | 清理已写 HLS，按可重试失败处理 | `TestWorkerCleansHLSWhenUploadFails` | PASS | PASS |
| TC-TRANS-009 | 停机时不误标失败 | 收到停机信号 | 处理中任务 | 不把停机当成任务失败 | `TestWorkerDoesNotFailJobDuringShutdown` | PASS | PASS |
| TC-TRANS-010 | ffmpeg 参数构造 | 不同源尺寸/模式 | copy、缩放、窄源 | copy 只重封装；缩放指定 HLS；窄源不放大 | `TestFFmpegArgs` | PASS | PASS |
| TC-TRANS-011 | 输出尺寸 | 不同源宽高 | 计算输出 | 保持比例，不超过目标高度/宽度 | `TestOutputDimensions` | PASS | PASS |
| TC-TRANS-012 | 磁盘空间检查 | 充足/不足/Statfs 失败 | 调用 `ensureDiskSpace` | 充足放行；不足拒绝；Statfs 失败放行 | `TestEnsureDiskSpace` | PASS | PASS |
| TC-TRANS-013 | ffmpeg 超时杀进程 | 假 ffmpeg 挂起 | 超时后 cancel | 杀死进程组；无残留进程；返回超时错误 | `TestProcessKillsTimedOutFFmpeg` | PASS | PASS |
| TC-TRANS-014 | stale 任务回收 | queued/processing 超时、重试耗尽 | `RecoverStale` | 未耗尽回 queued；耗尽 failed；新鲜/其他状态不动 | `TestTranscodeRepositoryRecoverStaleRequeues`、`TestTranscodeRepositoryRecoverStaleFailsExhausted`、`TestTranscodeRepositoryRecoverStaleIgnoresFreshAndOtherStates` | PASS | PASS |
| TC-TRANS-015 | stale 回收边界 | limit/非法参数 | 调用 `RecoverStale` | 遵守 limit；limit<=0 报错 | `TestTranscodeRepositoryRecoverStaleRespectsLimit`、`TestTranscodeRepositoryRecoverStaleRejectsBadArgs` | PASS | PASS |
| TC-TRANS-016 | 领取任务 | queued、退避未到、次数耗尽、非法参数 | `ClaimJob` | 只领取可执行任务；重复消息不重复领取 | `TestTranscodeRepositoryClaimJob` | PASS | PASS |
| TC-TRANS-017 | 写回结果 | 持有者/非持有者 | `MarkReady` | 持有者可写回；非持有者不能写回 | `TestTranscodeRepositoryMarkReady` | PASS | PASS |
| TC-TRANS-018 | 失败处理 | 可重试/次数耗尽/不可重试/已被接管 | `FailJob` | 可重试回 queued 并写退避 outbox；耗尽/不可重试写 failed+DLQ；被接管静默跳过 | `TestTranscodeRepositoryFailJob` | PASS | PASS |

### 4.11 outbox 与 Kafka

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-OUTBOX-001 | 发布到期 outbox | fake producer | 一次 relay tick | 按分区 key 发布；`published_at` 写回 | `TestRelayTickPublishesWithPartitionKey` | PASS | PASS |
| TC-OUTBOX-002 | 发布失败记录并重试 | producer 返回错误 | relay tick | 记录 attempts/last_error；下轮重试 | `TestRelayTickRecordsFailureThenRetries` | PASS | PASS |
| TC-OUTBOX-003 | 单批上限 | 多行到期 | relay tick | 只处理 batch 条，其余留待下轮 | `TestRelayTickProcessesAtMostBatch` | PASS | PASS |
| TC-OUTBOX-004 | 清理旧已发布行 | 有 7 天前/新行 | cleanup | 只删除旧的已发布行 | `TestRelayCleanupDeletesOldPublishedRows` | PASS | PASS |
| TC-OUTBOX-005 | 取消 context 不计失败 | 取消 context | relay tick | 不增加 attempts，不误记失败 | `TestRelayTickCanceledContextDoesNotCountFailure` | PASS | PASS |
| TC-OUTBOX-006 | 单条发布超时 | producer 卡住 | relay tick | 超时记 attempts+1；同批后续仍发布 | `TestRelayTickProduceTimeout` | PASS | PASS |
| TC-OUTBOX-007 | Kafka fake 行为 | 内存 fake | Produce/Poll/Commit/未提交重投/错误注入 | 生产后可消费；提交后不再投；未提交重投；错误可注入 | `TestProduceThenPoll`、`TestCommitRemovesFromPoll`、`TestUncommittedRedelivered`、`TestErrorInjection` | PASS | PASS |
| TC-OUTBOX-008 | 仓储领取到期行 | 到期/未到期/已发布 | `ProcessPending` | 只返回到期未发布行；已发布跳过；batch=0 报错 | `TestOutboxRepositoryProcessPendingPublishesDueRows`、`TestOutboxRepositoryProcessPendingSkipsPublished`、`TestOutboxRepositoryProcessPendingRejectsZeroBatch` | PASS | PASS |
| TC-OUTBOX-009 | 仓储记录失败 | 发布返回错误 | `ProcessPending` | attempts+1；写 last_error；不标记 published | `TestOutboxRepositoryProcessPendingRecordsFailure` | PASS | PASS |
| TC-OUTBOX-010 | 清理边界 | 有/无旧行、batch、非法参数 | `DeletePublishedBefore` | 只删旧已发布行；遵守 batch；无行返回 0；非法参数报错 | `TestOutboxRepositoryDeletePublishedBefore`、`TestOutboxRepositoryDeletePublishedBeforeRespectsBatch`、`TestOutboxRepositoryDeletePublishedBeforeNoRows`、`TestOutboxRepositoryDeletePublishedBeforeRejectsBadArgs` | PASS | PASS |
| TC-OUTBOX-011 | Kafka 客户端封装 | broker 不可达、canceled context、fake 记录 | 构造 producer/consumer、发送、提交、拉取 | 构造不连网；发送错误带 topic/key 且不带消息体；无原始句柄拒绝提交；canceled context 的 Poll 返回错误 | `TestNewProducerClose`、`TestProduceReportsTopicAndKey`、`TestConsumerCommitRejectsRecordWithoutRaw`、`TestConsumerPollStopsOnCanceledContext` | PASS | PASS |

### 4.12 个人资料、改密与头像

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-PROFILE-001 | 读取个人资料 | 已登录 | `GET /api/v1/users/me` | 200；恰好八个字段；无头像时 `avatar_url=""`；`role=user`；`Cache-Control: no-store` | `TestUserHandlerGetProfile` | PASS | PASS |
| TC-PROFILE-002 | 读取资料未授权/断库 | 无 token / 关闭连接池 | 读取资料 | 401/`40100`；断库 503/`50301` | `TestUserHandlerGetProfileUnauthorized`、`TestUserHandlerGetProfileDatabaseUnavailable` | PASS | PASS |
| TC-PROFILE-003 | 修改昵称 | 已登录 | `PUT /api/v1/users/me`，`"  Alice  "` | 200；返回 trim 后昵称；只改 `nickname`，账号/邮箱/角色不变 | `TestUserHandlerUpdateProfile` | PASS | PASS |
| TC-PROFILE-004 | 昵称校验与越权字段 | 已登录 | 缺字段、空/全空白、51 rune、换行、NUL、非法 JSON；请求体附带 username/email/role/avatar_url | 全部 400 且不落库；受保护字段在响应与数据库中都不变 | `TestUserHandlerUpdateProfileValidation`、`TestUserHandlerUpdateProfileIgnoresProtectedFields` | PASS | PASS |
| TC-PROFILE-005 | 修改昵称未授权/断库 | 无 token / 关闭连接池 | 修改昵称 | 401/`40100`；断库 503/`50301` | `TestUserHandlerUpdateProfileUnauthorized`、`TestUserHandlerUpdateProfileDatabaseUnavailable` | PASS | PASS |
| TC-PROFILE-006 | 修改密码成功 | 已登录 | `PUT /api/v1/users/me/password`，正确旧密码 | 200 且 `data` 为空；`no-store`；`token_version` +1；旧 token 立即 401；旧密码不能登录、新密码可以 | `TestUserHandlerChangePassword` | PASS | PASS |
| TC-PROFILE-007 | 修改密码失败路径 | 旧密码错误 / 参数非法 / 无 token / 断库 | 6 类非法输入；错误旧密码；关闭连接池 | 400 且不改库、不挤掉当前 token；401；503 | `TestUserHandlerChangePasswordWrongOld`、`TestUserHandlerChangePasswordInvalid`、`TestUserHandlerChangePasswordUnauthorized`、`TestUserHandlerChangePasswordDatabaseUnavailable` | PASS | PASS |
| TC-PROFILE-008 | 资料与密码仓储投影 | 用户已存在/不存在 | 读资料、读密码哈希、改昵称 | 资料只取八字段，`password`/`token_version`/`avatar_file_id` 为零值；密码查询只取 password；昵称只更新一列；不存在返回 `ErrNotFound` 或 0 行 | `TestUserRepositoryFindProfileByID`、`TestUserRepositoryFindPasswordByID`、`TestUserRepositoryUpdateNickname` | PASS | PASS |
| TC-PROFILE-009 | 改密仓储条件更新 | 旧哈希正确/错误/用户不存在 | 条件更新、8 并发改密 | 成功时更新哈希、`token_version`、`password_updated_at`；旧哈希不匹配 0 行；并发只有 1 个成功且版本只 +1 | `TestUserRepositoryChangePassword` | PASS | PASS |
| TC-PROFILE-010 | 头像绑定与解绑（仓储） | 文件属于本人且 ready | 首次绑定、换头像、重复绑定、非法文件、并发绑定、解绑 | 旧文件解绑、新文件 attached；非法文件整体回滚；并发最终只有一个 attached；解绑幂等；用户不存在 `ErrNotFound` | `TestUserRepositoryBindAvatar`、`TestUserRepositoryBindAvatarConcurrent`、`TestUserRepositoryClearAvatar` | PASS | PASS |
| TC-PROFILE-011 | 资料与昵称服务层 | 已注册用户 | 读取资料；修改昵称；非法昵称；不存在用户 | 八字段正确且可选头像为 nil；昵称 trim；50 rune 合法；非法返回 `ErrInvalidInput` 且不落库；不存在 `ErrNotFound` | `TestFindProfileByIDService`、`TestUpdateNicknameService` | PASS | PASS |
| TC-PROFILE-012 | 改密服务层 | 已注册用户 | 正确/错误旧密码；非法参数；不存在用户；50 并发改密 | 成功时 bcrypt 校验新密码、版本 +1；错误旧密码与不存在用户统一 `ErrWrongPassword`；非法参数 `ErrInvalidInput`；并发只有 1 个成功 | `TestChangePasswordService` | PASS | PASS |
| TC-PROFILE-013 | 资料校验函数 | 无 | 昵称长度/空白/控制符/ZWJ emoji；密码 5/6/72/73 字节、新旧相同、旧密码 73 字节 | 昵称 50 rune、去空白、拒绝控制符、放行 ZWJ emoji；密码边界与新旧相同规则正确 | `TestNormalizeNickname`、`TestValidateChangePassword` | PASS | PASS |
| TC-PROFILE-014 | 修改资料支持头像 | 已登录；本人 `avatar` 且 `ready` 的文件 | `PUT /api/v1/users/me` 只传 `avatar_file_id`；昵称+头像一起传；空请求体 `{}` | 200 且仍为八字段；只换头像时昵称不变、`attached_at` 写入；同时更新两者都生效；空请求体 400/`40000` | `TestUserHandlerUpdateProfileBindAvatar`、`TestUserHandlerUpdateProfileNicknameAndAvatar`、`TestUserHandlerUpdateProfileEmptyBody` | PASS | PASS |
| TC-PROFILE-015 | 修改资料头像失败路径 | 他人文件 / `attachment` / `pending` / `rejected` / 已软删 / `file_id=0` / 不存在 | `PUT /api/v1/users/me`，`avatar_file_id` 非法且同时带昵称 | 他人/已软删/0/不存在 404/`40400`；`attachment`/`pending`/`rejected` 400/`40001`；昵称与头像都不落库（同事务回滚） | `TestUserHandlerUpdateProfileAvatarInvalid` | PASS | PASS |
| TC-PROFILE-016 | 昵称+头像同事务（仓储） | 已注册用户；两个本人头像文件 | 只改昵称、只换头像、同时更新、非法文件、用户不存在 | 只传的字段生效；换头像清旧文件 `attached_at`；非法文件时昵称一起回滚；用户不存在 `ErrNotFound` | `TestUserRepositoryUpdateProfile` | PASS | PASS |
| TC-PROFILE-017 | 头像绑定服务层 | 已注册用户；本人 `avatar`/`ready` 文件 | 绑定成功、重复绑定、他人/attachment/pending/rejected/已软删/不存在文件、换头像 | 成功返回八字段并写 `attached_at`；幂等；非法文件不改库；他人/不存在/已软删 404；用途或状态 400/`40001` | `TestBindAvatarService` | PASS | PASS |
| TC-PROFILE-018 | 解绑头像 | 已登录；已有/没有头像 | `DELETE /api/v1/users/me/avatar`；无头像重复调用；无 token | 200 且八字段、`avatar_url` 空串；`users` 两列清空；文件软删；重复解绑仍 200；无 token 401/`40100` | `TestUserHandlerDeleteAvatar`、`TestUserHandlerDeleteAvatarIdempotent`、`TestUserHandlerDeleteAvatarUnauthorized` | PASS | PASS |
| TC-PROFILE-019 | 解绑头像服务层 | 已注册用户；有/无头像；文件行已物理删除；对象存储故障 | 解绑、重复解绑、`store.Delete` 失败、文件行不存在、用户不存在 | 事务清两列与 `attached_at`；随后软删文件并删公共桶 `FinalKey`；无头像幂等不碰存储；对象删除失败仍成功；文件行缺失仍成功；用户不存在 `ErrNotFound` | `TestDeleteAvatarService` | PASS | PASS |
| TC-PROFILE-020 | 绑定与删除竞态（仓储） | 已注册用户；本人 `avatar`/`ready` 文件 | 50 轮：`BindAvatar` 与 `DeleteFile` 同时起跑，奇偶轮错开 2ms | 每轮只有一个赢家：绑定先赢则删除 `ErrFileInUse`、文件未删且 `attached`；删除先赢则绑定 `ErrNotFound`、文件软删、用户不指向它；两种结果均出现 | `TestUserRepositoryBindAvatarVsDelete` | PASS | PASS |
| TC-PROFILE-021 | 已绑定头像的文件删除 | 已登录；头像已绑定到本人文件 | 绑定后 `DELETE /api/v1/files/{id}` | 409/`40900`，文件未被软删 | `TestUserHandlerDeleteBoundAvatarFileConflict` | PASS | PASS |
| TC-PROFILE-022 | 换头像清理旧头像 | 已注册用户；本人新旧头像文件 | `BindAvatar`/`UpdateProfile` 换新文件；重复绑定同一文件；对象删除失败；旧文件行已物理删除 | 旧文件软删、`attached_at` 清空、旧对象被删；同文件重绑不删自己；对象删除失败仍成功且 warn 含 `file_id`；只改昵称不碰存储；旧行缺失仍成功 | `TestReplaceAvatarService` | PASS | PASS |
| TC-PROFILE-023 | 头像生命周期与单附件不变量 | 已登录；头像已绑定 | 绑定→解绑→`DELETE /files/{id}` 连删两次；连续换两个头像 | 解绑后文件软删且状态 `deleted`，重复删文件幂等 200；换头像后全表只剩 1 个非空 `attached_at`，旧文件已软删；公开 `avatar_url` 只含 CDN 前缀，无临时键/签名参数 | `TestUserHandlerDeleteAvatarThenDeleteFile`、`TestUserHandlerReplaceAvatarLeavesSingleAttachment` | PASS | PASS |
| TC-PROFILE-024 | 依赖故障与恢复 | 文件表查询失败；用户表查询失败；超长密码 | 带故障回调请求资料/头像；移除回调重试；10KB 与 75 字节密码登录/注册/改密 | 文件故障 500/`50000` 且无半截写入，移除后 200；用户表故障鉴权 503/`50301`（不伪装 401），移除后同一 token 200；超长密码全部 400/`40000`，不泄露 `bcrypt`/`72`/`bytes` | `TestUserHandlerAvatarFileRepoUnavailableThenRecovers`、`TestUserHandlerAuthDatabaseFailureThenRecovers`、`TestUserHandlerPasswordExtremes` | PASS | PASS |
| TC-PROFILE-025 | request_id 贯穿与日志脱敏 | 固定 `X-Request-ID`；注入 `files` 查询故障 | 403/409/503/500/改密 200 各发一次；检查响应头、响应体、访问日志、错误日志 | 四处 `request_id` 一致；访问日志级别 WARN/WARN/ERROR/ERROR/INFO；500 的 `internal_error` 同 rid；日志不含密码、JWT token、`Authorization`、`old_password`/`new_password`、`incoming/`/`avatars/`/`X-Amz` | `TestUserObservabilityForbiddenRequestID`、`TestUserObservabilityConflictRequestID`、`TestUserObservabilityUnavailableRequestID`、`TestUserObservabilityInternalErrorRequestID`、`TestUserObservabilityPasswordChangeRequestID` | PASS | PASS |
| TC-PROFILE-026 | 文件服务关闭时的资料接口 | `UPLOAD_ENABLED=false` | 读资料、只改昵称、带头像 PUT、解绑头像；service 层绑定/更新/解绑 | 带 `avatar_file_id` 的绑定与更新返回 503/`50301`，且昵称与头像都无半截写入；读资料、只改昵称、解绑仍 200；service 层同一开关返回 `ErrFileServiceUnavailable` | `TestUpdateProfileAvatarWhenFileServiceDisabled`、`TestBindAvatarWhenFileServiceDisabled`、`TestUpdateProfileWhenFileServiceDisabled`、`TestDeleteAvatarWhenFileServiceDisabled` | PASS | PASS |

### 4.13 冒烟（独立运行）

冒烟用例使用 `//go:build smoke`，不在上面的全量 `./...` 统计中。本次单独执行 `TestSmoke`，12 个子测试全部 PASS。

| 用例 ID | 场景 | 前置条件 | 输入/步骤 | 预期结果 | 自动化用例 | 本次实际 | 判定 |
|---|---|---|---|---|---|---|---|
| TC-SMOKE-001 | 注册 | 真实服务 `127.0.0.1:18080` | 合法注册 | 201 | `TestSmoke/注册` | PASS | PASS |
| TC-SMOKE-002 | 重复注册 | 同名用户已存在 | 再次注册 | 409 | `TestSmoke/重复注册` | PASS | PASS |
| TC-SMOKE-003 | username 登录 | 用户已存在 | 正确密码 | 200，返回 token | `TestSmoke/username_登录` | PASS | PASS |
| TC-SMOKE-004 | 邮箱登录 | 用户已存在 | 正确密码 | 200，返回 token | `TestSmoke/邮箱登录` | PASS | PASS |
| TC-SMOKE-005 | 枚举防护 | 存在/不存在账号 | 错误密码、不存在账号 | 统一 401 | `TestSmoke/枚举防护` | PASS | PASS |
| TC-SMOKE-006 | 缺字段 | 无 | 空注册体 | 400 | `TestSmoke/缺字段` | PASS | PASS |
| TC-SMOKE-007 | 超过 1 MiB | 无 | 超大请求体 | 413 | `TestSmoke/超过_1MB` | PASS | PASS |
| TC-SMOKE-008 | 文章流程 | 已登录 | 创建、列表、详情、更新、删除 | 各步状态码与数据正确 | `TestSmoke/文章流程` | PASS | PASS |
| TC-SMOKE-009 | 评论流程 | 已登录、文章存在 | 创建、列表、删除 | 各步状态码与数据正确 | `TestSmoke/评论流程` | PASS | PASS |
| TC-SMOKE-010 | 健康检查 | 数据库正常 | `GET /healthz` | 200 | `TestSmoke/健康检查` | PASS | PASS |
| TC-SMOKE-011 | 未知路由 | 无 | 请求不存在的路径 | 统一 404 JSON | `TestSmoke/未知路由统一_404` | PASS | PASS |
| TC-SMOKE-012 | 错误方法 | 无 | 用不支持的方法请求已知路径 | 统一 405 JSON | `TestSmoke/错误方法统一_405` | PASS | PASS |

## 5. 未覆盖与未执行

### 5.1 本轮到底测了什么

已执行，全部有日志（详见第 2、3、8 节）：

| 项目 | 结果 |
|---|---|
| 全量 `go test -race ./...` | 859 顶层 + 998 子测试；1857 RUN / 0 FAIL / 0 SKIP |
| 冒烟 `TestSmoke` | 1 顶层 + 12 子测试全 PASS |
| 覆盖率 `go test -cover ./...` | 31 个有测试包均 >0%；`handlers` 88.4%、`service` 85.8%、`repository` 84.6%、`middleware` 93.3%、`blog` 85.7%、`internal/workerobs` 87.9%、`internal/metrics` 98.5%、`cmd/mail-worker` 52.1%、`cmd/outbox-relay` 47.4%、`cmd/transcode-worker` 55.1%、`cmd/migrate` 29.0%、`pkg/kafka` 62.1%、`pkg/requestid` 100.0% |
| `/healthz` 降级 | PASS：停库后 503 / `50301` / 无泄漏，起回恢复 200 |
| SIGTERM 生命周期 | PASS：relay/worker `exit=0`、`0s` 退出 |
| 容量 10 万 / 20 万 | PASS：4 个接口 200，15–45 ms |
| 真 R2 + Kafka 转码 | PASS：presign → PUT → complete → outbox → Kafka → worker → HLS manifest |
| 多实例限流 | PASS：两实例同配置，A 1×200 + 4×429，B 200 |
| 并发压测（本机 curl） | PASS：2000 列表请求 / 20 并发 6.25 s，500 热门 0.94 s，全部 200 |
| R2 返回 5xx | PASS：complete 返回 500 / `50000`，文件留在 `pending`，响应无泄漏 |
| ffmpeg 失败重试 → 死信 | PASS：3 次尝试后 `failed` / `ffmpeg_failed`，DLQ 消息可读 |
| Kafka 不可用 | PASS：complete 仍 `code=0` / `ready`，Kafka 恢复后 outbox 补发 |

未执行，不判定通过：

- 多实例的布隆过滤与 consumer 竞争：8.6 只验证限流器各算各的。
- 其他故障注入：Redis 不可用降级、对象存储超时（8.8 只注入立即 503）。
- 压测深度：8.7 是本机 `curl` 并发，没有用压测工具，没有 p95/p99，也没有长时间稳定性运行。

### 5.2 没有独立测试文件的包

`./...` 下的每个包现在都有 `_test.go`，不存在 0.0% 的包：

- `blog`：`main_test.go` 用子进程跑 `run()` 的启动失败分支，覆盖率 85.7%。
- `blog/cmd/migrate`：`cmd/migrate/main_test.go` 用子进程传入无参数/未知命令，验证用法与退出码 2，覆盖率 29.0%。
- `blog/pkg/kafka`：`kafka_test.go` 用不可达 broker `127.0.0.1:1` 和短超时验证 producer/consumer 的错误路径，不依赖真实 Kafka，覆盖率 62.1%。
- `blog/pkg/requestid`：`requestid_test.go` 验证 gin.Context 读写，覆盖率 100.0%。

唯一的例外是 `blog/smoke`：它只有 `//go:build smoke` 的冒烟用例，普通 `go test ./...` 会显示 `[no test files]`；冒烟单独用 `-tags smoke` 执行（见 7.3）。`blog/cmd/outbox-relay` 与 `blog/cmd/transcode-worker` 的 `main` 由包内其它文件的测试覆盖入口装配逻辑，入口本身没有单独的进程级用例。

### 5.3 代码缺口（不是测试项）

以下是迭代 3（`add-file-upload`，已归档）13.7 反查期间发现并已修复的缺口，针对性复测见对应小节。迭代 4 第 9 组反查（9.1–9.7）没有发现需要修改产品代码的缺口，补的都是测试与文档：

- 3.7：`DeleteIfUnused` 缺 `status IN ('pending','ready')`（§9）。
- 5.8：预签名 PUT 未约束实际字节数（§13）。
- 5.9：m4a/HEIC/AVIF 伪装视频（§10）。
- 5.11：R2 错误映射不分 404/5xx（§11）。
- 6.6：5xx 日志缺用户与错误上下文（§12）。
- 8.4：janitor 在途轮次不随停机取消（§14）。
- 9.7：outbox 领取/清理缺部分索引与稳定排序（§15）。
- 10.11：manifest 无切片数上限（§16）。

### 5.4 口径限制

- 本报告主体（第 1–4、7 节）覆盖 2026-12-11 20:57 的全量运行，覆盖率数据来自同日的 `go test -cover ./...`；第 8 节补充实测执行于 2026-12-08 15:09–15:27 及后续针对性复测。换代码、换数据库版本、换机器后都需要重新执行。
- 日志在 `/tmp`，不随仓库提交；复现命令见第 7、8 节。
- 全量运行使用 `-race`；第 8 节的补充实测未开 `-race`。容量与压测都是本机单机、同一台机器上发请求，不能替代真实压测、故障注入和多实例验证；多实例只验证了限流器独立计数。

### 5.5 迭代 4 明确不适用项

下面五项不在迭代 4 的部署形态和需求范围内。这里只写不适用原因与留待条件，**没有执行任何 probe，也不判定为 PASS**：

| 项目 | 不适用原因 | 何时需要补测 |
|---|---|---|
| 分布式锁 | 单实例部署；并发正确性由数据库行锁（`SELECT ... FOR UPDATE`）和条件 `UPDATE ... WHERE status/version = ?` 保证（`TestUserRepositoryBindAvatarConcurrent`、`TestReviewCommentConcurrent`、`TestChangePasswordService`）。没有 Redis 锁，就没有锁续期、锁泄漏、脑裂可测 | 引入跨实例写同一资源且无法用单行条件更新表达时 |
| 消息队列 | 迭代 4 的资料、改密、审核都是同步数据库事务；现有 Kafka 只服务迭代 3 的转码 outbox，不承载用户体系事件，因此没有消费幂等、乱序、积压或死信场景 | 用户体系改为事件驱动（如异步清理、审核通知）时 |
| 跨实例会话/缓存 | 登录态是无状态 JWT；`role` 与 `token_version` 每次请求从数据库读（`RequireAuth`），改密/升降权立即生效。缓存与限流器都是进程内实现，只有单实例语义 | 多实例共享会话或共享缓存时（需验证失效传播与时钟偏差） |
| 多机房/多区域 | 单 VPS + 单 PostgreSQL，没有跨区复制、读写分离或故障切换；副本延迟、区域故障、双写冲突均不存在 | 引入只读副本或多区域部署时 |
| 敏感词策略 | 需求定义的是评论默认 `pending` + 管理员人工 `approve/reject`，明确不含自动敏感词过滤；因此没有词库更新、误杀申诉、变体绕过等场景。审核并发与状态机已在 9.2 覆盖 | 产品加入自动内容过滤时 |

## 6. 门禁与静态检查

以下命令在本次报告写入后执行，输出如下。

```text
$ make check-matrix ALL=1
OK: openspec/changes/add-email-verification/tasks.md 测试矩阵 7/7
OK: openspec/changes/add-notification-pipeline/tasks.md 测试矩阵 7/7
```

```text
$ openspec validate add-notification-pipeline --strict
Change 'add-notification-pipeline' is valid

$ openspec validate add-email-verification --strict
Change 'add-email-verification' is valid
```

```text
$ go vet ./...
# 无输出，退出码 0

$ gofmt -l .
# 无输出，退出码 0

$ git diff --check
# 无输出，退出码 0

$ make check-tests
OK: 30 个包已检查，无「没有测试文件 / 0% 覆盖率」（service 85.3%；blog/smoke 仅有 smoke 标签）

$ make check-report TEST_LOG=/tmp/h4-full-20261211.log
OK: 报告与日志一致；日志中的顶层用例全部覆盖；报告中的测试名全部存在
```

说明：`Makefile` 中没有 `make check` 目标；迁移验收使用 `go test ./migrations` 或启动时的 `checkSchema`。`make check-tests` 只回答「每个包有没有测试」，测试是否正确仍由 `make test` 负责；本次全量已 0 失败。

上面 `check-matrix` 的输出包含两个进行中的 change：`add-notification-pipeline`（迭代 4.5a，本报告对应的实现）与 `add-email-verification`（迭代 4.5b，只有规划）。`add-user-system` 已于 2026-12-10 归档到 `openspec/changes/archive/2026-12-10-add-user-system/`，其矩阵随 change 一起归档，不再参与日常门禁。

## 7. 复现方式与本次实测证据

本节每条命令都对应第 1 节列出的日志。「本次实测」是执行后的真实结果，「核对」命令供读者自己对日志复核；两处对不上时，以日志为准并重新跑。

### 7.1 全量

```bash
cd /Volumes/MySSD/work/study/backend/go/homework4
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 -v ./... \
  > /tmp/h4-full-$(date +%Y%m%d-%H%M%S).log 2>&1
```

退出码：`0`（全部通过）。本次实际使用 `make test TEST_FLAGS=-v` 并写入 `/tmp/hw4-ci-fix.log`；`make test` 展开后同上，测试库为隔离临时 PostgreSQL 18.7 的 `blog_test`（宿主端口 55443）。

本次实测（`/tmp/hw4-ci-fix.log`，23:36 启动，23:40 写完）：

- 859 个顶层用例 + 998 个子测试，共 1857 次 `=== RUN`；0 FAIL、0 SKIP，32 个有测试的包全部 `ok`。
- 统计脚本的 PASS 为 1838，少掉的 19 条是缩进 8 个空格的三级嵌套子测试，不是失败（见第 2 节说明）。
- `blog/smoke` 不参与全量。

核对：

```bash
LOG=/tmp/hw4-ci-fix.log
grep -cE '^=== RUN   Test[^/]+$'   "$LOG"   # 859  顶层用例
grep -cE '^=== RUN   Test[^/]+/.+$' "$LOG"  # 998  子测试
grep -cE '^(    )?--- PASS:' "$LOG"        # 1838（另有 19 条 8 空格缩进的嵌套子测试 PASS）
grep -cE '^(    )?--- FAIL:' "$LOG"        # 0
grep -cE '^(    )?--- SKIP:' "$LOG"        # 0
grep -cE '^ok[[:space:]]' "$LOG"           # 32
grep -cE '^FAIL[[:space:]]+blog/' "$LOG"   # 0
```

上面的计数若与本报告不一致，说明代码或环境已经变化，不能继续引用本报告的数字，需要重跑并更新。

第 2 节的统计块由该日志生成，并可用下面的命令核对（统计块逐字一致、日志中的顶层用例都出现在报告、报告中的测试名都存在）：

```bash
make check-report TEST_LOG=/tmp/hw4-ci-fix.log
```

### 7.2 失败包单独复跑

本次全量 0 失败，没有需要单独复跑的问题包。修复前的 3.7 红项与复跑证据保留在 §9。

过程记录：2026-12-10 20:24 的一次全量运行中 `blog/cmd/transcode-worker` 的 `TestProcessKillsTimedOutFFmpeg` 在并发负载下超时失败（`ctx 结束后进程组未被及时杀死`）；该用例单独复跑 3 次全部通过（每次 `ok`，0.8–1.1 s），确认是既有用例的时序抖动，与第 5 组改动无关；随后 20:26 重跑全量得到干净日志，本次 20:54 全量再次通过（该用例 2.29 s PASS），均未放宽任何断言。2026-12-10 22:45 的一次全量运行中 `TestPostWriteInternalError` 在登录步骤收到 504：27 个包并行 + `-race` 时 bcrypt 超过默认 3s。该用例不验证超时中间件，已将 handler 测试引擎的请求/上传超时放宽到 30s/60s（`handlers/auth_test.go`），超时映射仍由 `middleware`/`router` 用例覆盖；22:47 重跑全量 0 失败。

### 7.3 冒烟

终端 A，启动服务（只连测试库；`LOG_FORMAT=json` 只为方便看日志，不影响断言）：

```bash
DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  PORT=18081 LOG_FORMAT=json go run .
```

等 `/healthz` 返回 200 后再在终端 B 执行：

```bash
SMOKE_BASE_URL=http://127.0.0.1:18081 \
  go test -tags smoke -count=1 -v -run '^TestSmoke$' ./smoke
```

退出码：`0`。

本次实测（`/tmp/h4-smoke-20261209.log`）：`TestSmoke` 3.69s，12 个子测试全部 PASS，包耗时 4.154s；服务日志 `/tmp/h4-smoke-server-20261209.log` 记录 66 条 `http_request`。冒烟结束后服务收到 SIGTERM 并优雅退出（日志中「收到退出信号，开始优雅关闭」→「server 已退出」）。

核对：

```bash
grep -cE '^--- PASS:'    /tmp/h4-smoke-20261209.log   # 1   顶层
grep -cE '^    --- PASS:' /tmp/h4-smoke-20261209.log  # 12  子测试
```

### 7.4 环境前提与核验

前提：PostgreSQL 18.7 监听 5433；`blog_test` 已迁移到版本 7；`TEST_DATABASE_URL` 必须指向 `blog_test`，不能指向开发库 `blog`——全量测试会清理/重建各包 schema，指向开发库会清数据。

跑之前先核验（本次执行时的输出相同）：

```bash
psql 'postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  -Atc 'select current_database()'
# blog_test

DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go run ./cmd/migrate version
# version=7 dirty=false
```

## 8. 补充实测（2026-12-08 15:09–15:27；覆盖率于 2026-12-11 重跑）

第 2–4 节以 2026-12-11 20:57 的 `go test ./...` 为准（`TestSmoke` 冒烟仍为 2026-12-09 单独一次运行）；本节保留 2026-12-08 对覆盖率、`/healthz` 降级、SIGTERM 生命周期、容量、真实 R2 + Kafka 转码链路、多实例限流、并发压测、R2 5xx、ffmpeg 重试进入死信、Kafka 不可用的补充实测，以及 2026-12-10 的头像文档走查；覆盖率表按 2026-12-11 的代码重跑更新。全部在 `blog_test` 上执行；结束后测试数据已清零，`blog-transcode-worker` 已恢复运行，18080–18082 端口已释放。

### 8.1 覆盖率

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test -count=1 -cover ./...
```

日志 `/tmp/h4-cover-20261211.log`。

| 包 | 覆盖率 | 包 | 覆盖率 |
|---|---:|---|---:|
| `blog` | 85.7% | `blog/pkg/kafka` | 62.1% |
| `blog/cmd/mail-worker` | 35.8% | `blog/pkg/kafka/kafkatest` | 86.3% |
| `blog/cmd/migrate` | 29.0% | `blog/pkg/logger` | 100.0% |
| `blog/cmd/outbox-relay` | 22.6% | `blog/pkg/logqueue` | 100.0% |
| `blog/cmd/transcode-worker` | 52.9% | `blog/pkg/mailer` | 80.3% |
| `blog/config` | 97.1% | `blog/pkg/mailer/mailertest` | 100.0% |
| `blog/db` | 76.2% | `blog/pkg/pagination` | 96.2% |
| `blog/handlers` | 85.2% | `blog/pkg/requestid` | 100.0% |
| `blog/internal/app` | 61.9% | `blog/pkg/response` | 52.4% |
| `blog/middleware` | 93.1% | `blog/pkg/storage` | 82.8% |
| `blog/migrations` | 56.2% | `blog/pkg/token` | 90.0% |
| `blog/models` | 40.0% | `blog/repository` | 67.5% |
| `blog/pkg/bloom` | 85.7% | `blog/router` | 75.0% |
| `blog/pkg/cache` | 93.3% | `blog/service` | 85.4% |
| `blog/pkg/counter` | 100.0% |  |  |

29 个包全部有数字且全部 `ok`，没有 0.0% 的包；`blog/smoke` 只有 `smoke` 构建标签，`go test ./...` 下显示 `[no test files]`，不计入上表。`blog/cmd/mail-worker` 的 35.8% 是入口装配与 `main`，核心状态机在包内文件里由 12 个用例覆盖；`blog/repository` 的 67.5% 含新增的通知投递仓储。覆盖率按语句统计。

### 8.2 `/healthz` 降级（503）

先启动服务（连 `blog_test`），再停库、跑用例、立刻起回：

```bash
docker compose stop db
SMOKE_HEALTHZ_DOWN=1 SMOKE_BASE_URL=http://127.0.0.1:18080 \
  go test -tags smoke -count=1 -v -run '^TestHealthzDatabaseDown$' ./smoke
docker compose start db
```

日志 `/tmp/h4-healthz-20261208-151019.log`，服务日志 `/tmp/h4-healthz-server.log`。

实际结果：

- `--- PASS: TestHealthzDatabaseDown (0.00s)`，`ok blog/smoke 0.468s`，退出码 0。
- 用例断言了 503、错误码 `50301`、统一文案、无 `data`、响应体不出现 `sql`/`postgres`/`password` 等泄漏词。
- 停库约 1 秒后重新启动，`blog-db` 恢复 `healthy`；服务 `/healthz` 从 503 回到 200，无需重启。

### 8.3 SIGTERM 生命周期

```bash
./scripts/check-graceful-shutdown.sh
```

日志 `/tmp/h4-lifecycle-20261208-151010.log`。脚本起两个一次性容器（不碰正在运行的 `blog-outbox-relay` / `blog-transcode-worker`），分别发 SIGTERM。

实际结果，退出码 0：

```text
OK: h4-lifecycle-relay-13821 exit=0 elapsed=0s
OK: h4-lifecycle-worker-13821 exit=0 elapsed=0s
全部通过：relay/worker 收到 SIGTERM 后退出码 0、10s 内退出、日志符合预期
```

### 8.4 容量：10 万文章 / 20 万评论

```bash
SEED_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  bash scripts/seed-large.sh
```

日志 `/tmp/h4-seed-20261208-151034.log`：4.4 秒造出 100 000 posts / 200 000 comments。服务连 `blog_test` 单实例运行，每个接口顺序请求 3 次（间隔 0.6 秒），日志 `/tmp/h4-volume-20261208-151048.log`：

| 请求 | 3 次耗时（秒） | 响应大小 |
|---|---|---:|
| `GET /api/v1/posts?page=1&size=10` | 0.0198 / 0.0174 / 0.0148 | 2 153 B |
| `GET /api/v1/posts?page=5000&size=10` | 0.0243 / 0.0222 / 0.0241 | 2 253 B |
| `GET /api/v1/posts?page=1&size=10&q=seed` | 0.0475 / 0.0452 / 0.0450 | 2 153 B |
| `GET /api/v1/posts/hot?limit=10` | 0.0047 / 0.0024 / 0.0037 | 2 193 B |

全部 200。深分页（第 5000 页，OFFSET 49 990）与首页同量级，搜索走 `pg_trgm` 索引约 45 ms，热门查询约 3 ms。这是单机、无并发、数据刚写入的顺序请求结果，不能当作压测结论（并发压测见 8.7）；数据在测完后已用 `seed_large` 用户级联删除，复查 `posts/comments/users/video_transcodes` 均为 0。

### 8.5 真实 R2 + Kafka 转码链路

用 `.env` 里的真实 R2 凭据（只注入进程环境，未打印密钥与签名 URL），`blog_test` 上完整走一遍：

1. 注册用户 → `POST /api/v1/uploads/presign`（`attachment` / `video/mp4` / 10 990 B）返回 `code=0`，拿到 `file_id=1`。
2. `PUT` 预签名地址：200。
3. `POST /api/v1/uploads/1/complete`：`code=0`，文件状态 `ready`。
4. 一次性 `outbox-relay`（连 `blog_test`）把 outbox 行发布到 Kafka：`published_at` 已写入，`attempts=0`；`video_transcodes` 出现 `queued` 行。
5. 暂停原 `blog-transcode-worker`（它连开发库，避免抢任务或写错库），用一次性容器连 `blog_test`、独立 consumer group 消费：

   ```bash
   docker run -d --name h4-e2e-worker --network homework4_default --env-file .env \
     -e DATABASE_URL='postgres://blog:blog@db:5432/blog_test?sslmode=disable' \
     -e KAFKA_BROKERS=kafka:9092 -e KAFKA_CONSUMER_GROUP=h4-e2e-1512 \
     -e CONFIG_ENV=dev homework4-transcode-worker
   ```

6. 转码完成，`video_transcodes` 变为 `ready`：

   ```text
   status=ready attempts=1 duration_ms=2000 width=320 height=240
   output_bytes=13304 playlist_key=hls/2/1/index.m3u8
   ```

7. `GET /api/v1/files/1/hls/index.m3u8`：200，525 B，`#EXT-X-VERSION:3`，1 个 `#EXTINF` 切片，切片地址带短时签名（未记录）。

服务日志 `/tmp/h4-e2e-server.log`，relay 日志 `/tmp/h4-e2e-relay.log`。收尾：`DELETE /api/v1/files/1` 返回 200；删除一次性 worker；`blog-transcode-worker` 重新启动并处于 `running`；`blog_test` 中 `files` / `outbox` / `video_transcodes` / 测试用户清零。R2 桶内对象是否随 DELETE 立即移除，本次没有单独核验。

### 8.6 多实例限流各自计数

两个进程连同一个 `blog_test`，都显式设置 `RATE_LIMIT_RPS=1`、`RATE_LIMIT_BURST=1`、`RATE_LIMIT_ENABLED=true`：

```bash
CONFIG_ENV=dev DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  KAFKA_BROKERS=127.0.0.1:19092 RATE_LIMIT_RPS=1 RATE_LIMIT_BURST=1 RATE_LIMIT_ENABLED=true \
  PORT=18081 /tmp/h4-app >/tmp/h4-mi2-18081.log 2>&1 &
# 同样参数换 PORT=18082，日志 /tmp/h4-mi2-18082.log
```

对 A（18081）连续发 5 次 `GET /api/v1/posts`，对 B（18082）发 1 次。实际状态码：

```text
A: 200 429 429 429 429
B: 200
```

按日志计数（含启动探活各 1 次 `healthz` 200）：A `200=2 / 429=4`，B `200=2 / 429=0`。说明两个进程的令牌桶互不影响：A 的配额耗尽后，B 仍然放行。这正是迭代 3 已登记的单实例边界——多实例部署时实际阈值是「单实例阈值 × 实例数」。本项只验证限流；布隆过滤只认本实例、consumer 竞争这两项没有在本次执行。

### 8.7 并发压测（本机 curl）

单实例（18080，连 `blog_test`），客户端与服务在同一台机器，用 `xargs -P 20` 并发发请求：

```bash
seq 1 2000 | xargs -P 20 -I{} curl -s -o /dev/null -w '%{http_code}\n' \
  'http://127.0.0.1:18080/api/v1/posts' | sort | uniq -c
seq 1 500  | xargs -P 20 -I{} curl -s -o /dev/null -w '%{http_code}\n' \
  'http://127.0.0.1:18080/api/v1/posts/hot?limit=10' | sort | uniq -c
```

日志 `/tmp/h4-load-20261208-151923.log`，服务日志 `/tmp/h4-load-server.log`。实测：

| 请求 | 并发 | 总耗时 | 吞吐（按总耗时折算） | 状态码 |
|---|---:|---:|---:|---|
| `GET /api/v1/posts` × 2000 | 20 | 6.248 s | 约 320 请求/s | 2000 个全部 200 |
| `GET /api/v1/posts/hot?limit=10` × 500 | 20 | 0.938 s | 约 533 请求/s | 500 个全部 200 |

注意口径：这是 `curl` + `xargs` 的本机并发，不是专业压测工具；没有采样延迟分位数，也没有持续负载下的内存/连接池观测，不能当成容量结论。

### 8.8 R2 返回 5xx

用一个本地 HTTP 服务模拟 S3 端点，对所有方法返回 503（`/tmp/fake_s3.py`，监听 19099），把应用的 `R2_ENDPOINT` 指向它：

```bash
python3 -I /tmp/fake_s3.py 19099 &
CONFIG_ENV=dev DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  R2_ENDPOINT='http://127.0.0.1:19099' PORT=18080 /tmp/h4-app
```

流程：注册 → presign（1024 B，`video/mp4`，HTTP 201，上传地址指向 `http://127.0.0.1:19099`）→ `PUT` 模拟端点（503）→ `POST /api/v1/uploads/8/complete`。实测：

```text
put_http=503
complete_http=500
{"code":50000,"message":"服务器内部错误","request_id":"ccd49b368a995f696765b34655133ec1"}
files: 8|pending|
```

证据文件：`/tmp/h4-r2down2-put.txt`、`/tmp/h4-r2down2-complete-http.txt`、`/tmp/h4-r2down2-complete.json`、`/tmp/h4-r2down2-status.txt`、应用日志 `/tmp/h4-r2down2-server.log`（presign 201、complete 500）。`files` 行保持 `pending`，没有推进到 `ready`；响应体不包含 bucket、endpoint、密钥或签名 URL。这验证了对象存储失败时接口返回统一 500、状态不前进、错误不外泄；没有验证真实 R2 的 5xx 重试节奏与超时边界。

### 8.9 ffmpeg 失败：重试与死信

准备一个 6 000 B 的截断 MP4（能通过 complete 的 `ftyp` 探测，但无法解码），走真实 R2 上传。一次性 worker 连 `blog_test`，consumer group `h4-dlq2-1523`，`TRANSCODE_RETRY_BACKOFF=1s`，`max_attempts` 用默认 3：

```bash
docker run -d --name h4-dlq2-worker --network homework4_default --env-file .env \
  -e DATABASE_URL='postgres://blog:blog@db:5432/blog_test?sslmode=disable' \
  -e KAFKA_BROKERS=kafka:9092 -e KAFKA_CONSUMER_GROUP=h4-dlq2-1523 \
  -e CONFIG_ENV=dev -e TRANSCODE_RETRY_BACKOFF=1s homework4-transcode-worker
```

worker 日志 `/tmp/h4-dlq2-worker.log`（已从容器导出）：

```text
msg=开始转码任务 job_id=4 file_id=6 attempt=1
msg=转码失败，安排重试 job_id=4 file_id=6 attempt=1 error_code=ffmpeg_failed backoff=1s
msg=开始转码任务 job_id=4 file_id=6 attempt=2
msg=转码失败，安排重试 job_id=4 file_id=6 attempt=2 error_code=ffmpeg_failed backoff=1s
msg=开始转码任务 job_id=4 file_id=6 attempt=3
msg=转码失败，进入终态 job_id=4 file_id=6 attempt=3 error_code=ffmpeg_failed
```

数据库与 outbox（`/tmp/h4-dlq2-outbox.txt`）：

```text
video_transcodes: status=failed attempts=3 max_attempts=3 error_code=ffmpeg_failed
outbox 13: topic=video.transcode.dlq attempts=0 已发布
payload: {"job_id": 4, "reason": "ffmpeg_failed", "attempt": 3, "file_id": 6}
```

从 `video.transcode.dlq` 读到的消息（`/tmp/h4-dlq2-message.txt`）：

```text
{"job_id": 2, "reason": "ffmpeg_failed", "attempt": 3, "file_id": 3}
{"job_id": 3, "reason": "ffmpeg_failed", "attempt": 3, "file_id": 4}
{"job_id": 4, "reason": "ffmpeg_failed", "attempt": 3, "file_id": 6}
```

前两条是早先两次故障注入留下的死信；job 3 对应 8.10 中 Kafka 恢复后被 worker 消费的积压任务，也说明恢复后的消息能被正常消费。重试期间每次失败都会再写一条 `video.transcode.jobs` outbox（本次 outbox 共 4 行：首次任务 + 2 次重试 + 1 条死信）。

### 8.10 Kafka 不可用

停掉 Kafka 后仍走真实 R2 上传：

```bash
docker compose stop kafka
# 注册 → presign → PUT → complete（日志 /tmp/h4-kdown2-complete.json）
```

complete 返回 HTTP 200、`code=0`，文件 `status=ready`、`hls_status=queued`：

```json
{"code":0,"message":"ok","data":{"file_id":7,"status":"ready","hls_status":"queued", ...}}
```

此时 outbox 行（`/tmp/h4-kdown2-outbox-down.txt`）未发布，relay 已重试：

```text
id=14 attempts=1 published=f
last_error=发布 kafka 消息 topic=video.transcode.jobs key=7: unable to dial: dial tcp 127.0.0.1:19092: connect: connection refused
```

`docker compose start kafka` 后，同一行在 relay 下一次轮询时发出（`/tmp/h4-kdown2-outbox-up.txt`）：

```text
id=14 attempts=3 published=t
```

`last_error` 仍保留最后一次失败原因（成功发布后不清空），排查时需结合 `published_at` 判断。relay 日志 `/tmp/h4-dlq2-relay.log` 第 75/78/81 行是三次 `attempts+1`，第 84 行是 `published_at=now()`。结论：API 路径不依赖 Kafka，Kafka 故障只影响异步转码的启动时间，恢复后 outbox 自动补发。

### 8.11 头像文档走查（2026-12-10 20:00）

按 `docs/api.md` 的「头像绑定/解绑」与 `docs/runbook.md` §1.10，在 `blog_test` 上用真实 R2 走一遍完整流程（服务 `PORT=18080`，日志 `/tmp/h4-46-app.log`；请求/响应留在 `/tmp/h4-46-*.json`）：

1. `POST /uploads/presign`（`purpose=avatar`，70 字节 PNG）→ 客户端 `PUT upload_url` 返回 200 → `POST /uploads/1/complete` 返回 `200`、`status=ready`、`width=1`、`height=1`；
2. `PUT /users/me {"avatar_file_id":1}` 返回 200，`avatar_url` 为 `https://img.joyminis.com/avatars/1/1`（公开桶地址，未签名）；
3. `DELETE /files/1` 返回 `409`/`40900`，message `文件正在使用或转码中，无法删除`（`attached_at` 删除保护）；
4. `DELETE /users/me/avatar` 返回 200，`avatar_url` 为空字符串；
5. 解绑后再查 `GET /files/1` 返回 `404`/`40400`，确认文件记录已软删。

结论：文档描述的 `avatar_file_id` 获取方式、绑定事务、`attached_at` 删除保护与解绑清理顺序均可复现。

## 9. 3.7 修复后复测（16:50）

第 1–4、7.1 节现以 2026-12-13 23:12 的全量为基线（677 顶层 + 856 子测试，0 失败），本节保留 3.7 修复时的针对性复测作为过程证据。

修复内容：`repository.DeleteIfUnused` 增加 `status IN ('pending','ready')`，`rejected` 行不再被用户 DELETE 改写；`DeletedAt` 已置的行仍走「重复删除幂等」，`queued`/`processing` 仍由 `NOT EXISTS` 子查询挡住。

复测命令与日志：

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./repository -run 'TestFileRepositoryDeleteIfUnused|TestFileRepositoryDeleteFile' -race -count=1 -v
# 日志 /tmp/h4-37-repo-20261208-165010.log

TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./service -run 'Delete|CompleteRace' -race -count=1 -v
# 日志 /tmp/h4-37-svc-20261208-165010.log
```

两包均 `ok`（退出码 0），关键结果：

| 用例 | 结果 | 说明 |
|---|---|---|
| `TestFileRepositoryDeleteIfUnused/rejected_不可删` | PASS | 原失败项，`rows = 0` |
| `TestFileRepositoryDeleteIfUnused/pending_未绑定可删` | PASS | 正常删除路径未被收紧误伤 |
| `TestFileRepositoryDeleteFile/重复删除幂等` | PASS | `deleted` 行仍返回 nil |
| `TestFileRepositoryDeleteFile/并发删除只删一次` | PASS | 竞争下只产生一次更新 |
| `TestFileServiceCompleteRaceLostToDelete` | PASS | 迟到 complete 发现行已删，删除自己复制的 final 对象 |
| `TestFileServiceCompleteRaceLostToJanitor` | PASS | 迟到 complete 发现行已 rejected，同上 |
| `TestFileServiceCompleteRaceLostToComplete` | PASS | 对方已 ready，保留 final 对象 |

结论：3.7 的验收用例全部通过，仓库自动测试的已知红项清零。因为未重跑全量，本报告不把「全量 0 失败」当作结论；等 13.7 收尾重跑全量时，再用新日志整体替换 §2/§3 并删除本节。

## 10. 5.9 修复后复测（16:56）

与 §9 同样的口径：报告主体仍是 19:19 全量，本节只记录 5.9 修复后的针对性复测，不改统计块。

修复内容：`detectMIME` 在 `ftyp` 之后读取 major brand（文件偏移 8–12），`M4A `/`M4B `/`M4P ` 返回 `audio/mp4`，`heic`/`heix`/`heim`/`heis`/`hevc`/`hevx`/`mif1` 返回 `image/heic`，`avif`/`avis` 返回 `image/avif`；未知 brand 仍返回 `video/mp4`，避免误伤 3gp 等合法容器。complete 侧不需要新错误码：探测结果与声明的 `Content-Type` 不一致即 415（`error_code=magic`）。

复测命令与日志：

```bash
go test ./service \
  -run 'TestDetectMIME|TestFileServiceCompleteRejectsAudioOnlyContainer|TestFileServiceCompleteVideoEnqueues|TestFileServiceCompleteMagicMismatch' \
  -race -count=1 -v
# 日志 /tmp/h4-59-20261208-165632.log
```

结果 `ok`（退出码 0），关键用例：

| 用例 | 结果 | 说明 |
|---|---|---|
| `TestDetectMIME/m4a`、`/m4b` | PASS | `audio/mp4`，不再当视频 |
| `TestDetectMIME/heic`、`/heix` | PASS | `image/heic` |
| `TestDetectMIME/avif` | PASS | `image/avif` |
| `TestDetectMIME/mp4_isom`、`/mp4_mp42`、`/mp4_avc1` | PASS | 常见视频 brand 仍为 `video/mp4` |
| `TestDetectMIME/unknown_brand_3gp4` | PASS | 未知 brand 保持旧行为，不误伤 |
| `TestFileServiceCompleteRejectsAudioOnlyContainer/m4a_冒充_mp4` | PASS | 415、不入队、不复制正式对象、`error_code=magic` |
| `TestFileServiceCompleteRejectsAudioOnlyContainer/heic_冒充_png` | PASS | 415、不复制正式对象 |
| `TestFileServiceCompleteVideoEnqueues` | PASS | 正常 mp4 仍入队，未收紧误伤 |
| `TestFileServiceCompleteMagicMismatch` | PASS | 原有伪装类型路径不变 |

另跑 `go test ./service -race -count=1` 整包通过（4.130s）。结论：5.9 的目标用例全绿；同样等 13.7 全量重跑时把本节并入主体后删除。

## 11. 5.11 修复后复测（17:10）

口径同 §9/§10：报告主体仍是 19:19 全量，本节只记录 5.11 修复后的针对性复测。

修复内容：`pkg/storage/r2.go` 的 `GetObject` 与 `Copy` 不再只包一层 `fmt.Errorf`，改为调用 `mapS3Error`，404 统一映射为 `storage.ErrNotFound`；`GetObjectText` 走 `GetObject`，自动跟随。`PutObject` 保持原样（写入失败没有「不存在」语义）。

复测命令与日志：

```bash
go test ./pkg/storage -run TestR2ErrorMapping -race -count=1 -v
# 日志 /tmp/h4-511-20261208-171029.log
```

结果 `ok`（退出码 0）：

| 子用例 | 结果 | 断言 |
|---|---|---|
| `404 映射为 ErrNotFound` | PASS | Head、GetObject、GetObjectText、Copy 的 404 都能被 `errors.Is(err, storage.ErrNotFound)` 识别 |
| `5xx 不当作不存在` | PASS | 500 返回非 nil 错误且不是 `ErrNotFound` |
| `连接中断不当作不存在` | PASS | hijack 后直接断开连接，错误不被误判成 404 |

另跑 `go test ./pkg/storage ./service ./cmd/transcode-worker -race -count=1`，三包均 `ok`。连带影响：`HLSManifest` 现在能拿到 `ErrNotFound`，但 handler 仍统一返回 500，是否透出 404 已在 tasks 5.11 备注，留作后续。

## 12. 6.6 5xx 日志补齐后复测（17:22）

口径同 §9–§11：报告主体仍是 19:19 全量，本节只记录 6.6 的针对性复测。

修复内容：`handlers/errors.go` 的 `respondInternal` 写 `internal_error`，字段为 `user_id/method/path/err`（`request_id` 来自 AccessLog 挂到 logger 的 base attrs）；日志放在超时判断之前，500 与 504 都记录；`middleware/accesslog.go` 的 `attrs` 增加 `user_id`，匿名请求记为 `0`。

复测命令与日志：

```bash
go test ./handlers ./middleware -run 'TestRespondInternalLogsDiagnostics|TestAccessLogUserID' -race -count=1 -v
# 日志 /tmp/h4-66-20261208-172210.log（该次还跑了同前缀的 500/504 映射与访问级别用例）
```

结果 `ok`（退出码 0），新增用例：

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestRespondInternalLogsDiagnostics` | PASS | 500 日志含 `msg=internal_error`、`request_id=trace-6-6`、`user_id=7`、`method=GET`、`path=/files/9` 与原始 `err`；不含 `X-Amz-Signature`/`X-Amz-Credential`/secret |
| `TestAccessLogUserID/已登录带_user_id` | PASS | 已登录请求访问日志出现 `user_id=7` |
| `TestAccessLogUserID/匿名记_user_id=0` | PASS | 匿名请求字段存在且为 `user_id=0` |

另跑 `go test ./handlers ./middleware -race -count=1`（全包），两包均 `ok`（handlers 75.7s、middleware 4.0s）。

504 补测（17:30）：日志上移到超时判断之前后，请求 ctx 已超时仍返回 504/50400，同时写出 `internal_error`。

```bash
go test ./handlers -run TestRespondInternalLogsDeadline -race -count=1 -v
# 日志 /tmp/h4-66-504-20261208-173000.log
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestRespondInternalLogsDeadline` | PASS | 504 日志含 `msg=internal_error`、`request_id=trace-504`、`user_id=9`、`path=/slow` 与原始超时错误 |

## 13. 5.8 修复后复测（17:46）

口径同 §9–§12：报告主体仍是 19:19 全量，本节只记录 5.8 的针对性复测。

修复内容：`storage.Store.PresignPut` 增加 `size` 参数，`pkg/storage/r2.go` 把它放进 `PutObjectInput.ContentLength`，使 `Content-Length` 进入 `X-Amz-SignedHeaders`；实际字节数不符时 R2 返回 `403 SignatureDoesNotMatch`。`service.Presign` 传 `in.SizeBytes`，接口响应形状不变（`method=PUT` + `headers`）。

**走过的弯路**：先实现 S3 POST policy（`content-length-range`），真实 R2 返回 `501 NotImplemented: Presigned post requests are not yet implemented`，该方案不可用；改为签名 Content-Length。

单元测试（`ok`，退出码 0）：

```bash
go test ./pkg/storage ./service ./handlers \
  -run 'TestR2PresignPutSignsSize|TestFileServicePresignSignsDeclaredSize|TestFileServicePresignAvatar|TestFileServicePresignContentTypes|TestUploadHandlerPresignValid' \
  -race -count=1 -v
# 日志 /tmp/h4-58-unit-20261208-174700.log（该次还跑了同批次其余 presign 用例）
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestR2PresignPutSignsSize` | PASS | `X-Amz-SignedHeaders` 含 `content-length` 与 `content-type`；1024 与 2048 生成不同签名 |
| `TestFileServicePresignSignsDeclaredSize` | PASS | 同一类型声明 4000 / 1 MiB / 2 MiB，传给存储层的 size 分别等于声明值 |
| `TestFileServicePresignAvatar` | PASS | `method=PUT`、`headers.Content-Type`、签名调用 size=1024 |
| `TestFileServicePresignContentTypes` | PASS | 8 种组合的 TTL 与 size（边界值=类型上限） |
| `TestUploadHandlerPresignValid` | PASS | 响应 `method=PUT`，`headers.Content-Type` 与请求一致 |

真实 R2 复测（临时程序，验收后删除）：

```text
PUT 2048 bytes -> 403
PUT 1024 bytes -> 200
# 日志 /tmp/h4-58-r2-20261208-174600.log
```

声明 1024 字节时：实传 2048 被 R2 以签名不匹配拒绝，恰好 1024 成功。

## 14. 8.4 janitor 停机取消在途轮次复测（18:08）

口径同 §9–§13：报告主体仍是 19:19 全量，本节只记录 8.4 的针对性复测。

修复内容：`runFileJanitor` 参数由 `stop <-chan struct{}` 改为可取消的 `ctx context.Context`；调用处创建 `janitorCtx` 并在停机 `defer` 里 `janitorCancel()`。每轮 `roundCtx` 从 `janitorCtx` 派生（`WithTimeout(ctx, 30s)`），因此停机时在途的 `RunOnce`（`ClaimExpiredPending` / `store.Delete`）立即收到取消；`ctx.Err() != nil` 时直接返回，不再把停机取消记成「清理过期上传失败」。

修复前：SIGTERM 后最多要等在途轮次跑满 30s 超时，`janitorWG.Wait()` 才能返回，期间也无法先关连接池。

单元测试（`ok`，退出码 0）：

```bash
go test -race -count=1 -v ./internal/app
# 日志 /tmp/h4-84-20261208-180819.log
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestRunFileJanitorCancelsInFlightRound` | PASS（0.01s） | `RunOnce` 阻塞在 `<-ctx.Done()`；取消后 1s 内循环返回，`RunOnce` 收到的 `ctx.Err()` 非 nil，日志无「清理过期上传失败」 |
| `TestRunFileJanitorStopsOnSignal` | PASS（0.04s） | 取消后退出，退出后不再触发 `RunOnce` |
| `TestRunFileJanitorNilReturnsImmediately` | PASS | `nil` runner 立即返回 |

静态检查：`go vet ./internal/app` 无输出（曾报 `lostcancel`，`janitorCancel` 声明移入 `if d.janitor != nil` 后消除）。

## 15. 9.7 outbox 索引与排序修复后复测（19:02）

口径同 §9–§14：报告主体仍是 19:19 全量，本节只记录 9.7 的针对性复测。

修复内容：

- `repository/outbox.go` 的 `ProcessPending` 排序 `ORDER BY id` → `ORDER BY available_at, id`，复用已有部分索引 `idx_outbox_pending (available_at, id) WHERE published_at IS NULL`。
- `DeletePublishedBefore` 子查询排序 `ORDER BY id` → `ORDER BY published_at, id`，并使用新部分索引 `idx_outbox_published (published_at, id) WHERE published_at IS NOT NULL`（`000006_files` up/down 同步）。

数据量复测：临时 schema 灌 1M 行 outbox（90 万已发布、10 万待发布），`ANALYZE` 后跑 `EXPLAIN (ANALYZE, BUFFERS)`，日志 `/tmp/h4-97-explain-20261208-190217.log`。

| 查询 | 修复前 | 修复后 |
|---|---|---|
| `ProcessPending`（LIMIT 100） | pkey，过滤 90 万已发布行，81.0ms / 12690 buffers | `idx_outbox_pending` Index Scan，0.46ms / 102 buffers，免排序 |
| `DeletePublishedBefore`（LIMIT 100，7 天前） | pkey，过滤 60.5 万行，67.5ms / 8528 buffers | `idx_outbox_published` Index Only Scan，0.04ms / 5 buffers，免排序 |

单元测试（`ok`，退出码 0）：

```bash
TEST_DATABASE_URL=... go test -race -count=1 ./repository ./migrations
# 日志 /tmp/h4-97-race.log
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestOutboxRepositoryProcessPendingOrdersByAvailableAt` | PASS | 三行 id 顺序与到点顺序相反时，发布顺序为 `b,c,a`（available_at 升序） |
| `TestOutboxRepositoryDeletePublishedBeforeDeletesOldestFirst` | PASS | batch=1 时删除 published_at 更早的行，较新的留给下一批 |
| `TestMigrationUpDownUp` / `TestMigration000005DownKeepsData` | PASS | `idx_outbox_published` 存在、`indisvalid=true`，定义为 `(published_at, id) ... WHERE published_at IS NOT NULL` |

说明：复测前连跑两次 `./repository ./migrations` 出现过一次 `000005` 的 `CREATE INDEX CONCURRENTLY` 报 `relation "posts" does not exist`（两个包并行重建 schema 的瞬时竞争，之后连续 4 次单跑/并行均通过，未再复现）；13.7 全量重跑会一并观察。

## 16. 10.11 HLS manifest 切片数上限复测（19:16）

口径同 §9–§15：报告主体仍是 19:19 全量，本节只记录 10.11 的针对性复测。

修复内容：`service/file.go` 的 `rewriteHLSManifest` 增加 `maxHLSSegments = 10000`，每遇到一个合法切片行先计数，超过上限立即返回 `ErrManifestInvalid`，不再继续调用 `PresignGet`。超限错误在 handler 走默认分支（500 + `respondInternal` 的 5xx 日志），该映射已有 `TestUploadHandlerHLSManifestIllegalLine` 覆盖，未新增 handler 用例。

测试（`ok`，退出码 0，日志 `/tmp/h4-1011-20261208-191651.log`）：

```bash
TEST_DATABASE_URL=... go test -race -count=1 -v -run 'TestFileServiceHLSManifest' ./service
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestFileServiceHLSManifest` | PASS | 正常 manifest 逐段签名、注释保留、TTL 6h、读私有桶 |
| `TestFileServiceHLSManifestSegmentCap/恰好等于上限` | PASS | 10000 段成功，`PresignGet` 恰好 10000 次 |
| `TestFileServiceHLSManifestSegmentCap/超过上限` | PASS | 10001 段返回 `ErrManifestInvalid`，签名次数 ≤ 10000 |
| `TestFileServiceHLSManifestSegmentCap/远超上限` | PASS | 50000 段返回 `ErrManifestInvalid`，签名次数 ≤ 10000（不随行数增长） |
| `TestFileServiceHLSManifestRejectsIllegalLines` | PASS | 非法行仍整体拒绝、零签名 |
| `TestFileServiceHLSManifestStatus` / `TestFileServiceHLSManifestFailures` | PASS | 状态与存储失败路径无回归 |

包级回归（`ok`，退出码 0，日志 `/tmp/h4-1011-svc-20261208-191659.log`）：`go test -race -count=1 ./service ./handlers`，`blog/service 26.8s`、`blog/handlers 75.5s`，全部通过。

## 9. 迭代 4 验收（9.1–9.8，2026-12-10）

本节是 `add-user-system` 第 9 组的逐项证据。自动化用例跑在 `blog_test`（schema 隔离）上；迁移与数据量演练只连独立演练库 `blog_mig_life`、`blog_mig_dup`、`blog_vol`，**从未连接开发库 `blog`**。命令可直接复现，手工 drill 的数字来自当次终端输出。

### 9.1 权限矩阵

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test -race -count=1 -run 'TestPostPermissionMatrix|TestAdminCommentRoutesForbiddenOnExistingComment' ./handlers -v
# ok blog/handlers 9.4s
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestPostPermissionMatrix` | PASS | 普通用户改删他人已发布 403/`40300`、他人草稿 404（不暴露存在性）；admin 改删他人草稿/已发布 200 且 `status`/`user_id` 不变；admin 改删不存在/已软删 404；响应不含 email/role/password/avatar_file_id/deleted_at |
| `TestAdminCommentRoutesForbiddenOnExistingComment` | PASS | 评论真实存在时普通用户仍 403，落库状态保持 pending |

伪造 `role`/`status`/`user_id`、改密后旧 token 401 复用既有用例（`TestUpdatePostForgeFieldsIgnored`、`TestCreateCommentIgnoresForgedFields`、`TestUserHandlerUpdateProfileIgnoresProtectedFields`、`TestUserHandlerChangePassword`）。

### 9.2 审核状态机并发

```bash
TEST_DATABASE_URL='...' go test -race -count=1 -run 'TestReviewCommentConcurrentMixed|TestAdminCommentReviewConcurrentMixed' ./service ./handlers -v
# blog/service 3.0s，blog/handlers 7.3s，均为 ok
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestReviewCommentConcurrentMixed` | PASS | 20 goroutine × 50 轮 approve/reject 混合；每轮恰好 1 个成功，其余 `ErrCommentAlreadyReviewed`；库内终态等于赢家，反向再审仍失败 |
| `TestAdminCommentReviewConcurrentMixed` | PASS | 真实 router 每轮 1 个 200 + 19 个 409，无其他状态码；无 DATA RACE |

### 9.3 头像绑定对抗

```bash
TEST_DATABASE_URL='...' go test -race -count=1 -run 'TestUserHandlerUpdateProfileAvatarInvalid|TestUserHandlerDeleteAvatarThenDeleteFile|TestUserHandlerReplaceAvatarLeavesSingleAttachment' ./handlers -v
# ok blog/handlers 143.6s（同次还跑了 ./service ./repository：67.2s / 20.8s）
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestUserHandlerUpdateProfileAvatarInvalid` | PASS | 他人文件、`attachment`/`pending`/`rejected`、已软删、`file_id=0`、不存在文件分别 404/400；每个子用例都断言 nickname 与 `avatar_file_id` 未被半截写入 |
| `TestUserHandlerDeleteAvatarThenDeleteFile` | PASS | 绑定→解绑→`/files/{id}` 连删两次均 200；文件行已软删且 `status=deleted` |
| `TestUserHandlerReplaceAvatarLeavesSingleAttachment` | PASS | 连续换两个头像后全表只剩 1 个非空 `attached_at`；旧文件软删；`avatar_url` 只含公开 CDN 前缀，无 `incoming/`、`X-Amz` 或查询串 |

### 9.4 迁移生命周期

演练库：`blog_mig_life`（空库与带数据 up/down）、`blog_mig_dup`（重复邮箱失败）、`blog_vol`（10 万用户 + 20 万 pending 评论与中断恢复）。主要命令：

```bash
export DRILL_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_mig_life?sslmode=disable'
DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate up
DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate version   # version=7 dirty=false
DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate down 1
# 造 2 用户（含大小写邮箱）/1 文章/3 评论（2 pending）后：
DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate up        # 0.136s

# 重复邮箱：blog_mig_dup 在版本 6 先造 Dup@Example.com 与 dup@example.com
DATABASE_URL="$DRILL_DUP_URL" go run ./cmd/migrate up             # exit=1
DATABASE_URL="$DRILL_DUP_URL" go run ./cmd/migrate version        # version=7 dirty=true
# 按 docs/runbook.md §3.3 恢复：
#   DROP INDEX CONCURRENTLY IF EXISTS users_email_lower_uidx;
#   go run ./cmd/migrate force 6
#   go run ./cmd/migrate up
```

| 场景 | 结果 |
|---|---|
| 空库全量 up | `version=7 dirty=false`；`nickname`/`role` NOT NULL、`users_role_check` 存在；`users_email_lower_uidx`、`idx_comments_pending_created_at_id` 均 `indisvalid=t`；旧 `idx_users_email` 已删 |
| 版本 6 带数据 up | 0.136s 到 7；`nickname=username`、`role=user`、可选列为空、0 行 NULL |
| 重复大小写邮箱 | up 退出 1、`version=7 dirty=true`、`users_email_lower_uidx indisvalid=f`；去重并按 runbook 恢复后 7 干净、两索引 `t`；再插 `DUP@example.com` 被唯一索引拒绝 |
| `CONCURRENTLY` 中断 | 执行中按 `pg_locks` 的 `ShareUpdateExclusiveLock` 定位后端并用 `pg_cancel_backend` 取消 → 退出 1、7 dirty、`idx_users_email=t`/`users_email_lower_uidx=f`；恢复后两索引 `t`，行数保持 100000/200000、0 行 NULL |
| down/up | `down 1` 回到 6 且数据保留、旧索引恢复；`up` 再回 7。`blog_vol` 完整 6→7 计时 **1.713s** |

### 9.5 数据量

`blog_vol`（10 万用户 + 20 万 pending 评论）上执行 `EXPLAIN (ANALYZE, BUFFERS)`，查询与 GORM 生成的一致（含 `deleted_at IS NULL` 与 `EXISTS posts` 过滤）：

| 查询/接口 | 结果 |
|---|---|
| 审核队列数据查询 | `Index Scan using idx_comments_pending_created_at_id`，20 行，`Execution Time: 0.090 ms`，`shared hit=6` |
| `count(*)` | `Parallel Seq Scan`，**20.378 ms**（20 万 pending 全量计数，已登记为已知成本） |
| `GET /admin/comments/pending?page=1&size=20` | 200，4313 bytes，23.9 ms |
| `GET /admin/comments/pending?size=1000` | size 夹到 100：200，20953 bytes，16.0 ms，`total=200000`，`items=100` |
| SQL 条数 | 每个队列请求恰好 4 条（鉴权 token_version/role、count、`users` 预加载 IN、评论列表），与 page size 无关，无 N+1 |

启动方式：`PORT=18081 UPLOAD_ENABLED=false DATABASE_URL=... go run .`，注册后手动 `UPDATE users SET role='admin'` 提权；日志在 `/tmp/vol-app.log`。

### 9.6 依赖故障

```bash
TEST_DATABASE_URL='...' go test -race -count=1 \
  -run 'TestUserHandlerAvatarFileRepoUnavailableThenRecovers|TestUserHandlerAuthDatabaseFailureThenRecovers|TestUserHandlerPasswordExtremes' \
  ./handlers -v
# ok blog/handlers 6.417s
```

| 用例 | 结果 | 断言 |
|---|---|---|
| `TestUserHandlerAvatarFileRepoUnavailableThenRecovers` | PASS | GORM 查询回调只让 `files` 报错 → 500/`50000`，响应不含 SQL/错误细节；nickname、`avatar_file_id`、`attached_at` 均不变；移除回调后同一请求 200 并成功绑定 |
| `TestUserHandlerAuthDatabaseFailureThenRecovers` | PASS | `users` 查询失败 → 受保护接口 503/`50301`（不伪装 401），无泄漏；移除回调后同一 token 立即 200 |
| `TestUserHandlerPasswordExtremes` | PASS | 10KB 密码登录/注册/改密（旧、新）全部 400/`40000`；25 个汉字（75 字节）登录 400；不泄露 `bcrypt`/`72`/`bytes` |

### 9.7 观测（request_id 与日志脱敏）

```bash
TEST_DATABASE_URL='...' go test -race -count=1 \
  -run 'TestUserObservabilityForbiddenRequestID|TestUserObservabilityConflictRequestID|TestUserObservabilityUnavailableRequestID|TestUserObservabilityInternalErrorRequestID|TestUserObservabilityPasswordChangeRequestID' \
  ./handlers -v
# 5 个用例全 PASS，包内合计 9.790s

TEST_DATABASE_URL='...' go test -race -count=1 ./handlers ./router ./middleware
# blog/handlers 148.994s、blog/router 4.163s、blog/middleware 5.096s，全部 ok
```

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestUserObservabilityForbiddenRequestID` | 403 非管理员队列 | PASS：响应头、响应体、访问日志三处 `request_id` 一致；WARN；无密码/token |
| `TestUserObservabilityConflictRequestID` | 409 删除已绑定头像文件 | PASS：三处一致；WARN；日志无 `incoming/`、`avatars/`、`X-Amz` |
| `TestUserObservabilityUnavailableRequestID` | 503 文件服务关闭绑头像 | PASS：三处一致；ERROR |
| `TestUserObservabilityInternalErrorRequestID` | 500 `files` 查询故障 | PASS：`msg=internal_error` 错误日志与访问日志同 rid；响应不含 `files db down` |
| `TestUserObservabilityPasswordChangeRequestID` | 200 改密成功 | PASS：三处一致；INFO；日志无新旧密码、token、`old_password`/`new_password` |

### 9.8 不适用项

见 §5.5：分布式锁、MQ、跨实例会话/缓存、多机房、敏感词策略均写明不适用原因与补测条件；未执行任何 probe，也未判定为 PASS。

### 9.9 已知边界

- 9.4/9.5 是手工 drill，不进入 `go test`；数据库版本、数据分布或部署形态变化后需要重跑。
- 审核队列的 `count(*)` 在 20 万 pending 下约 20 ms，分页越深总耗时越接近这个数；未做 keyset 分页或计数缓存。
- 9.7 只验证单进程同步日志；异步队列（`logqueue`）满时丢弃与 5xx 同步写的既有用例见 TC-MW-008–010，本轮未重复压测。
- handler 测试引擎把请求超时放宽到 30s、上传超时放宽到 60s（`handlers/auth_test.go`）。handler 用例不验证超时中间件，全量并行跑时 bcrypt 偶尔会超过默认 3s，曾把 `TestPostWriteInternalError` 的登录步骤误伤成 504；超时映射本身仍由 `middleware`/`router` 的既有用例覆盖。
- §5.5 所列能力没有实现，因此也没有对应的 probe 或测试。

## 17. 迭代 4.5a 通知链路（2026-12-11）

实现阶段的分包验证完成后，第 9 组已跑全量，统计并入第 2 节本次运行（2026-12-11 20:57）。

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test -race -count=1 -v ./cmd/mail-worker ./pkg/mailer ./repository ./config ./models
# 日志 /tmp/h4-mail-20261211.log，五个包全部 ok
```

**mail-worker（`cmd/mail-worker`）**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestWorkerSendsAndMarksSent` | 正常领取 → 渲染 → 发送 → `sent` | PASS |
| `TestWorkerDuplicateMessageIsCommitted` | 重复消息 Claim 0 行，直接 Commit | PASS |
| `TestWorkerMalformedMessageIsCommitted` | 坏 JSON / `delivery_id=0` 不阻塞分区 | PASS |
| `TestWorkerRetryBackoffSequence` | 1m/5m/15m 退避与延迟 outbox | PASS |
| `TestWorkerExhaustedAttemptsGoesToDLQ` | 4 次耗尽 → `failed` + DLQ | PASS |
| `TestWorkerPermanentFailureGoesToDLQ` | 不可重试错误直接终态 | PASS |
| `TestWorkerRenderErrorIsPermanent` | 模板渲染失败按永久失败 | PASS |
| `TestWorkerShutdownDoesNotConsumeAttempts` | 停机取消发送不调 `Fail` | PASS |
| `TestWorkerClaimFailureReturnsError` | Claim 数据库错误上报并重试 | PASS |
| `TestWorkerMarkSentFailureReturnsError` | 状态写回失败不 Commit | PASS |
| `TestWorkerFailWriteErrorReturnsError` | `Fail` 写回失败上报 | PASS |
| `TestWorkerLogsDoNotLeakSensitiveData` | 日志无邮箱明文/正文/密码 | PASS |

**模板与 mailer（`pkg/mailer`）**

四类事件渲染、审核 approved/rejected 映射、非法输入、敏感字段不进邮件、Message-ID 确定性等用例全部通过：`TestRenderRegisterWelcome`、`TestRenderLoginAlert`、`TestRenderPasswordChanged`、`TestRenderCommentModeration`、`TestRenderRejectsUnknownEventType`、`TestRenderRejectsMissingOrInvalidPostID`、`TestRenderRejectsUnknownModerationStatus`、`TestRenderIgnoresSensitiveExtraData`、`TestRenderAllKnownEventsHaveTemplates`、`TestMessageIDForIsDeterministic`；SMTP 与错误分类：`TestPermanentNilReturnsNil`、`TestPermanentWrapsAndUnwraps`、`TestIsRetryable`、`TestNewSMTPValidatesOptions`、`TestSMTPRejectsInvalidRecipientAsPermanent`、`TestSMTPRcpt5xxIsPermanent`、`TestSMTPRcpt4xxIsRetryable`、`TestSMTPSendBuildsMultipartMessage`、`TestSMTPTimesOutOnSilentServer`；fake 的 `TestFakeRecordsSentMessages`、`TestFakeConcurrentSends`、`TestFakeFailWithRecordsNothing`、`TestFakeReset`。

**仓库与配置**

| 包 | 覆盖点 | 结果 |
|---|---|---|
| `repository` | `TestNotificationRepositoryClaim`、`TestNotificationRepositoryMarkSent`、`TestNotificationRepositoryFail`、`TestNotificationRepositoryRecoverStale`、`TestNotificationRepositoryDeleteTerminalBefore`、`TestNotificationEventConstructors`、`TestUserRepositoryCreateWithEvent`、`TestUserRepositoryIncrementTokenVersionWithEvent`、`TestUserRepositoryChangePasswordWithEvent`、`TestCommentRepositoryReviewWithEvent` | ok |
| `service` | `TestRegisterRegistersVerifyDelivery`、`TestLoginRegistersAlertDelivery`、`TestChangePasswordRegistersDelivery`、`TestReviewCommentRegistersModerationDelivery`、`TestReviewCommentConcurrentRegistersOnce` | ok |
| `config` | `TestLoadMailDefaults`、`TestLoadMailEnvOverride`、`TestLoadMailValidation`、`TestLoadMailDisabledAllowsBlankSMTP`、`TestMailRetrySchedule` | ok |
| `models` | `TestNotificationDeliveryTableName`、`TestNotificationDeliveryStatusConstants`、`TestNotificationEventTypeConstants`、`TestNotificationDeliveryJSONOmitsSensitiveFields` | ok |
| `cmd/outbox-relay` | `TestRelayTickPublishesNotificationMail`、`TestRelayTickSkipsFutureNotificationRow` | ok |

**集成验收（2026-12-11，宿主机演练）**

Docker Hub 在本机 daemon 侧不可达，Mailpit 镜像拉取失败；改用 `go install github.com/axllent/mailpit@v1.21.8` 构建的二进制监听 `127.0.0.1:1025/8025`，API 与 mail-worker 以宿主机进程运行，db/kafka/relay 仍用 compose。演练后已停掉临时进程并清理测试用户、文章、评论与投递行。

| 场景 | 操作 | 结果 |
|---|---|---|
| 9.1 欢迎信 | 新用户注册 | 201；Mailpit 收到「欢迎加入博客」；投递 `sent` |
| 9.2 四类事件 | 登录、改密、发评论后管理员审核 | 收到「新登录提醒」「密码已修改」「评论审核结果」，加上欢迎信共四类 |
| 9.3 SMTP 停机 | 停 Mailpit 后注册 | 注册仍 201；投递 `pending attempts=1`，`next_run_at≈+58s`，`last_error` 为连接拒绝；恢复并快进到点后 `sent attempts=2` |
| 9.4 Kafka 停机 | 停 `blog-kafka` 后注册 | 注册仍 201；投递 `pending attempts=0`，outbox 未发布；Kafka 恢复后 relay 补发，`sent attempts=1` |
| 9.5 stale 回收 | 插入 `processing attempts=1 locked_at=now()-5m` | janitor 下一轮改回 pending 并补 outbox；最终 `sent attempts=2`，未重复消耗 |
| 9.7 安全 | grep worker 日志、查 outbox payload | 邮箱/密码 0 命中；payload 全是 `{"delivery_id": N}` |

**100 万投递行 `EXPLAIN (ANALYZE, BUFFERS)`（`blog_test`）**

| 查询 | 计划 | 耗时 |
|---|---|---|
| Claim by `id` | `Index Scan using idx_notification_deliveries_claim` | 7.8 ms（冷缓存；命中后亚毫秒） |
| 到点 pending 批扫 `ORDER BY next_run_at,id LIMIT 100` | 同一部分索引 | 0.8 ms |
| 清理终态 1000 行/批（事务内回滚） | `Seq Scan` + `DELETE` | 4.0 ms |
| 25 万 pending 计数 | `Index Only Scan`（250k heap fetch） | 174 ms |

结论：Claim 与到点扫描走 `(next_run_at,id)` 部分索引；清理按批 1000 行可控，但当前无 `(status,updated_at)` 索引，数据量与保留期继续增长后应补索引或改为按 id 游标删除。



## 18. 迭代 4.5b 邮箱验证（2026-12-13）

实现完成后跑了一次全量；第 2 节统计块即本次运行。新增/改名的用例全部来自 `/tmp/h4-full.log`，均在 `-race` 下 PASS。

**token（`pkg/token`）**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestNewTokenPair` | 32 字节随机、43 字符 base64url 明文 + SHA-256 哈希 | PASS |
| `TestNewTokenPairRandom` | 连续生成不重复 | PASS |
| `TestHashStable` | 同一明文哈希稳定，可直接查库 | PASS |

**仓库（`repository`）**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestVerificationCreateTokenFirstTime` | 首次签发写库 | PASS |
| `TestVerificationCreateTokenInvalidatesOld` | 新 token 作废旧 token | PASS |
| `TestVerificationCreateTokenPartialUniqueIndex` | 部分唯一索引：每用户最多一个未使用 token | PASS |
| `TestVerificationFindLatestTokenByUser` | 冷却查询取最新一条 | PASS |
| `TestVerificationConsumeToken` | CTE 条件更新：消费 token 与标记用户同一语句 | PASS |
| `TestVerificationConsumeTokenConcurrent` | 并发消费只有一条成功 | PASS |
| `TestUserRepositoryCreateEvent` | 注册事务内登记投递 | PASS |

**service**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestVerifyEmailSuccess` | 有效 token → 用户 `email_verified_at` 落库 | PASS |
| `TestVerifyEmailSingleUse` | 同一 token 第二次失败 | PASS |
| `TestVerifyEmailRejectsInvalidTokens` | 缺失/乱码/过期/已用统一错误 | PASS |
| `TestVerifyEmailConcurrentOnlyOneSucceeds` | 并发点同一链接只成功一次 | PASS |
| `TestLoginRejectsUnverifiedEmail` | 密码正确但未验证 → 40301，不签 JWT | PASS |
| `TestResendVerificationSuccess` | 凭据正确登记新投递 | PASS |
| `TestResendVerificationVerifiedUserNoop` | 已验证账号不登记投递 | PASS |
| `TestResendVerificationRejectsBadInput` | 账号不存在/密码错误统一 401 | PASS |
| `TestResendVerificationCooldown` | 60 秒冷却期内 429 | PASS |
| `TestResendVerificationConcurrentOnlyOneAllowed` | 并发重发只放行一次 | PASS |
| `TestResendVerificationOldTokenInvalidAfterWorkerSend` | 重发后旧链接失效 | PASS |
| `TestRegisterRegistersVerifyDelivery` | 注册事件改为 `register_verify` | PASS |

**handlers**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestVerifyEmailHandlerSuccess` | 200/code=0，响应不回显 token 与哈希，随后登录放行 | PASS |
| `TestVerifyEmailHandlerRejectsInvalidTokens` | 四种无效输入统一 400/40000 文案 | PASS |
| `TestVerifyEmailHandlerLogsDoNotLeakToken` | 访问日志只记 path，无 query token | PASS |
| `TestLoginHandlerRejectsUnverifiedEmail` | 403/40301，message 固定，无 token | PASS |
| `TestResendVerificationHandlerSuccess` | 200/data=null，登记一条重发投递 | PASS |
| `TestResendVerificationHandlerRequiresPOST` | GET 同路径 405 | PASS |
| `TestResendVerificationHandlerRejectsBadInput` | 输入错误 400/401；账号不存在与密码错误 message 完全一致 | PASS |
| `TestResendVerificationHandlerVerifiedUserNoop` | 已验证 200 且不登记投递 | PASS |
| `TestResendVerificationHandlerCooldown` | 429/42900 + `Retry-After: 60`，冷却后放行 | PASS |

**日志脱敏（`db`）**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestWithSlogLoggerRedactsEmailInRawSQL` | `Raw(...).Scan` 日志路径：邮箱本地部分脱敏为 `a***@example.com` | PASS |
| `TestWithSlogLoggerRedactsBcryptHash` | Raw SQL 日志里的 bcrypt 哈希只保留算法与 cost 前缀 | PASS |

**模型与迁移**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestEmailVerificationTokenJSONOmitsTokenHash` | token 行序列化不暴露哈希 | PASS |
| `TestMigration000009Backfill` | 存量用户回填 `email_verified_at`，四个索引存在 | PASS |

**mail-worker 与 mailer**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestWorkerRegisterVerifyIssuesToken` | 发送时签发 token 并落哈希，邮件含链接 | PASS |
| `TestWorkerRegisterVerifyRetryRenewsTokenAndMessageID` | 重试重新签发 token，Message-ID 随哈希变化 | PASS |
| `TestWorkerRegisterVerifyTokenFailureRetries` | token 写库失败按可重试处理 | PASS |
| `TestWorkerRegisterVerifyLogsDoNotLeakToken` | worker 日志无明文 token | PASS |
| `TestRenderRegisterVerify` | 注册验证模板渲染 `verify_url` | PASS |
| `TestRenderRegisterVerifyRejectsMissingURL` | 缺 `verify_url` 渲染失败 | PASS |
| `TestMessageIDForVerifyChangesWithToken` | `delivery_id + token_hash` 派生 Message-ID | PASS |

**端到端（`cmd/mail-worker`）**

`TestRegisterVerifyLoginEndToEnd`：隔离 schema 内注册 → 捕获 `register_verify` 邮件并解析链接 → 断言邮件明文 token 的哈希与库中一致且库中无明文 → 调用验证接口 → 登录 200 拿 JWT。PASS。

**集成演练**

Mailpit 实收、SMTP 停机重试、消费端停机补发、10 万行 `EXPLAIN` 见 `docs/mail-flow.md` 第十节（2026-12-13 手工演练记录）。

## 19. 迭代 5 标签系统（2026-12-14）

第 2 节统计块即本次全量运行；下列用例全部来自 `/tmp/h4-tags-full.log`，均在 `-race` 下 PASS。`TestTagFilterQueryPlanUsesIndex` 带 `perf` 构建标签，单独运行，不计入全量统计。

**模型与迁移**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestPostTagsMany2ManyMapping` | `Post.Tags` 映射 `post_tags` 连接表，字段与主键正确 | PASS |
| `TestTagsMigrationUpDownUp` | 迁移 000010 up → down → up 幂等，索引与唯一约束存在 | PASS |
| `TestPostTagsCompositePrimaryKey` | 复合主键拒绝重复 `(post_id, tag_id)` | PASS |
| `TestPostTagsCascadeOnPostDelete` | 删除文章级联清理 `post_tags` | PASS |

**仓库（`repository`）**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestTagUpsertCreatesAndReuses` | 批量 `ON CONFLICT` upsert：同名复用、新名创建 | PASS |
| `TestTagListCountsOnlyPublished` | 标签列表只统计 published 且未软删文章 | PASS |
| `TestTagListEmptyReturnsEmptySlice` | 无标签时返回空切片而非 nil | PASS |
| `TestCreatePostWithTagsAtomic` | 文章与标签关联在同一事务提交 | PASS |
| `TestUpdatePostTagsTriState` | `nil` 不动、`[]` 清空、非空整体替换 | PASS |
| `TestUpdatePostWithTagsRollbackOnFailure` | 文章更新失败时标签改动回滚 | PASS |
| `TestPostReadPreloadsTagsWithoutNPlusOne` | 列表/详情用一次 `IN` 预加载标签，无 N+1 | PASS |
| `TestListPostsFilteredByTag` | `?tag=` 精确匹配且只返回 published | PASS |
| `TestListPostsTagAndSearchCombined` | 标签与关键词组合筛选 | PASS |
| `TestListPostsTagTotalMatchesItems` | total 与分页条件同口径，复合主键不重复计数 | PASS |
| `TestConcurrentTagUpsertSameName` | 50 goroutine 并发建同名标签只产生 1 行 | PASS |
| `TestConcurrentTagReplace` | 50 goroutine 并发替换同一文章标签，无 500/无部分写入 | PASS |
| `TestCreatePostTagsRollbackOnFailure` | 标签写入失败时文章不落库 | PASS |
| `TestUpdateTagsRollbackOnPostFailure` | 文章更新失败时标签与关联均不变 | PASS |
| `TestListPostsQueryCountBounded` | 页大小 1/5/10 时 SQL 条数恒定，不随页大小增长 | PASS |
| `TestTagFilterQueryPlanUsesIndex` | 10 万文章 `EXPLAIN (ANALYZE, BUFFERS)` 命中 `idx_post_tags_tag_id`；筛选 total=1000，10 条列表 5.95ms（`go test -tags=perf`） | PASS |

**service**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestNormalizeTagNames` | 去首尾空白、折叠空白、小写、去重、1–30 rune、拒绝控制字符 | PASS |
| `TestCreatePostWithTags` | 创建文章时归一化并写入标签 | PASS |
| `TestUpdatePostTagsNilEmptyReplace` | 服务层 nil/空/非空三种更新语义 | PASS |
| `TestListPostsInvalidTagParam` | 超长/控制字符标签参数返回 `ErrInvalidInput` | PASS |
| `TestGetPostDetailWithTags` | 详情返回按名称排序的标签 | PASS |
| `TestPostDetailCacheIncludesTags` | 详情缓存快照包含标签 | PASS |
| `TestPostDetailCacheInvalidatedAfterTagUpdate` | 更新标签后详情缓存失效 | PASS |
| `TestListTagsOrderByCountThenName` | 标签列表按文章数倒序、名称升序 | PASS |
| `TestListTagsEmptyReturnsEmptySlice` | 空列表返回空切片 | PASS |
| `TestTagFilterInvalidParamNoQuery` | 非法标签参数在查库前拒绝（关闭连接池仍返回输入错误） | PASS |

**handlers**

| 用例 | 场景 | 结果 |
|---|---|---|
| `TestPostDTOIncludesTags` | 详情/摘要 DTO 含 `tags` 且按名称排序 | PASS |
| `TestPostDTOEmptyTagsSerializesAsArray` | 空标签序列化为 `[]` 而非 `null` | PASS |
| `TestCreatePostHTTPWithTags` | 创建接口接受 `tags`，响应回显归一化结果 | PASS |
| `TestUpdatePostHTTPTagsTriState` | 更新接口 nil/空/非空语义 | PASS |
| `TestListPostsHTTPTagFilter` | 列表接口 `?tag=` 筛选 | PASS |
| `TestGetTagsHTTP` | `GET /api/v1/tags` 返回 `{items:[{name,post_count}]}` 且按计数倒序 | PASS |
| `TestTagsEndToEnd` | 创建带标签 → 列表/详情/热门返回 → `?tag=` 筛选 → 替换/清空 → 删除后计数变化 | PASS |
| `TestTagFilterExcludesDraftsAndDeleted` | 草稿与软删文章不进入筛选结果和计数 | PASS |
| `TestTagResponseNoInternalFields` | 响应不含 `tag_id`/`post_id` 等内部字段 | PASS |


## 18. 迭代 6a 接口生产化（2026-12-14 18:06）

### 18.1 新增自动化用例

全量日志 `/tmp/h4-6a-full.log` 中以下 20 个顶层用例全部 PASS。

| 用例 ID | 场景 | 自动化用例 | 本次实际 |
|---|---|---|---|
| TC-6A-001 | CORS origin 列表拆分与去重 | `TestCORSAllowedOriginList` | PASS |
| TC-6A-002 | CORS origin 格式校验拒绝 `*`/路径/尾斜杠 | `TestValidateCORSRejectsInvalidOrigins` | PASS |
| TC-6A-003 | 可信代理列表拆分 | `TestTrustedProxyList` | PASS |
| TC-6A-004 | 可信代理 IP/CIDR 校验 | `TestValidateTrustedProxies` | PASS |
| TC-6A-005 | Swagger 开关默认值与环境覆盖 | `TestLoadSwaggerEnabledDefaults` | PASS |
| TC-6A-006 | 生成文档与 Gin 注册路由一致 | `TestSwaggerDocCoversRegisteredRoutes` | PASS |
| TC-6A-007 | 每个操作注解完整（摘要/分组/成功响应/路径参数/admin 安全） | `TestSwaggerDocOperationsComplete` | PASS |
| TC-6A-008 | 文档示例无密钥、JWT、真实邮箱与密码字段 | `TestSwaggerDocNoSensitiveExamples` | PASS |
| TC-6A-009 | Swagger 开启时 UI 与 doc.json 可访问 | `TestRouterSwaggerEnabledServesUIAndDoc` | PASS |
| TC-6A-010 | Swagger 默认/显式关闭返回 404 | `TestRouterSwaggerDisabledReturns404` | PASS |
| TC-6A-011 | 未配置可信代理时忽略伪造转发头 | `TestRouterTrustedProxiesDefaultIgnoresForwardedFor` | PASS |
| TC-6A-012 | 可信来源采信 XFF / X-Real-IP，多级取最右非可信 | `TestRouterTrustedProxiesConfiguredUsesForwardedFor` | PASS |
| TC-6A-013 | 非可信来源忽略转发头 | `TestRouterTrustedProxiesRejectsUntrustedSource` | PASS |
| TC-6A-014 | 允许来源预检 204 且头齐全 | `TestCORSAllowListPreflight` | PASS |
| TC-6A-015 | 预检不进入鉴权中间件 | `TestCORSPreflightSkipsAuth` | PASS |
| TC-6A-016 | 不允许来源不发 CORS 头但业务照常 | `TestCORSDisallowedOriginNoHeaders` | PASS |
| TC-6A-017 | 永不返回 Allow-Credentials | `TestCORSNoCredentialsHeader` | PASS |
| TC-6A-018 | 空允许列表不启用 CORS | `TestCORSDisabledWhenEmpty` | PASS |
| TC-6A-019 | 50 并发预检无竞争且结果不串扰 | `TestCORSConcurrentPreflightIsStateless` | PASS |
| TC-6A-020 | 真实路由上预检绕过鉴权与限流 | `TestRouterCORSPreflightBypassesAuthAndRateLimit` | PASS |

### 18.2 手工冒烟（开发配置）

命令输出保存在 `/tmp/h4-6a-smoke.log`，服务访问日志在 `/tmp/h4-6a-app.log`。

| 检查 | 命令/操作 | 本次实际 |
|---|---|---|
| 健康检查 | `curl /healthz` | 200 |
| Swagger UI | `curl /swagger/index.html` | 200 |
| Swagger JSON | `curl /swagger/doc.json` | 200，解析出 25 个 path |
| Swagger 关闭 | `SWAGGER_ENABLED=false PORT=18080` 后请求 `/swagger/index.html` | 404，`{"code":40400,...}` |
| 允许来源预检 | `OPTIONS /api/v1/posts`，`Origin: https://app.example.com` | 204，带 `Allow-Origin`/`Allow-Methods`/`Allow-Headers`/`Max-Age`，无 `Allow-Credentials` |
| 不允许来源预检 | 同上，`Origin: https://evil.example.net` | 204，无任何 `Access-Control-Allow-*` |
| 普通跨域响应 | `GET /api/v1/posts` 带允许 Origin | 200，带 `Allow-Origin`、`Expose-Headers`、`Vary: Origin` |
| 伪造转发头 | `GET /api/v1/posts` 带 `X-Forwarded-For: 1.2.3.4` | 访问日志 `client_ip=127.0.0.1`（未信任代理） |

## 20. 迭代 6b 指标与可观测用例（2026-12-14 至 2026-12-15 全量运行）

全量日志 `/tmp/h4-6d-full.log` 中以下 19 个 6b-1 顶层用例全部 PASS（6b-2 日志/告警栈为配置与本地演练，无新增 Go 测试，演练记录见 `docs/drills/2026-12-14-observability-alerting.md`）。

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `config` | `TestLoadMetricsDefaults` | 未配置时指标默认值 | PASS |
| `config` | `TestLoadMetricsEnvOverride` | 环境变量覆盖指标配置 | PASS |
| `config` | `TestValidateMetricsBindRejectsInvalid` | 非法 `METRICS_BIND` 启动校验拒绝 | PASS |
| `internal/metrics` | `TestMetricsHandlerServesRegistry` | `/metrics` handler 暴露注册表 | PASS |
| `internal/metrics` | `TestMetricsObserveRequest` | HTTP 请求指标计数与耗时观察 | PASS |
| `internal/metrics` | `TestMetricsInflightGauge` | 在途请求 gauge 增减 | PASS |
| `internal/metrics` | `TestMetricsNewRegistriesAreIndependent` | 新注册表互不影响 | PASS |
| `internal/metrics` | `TestMetricsRegistryExposesSeries` | 指标序列与标签可被抓取 | PASS |
| `internal/metrics` | `TestMetricsDroppedCounterFunc` | 日志队列丢弃计数回调 | PASS |
| `middleware` | `TestMetricsMiddlewareRecordsRequest` | 指标中间件记录请求 | PASS |
| `middleware` | `TestMetricsMiddlewareConcurrentRequests` | 并发请求下指标无竞争 | PASS |
| `middleware` | `TestMetricsNoSensitiveLabels` | 指标标签不含敏感值 | PASS |
| `middleware` | `TestMetricsRouteLabelUsesTemplate` | 路由标签使用模板而非原始路径 | PASS |
| `internal/app` | `TestStartMetricsServer` | 独立指标服务启动并响应 | PASS |
| `internal/app` | `TestStartMetricsServerPortInUse` | 指标端口占用时启动失败 | PASS |
| `internal/app` | `TestMetricsDisabledNoListener` | 关闭指标时不监听端口 | PASS |
| `internal/app` | `TestMetricsServerShutdown` | 指标服务随应用优雅关闭 | PASS |
| `internal/app` | `TestHeartbeat` | 5 分钟心跳日志与观测前提 | PASS |
| `router` | `TestRouterMetricsNotExposedOnMainPort` | 主 API 端口不暴露 `/metrics` | PASS |

## 21. 迭代 6c 发布升级/回滚演练验收（2026-12-14）

本 change 不改 Go 代码与迁移 SQL，不新增自动化测试；验收以一次性隔离环境（独立 Compose project `hw4-release-drill-20261214-155005`、库 `blog_release_drill`、`127.0.0.1:18080`、临时假凭据 0600）中的真实演练为证据，完整命令、耗时、行数核对与失败处理见 `docs/drills/2026-12-14-release-upgrade-rollback.md`。

| 演练项 | 结果 |
|---|---|
| 旧镜像 schema 9 基线（`4e685f0`） | 100 用户 / 1000 文章 / 1000 评论造数成功；注册/登录/列表/创建文章冒烟 2xx；`version=9 dirty=false` |
| 备份与恢复验证 | `backup.sh` 0.8s 产出 57K 备份，非空、`pg_restore -l` 101 条目、sha256 与 `.sha256` 一致；恢复到独立库 0.1s 后版本与 `101/1001/1000` 行数一致 |
| 反例：未迁移先启新镜像 | `/healthz` 仍 200，但 `/api/v1/tags`、`?tag=go`、带 tags 创建均 500（缺表 `42P01`）；切回旧镜像后恢复，数据与版本 9 不变 |
| 新镜像执行 9→10 迁移 | 0.9s，`version=10 dirty=false`；`tags`、`post_tags`、`idx_post_tags_tag_id` 存在，基线行数不变 |
| 旧镜像兼容 schema 10 | 登录/列表/创建文章正常；`GET /api/v1/tags` 404 属预期；新表与基线数据保留 |
| 新镜像标签冒烟 | `/healthz` 200；创建带 `go`/`release` 标签文章 201、`?tag=go` 返回该文、`/api/v1/tags` 返回 `go:1 release:1`；`/readyz` 当前未实现返回 404（如实记录，不作门禁） |
| 回滚与再前滚 | 只切 `IMAGE_TAG` + `up -d --no-deps api`，未执行迁移；schema 保持 10、标签与关联保留；再前滚后 `?tag=go` 与 `/api/v1/tags` 仍可查到 |
| 异常故障注入 | 临时 override 置 `UPLOAD_ENABLED=true` 且 R2 为空，新镜像启动失败并循环重启，日志无密钥；恢复配置并切回旧镜像后 `/healthz` 200，数据与 schema 10 完整 |
| 隔离与清理 | 演练前后共享 `homework4` 容器状态一致；临时 project 的容器/卷/网络、worktree、临时目录、临时镜像与 18080 监听均已清除；全程未触碰开发库 `blog` |
| 门禁 | `format`/`vet` 无产品代码改动；全量 `test` 与 `check-tests`、矩阵与测试报告门禁均通过（见 §1–§2 与 `make check-*`） |

## 22. 迭代 6d worker/消息链路可观测实现与演练验收（2026-12-15）

本 change 实现共享指标 HTTP server、`internal/workerobs`（标准指标/心跳/积压采样）与三个 worker（outbox-relay、transcode-worker、mail-worker）接入，并补齐 Compose/Alloy/Prometheus/Alertmanager/kafka-exporter/Grafana worker 看板/runbook。全量日志 `/tmp/h4-6d-full.log` 中新增 36 个顶层用例全部 PASS；隔离环境演练完整记录见 `docs/drills/2026-12-15-worker-observability.md`，不触碰共享 `homework4` 容器。

### 22.1 新增自动化用例

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `internal/metrics` | `TestServerOnlyExposesGetMetrics` | 共享指标 server 仅暴露 `GET /metrics`，其他方法/路径拒绝 | PASS |
| `internal/metrics` | `TestServerPortInUseAndDisabled` | 指标端口占用启动失败；禁用时不监听 | PASS |
| `internal/metrics` | `TestServerShutdownIdempotent` | 指标 server Shutdown 幂等/超时边界 | PASS |
| `internal/workerobs` | `TestSampleOutboxBacklogEmptyAndBoundaries` | outbox 积压空表/未来 next_run_at/边界聚合 | PASS |
| `internal/workerobs` | `TestSampleMailBacklogBoundaries` | 邮件投递积压状态与 stale 阈值边界 | PASS |
| `internal/workerobs` | `TestSampleTranscodeBacklogBoundaries` | 转码队列积压状态与 stale 阈值边界 | PASS |
| `internal/workerobs` | `TestBacklogVolumeValuesThresholdsAndExplain` | 批量积压聚合值、告警阈值与查询计划 | PASS |
| `internal/workerobs` | `TestBacklogSamplerDBFailureSetsNaNAndScrapeStaysAvailable` | DB 失败置 NaN、错误计数且 scrape 仍可用 | PASS |
| `internal/workerobs` | `TestBacklogQueriesDoNotReadSensitiveColumns` | 积压 SQL 不读取 payload 等敏感/大字段 | PASS |
| `internal/workerobs` | `TestHeartbeatUpdatesGaugeAndLogs` | 心跳更新时间戳 gauge 并输出安全日志 | PASS |
| `internal/workerobs` | `TestHeartbeatImmediateTimestamp` | 启动即写心跳时间戳 | PASS |
| `internal/workerobs` | `TestMetricsStandardContract` | worker 标准指标名/六种 outcome/桶/label 契约 | PASS |
| `internal/workerobs` | `TestMetricsEnumsAndAccessors` | stage/kind 枚举与安全取值 | PASS |
| `internal/workerobs` | `TestMetricsConcurrentInflightAndCounts` | 并发计数精确与 inflight 归零 | PASS |
| `internal/workerobs` | `TestMetricsLabelAllowlistAndNoSensitiveStrings` | 标签白名单与指标文本无敏感值 | PASS |
| `internal/workerobs` | `TestRuntimeStartsScrapeAndHeartbeatAndStops` | runtime 启动抓取/心跳并优雅停止 | PASS |
| `internal/workerobs` | `TestRuntimeScrapeDoesNotTriggerSampler` | scrape 不触发积压采样查询 | PASS |
| `internal/workerobs` | `TestRuntimeDisabledDoesNotListen` | 关闭指标时不监听端口 | PASS |
| `internal/workerobs` | `TestRuntimePortInUseFails` | 指标端口占用启动失败 | PASS |
| `internal/workerobs` | `TestRuntimeInvalidBindFails` | 非法 metrics_bind 启动失败 | PASS |
| `internal/workerobs` | `TestRuntimeSamplerErrorClosesServer` | 采样失败不影响 runtime 关闭/生命周期 | PASS |
| `internal/workerobs` | `TestSamplerSuccessAndScrapeDoesNotQueryDB` | 采样成功不随 scrape 重复查库 | PASS |
| `internal/workerobs` | `TestSamplerFailureSetsNaNCountsAndRateLimitsLog` | 采样失败置 NaN、计数、限频日志 | PASS |
| `internal/workerobs` | `TestSamplerMissingGaugeIsFailure` | 缺 gauge 配置按失败处理 | PASS |
| `internal/workerobs` | `TestSamplerTimeoutAndParentCancel` | 采样超时与父上下文取消 | PASS |
| `internal/workerobs` | `TestSamplerSlowQueryDoesNotOverlapAndStops` | 慢查询不重叠且可停止 | PASS |
| `internal/workerobs` | `TestSamplerRejectsInvalidInputs` | 采样器非法参数校验 | PASS |
| `cmd/outbox-relay` | `TestRelayObservabilityPublishOutcomes` | relay 发布成功/失败 outcome 计数 | PASS |
| `cmd/outbox-relay` | `TestRelayObservabilityStaleRecoveredAndErrors` | relay stale 回收与循环错误 stage 计数 | PASS |
| `cmd/transcode-worker` | `TestTranscodeWorkerObservabilityOutcomes` | 转码成功/重试/DLQ/重复/跳过 outcome 映射 | PASS |
| `cmd/transcode-worker` | `TestTranscodeWorkerLoopErrorsAndStructuredLogs` | 转码循环错误与结构化日志安全字段 | PASS |
| `cmd/transcode-worker` | `TestTranscodeWorkerConcurrentInflightZero` | 转码并发处理计数与 inflight 归零 | PASS |
| `cmd/mail-worker` | `TestMailWorkerObservabilityOutcomes` | 邮件发送/重试/DLQ/重复/跳过 outcome 映射 | PASS |
| `cmd/mail-worker` | `TestMailWorkerStructuredLogsAndRedaction` | 邮件结构化日志字段与敏感信息脱敏 | PASS |
| `cmd/mail-worker` | `TestSanitizeLogReason` | 错误原因脱敏与截断 | PASS |
| `cmd/mail-worker` | `TestMailJanitorObservability` | janitor stale 回收计数与指标 | PASS |

### 22.2 隔离演练与静态门禁

| 项目 | 结果 |
|---|---|
| 配置与静态校验 | `bash scripts/check-observability-config.sh` 通过；负例 `scripts/test-observability-config.sh` 14 项均按预期非零退出；Prometheus/Alertmanager 配置检查通过 |
| 正常链路 | 注册触发 outbox → Kafka → mail-worker → Mailpit 送达；`worker_processed_total{outcome="success"}` 增加、积压与 lag 回落 0、Loki 按 `service` 可查且无明文邮箱/凭据 |
| 故障与告警 | 停 mail-worker 触发 `WorkerDown`，注入积压触发 `MailDeliveryBacklogStuck`，多分区 lag 触发 `KafkaConsumerLagHigh`；Alertmanager 抑制 `WorkerDown` 下同类告警且不抑制 Kafka 告警；重启后计数/邮件恢复、告警 resolved |
| DLQ 与日志脱敏 | 临时缩短退避并阻断 SMTP：retry→DLQ，`WorkerDlqAdded` 触发，DB attempts=4，日志仅脱敏原因，无收件人/正文/凭据 |
| 并发、超时与生命周期 | 8 并发注册均 201；转码表持锁时采样 `errors_total` 增加、gauge=NaN、时间戳保留、scrape 低延迟且无误报；SIGTERM 优雅退出并重启恢复；API 告警/看板不回归 |
| 数据量与安全 | 多分区 lag 聚合正确；5500 条未来 outbox 验证 pending/due/oldest 口径与 `EXPLAIN` 走既有索引；指标/日志敏感扫描 0 命中，标签仅白名单；仅用隔离项目/临时假值并清理，共享容器前后一致 |
| 已知限制 | `kafka_exporter` 对未提交 offset 的分区返回 lag=-1 且不计入 `_sum` 聚合，已记录到 `docs/runbook.md` 的 `KafkaConsumerLagHigh` 处置说明 |

## 23. 迭代 7 验收（2026-12-15 全量运行）

全量日志 `/tmp/hw4-ci-fix.log` 中迭代 7 第 0–5 项新增的 69 个顶层用例全部 PASS。测试库为隔离临时 PostgreSQL 18.7 的 `blog_test`（迁移版本 11），不触碰开发库 `blog`。

### 23.1 限流器上限、并发与生命周期（`middleware`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `middleware` | `TestRateLimiterEvictsOldest` | map 满时删 `lastSeen` 最早的 key，最近访问过的 key 保留 | PASS |
| `middleware` | `TestRateLimiterEvictedKeyStartsFresh` | 上限为 1：被淘汰的 key 再次出现时按新桶重新计数 | PASS |
| `middleware` | `TestRateLimiterMaxEntriesConcurrent` | 并发插入大量唯一 key 与清理同时进行：记录数不超过上限，`-race` 无报告 | PASS |
| `middleware` | `TestRateLimiterCloseWaitsNoLeak` | `Close` 等待清理 goroutine 退出；重复/并发调用安全且无残留 goroutine | PASS |

### 23.2 进程内有界异步事件队列（`pkg/eventqueue`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `pkg/eventqueue` | `TestQueueProcessesAcceptedEvents` | `Submit` 的事件会被 worker 交给 handler | PASS |
| `pkg/eventqueue` | `TestQueueRejectsWhenFull` | 队列满时 `Submit` 立即返回 `ErrFull`，不阻塞 | PASS |
| `pkg/eventqueue` | `TestQueueCloseDrains` | `Close` 返回时已经入队的事件全部处理完，worker 全部退出 | PASS |
| `pkg/eventqueue` | `TestQueueCloseIdempotent` | 重复和并发 `Close` 不 panic、不死锁 | PASS |
| `pkg/eventqueue` | `TestQueueCloseTimeoutCancels` | handler 遵守 ctx 时，`Close` 超时会取消 handler 并等待 worker 退出 | PASS |
| `pkg/eventqueue` | `TestQueueRejectsAfterClose` | `Close` 之后 `Submit` 返回 `ErrClosed`，不 panic | PASS |
| `pkg/eventqueue` | `TestQueueDuplicateKeySkipped` | 同一幂等键在 TTL 内只接受一次，第二次返回 `ErrDuplicate` 且不执行 handler | PASS |
| `pkg/eventqueue` | `TestQueueDedupMapBounded` | 去重表满 10000 条后淘汰最早过期项，不会无限增长 | PASS |
| `pkg/eventqueue` | `TestQueueRetriesWithBackoff` | 前两次失败、第三次成功，总耗时包含 100ms+200ms 退避 | PASS |
| `pkg/eventqueue` | `TestQueueFailsAfterMaxAttempts` | 始终失败时最多尝试 3 次，之后不再重试 | PASS |
| `pkg/eventqueue` | `TestQueueRecoversHandlerPanic` | handler panic 被恢复并计入失败尝试，重试成功且 worker 继续处理后续事件 | PASS |
| `pkg/eventqueue` | `TestQueueConcurrentSubmit` | 1000 个 goroutine 并发提交唯一键，队列满时重试；最终 1000 条全部被接受并处理，无丢失无 race | PASS |
| `pkg/eventqueue` | `TestQueueConcurrentDuplicateKey` | 同键并发提交只接受一次，其余都是重复，handler 只执行一次 | PASS |
| `pkg/eventqueue` | `TestQueueNoGoroutineLeak` | `Close` 返回后不残留 worker 或 runner goroutine | PASS |

### 23.3 文章点赞：计数分片、接口、落库与迁移（`pkg/counter`、`repository`、`service`、`handlers`、`migrations`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `pkg/counter` | `TestCounterConcurrent10000` | 1 万个 goroutine 同时给同一篇文章 +1：分片计数不丢，`Pending` 精确等于 10000，`TakeBatch` 一次取走后清零 | PASS |
| `repository` | `TestLikeRepositoryAddIsIdempotent` | 首次点赞插入成功，同用户重复点赞幂等不新增行 | PASS |
| `repository` | `TestLikeRepositoryAddConcurrentSameUser` | 16 并发同用户点赞只有一次插入成功，其余幂等 | PASS |
| `repository` | `TestLikeRepositoryAddForeignKeyRace` | 给不存在文章点赞触发外键错误并被识别为 `post_likes_post_id_fkey` | PASS |
| `repository` | `TestLikeRepositoryPublishedLikeCountRejectsUnavailable` | 点赞数批量更新只影响已发布文章，草稿/已删文章不更新计数 | PASS |
| `repository` | `TestLikeRepositoryBatchIncrementLikeCount` | 多文章点赞增量按批次一次性累加，计数准确 | PASS |
| `repository` | `TestLikeRepositoryBatchIncrementLikeCountCanceled` | context 已取消时批量更新返回错误且不写库 | PASS |
| `service` | `TestLikeRepeatedBySameUserIsIdempotent` | 同一用户重复点赞幂等，计数只增加 1 | PASS |
| `service` | `TestLikeConcurrentSameUserCountsOnce` | 20 并发同用户点赞只计一次 | PASS |
| `service` | `TestLikeConcurrentDistinctUsersNoLoss` | 100 个不同用户并发点赞计数无丢失 | PASS |
| `service` | `TestLikeConcurrentWithFlushNoLoss` | 100 个用户并发点赞与 flush 交错执行，计数无丢失 | PASS |
| `service` | `TestLikeRejectsUnavailablePost` | 草稿与已删文章点赞被拒绝 | PASS |
| `service` | `TestLikeInvalidInput` | `userID` 或 `postID` 为 0 等非法输入被拒绝 | PASS |
| `service` | `TestLikeResultCountIncludesPending` | 点赞返回计数包含尚未落库的待写增量 | PASS |
| `service` | `TestFlushLikesFailureRequeuesBatch` | flush 写库失败后批次重新入待落库集合，不丢增量 | PASS |
| `service` | `TestFlushLikesBatchLimit` | 单次 flush 遵守批量上限，分批写库 | PASS |
| `service` | `TestFlushAllLikesDrainsEverything` | `FlushAllLikes` 分批清空全部待落库增量 | PASS |
| `service` | `TestFlushLikesNoPending` | 无待落库增量时 flush 返回 0，不调用仓储 | PASS |
| `service` | `TestFlushLikesContextCanceledRequeues` | flush 上下文取消后增量重新入队 | PASS |
| `service` | `TestFlushLikesSkipsDeletedPosts` | 已删文章的点赞增量被跳过，不写回计数 | PASS |
| `handlers` | `TestLikePostHandler` | `POST /api/v1/posts/:id/like` 成功返回 `liked` 与计数，重复点赞幂等 | PASS |
| `handlers` | `TestLikePostHandlerRequiresAuth` | 未登录点赞返回 401/`40100` 且不写点赞记录 | PASS |
| `handlers` | `TestLikePostHandlerRejectsInvalidAndMissing` | 非法 ID、不存在、草稿、已删文章按契约返回 4xx 且不写库 | PASS |
| `handlers` | `TestLikePostHandlerConcurrentSameUser` | 20 并发同用户经 HTTP 点赞只计一次，无 race | PASS |
| `migrations` | `TestPostLikesMigrationUpDownUp` | 000011 升降级：down 删除点赞表与列并保留文章，再 up 恢复结构且存量计数归 0 | PASS |
| `migrations` | `TestPostLikesPrimaryKeyAndCascade` | 复合主键拒绝重复点赞；同用户可赞不同文章；删用户/文章级联删除点赞行 | PASS |
| `migrations` | `TestPostsLikeCountCheck` | `posts.like_count` 默认 0，`CHECK` 约束拒绝负数 | PASS |
| `internal/app` | `TestRunLikeFlushTicksAndStops` | 点赞后台定时 flush 按 tick 落库，停止信号后安全退出 | PASS |
| `internal/app` | `TestCheckSchemaMissingPostLikesTable` | 缺少 `post_likes` 表时启动 schema 检查报未迁移 | PASS |
| `internal/app` | `TestDepsCloseNoGoroutineLeak` | goleak 验证关闭后不残留限流器、日志队列与连接池维护 goroutine | PASS |

### 23.4 详情并发聚合与缓存击穿/回填一致性（`repository`、`service`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `repository` | `TestFindPublishedWithAuthor` | 已发布详情查询联表返回作者公开资料，未发布/不存在返回未找到 | PASS |
| `repository` | `TestFindPostTags` | 文章标签按名称升序返回，无标签返回空 | PASS |
| `service` | `TestRunParallelTasksFourDependencies` | 四个独立任务各 100ms，并发总耗时接近 100ms 而非 400ms | PASS |
| `service` | `TestRunParallelTasksTimeoutCancelsAll` | 必选任务卡住超过超时：整体约 300ms 返回 deadline，其他任务被取消并退出 | PASS |
| `service` | `TestRunParallelTasksRequiredErrorCancelsOthers` | 必选任务失败：其他任务收到 context 取消，`Wait` 返回失败任务错误 | PASS |
| `service` | `TestRunParallelTasksOptionalFailureDegrades` | 可选任务失败被忽略，整体仍然成功 | PASS |
| `service` | `TestRunParallelTasksParentCancelPropagates` | 上游 context 取消传导到所有子任务 | PASS |
| `service` | `TestGetDetailParallelQueries` | 缓存未命中时详情与标签并发查询约 100ms 返回；第二次命中缓存只查 `FindPublishedMeta` | PASS |
| `service` | `TestDetailBackfillSkippedAfterUpdate` | 读请求拿到旧标题后暂停，期间更新成功并删缓存；读恢复后旧快照不留在缓存 | PASS |
| `service` | `TestNegativeCacheBackfillSkippedAfterPublish` | 读请求拿到「不存在」后暂停，期间发布成功并删缓存；读恢复后不留下负缓存 | PASS |
| `service` | `TestCacheEpochConcurrentInvalidateAndFill` | 并发回填与失效反复执行无数据竞争；版本变化后的旧回填必须删掉 | PASS |
| `service` | `TestCacheBreakdown1000ConcurrentOneSource` | 1000 个并发请求同时遇到已发布文章缓存未命中：文章+作者与标签各只查库 1 次 | PASS |
| `service` | `TestPostServiceFlushViewsBatchesManyRequests` | 同一篇文章攒 1000 次浏览量，一次 flush 只发一条批量写库；再 flush 无增量 | PASS |

### 23.5 评论审核审计事件（`service`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `service` | `TestReviewEnqueuesModerationAuditEvent` | 审核评论后通过事件队列提交审核审计事件 | PASS |
| `service` | `TestReviewSkippedWhenInvalidOrDuplicate` | 无效或重复审核不重复提交审计事件 | PASS |
| `service` | `TestReviewSucceedsWhenEventQueueRejects` | 事件队列拒绝时审核操作仍成功降级 | PASS |
| `service` | `TestModerationAuditLogNoSensitiveContent` | 审核审计日志不包含评论正文等敏感内容 | PASS |

### 23.6 指标与压测基线（`internal/metrics`、`service`）

| 包 | 自动化用例 | 场景 | 本次实际 |
|---|---|---|---|
| `internal/metrics` | `TestMetricsEventQueueStats` | 事件队列计数与深度指标按抓取时的快照输出 | PASS |
| `service` | `TestLatencyRecorderQuantiles` | 延迟记录器空样本、单样本及分位数计算正确 | PASS |
| `service` | `TestGetPostBaselineConcurrent` | 屏障同时放行 50 个 goroutine 并发读同一篇文章，全部成功 | PASS |
| `service` | `TestCreateCommentBaselineConcurrent` | 屏障同时放行 50 个 goroutine 创建评论，全部成功且评论行数精确增加 50 | PASS |
