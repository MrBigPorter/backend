# Proposal: add-post-likes

## Why

迭代 7 第 6 项（可选）要求落地「点赞/计数分片」的进阶案例：唯一索引保证同一用户对同一文章只点赞一次，内存分片计数承接热点文章并发，定时批量落库并在失败时回加、停机时排空。当前项目已有 `pkg/counter.Counter` 的 16 分片 `atomic.Int64` 与浏览量批量落库链路，但还没有文章点赞的数据结构、接口和独立计数链路。

本 change 复用现有计数器与批量 UPDATE 模式，补一个最小可用的「点赞（只增不减）」能力，用来验证幂等与分片 flush 的正确性。

## What Changes

- 新增迁移 `000011_post_likes`：`posts` 增加 `like_count bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0)`；新建 `post_likes(user_id, post_id, created_at)`，复合主键 `(user_id, post_id)` 保证幂等，两个外键 `ON DELETE CASCADE`，并加 `post_id` 索引。
- 新增 `POST /api/v1/posts/:id/like`（受保护、需登录）：只允许对已发布且未软删的文章点赞；重复点赞幂等返回 200，不重复写点赞行、不重复计数；响应 `{post_id, liked, like_count}`，其中 `like_count = 数据库值 + 内存未落库增量`（与并发 flush 交错时可能有短暂近似）。
- 新增 `repository.LikeRepository`（`Add` 使用 `INSERT ... ON CONFLICT DO NOTHING`、`PublishedLikeCount`、`BatchIncrementLikeCount` 单条批量 UPDATE）与 `service.LikeService`（复用 `pkg/counter.Counter` 16 分片计数，`Like`、`FlushLikes`、`FlushAllLikes`，失败整批 `Add` 回加）。
- 配置新增 `like_flush_interval`（默认 5s）、`like_flush_timeout`（默认 2s）、`like_flush_batch_size`（默认 500），均必须大于 0；`internal/app` 启动时装配点赞服务与 ticker goroutine，停机时先停 ticker，再在超时内 `FlushAllLikes`，最后才关数据库。
- 更新启动 schema 检查（检查 `post_likes` 表与 `posts.like_count` 列）、Swagger 文档、`docs/testing.md`、`docs/environment.md`、`docs/roadmap.md`，补齐迁移、repository、service、handler、配置与装配测试。

## Capabilities

### New Capabilities

- `post-likes`: 登录用户点赞已发布文章的幂等规则、内存分片计数与批量落库、响应计数口径及生命周期边界。

## Impact

- 代码：新增 `repository/like.go`、`service/like.go`、`handlers/like.go` 及对应测试；修改 `models/models.go`、`router/router.go`、`config/config.go`、`internal/app/build.go`、`internal/app/app.go`、`internal/app/check.go` 与 `docs/swagger/`。
- 数据库：新增迁移 `migrations/000011_post_likes.up.sql` / `.down.sql`；down 为有损回滚（删除 `post_likes` 与 `posts.like_count` 及其已落库计数）。
- 配置与文档：`config/config.dev.yaml`、`config/config.prod.yaml`、`docs/environment.md`、`docs/testing.md`、`docs/roadmap.md`、`docs/swagger/*`。
- 不做：取消点赞（unlike）、点赞列表/谁赞过、在现有文章详情/列表 DTO 增加 `like_count`、点赞通知或审计事件、跨实例计数一致性、点赞相关 Prometheus 指标。
- 兼容性：现有文章响应字段、浏览计数、缓存、审核与通知链路不变；旧测试构造 `router.Handlers` 时可继续不注入 `Like`（nil 时跳过注册）。
