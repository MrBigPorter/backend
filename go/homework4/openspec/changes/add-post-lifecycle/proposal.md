# Proposal

## Why

迭代 0–1 的文章只有「存在 / 不存在」两种状态：创建即公开，删除是硬删并级联清掉评论，也没有浏览量。这让「先写草稿、确认后再发布」这一最基本的写作流程无法实现，删除后的数据也无法追溯。同时，迭代 1 只完成了同步访问日志与 HTTP 超时，`docs/architecture.md` 规划的异步日志、请求超时与 SQL 日志追踪仍未落地，生产基线不完整。

## What Changes

- 文章新增 `draft` / `published` 状态：创建默认 `draft`，作者可通过 `PATCH /api/v1/posts/:id/publish` 发布；重复发布幂等返回 200。
- 公开接口 `GET /api/v1/posts`、`GET /api/v1/posts/:id` 只返回 `published` 且未删除的文章，并忽略 `Authorization` 头。
- 新增作者受保护入口 `GET /api/v1/users/me/posts`、`GET /api/v1/users/me/posts/:id`，可查看自己的草稿与已发布文章。
- 文章删除改为软删除，`deleted_at` 非空即不可见、不可再更新；**BREAKING**：删除文章不再级联删除评论行，评论行保留但随文章不可见。
- 文章响应增加 `status`、`view_count` 两个字段（7 → 9 字段）。
- 新增 `view_count`：公开详情命中后进程内累加，定时批量落库；计数为近似值。
- 评论创建与列表只允许目标文章为 `published` 且未删除，草稿或已删文章一律 404。
- 访问日志改为有界队列异步写，队列满时丢弃并计数；错误日志、panic 日志、启动/关闭日志保持同步。
- 新增 3 秒请求超时中间件，超时返回 504 / `code=50400`，且不重复写响应。
- GORM SQL 日志通过自定义 logger 从 context 取 `request_id`；修复鉴权中间件查询未透传 context。
- 新增迁移 `000004_post_lifecycle`，存量文章回填为 `published`，新文章默认 `draft`。
- 修复 `service/post.go` 中回查 miss 被误映射为 `ErrCommentNotFound`、最终返回 500 的旧 bug。

## Capabilities

### New Capabilities

（无）

### Modified Capabilities

- `posts`: 新增状态机与发布、可见性规则、软删除、浏览量；修改响应契约与创建默认状态。
- `comments`: 评论目标从「存在的文章」收紧为「published 且未删除的文章」；文章删除由硬删级联改为软删保留。
- `production-baseline`: 访问日志异步化与丢弃计数、SQL 日志带 `request_id`；新增请求超时 504/50400。

## Impact

- 数据库：`posts` 表新增 `status`、`view_count`、`deleted_at` 三列，新增 CHECK 约束与三个部分索引；迁移 `000004` 的 down 有损。
- API：`POST /posts` 默认返回草稿；公开列表/详情只含已发布文章；文章响应新增两个字段；新增发布与作者列表/详情接口。
- 代码：`models`、`repository/post.go`、`service/post.go`、`service/comment.go`、`handlers/post*.go`、`router`、`main.go`、`config`、`db`、`middleware`；新增 `pkg/counter`、`pkg/logqueue`、`middleware/timeout.go`。
- 测试：现有 handler 与 smoke 用例需显式创建 `published` 文章；`migrations/migrate_test.go` 版本断言更新。
- 兼容性：**BREAKING** 行为变化——创建默认草稿、删除不再级联清评论、公开读取不再返回全部文章。
