# Proposal

## Why

迭代 0 只剩文章 CRUD。用户已经能注册、登录，但登录后的身份还没有可操作的对象；文章是后续评论、标签、分页等能力的基础，也是鉴权中间件第一次挂到真实业务路由。完成它能补齐迭代 0 MVP，并端到端验证「登录 → 带 token 访问受保护接口」这条链路。

## What Changes

- 新增 5 个接口：
  - `GET /api/v1/posts`、`GET /api/v1/posts/:id` 公开
  - `POST /api/v1/posts`、`PUT /api/v1/posts/:id`、`DELETE /api/v1/posts/:id` 需要 Bearer token
- 创建、更新、删除校验作者：文章不存在 404，存在但不是作者 403
- `PUT` 为局部更新：`title`、`content` 至少传一个，传了就不能为空
- 响应统一 `postResponse`：`id/title/content/user_id/username/created_at/updated_at`；创建 201，其余成功 200
- 列表按 `created_at DESC, id DESC`，空列表返回 `[]`；迭代 0 不分页
- **BREAKING**（内部装配）：`router.New` 改为接收数据库连接与 JWT 密钥，由 router 构造 `RequireAuth` 并划分公开/受保护路由组；现有 handler 测试同步调整
- 新增 service 哨兵 `ErrPostNotFound`、`ErrForbidden`，复用 `ErrInvalidInput`
- `docs/api.md`、`docs/errors.md`、`docs/testing.md` 同步文章接口、403/404 错误矩阵与测试用例

## Capabilities

### New Capabilities

- `posts`: 文章的创建、公开列表与详情、作者更新与删除、字段校验、响应契约与错误行为

### Modified Capabilities

（无）

## Impact

**接口**：新增 5 个 `/api/v1/posts` 接口；公开读、受保护写；错误码使用 40000/40100/40300/40400/50000。

**代码**（本变更只写文档，代码按 tasks 分阶段实现）：新增 `service/post.go`、`handlers/post.go`、`handlers/post_dto.go`；修改 `service/errors.go`、`router/router.go`、`main.go`、现有 handler 测试；`models.Post` 不改表。

**数据库**：无迁移。`posts` 表已由迭代 0 的 AutoMigrate 建好，`user_id` 已建索引。

**依赖**：无新增。

**Non-Goals**：
- 分页、搜索、草稿/发布、软删除、浏览量（迭代 2–3）
- 评论、标签（迭代 1、5）
- 管理员权限（迭代 4）
- 文章摘要 DTO：迭代 0 列表与详情复用同一个响应结构

**已知风险**：列表全量返回，文章量大后响应会变大；作者名通过 `Preload("User")` 获取，列表会多一条查询，迭代 0 可接受。
