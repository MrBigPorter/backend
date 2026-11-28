# Proposal

## Why

注册已经能建账号，但用户还无法证明自己是谁，后续文章作者校验、评论、改密码都缺一块前置能力。迭代 0 需要登录接口签发 JWT，把访问者变成可识别的登录用户。

## What Changes

- 新增 `POST /api/v1/login`：用 `account`（用户名或邮箱）+ `password` 登录
- 成功返回 200、24 小时有效的 JWT，以及公开用户信息；响应设置 `Cache-Control: no-store`
- 账号统一 trim + 小写；用户不存在与密码错误统一返回 401「用户名或密码错误」，并用 dummy bcrypt 抹平时间差，降低账号枚举
- 登录密码超过 72 字节直接拒绝（bcrypt 截断保护）
- 单端登录：`users` 增加 `token_version`，登录时原子 +1 并写入 token claims；新增鉴权中间件按版本作废旧 token，旧 token 立即 401
- 新增 `pkg/token`：HS256 签发与解析，强制 `exp`、校验 issuer、拒绝 `user_id=0`
- 新增全局 1MB 请求体上限，登录/注册共用
- 新增全局错误码文档 `docs/errors.md`，`docs/api.md` 的 code 表改为链接
- 中间件区分「无用户/版本旧」（401）与「数据库错误」（503）

## Capabilities

### New Capabilities

（无）

### Modified Capabilities

- `user-auth`: 在既有注册能力上增加登录、单端登录、token 契约、账号枚举防护与登录错误行为

## Impact

**接口**：新增 `POST /api/v1/login`，登录请求字段为 `account` / `password`；`docs/api.md`、`docs/errors.md` 同步。

**代码**（本变更先写规格与文档，代码按 tasks 分阶段实现）：`models.User.TokenVersion`、`service/errors.go`、`service/auth.go`、`pkg/token`、`handlers/auth*.go`、`middleware/bodylimit.go`、`middleware/auth.go`、`router`、`config`、`pkg/response`。

**依赖**：新增 `github.com/golang-jwt/jwt/v5`。

**数据库**：`users` 增加 `token_version integer NOT NULL DEFAULT 0`；迭代 0 由 AutoMigrate 补列，迭代 1 固化进基线迁移。

**Non-Goals**：
- 登出 / 主动吊销 token 接口
- 登录限流、验证码、失败登录审计（迭代 3）
- token 内放 role、改密码（迭代 4）
- 注册接口防枚举（注册 409 仍可探测账号，记录为已知风险）

**已知风险**：无 TLS 时密码与 token 明文传输；无登出与限流；注册 409 可枚举；token 被偷后在再次登录或过期前可用。
