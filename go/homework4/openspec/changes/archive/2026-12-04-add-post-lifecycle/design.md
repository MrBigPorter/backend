# Design

## Context

见 `proposal.md` 的 Why。当前约束：

- `posts` 没有 `status`、`view_count`、`deleted_at`；`DELETE` 由 GORM 直接物理删除，`comments.post_id` 外键是 `ON DELETE CASCADE`。
- 公开列表/详情只按 id 查询，没有可见性概念；`repository/post.go` 的 `FindByID` 会 `Preload("User")`。
- `service/post.go:46-48` 在创建后回查失败时错误地返回 `ErrCommentNotFound`，handler 无法识别，最终落到 500。
- `middleware/auth.go` 的 `db.Select(...).First(...)` 没有 `.WithContext(ctx)`，超时与取消传不到数据库。
- GORM v1.31.2 的 slog logger 固定调用 `l.Logger.Handler().Handle(ctx, r)`，不会从 context 取请求级 logger，所以 SQL 日志天然没有 `request_id`。
- `docs/architecture.md` 已规划中间件顺序、异步访问日志、`pkg/logqueue`、`pkg/counter` 与关闭时的 flush 顺序。

## Goals / Non-Goals

**Goals:**

- 用最小状态集合实现草稿 → 发布，软删除作为独立的可见性维度。
- 所有公开读路径只暴露 `published` 且未删除文章；所有作者写路径在 SQL 层带 `user_id`。
- 浏览量计数在高并发下不打爆行锁，允许近似但关闭前落库。
- 访问日志异步化后不阻塞请求，队列满可丢弃且可观测；错误日志始终同步。
- 请求超时能真正取消下游数据库操作，且不产生重复响应。

**Non-Goals:**

- 取消发布、恢复删除、定时发布、审核流。
- 精确 UV / PV 去重、Redis、多实例共享计数。
- 评论状态机改造；评论仍沿用 `approved` + 软删。
- 引入 `pkg/apperr`、DI 框架或缓存层。

## Decisions

### 1. 状态用 `text + CHECK`，不用布尔或枚举表

`status text NOT NULL CHECK (status IN ('draft','published'))`，Go 侧用 `models.PostStatusDraft/Published` 常量。

- 备选：`is_published boolean` —— 未来加状态要改列类型和所有查询；枚举表 —— 本项目的状态集合是封闭的两个值，多一张表和 join 不划算。
- DB 约束是最后一道防线；service 仍先做显式校验，返回 400/40001 而不是 500。
- 创建请求的 `status` 用 `*string` 或等价方式解码：字段缺失与显式 `null` 都视为未指定，落库为 `draft`；显式空串 `""` 仍非法。不能用普通 `string`，否则 null、缺失、空串会一起变成零值 `""`，无法区分。

### 2. 软删除与状态正交

`deleted_at timestamptz` + `gorm.DeletedAt`。删除是「可见性」而不是「状态迁移」，不引入 `deleted` 状态。

- 合法迁移只有 `draft→published`；删除可发生在任意状态，且是终态。
- GORM 会自动给带 `DeletedAt` 的查询加 `deleted_at IS NULL`，但**不会**自动加 `status='published'`，所以公开查询必须显式写状态条件。repository 只暴露 `ListPublished`/`FindPublishedByID`，禁止 handler 自己拼查询。

### 3. 发布用条件 UPDATE 保证幂等

```sql
UPDATE posts SET status='published', updated_at=now()
WHERE id=? AND user_id=? AND status='draft' AND deleted_at IS NULL
```

`RowsAffected=1` 即成功。为区分 404/403/已发布，先用一次只读查询**只按 `id + deleted_at IS NULL`** 取回 `user_id` 与 `status`（不能在该查询里带上 `user_id`，否则查不到时需要靠「查不到」区分 404 和 403 就不可能）：

- 查不到 → 404（不存在或已删，合并语义，避免探测）。
- 查到但 `user_id` 不符 → 已发布 403，草稿 404。
- 查到、作者本人、已发布 → 直接 200，不执行 UPDATE。
- 查到、作者本人、草稿 → 执行条件 UPDATE；`RowsAffected=0` 说明并发下已被别人发布或删除，重新读取后：已发布 → 200；不存在或已删除 → 404；不得 500。

条件 UPDATE 必须带 `id + user_id + status='draft' + deleted_at IS NULL`，权限和状态都在 SQL 里兜底。

备选「先查后无条件 UPDATE」在并发下会重复写 `updated_at`，条件 UPDATE 更干净。

### 4. 可见性与判定顺序

固定顺序：**参数合法性 400 → 资源存在性 404 → 可见性（草稿对非作者 404）→ 权限 403 → 业务规则**。

- 公开接口永远忽略 token，不因身份改变结果，避免缓存与测试歧义。
- 草稿对非作者 404 而不是 403：403 会泄露「该 id 存在」。
- 已发布文章对非作者 403：资源本就公开，只是无写权限。

作者入口选择 `/users/me/posts` 而不是 `?scope=mine`：

- 与 `/posts/:id` 不存在静态/参数路由冲突。
- 鉴权边界清晰：整个 `/users/me/*` 组强制登录。
- 公开接口语义完全不变，无需在同一个 handler 里分支身份。

### 5. 迁移顺序必须 expand-only 先行

```sql
ALTER TABLE posts ADD COLUMN status text;              -- 可空、无默认
ALTER TABLE posts ADD COLUMN view_count bigint NOT NULL DEFAULT 0;
ALTER TABLE posts ADD COLUMN deleted_at timestamptz;
UPDATE posts SET status='published' WHERE status IS NULL;
ALTER TABLE posts ALTER COLUMN status SET DEFAULT 'draft';
ALTER TABLE posts ALTER COLUMN status SET NOT NULL;
-- CHECK + 三个部分索引
```

关键陷阱：如果第一步就 `ADD COLUMN status NOT NULL DEFAULT 'draft'`，存量行全部变成 `draft`，后续 `WHERE status IS NULL` 回填不到任何行，旧文章会全部隐身。必须「可空无默认 → 回填 → 再设默认/NOT NULL」。

索引：

- `(status, created_at DESC, id DESC) WHERE deleted_at IS NULL` 服务公开列表。
- `(user_id, created_at DESC, id DESC) WHERE deleted_at IS NULL` 服务作者列表。
- `(deleted_at) WHERE deleted_at IS NOT NULL` 服务后续清理/审计。

### 6. 浏览量：进程内聚合 + 定时批量落库

`pkg/counter` 用 `map[uint]*atomic.Int64` + `RWMutex` 保护 map 本身，值用 atomic：

- 公开详情成功后 `Inc(postID)`；响应 `view_count = DB 值 + Pending(postID)`。
- `TakeBatch(n)` 先扣减再返回，flush 失败时 `Add` 回加，保证不丢不重。
- 后台 ticker 每 5s 用单条 `UPDATE posts SET view_count = view_count + v.delta FROM (VALUES ...) v(id,delta) WHERE posts.id=v.id AND posts.deleted_at IS NULL` 落库；批量上限 500、超时 2s。
- 关闭时 `Shutdown` 返回后、`sqlDB.Close()` 之前执行 `FlushAll`。

备选：每次请求 `UPDATE posts SET view_count=view_count+1` —— 热点文章行锁竞争严重；Redis INCR —— 引入新依赖，超出本轮范围；DB 触发器 —— 难测试且把逻辑藏进数据库。

代价：进程被 `kill -9` 最多丢一个 flush 周期（≤5s），文档声明为近似计数。

### 7. 访问日志：有界队列 + 丢弃计数，只异步访问日志

`pkg/logqueue`：容量 1024 的 `chan func()`，单 worker 顺序执行；投递用非阻塞 `select/default`，满则 `atomic.Add` 丢弃计数，并**按固定周期输出累计值** `access_log_dropped_total`（不是每次丢弃刷一条日志）。

- 只把访问日志放进队列；错误、panic、启动/关闭日志同步写，排障信息不能丢。
- 关闭顺序：停止接收（`Shutdown`）→ 关闭队列并 drain（带超时）→ counter `FlushAll` → `sqlDB.Close()`。
- 备选：无界队列 —— 内存不可控；多 worker —— 日志顺序无意义且增加关闭复杂度。

### 8. SQL 日志的 request_id：自定义 GORM logger

在 `db/db.go` 包一层实现 `gormlogger.Interface` 的 logger，`Trace`/`Error` 中先 `logger.FromContext(ctx)` 取请求级 `*slog.Logger`，取不到回退全局 logger。保留 GORM 原有的参数化占位符、慢查询阈值与错误级别。

同时在 `middleware/auth.go` 的查询补 `.WithContext(ctx.Request.Context())`，否则超时取消传不到 DB，SQL 也拿不到请求 logger。

备选：改 slog handler 全局携带 —— 无法区分请求；在每个 repository 方法手动加日志 —— 重复且容易漏。

### 9. 超时中间件放在 BodyLimit 之后、Auth 之前

`middleware/timeout.go`：3s `context.WithTimeout` 注入 request；`Next()` 后若 `DeadlineExceeded` 且 `!c.Writer.Written()` 则写 504/50400。

- 放在 BodyLimit 之后，使请求体读取也受总时长约束。
- 放在 Auth 之前，鉴权查询同样受超时保护。
- 防双写：中间件记录 `c.Writer.Written()`；所有 `response.*` 写前检查；handler 里把 `context.DeadlineExceeded` 映射 504，谁先写谁生效。
- 配置 `REQUEST_TIMEOUT` 默认 3s，必须小于 `WriteTimeout`(15s) 与 `Shutdown`(10s)；小于等于 0 或不满足该关系时启动失败。

### 10. 顺手修复旧 bug

`service/post.go:46-48` 的回查 miss 改为 `ErrPostNotFound`。不改的话，创建后的极端失败会返回 500/50000 而不是 404/500 的正确语义。

## Risks / Trade-offs

- **默认 draft 的发布窗口**：迁移完成后，旧二进制创建的文章会因 DB 默认 `draft` 而隐身。→ 停机发布，迁移与新二进制一起上线；不能停机时临时把默认设 `'published'`，下个版本再切回 `'draft'`（expand/contract）。
- **down 迁移有损**：`DROP deleted_at` 会让软删文章重新公开，并可能连带评论。→ down 先 `DELETE FROM posts WHERE deleted_at IS NOT NULL;`，该语句会因 `comments.post_id` 的 `ON DELETE CASCADE` 一并删除这些文章的评论；在 SQL 注释与 `docs/database.md` 明示；测试库验证前先备份。
- **计数非精确**：`kill -9` 丢 ≤5s 计数。→ 文档声明近似计数，不做精确对账；正常关闭保证落库。
- **异步日志丢弃**：队列满时访问日志丢失。→ 暴露 `access_log_dropped_total`，错误日志永不同步走队列。
- **现有测试大面积改动**：默认 draft 会让 handler/smoke 现有用例失败。→ 先改测试 helper，统一显式创建 `published`，单独加 draft helper，再改默认值。
- **漏写状态条件**：GORM 软删只过滤 `deleted_at`，忘记 `status='published'` 会泄露草稿。→ repository 只暴露公开专用方法；用 IDOR 测试覆盖「带作者 token 读公开详情仍 404」。
- **软删与评论**：评论行保留但文章不可访问。→ 评论 service 的存在性检查统一走 `FindPublishedByID`，不依赖外键级联。

## Migration Plan

1. 备份测试库；对已有数据的环境先导出 `posts`。
2. 发布 `000004_post_lifecycle`（up），确认存量 `status='published'`、新行默认 `draft`、三个索引与约束存在。
3. 同时上线新二进制；启动自检会检查三列是否存在，缺列快速失败。
4. 回滚：`down 1` 会先删除已软删文章再删列，属有损操作；只在确认不需要恢复软删数据时执行。
5. 验证顺序：空库 up → 带数据 up → down 1 → up，结构与回填一致。
