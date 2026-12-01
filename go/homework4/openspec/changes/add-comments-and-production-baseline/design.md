# Design

## Context

迭代 0 的现状（详见 `proposal.md` 与 `openspec/specs/`）：

- `main.go` 启动时执行 `AutoMigrate(&models.User{}, &models.Post{})`；数据库里没有 `schema_migrations`，结构与代码靠 GORM 自动对齐。
- 现有 `users`、`posts` 由 AutoMigrate 建出：时间列可空；索引名为 `idx_users_username`、`idx_users_email`、`idx_posts_user_id`；外键 `fk_posts_user`；`users.token_version` 为 `bigint NOT NULL DEFAULT 0`。
- `PostService.Delete` 是**硬删除**（`Delete(&post)`），因此评论表若不带级联，删除有评论的文章会触发外键错误并返回 500。
- 鉴权中间件已挂到文章写路由；service 通过 `NewXxxService(db)` 注入，handler 只映射哨兵错误；统一响应在 `pkg/response`。
- 测试用真实 PostgreSQL：service 测试在 `public`，handlers/middleware/migrations 分别用 `handlers_test`/`middleware_test`/`migrations_test`（`search_path` 隔离）；service/handlers/migrations 用 `migrations.Up` 建表，middleware 只依赖 `users`、仍用 `AutoMigrate`。
- `config.Load` 只校验 `JWT_SECRET` 非空；文档中「≥32 字节、prod 拒绝默认值」尚未实现（既有偏差，本变更不扩大）。

## Goals / Non-Goals

**Goals:**

- 评论三个接口端到端可用：公开列表、登录发表、作者软删除，错误顺序固定。
- 评论表现在就带三态 `status` 与 `deleted_at`，后续审核迭代只加接口和 `role`，不再改表。
- 数据库结构从 AutoMigrate 切到版本化迁移，现有库可原地接管、数据不丢。
- 生产基线最小闭环：`/healthz`、Request-ID、结构化日志（slog）、统一错误出口（404/405/panic）、HTTP 超时、SIGTERM 优雅关闭。
- 测试建库改用迁移，避免测试 schema 与真实迁移漂移。

**Non-Goals:**

- 审核接口、管理员身份、审核队列。
- 评论分页、楼中楼、点赞、敏感词。
- 文章状态/软删除（迭代 2）；本轮所有存在的文章都可评论。
- `/readyz` 拆分、指标、日志采集/存储（Loki、Kafka 缓冲，见 `docs/roadmap.md`）。
- 修复 `JWT_SECRET` 校验的文档偏差。

## Decisions

### 1. 一个变更、两个 capability

`comments` 与 `production-baseline` 分开写 spec，便于归档后各自演进；放在同一个 change 里，是因为迁移顺序与测试建库把两者绑在一起。替代方案是两个独立 change，但会造成迁移文件归属和执行顺序的重复描述。

### 2. 迁移以库方式接入，不用 CLI

本机未安装 `migrate` CLI，且现有 DSN 是 key-value 形式，CLI 需要改写 scheme。因此：

- 依赖 `github.com/golang-migrate/migrate/v4`、`database/pgx/v5`、`source/iofs`。
- `migrations/embed.go` 用 `//go:embed *.sql` 打包 SQL，对外提供 `Up/Down/Steps/Version/Force`；内部 `pgx5.WithInstance` 接收 `sql.Open("pgx", dsn)`，并显式开启 `MultiStatementEnabled`（pgx5 默认关闭多语句）。
- `cmd/migrate` 只做参数解析：`up`、`down [n]`、`version`、`force <v>`。
- `Makefile` 封装 `migrate-up/down/version/force`，开发统一走 `make`。
- 仍兼容官方 CLI 与同一个 `schema_migrations` 表，不锁定工具。

替代方案：只在启动时跑迁移（多副本竞争、回滚困难，且与架构文档 3.9 冲突）；或继续 AutoMigrate（无法版本化）。

### 3. baseline 精确镜像现有库

`000001_baseline.up.sql` 复刻当前 AutoMigrate 结果，而不是 `docs/database.md` 的最终态：

- `users`：`id bigserial PK`、`username varchar(50) NOT NULL`、`email varchar(255) NOT NULL`、`password varchar(60) NOT NULL`、`token_version bigint NOT NULL DEFAULT 0`、`created_at/updated_at timestamptz`（可空）。
- `posts`：`id bigserial PK`、`title varchar(200) NOT NULL`、`content text NOT NULL`、`user_id bigint NOT NULL`、可空时间列；`fk_posts_user`；`idx_posts_user_id`。
- 全部使用 `IF NOT EXISTS`，让已有开发库原地接管，不重复建表。
- `000001_baseline.down.sql` 先删 `posts` 再删 `users`；因为会丢数据，只在测试库执行。

`IF NOT EXISTS` 会掩盖漂移：迁移前后各跑一次 `information_schema`/`\d` 核对（写入 runbook）。时间列的可空属于现状，收紧留到后续迁移，不混进 baseline。

### 4. comments 表与级联

```sql
CREATE TABLE IF NOT EXISTS comments (
  id         bigserial PRIMARY KEY,
  post_id    bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id    bigint NOT NULL REFERENCES users(id),
  content    text NOT NULL,
  status     varchar(20) NOT NULL DEFAULT 'pending',
  deleted_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT comments_content_check CHECK (char_length(content) BETWEEN 1 AND 1000),
  CONSTRAINT comments_status_check  CHECK (status IN ('pending','approved','rejected'))
);
CREATE INDEX IF NOT EXISTS idx_comments_post_id    ON comments (post_id);
CREATE INDEX IF NOT EXISTS idx_comments_user_id    ON comments (user_id);
CREATE INDEX IF NOT EXISTS idx_comments_status     ON comments (status);
CREATE INDEX IF NOT EXISTS idx_comments_deleted_at ON comments (deleted_at);
```

- `ON DELETE CASCADE` 解决文章硬删除回归；迭代 2 文章改软删除后级联不再触发。
- 数据库默认 `pending` 是对未来审核的安全默认；阶段 1 由 service 显式写 `approved`，测试断言 service 写入值，不依赖默认值。
- `char_length` 按字符计，与 Go 的 rune 校验一致；`content` 入库前已 trim，CHECK 只兜底。
- `updated_at` 现在就建，审核通过/拒绝时要更新它。

### 5. 启动不迁移，只快速失败

`main.go` 删除 AutoMigrate；`db.New` 之后检查 `dbConn.Migrator().HasTable(&models.Comment{})`，缺失则 `log.Fatal("数据库未迁移：请先执行 make migrate-up")`。迁移作为独立步骤（本地 `make migrate-up`、生产 job）执行，避免多副本同时 DDL 和隐式改表。测试 helper 自己调 `migrations.Up`，不依赖应用启动。

### 6. 评论模型与可见性

- `models.Comment`：`ID`、`PostID`、`UserID`、`Content`、`Status`、`gorm.DeletedAt`、`CreatedAt`、`UpdatedAt`、`User` 关联；状态常量 `pending/approved/rejected`。
- `CommentService{db}`：
  - `Create(userID, postID, content)`：先校验内容（400）→ 查文章（404）→ 写 `status=approved` → `Preload("User")` 返回。文章在检查后被删导致的 `23503` 外键错误也映射为 `ErrPostNotFound`。
  - `ListByPost(postID)`：先查文章（404）→ `status=approved` 且 `deleted_at IS NULL`（GORM 自动）→ `created_at ASC, id ASC` → `Preload("User")`；初始化 `[]models.Comment{}` 保证 `[]`。
  - `Delete(userID, commentID)`：查未删除评论（404）→ 作者判断（403）→ 条件软删除；`RowsAffected==0` 按 404 处理竞态。
- 公开响应不暴露 `status`：公开列表天然只有 approved，暴露状态反而泄露审核实现；作者也无需知道内部状态。审核接口后续单独返回。
- 软删除用 `gorm.DeletedAt`，查询自动过滤；测试同时断言 API 不可见与原始行仍存在。

### 7. 错误契约

新增 `ErrCommentNotFound`，复用 `ErrInvalidInput`、`ErrPostNotFound`、`ErrForbidden`。判断顺序：

- 创建/列表：handler 先校验 id（400）与 JSON/内容（400），service 再判文章（404）。
- 删除：id（400）→ 评论存在（404）→ 作者（403）。
- 未知数据库错误：日志记明细，响应 500/50000；鉴权阶段数据库故障仍是 503/50301。

### 8. Request-ID 与结构化日志

**中间件顺序**（AccessLog 必须在 Recovery 外层，才能记录 panic 后的 500）：

```text
RequestID → AccessLog → Recovery → BodyLimit → [Auth] → Handler
```

- 新增 `pkg/requestid`：统一 `HeaderName`、Gin 上下文键与 context 键，避免各层重复字符串。
- `middleware.RequestID()`：只接受**恰好一个**匹配 `^[A-Za-z0-9._-]{1,64}$` 的 `X-Request-ID`；缺失、非法或多值都用 `crypto/rand` 生成 16 字节 hex。在 `c.Next()` 前写 `c.Set` 与响应头。
- `pkg/response` 增加 `request_id,omitempty`，`write` 从上下文读取；`omitempty` 保证未挂中间件的孤立测试响应不变。
- 新增 `pkg/logger`（`New/ParseLevel/ParseFormat/WithContext/FromContext/Discard`）：dev 用 `TextHandler` + info，prod 用 `JSONHandler` + warn；`LOG_LEVEL`/`LOG_FORMAT` 可覆盖；只在 `main` 调一次 `slog.SetDefault`。
- `middleware.AccessLog` 生成 `base.With("request_id", id)` 并通过 `logger.WithContext` 放入请求 context；handler 与鉴权中间件用 `logger.FromContext(c.Request.Context())` 记录错误，不把 logger 穿过 service 构造函数。
- 访问日志字段：`method`、`path`、`status`、`latency`、`client_ip`、`size`、`request_id`；2xx/3xx info，4xx warn，5xx error。绝不记录请求体、Authorization、密码或 token。
- GORM 用 `gormlogger.NewSlogLogger`（v1.31.2 内置，已实现 `ParamsFilter`），保留 `ParameterizedQueries`、`SlowThreshold=200ms`、`IgnoreRecordNotFoundError`；dev Info，prod Warn。
- `db.New` 与 `router.New` 用可变参数选项接收 logger：测试默认传 `logger.Discard()`，避免日志噪音；`main` 传应用 logger。
- 既有「枚举防护」测试按字节比较响应体，会因 ID 不同而失败：测试改为所有请求携带同一个合法 `X-Request-ID`。
- service 尚未接收 `context.Context`，本轮 SQL 日志不带 `request_id`；HTTP 访问/错误日志已关联，SQL 关联列为后续项。

### 9. 统一错误出口与 `23503`

- `pkg/response` 增加 `MethodNotAllowed`（405/40500）。
- `router.New` 设置 `HandleMethodNotAllowed = true`；`NoRoute` 返回 404/40400，`NoMethod` 返回 405/40500，避免 Gin 默认纯文本。
- 自定义 `middleware.Recovery` 替换 `gin.Recovery`：记录 `panic` 与 `debug.Stack()`；`!c.Writer.Written()` 时写 500/50000 统一 JSON；无论是否已写响应都 `c.Abort()`，防止后续 handler 被执行。
- `CommentService.Create` 的 `23503` 只映射文章外键（`comments_post_id_fkey`，带 `post_id` 子串兜底）为 `ErrPostNotFound`；`comments_user_id_fkey` 等其他外键仍返回 500，避免误报 404。

### 10. healthz

`GET /healthz` 挂在引擎根、`/api/v1` 之外、免鉴权。用 `sqlDB.PingContext`，2 秒超时；成功 `200/code=0`，失败 `503/50301`，不返回错误细节。本轮 healthz 同时承担 readiness 语义；`/readyz` 拆分留到迭代 6。

### 11. 优雅关闭

`main.go` 改用 `http.Server`（`ReadHeaderTimeout 5s`、`ReadTimeout 10s`、`WriteTimeout 15s`、`IdleTimeout 60s`），`signal.NotifyContext(SIGINT, SIGTERM)`，`Shutdown` 超时 10 秒；`http.ErrServerClosed` 视为正常；`Shutdown` 返回后再关 `sql.DB`，保证在途请求仍有连接。可选把 `serve(ctx, srv)` 抽出做单元测试，否则以冒烟/手工验证为准。

### 12. 测试建库策略

- 新增 `migrations/migrate_test.go`：独立 schema 里 `Up` → 校验表/索引/外键/CHECK → `Down`/`Up` 往返。
- `service/{auth,post,comment}_test.go` 与 `handlers/auth_test.go` 的 helper 改为先 `migrations.Up`；`TRUNCATE` 改为 `comments, posts, users RESTART IDENTITY CASCADE`。
- `middleware` 测试只用到 `users`，可继续 AutoMigrate users，避免无关迁移依赖。
- 测试 DSN 仍需 URL 形式，因为 handler helper 会追加 `search_path`；迁移 helper 同时接受 key-value 与 URL。

### 13. 审核状态机（本轮只设计，不实现）

- 状态：`pending → approved` 或 `pending → rejected`；`approved`/`rejected` 为终态，重复审核返回 409/40900。
- `rejected` 保留记录，公开列表不可见；软删除与状态独立，作者删除优先于审核展示。
- 管理员身份在实施审核迭代时决定（`users.role` 或配置白名单）；无论哪种，审核接口都挂受保护路由并复用 `RequireAuth`。
- 阶段 1 自动通过等价于创建即 `approved`，未来切换为人工审核只需改 service 写入值并加审核接口，无需迁移默认值。

## Risks / Trade-offs

- [baseline 与现有库漂移] → `IF NOT EXISTS` 会掩盖差异；runbook 增加迁移前后核对查询，验收时人工比对。
- [pgx5 多语句默认关闭] → `migrations` 显式开启；将来 `CREATE INDEX CONCURRENTLY` 必须单独成一个迁移文件。
- [文章硬删除 + 评论外键] → 已用 `ON DELETE CASCADE` 并在测试中覆盖「删有评论的文章」。
- [检查后文章被删] → 创建时映射 `23503` 为 404，避免 500。
- [Request-ID 破坏字节级断言] → 调整枚举防护测试的请求头；新增 request-id 单测。
- [软删除过滤遗漏] → 公开列表与删除查询都依赖 GORM 默认过滤，测试同时验证 API 与原始行。
- [无分页] → 评论量大时响应膨胀，记录为迭代 3 风险。
- [既有文档偏差] → `JWT_SECRET` 校验文案本轮只记录不修改；在 runbook 标注为未实现。

## Migration Plan

1. 备份开发库；用核对查询记录当前 `users`/`posts` 结构。
2. 测试库先验证 `000001` + `000002` 的 `up → down 1 → up`。
3. 开发库执行 `make migrate-up`，`make migrate-version` 应为 2 且 `dirty=false`；核对 `comments` 结构与索引。
4. 部署顺序：备份 → 迁移 → 发布新版本 app（旧版本在新增表上仍可运行）→ `/healthz` 通过后切流量。
5. 回滚：应用回旧镜像；schema 用向前修复，不在生产执行 `down`。

## Open Questions

- 管理员身份采用 `users.role` 还是配置白名单：不影响本轮表结构与接口，按 `docs/roadmap.md` 安排在迭代 4，与审核接口一起决定。
- 评论分页参数（页码或游标）：留到迭代 3，与文章分页一起定。
