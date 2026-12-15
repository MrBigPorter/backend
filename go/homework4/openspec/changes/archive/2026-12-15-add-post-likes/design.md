# Design

## 背景与取舍

迭代 7 第 1 项已经把 `pkg/counter.Counter` 改造成每篇文章 16 个 `atomic.Int64` 分片，浏览量链路（`PostService.FlushViews`、`internal/app.runViewFlush`、停机 `FlushAllViews`）已具备批量落库、失败回加与排空。本次只做最小点赞功能，直接复用同一计数器，不新建第二套分片实现。

- 方案 A（已选）：独立 `post-likes` capability；`posts.like_count` 做已落库总数，`post_likes` 做幂等记录，内存 `counter.Counter` 存未落库增量；独立 `LikeService` 与 `like_flush_*` 配置。
- 方案 B：把点赞计数塞进 `PostService` 并共享浏览量配置。会让 `PostService` 继续膨胀、浏览量字段语义混淆，不采用。
- 方案 C：点赞直接同步 `UPDATE posts SET like_count = like_count + 1`，不经过内存分片。热帖写放大且没落地分片案例，不采用。

## 数据库

迁移 `000011_post_likes`：

```sql
ALTER TABLE posts
    ADD COLUMN like_count bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0);

CREATE TABLE post_likes (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, post_id)
);
CREATE INDEX idx_post_likes_post_id ON post_likes (post_id);
```

- 复合主键 `(user_id, post_id)` 同时承担幂等键与「某文章点赞数」索引：按文章统计可用最左前缀？不能——最左列是 `user_id`，因此另建 `idx_post_likes_post_id`。
- 物理删除用户/文章时级联清理点赞行；软删除文章不物理删除，`post_likes` 保留。
- down：`DROP TABLE post_likes; ALTER TABLE posts DROP COLUMN like_count;`。有损，回滚前需知晓已落库点赞数会丢失。

## Repository

`repository.LikeRepository`：

- `Add(ctx, userID, postID) (bool, error)`：`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?) ON CONFLICT (user_id, post_id) DO NOTHING`，`RowsAffected == 1` 表示首次点赞。并发同键由数据库唯一索引串行化，无需应用层锁。
- `PublishedLikeCount(ctx, postID) (int64, error)`：只查 `status = 'published' AND deleted_at IS NULL` 的文章 `like_count`，查不到返回 `ErrNotFound`，用于 404 与响应基数。
- `BatchIncrementLikeCount(ctx, deltas map[uint]int64) error`：与浏览量相同的单条 `UPDATE posts SET like_count = like_count + v.delta FROM (VALUES ...) WHERE posts.id = v.id AND posts.deleted_at IS NULL`；已软删文章跳过（增量丢弃不回加），空 map 不发 SQL。

## Service

`service.LikeService` 持有 `repository.LikeRepository` 与 `*counter.Counter`（构造默认 `counter.New()`，`WithCounter` 允许测试注入同一个实例观察 pending）。

`Like(ctx, userID, postID)` 流程：

1. `userID == 0 || postID == 0` 返回 `ErrInvalidInput`。
2. `PublishedLikeCount` 校验文章可点赞并取当前 DB 值；`ErrNotFound` 映射 `ErrPostNotFound`。
3. `Add` 插入点赞行；首次插入为 true。若插入期间文章被物理删除导致外键失败（`post_likes_post_id_fkey`），映射 `ErrPostNotFound`。
4. 仅当 `inserted == true` 时 `counts.Inc(postID)`；重复点赞不动计数。
5. 返回 `{Liked: true, LikeCount: base + counts.Pending(postID)}`。因为 DB 读取与内存读取不在同一事务，若 flush 恰在两步之间，响应可能短暂少算本次 flush 的增量；最终值以落库结果为准。这是近似读数的已知边界。

`FlushLikes(ctx, limit)` 与 `PostService.FlushViews` 同构：`TakeBatch(limit)` 取走并清零 → 一条批量 UPDATE → 失败时逐项 `counts.Add` 加回并返回错误；成功返回落库文章数。`FlushAllLikes` 循环调用直到 `n == 0`，用于停机。

## HTTP 与装配

- 新增 `handlers.LikeHandler`，路由挂在受保护组：`protected.POST("/posts/:id/like", h.Like)`。id 解析失败或 `<= 0` 返回 400；`user_id == 0` 返回 401；`ErrInvalidInput` 400；`ErrPostNotFound` 404；其余走 `respondInternal`（超时 504、否则 500）。
- 响应 DTO 固定三字段 `{post_id, liked, like_count}`。不修改现有 `postResponse`/`postSummaryResponse`，避免破坏严格字段数断言与缓存快照。
- `router.Handlers` 新增可选 `Like LikeRouter`，nil 时不注册，兼容旧测试。
- `internal/app/build.go` 装配 `LikeRepository → LikeService → LikeHandler`，`deps` 保存 `likeSvc`。`internal/app/app.go` 仿浏览量启动 `runLikeFlush` ticker goroutine；停机 defer 先 `close(likeStop)` 并 `Wait`，再用 `like_flush_timeout` 调用 `FlushAllLikes`，之后才轮到 `d.close` 关库。为避免复制两套循环，可把周期性 flush 逻辑抽成接收 name 与 flush 闭包的通用函数，`runViewFlush`/`runLikeFlush` 仅作薄封装，保持现有日志语义。
- `checkSchema` 增加 `post_likes` 表与 `posts.like_count` 列检查，迁移未执行时启动快速失败。
- 配置新增 `like_flush_interval`/`like_flush_timeout`/`like_flush_batch_size`，默认 5s/2s/500，与浏览量配置独立，启动校验均 > 0。

## 正确性不变量与边界

- `post_likes` 唯一约束是幂等最终防线，即使两个请求都读到未点赞并同时 `Add`，也只有一个 `RowsAffected == 1`，另一个不会 `Inc`。
- `counter.Counter` 的 `TakeBatch` 持有写锁执行分片 `Swap(0)`，与 `Inc`/`Add` 的读锁互斥，flush 期间新点赞落到新分片；失败回加不丢也不重。
- 单实例内存计数，进程被 `kill -9` 会丢失最多一个 `like_flush_interval` 的未落库增量；多实例部署不共享计数。
- 不做取消点赞；不考虑物理删除文章后尚未 flush 的增量（UPDATE WHERE 会跳过，按设计丢弃）。
