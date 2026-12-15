# Tasks

## 1. 迁移、模型与配置

- [x] 1.1 新增 `migrations/000011_post_likes.up.sql` / `.down.sql`：`posts.like_count bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0)` 与 `post_likes(user_id, post_id, created_at)` 复合主键 `(user_id, post_id)`、两个 `ON DELETE CASCADE` 外键、`idx_post_likes_post_id`；down 删除 `post_likes` 与 `posts.like_count`。
- [x] 1.2 在 `models/models.go` 给 `Post` 增加 `LikeCount int64`，新增 `PostLike` 模型（表名 `post_likes`）；在 `internal/app/check.go` 检查 `post_likes` 表与 `posts.like_count` 列，并更新 `internal/app/check_test.go`。
- [x] 1.3 在 `config/config.go` 增加 `LikeFlushInterval`（`like_flush_interval`，默认 5s）、`LikeFlushTimeout`（`like_flush_timeout`，默认 2s）、`LikeFlushBatchSize`（`like_flush_batch_size`，默认 500），启动校验均必须大于 0；同步 `config/config.dev.yaml`、`config/config.prod.yaml`、`config/config_test.go` 默认值/环境变量覆盖/非法值用例与 `docs/environment.md`。

## 2. Repository 与 Service

- [x] 2.1 新建 `repository/like.go`：定义 `LikeRepository` 接口与实现，`Add` 用 `INSERT ... ON CONFLICT (user_id, post_id) DO NOTHING` 返回是否首次插入；`PublishedLikeCount` 只查已发布未软删文章，缺失返回 `ErrNotFound`；`BatchIncrementLikeCount` 单条 `UPDATE ... FROM (VALUES ...)` 批量累加并跳过已软删文章。
- [x] 2.2 新建 `service/like.go`：`LikeService` 复用 `pkg/counter.Counter`，实现 `Like`（参数校验 400、文章不可用 404、唯一插入成功才 `Inc`、重复点赞幂等、返回 DB 值 + `Pending`）、`FlushLikes`（`TakeBatch` → 批量写 → 失败整批 `Add` 回加）、`FlushAllLikes`（停机循环取空），以及插入竞态外键失败映射 `ErrPostNotFound`。

## 3. HTTP 与装配

- [x] 3.1 新建 `handlers/like.go`：`LikeHandler` 与 `LikeRoutes` 注册受保护路由 `POST /api/v1/posts/:id/like`，解析路径 ID、校验登录用户、映射 400/401/404/500/504，返回三字段 `likeResponse{post_id, liked, like_count}` 并补 Swagger 注释；在 `router/router.go` 增加可选 `LikeRouter` 与 `Handlers.Like` 并在受保护组 nil-safe 注册。
- [x] 3.2 在 `internal/app/build.go` 装配 `LikeRepository → LikeService → LikeHandler` 并保存 `deps.likeSvc`；在 `internal/app/app.go` 增加后台点赞 flush goroutine（按 `like_flush_interval` 调 `FlushLikes`，`like_flush_timeout` 单轮超时），停机顺序为先停 ticker 并等待退出，再在 `like_flush_timeout` 内 `FlushAllLikes`，最后才 `d.close` 关库。

## 4. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| `POST /posts/:id/like` 首次点赞 | 一行 `post_likes` + 内存点赞增量 | PostgreSQL + 进程内 `counter.Counter` 分片 | 先查文章可点赞 → 唯一插入成功 → 内存 `Inc`；重复插入不 `Inc` | 插入失败不计数，文章不可用返回 404，API 错误不写行 | 点赞行已提交但内存增量丢失时，本次点赞未计入 `like_count`（不自动对账） |
| 周期 flush | 批量累加 `posts.like_count` | PostgreSQL（单条 `UPDATE ... FROM VALUES`） | `TakeBatch` 取走并清零 → 批量 UPDATE → 失败整批 `Add` 回加 | 本轮记日志，增量回内存，下一轮重试 | 最多丢失一个 `like_flush_interval` 的未落库增量 |
| 应用关闭 | 排空全部内存点赞增量 | PostgreSQL | HTTP 停止 → ticker stop + Wait → `FlushAllLikes`（≤ `like_flush_timeout`）→ limiter/cache/DB 关闭 | 超时或失败记告警，已落库部分保留，未落库增量丢失 | 同周期 flush 边界 |

**三问结论**：

1. 谁先于谁：唯一插入先于内存 `Inc`；停机时 HTTP 停止先于 ticker 停，ticker 退出先于 `FlushAllLikes`，`FlushAllLikes` 先于数据库关闭。
2. 一个成功一个失败：`Add` 失败不会 `Inc`；重复点赞成功但不会改变计数；`FlushLikes` 写库失败会把整批增量加回内存，不影响后续点赞请求；配置非法启动失败。
3. 中途被 kill：`post_likes` 是硬约束幂等记录；`posts.like_count` 与内存 pending 之间无持久化衔接，强杀会丢失尚未 flush 的点赞计数（后续重复点赞也不会补加），这是单实例近似计数的已知边界。

**不变量**：`post_likes` 同一 `(user_id, post_id)` 最多 1 行；每篇文章 pending 等于其分片之和且非负；首次插入恰触发一次 `Inc`；flush 成功与回加二选一，总量守恒；已发布判定在插入前执行。

- [x] 4.1 迁移测试：更新 `migrations/migrate_test.go` 所有版本断言与既有 down 步数到版本 11/回滚 000011，新增 `TestPostLikesMigrationUpDownUp` 验证 up/down/再 up、`post_likes` 复合主键唯一、两个级联外键、`idx_post_likes_post_id`、`posts.like_count` 默认 0 与 `CHECK (like_count >= 0)`；验证 `TestCheckSchema*` 覆盖缺失 `post_likes` 表与 `like_count` 列。
- [x] 4.2 Repository 测试：新增 `repository/post_like_test.go`，覆盖 `TestLikeRepositoryAddIsIdempotent`、`TestLikeRepositoryAddConcurrentSameUser`、`TestLikeRepositoryPublishedLikeCountRejectsUnavailable`、`TestLikeRepositoryBatchIncrementLikeCount`、`TestLikeRepositoryBatchIncrementLikeCountCanceled`。
- [x] 4.3 Service 测试：新增 `service/like_test.go`，覆盖 `TestLikeRepeatedBySameUserIsIdempotent`、`TestLikeConcurrentSameUserCountsOnce`、`TestLikeConcurrentDistinctUsersNoLoss`、`TestLikeConcurrentWithFlushNoLoss`、`TestLikeRejectsUnavailablePost`、`TestLikeInvalidInput`、`TestLikeResultCountIncludesPending`、`TestFlushLikesFailureRequeuesBatch`、`TestFlushLikesBatchLimit`、`TestFlushAllLikesDrainsEverything`、`TestFlushLikesNoPending`、`TestFlushLikesContextCanceledRequeues`、`TestFlushLikesSkipsDeletedPosts`。
- [x] 4.4 Handler 与装配测试：新增 `handlers/like_test.go` 覆盖 `TestLikePostHandler`、`TestLikePostHandlerRequiresAuth`、`TestLikePostHandlerRejectsInvalidAndMissing`、`TestLikePostHandlerConcurrentSameUser`；在 `handlers/auth_test.go` 注入 Like handler 并暴露测试用 `LikeService` 以验证 flush 后 DB；`internal/app/build_test.go` 断言 `d.likeSvc != nil`，新增 `internal/app/like_flush_test.go` 的 `TestRunLikeFlushTicksAndStops` 验证周期触发与停止退出。
- [x] 4.5 文档与生成物：运行 `make swagger` 更新 `docs/swagger/*`；更新 `docs/testing.md` 迭代 7 第 6 项测试说明与命令、`docs/roadmap.md` 第 6 项状态、`docs/environment.md` 配置说明；验证 `make check-matrix ALL=1`、`make check-tests`、`git diff --check`。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 4.2、4.3、4.4：`TestLikeRepositoryAddIsIdempotent`、`TestLikeRepeatedBySameUserIsIdempotent`、`TestLikeResultCountIncludesPending`、`TestLikePostHandler`、`TestFlushLikesBatchLimit`、`TestFlushAllLikesDrainsEverything` 验证首次点赞写入、重复幂等、响应计数含 pending、分页 flush 与全部排空 |
| 反例 | 覆盖 | 任务 4.1、4.2、4.3、4.4：`TestLikeRejectsUnavailablePost`、`TestLikeInvalidInput`、`TestLikePostHandlerRequiresAuth`、`TestLikePostHandlerRejectsInvalidAndMissing`、`TestLikeRepositoryPublishedLikeCountRejectsUnavailable`、`TestPostLikesMigrationUpDownUp` 验证非法 ID、未登录、草稿/已删/不存在 404、重复主键与 `like_count` 负数 CHECK |
| 并发 | 覆盖 | 任务 4.2、4.3、4.4：`TestLikeRepositoryAddConcurrentSameUser`、`TestLikeConcurrentSameUserCountsOnce`、`TestLikeConcurrentDistinctUsersNoLoss`、`TestLikeConcurrentWithFlushNoLoss`、`TestLikePostHandlerConcurrentSameUser` 在 `-race` 下验证同用户并发只计一次、不同用户并发与 flush 交错总量守恒 |
| 异常故障 | 覆盖 | 任务 4.3：`TestFlushLikesFailureRequeuesBatch`、`TestFlushLikesContextCanceledRequeues` 验证写库失败/ctx 取消整批回加且恢复后计数准确；`TestLikeRepositoryBatchIncrementLikeCountCanceled` 验证取消传导 |
| 生命周期 | 覆盖 | 任务 4.1、4.3、4.4：`TestPostLikesMigrationUpDownUp` 验证迁移升降级与数据保留/清除；`TestFlushAllLikesDrainsEverything`、`TestFlushLikesSkipsDeletedPosts` 验证停机排空与软删跳过；`TestRunLikeFlushTicksAndStops` 验证后台 goroutine 收到 stop 后退出；`TestBuildWiresDependencies` 验证装配 |
| 数据量 | 覆盖 | 任务 4.3：`TestLikeConcurrentDistinctUsersNoLoss`（100 个不同用户并发点赞同一文章）与 `TestLikeConcurrentWithFlushNoLoss` 验证大量并发下分片计数无丢失；`TestFlushLikesBatchLimit` 验证 batch limit 分批处理 |
| 安全 | 覆盖 | 任务 4.4、4.3：`TestLikePostHandlerRequiresAuth` 验证未登录 401 不写库；`TestLikeRejectsUnavailablePost` 验证草稿/已删/不存在不可被探测计数；点赞响应仅返回 `post_id`/`liked`/`like_count`，不包含用户列表、邮箱或 token |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change，同步新建主规格 `openspec/specs/post-likes/spec.md`，并更新 `docs/roadmap.md` 第 6 项为已实现并归档。
