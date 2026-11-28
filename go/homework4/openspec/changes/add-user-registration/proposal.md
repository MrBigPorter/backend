# Proposal

## Why

博客后端需要账号体系才能区分作者与访客：文章的作者校验、评论、登录都依赖用户数据。迭代 0 的模型、统一响应、配置与数据库连接已就绪，注册是第一个业务功能，也是后续登录与 JWT 的前置条件。

## What Changes

- 新增 `POST /api/v1/register`：未登录访客用 username、email、password 创建账号
- 注册成功后返回 201 与公开信息（id、username、email、created_at），**不下发 token**
- 注册前做归一化（trim、username/email 转小写）与校验：username 3–50 字符、`a-z0-9_`；email 格式与 ≤254 字节；password 6–72 字节
- password 用 bcrypt 哈希后入库，明文不落库、不进日志、不进响应
- 重复用户名或邮箱统一返回 409 +「用户名或邮箱已被注册」，不区分具体字段
- 并发竞态由数据库唯一索引兜底，PostgreSQL `23505` 按约束名映射为 409；查询错误等其他异常返回 500

## Capabilities

### New Capabilities

- `user-auth`: 用户身份能力，本轮只覆盖注册；后续登录、修改密码归入同一能力

### Modified Capabilities

（无）

## Impact

**接口**：新增 `POST /api/v1/register`；`docs/api.md` 注册小节同步字段规则与响应字段。

**代码**（后续按 tasks 实现，本变更只写规格）：`service/auth.go`、`handlers/auth.go`、路由注册；复用 `models.User`、`pkg/response`、`db`。

**依赖**：已有 `golang.org/x/crypto/bcrypt`、`gorm.io/gorm`、`gorm.io/driver/postgres`，不新增依赖。

**Non-Goals**：
- 二次密码、邮箱验证、验证码
- 注册即登录、JWT 签发、登录态存储
- 防枚举的「静默 201 + 邮件通知」
- 请求体大小限制（迭代 1 中间件统一处理）
- 注册限流（迭代 3）

**已知风险**：可通过 201/409 枚举用户名或邮箱；注册接口的固有限制，接受该风险，缓解措施为迭代 3 的限流。不做匀速哈希抹平时间差。
