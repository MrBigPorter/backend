# Proposal

## Why

当前文章与评论的 `Preload("User")` 会把 `users.password` 哈希读进内存。虽然 handler 已全部转 DTO、响应没有泄露，但这个写法散落在 7 处，以后每个展示接口都会重复一遍；注册查重也顺手读入了用不到的密码。项目没有 repository 层，SQL 分散在 service 里，无法用一个入口保证「只有登录能读密码」。

## What Changes

- 新增 `models.UserPublic`（仅 `id`、`username`），把 `Post.User`、`Comment.User` 的关联类型从 `User` 改为 `UserPublic`；展示代码在编译期就拿不到密码。
- `models.User.Password`、`TokenVersion` 增加 `json:"-"`，作为序列化兜底。
- 新增 `repository` 层：`UserRepository`、`PostRepository`、`CommentRepository`，所有 SQL 收口；作者 Preload 统一只选 `id`、`username`。
- **BREAKING（仅内部构造）**：service 构造函数从接收 `*gorm.DB` 改为接收 repository；service 方法增加 `context.Context` 首参。
- handler 传递 `c.Request.Context()`；请求/响应字段与状态码不变。
- 防回归测试三层：models 序列化、repository SQL 列、handler 响应。
- 本 change 取代 `fix-audit-findings` 的 3.3/3.4（Preload 投影与投影测试），避免重复执行。

## Capabilities

### New Capabilities

- `user-data-access`: 规定展示型查询只能暴露用户公开字段、密码只在登录路径可读、数据库访问集中在 repository 并携带 context。

### Modified Capabilities

<!-- 无。posts 的「文章响应契约」与 user-auth 的「密码安全存储」已经规定响应不含密码，本 change 不改变任何外部行为。 -->

## Impact

**接口**：无变化。请求与响应字段、状态码、错误码保持原样。

**代码**：修改 `models/models.go`；新增 `repository/`；修改 `service/{auth,post,comment}.go` 及测试；修改 `handlers/{auth,post,comment}.go` 的 service 调用；修改 `main.go`、`handlers/auth_test.go`。middleware 保持直接使用 `*gorm.DB`（已只查 `token_version`）。

**数据库**：无迁移，无表结构变化。

**测试**：service 测试约 40 处 `svc.db` 改为独立 `conn`；新增 models、repository 测试；现有 handler 响应断言保留。

**Non-Goals**：分页、连接池、优雅关闭、HTTP 超时、CI 均已在 roadmap 或其他 change 登记；本次不引入事务抽象、数据库列级权限或 mock 框架。
