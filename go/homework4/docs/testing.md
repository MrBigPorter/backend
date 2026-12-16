# 测试方案

## 一、测试分层

| 层 | 工具 | 测什么 | 何时写 |
|---|---|---|---|
| 单元 | 标准库 testing + 表驱动 | service 业务规则 | 写 service 时 |
| 组合根 | 标准库 testing + `net.Listen` / `httptest` | `internal/app` 的启动顺序、结构检查、优雅关闭 | 改启动/关闭流程时 |
| 集成 | httptest + 测试库 | 路由、中间件、状态码 | 每个接口 |
| 迁移 | golang-migrate + information_schema | up/down/回填/索引 | 每个迁移文件 |
| 并发 | `go test -race` + 多 goroutine | 文章状态机与 repository 竞态（当前）；counter/logqueue（迭代 2 落地后）；缓存（迭代 3 已落地） | 并发代码 |
| 外部依赖 | fake + compose 集成 | R2、Kafka、ffmpeg：单元测试一律用 fake；真实服务只在 11/13 的容器联调验证 | 迭代 3.5 起 |
| 基准 | `go test -bench` + `b.RunParallel` | 鉴权链路；迭代 7 第 0 项 `BenchmarkGetPost`、`BenchmarkCreateComment` 服务层基线（串行/并行、p50/p99/QPS/alloc/pool） | 性能相关改动 |
| 冒烟 | `go test -tags smoke ./smoke`（需先起服务；遇 429 按 `Retry-After` 自动重试） / Postman | 端到端业务流 | 每轮结束 |

## 二、测试环境与数据库约定

测试连真实 PostgreSQL（独立库 `blog_test`），不 mock。本节是数据库相关约定的权威说明；建库、跑测试等命令见 [runbook.md](runbook.md) 第二节。

### 2.1 库与 DSN

- 只连独立库 `blog_test`，用 `TEST_DATABASE_URL` 指定：

  ```bash
  export TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable'
  ```

- 必须是 URL 形式。`handlers`、`repository`、`middleware`、`migrations` 的 helper 会解析它并追加 `search_path`；`host=... user=...` 形式无法解析。
- **绝不能指向开发库 `blog`**：测试会 `TRUNCATE` 表、`DROP SCHEMA`。
- 只有环境变量为空时才 `t.Skip`；DSN 写错会直接 `t.Fatalf`，不会静默跳过。`go test` 显示 `ok` 不代表数据库用例真的跑了，用 `-v` 看 `SKIP`。

### 2.2 一个库，多个 schema

`go test ./...` 默认并行跑不同包。service 用默认 `public`，其他包各自换 schema，避免同时 `TRUNCATE` 互相删数据。

| 包 | 入口 helper | schema | 建表 | 清理 |
|---|---|---|---|---|
| service | `newTestAuthService` / `newTestPostService` / `newTestCommentService` | `public` | `migrations.Up` | 用例前后 `TRUNCATE comments, posts, users ...` |
| handlers | `newTestEngine` | `handlers_test` | 删/建 schema 后 `migrations.Up` | 同上 |
| repository | `newTestEnv` | `repository_test` | 删/建 schema 后 `migrations.Up` | 同上 |
| middleware | `newTestDB` | `middleware_test` | `CREATE SCHEMA IF NOT EXISTS` + `AutoMigrate(users)` | `TRUNCATE users ...` |
| migrations | `setupMigrationSchema` | `migrations_test` | 删/建 schema 后 `Up → Down 1 → Up` | `DROP SCHEMA ... CASCADE` |
| internal/app | `testDSNWithSchema` | `app_test` | 删/建 schema 后按需 `migrations.Up` | `DROP SCHEMA ... CASCADE` |

- `internal/app` 的 `serve` 用例不连库：用 `net.Listen("tcp", "127.0.0.1:0")` 拿随机端口，验证取消 ctx 后在途请求仍能完成、Listener 错误会向上返回。`Run` 只测试错误返回（非法 `CONFIG_ENV`、非法日志配置），不启动 HTTP。
- `internal/app` 的结构检查与装配用例需要 `TEST_DATABASE_URL`，复用独立 `app_test` schema；缺 `status`/`view_count`/`deleted_at` 列的用例只在 `app_test` 里 `DROP COLUMN ... CASCADE`。
- `make test-unit` 只跑 `./config ./pkg/...`，不包含 `internal/app`；本地验证用 `go test -race ./internal/app`。`internal/app` 的 `TestBuild*`/`TestCheck*` 在缺少 `TEST_DATABASE_URL` 时会 skip，加 `-v` 确认真的执行。

- `schema_migrations` 也在各自 schema 里，所以迁移测试不会改到 `public` 的版本记录；middleware 用 AutoMigrate，没有这张表。
- `db` 包只连库执行 `pg_class` 查询，不建表也不写数据，不参与 schema 隔离。
- 除 service 外，新测试包不要再占用 `public`。同一包内的数据库用例不要加 `t.Parallel()`，它们共享一个 schema，会互相清表。

### 2.3 建表方式：以迁移为准

- service / handlers / repository 一律用 `migrations.Up`，和线上执行同一套 SQL；不要用 `AutoMigrate` 建 `users`、`posts`、`comments`，否则外键、索引、CHECK 会和迁移文件漂移。
- handlers、repository 和 migrations 每次先删/建 schema，避免旧的 AutoMigrate 结构混进迁移 SQL。
- 唯一例外是 middleware：它只依赖 `users` 表，所以保留 `AutoMigrate(&models.User{})`。新测试如果用到 posts/comments，应改用 `migrations.Up` 并像 handlers 一样重建 schema，不要扩大这个例外。

### 2.4 清理策略

- service / handlers / repository：每个用例开始前 `TRUNCATE comments, posts, users RESTART IDENTITY CASCADE`，`t.Cleanup` 再清一次。`CASCADE` 处理外键，`RESTART IDENTITY` 让自增 ID 从 1 开始。
- middleware：只清 `users`。
- migrations：不 `TRUNCATE`，直接删/建整个 schema，结束后 `DROP SCHEMA ... CASCADE`。
- helper 里的 cleanup 错误是故意忽略的：故障注入用例会主动关掉连接池，这时清理失败是预期行为。
- 同一个 schema 同时只能跑一组测试。不要并行执行两次 `go test ./service`，也不要在 service 测试期间手动 TRUNCATE/migrate `public`。
- 进程被强杀时 cleanup 可能没执行，残留数据要手动清（命令见 [runbook.md](runbook.md) 2.5）。

### 2.5 运行、跳过与排错

- 完整命令：`TEST_DATABASE_URL='...' make test`（内部是 `go test -race -count=1 ./...`）。`-race` 必开，`-count=1` 避免使用缓存。
- 包默认并行，正确性靠 schema 隔离，不靠串行。机器慢或日志太乱时可以加 `-p 1`，约定不变。
- `make test` 在缺少 `TEST_DATABASE_URL` 时**直接失败**并提示，不会假全绿；不依赖数据库的用例用 `make test-unit`（只跑 `./config ./pkg/...`）。
- 直接执行 `go test ./...` 时数据库用例仍会 `t.Skip`，看到 `ok` 不代表跑了数据库用例；加 `-v` 查 `SKIP`。
- 常见问题：
  - 旧 schema 残留：handlers/migrations 每次重建；middleware 的 `CREATE IF NOT EXISTS` 不会删旧结构，`public` 也一直保留。结构异常时手动 `DROP SCHEMA middleware_test CASCADE`，或重建 `blog_test`。
  - 修改已执行过的迁移不会自动重跑，需要重置对应 schema。
  - 迁移 `dirty=true`：后续 `up` 都会失败。先修 SQL，再用 `cmd/migrate force <version>` 修正（对测试库执行时加 `DATABASE_URL="$TEST_DATABASE_URL"`，scoped schema 要使用带 `search_path` 的 DSN），或者直接删/建 schema。
- 手动查看：`\dt public.*`、`\dt handlers_test.*`、`\dt repository_test.*`、`\dt middleware_test.*`、`\dt migrations_test.*`，以及对应 schema 里的 `schema_migrations`。

### 2.6 repository 层测试

- `repository/` 用独立 schema `repository_test`，由 `newTestEnv` 删/建 schema 后跑正式迁移；与 service 的 `public`、handlers 的 `handlers_test` 并行跑也不会互相清表。
- 每个 repository 方法都要求传 `ctx`。`TestPostRepositoryContextCanceled`、`TestCommentRepositoryContextCanceled` 传入已取消的 context，断言返回 `context.Canceled` 且不返回业务数据。
- 公开方法约定：`ListPublished`、`FindPublishedByID` 只返回 `status='published'` 且未软删；列表按 `created_at DESC, id DESC`，空结果为 `[]`；草稿、软删、他人数据一律不可见。`ListByAuthor`、`FindByIDForAuthor` 按 `user_id` 过滤并包含草稿。新增方法同样要覆盖 context 取消与连接池关闭。
- `TestUserQueryOnlySelectsPublicColumns` 用 `db.WithSlogLogger` + `bytes.Buffer` 捕获 SQL：文章和评论的作者查询必须出现 `username`，不能出现 `password`、`email`、`*`。第三个子用例故意用未加投影的 `Preload("User")`，断言检查函数能识别出 `SELECT *`，防止测试本身失效。
- 数据库故障用例主动关闭连接池，断言错误原样上抛，不被误判成 404/403/400；唯一约束冲突仍保留 `23505`，由 service 映射成业务错误。

### 2.7 其它测试约定

- service 覆盖率目标 ≥ 70%；不带 `TEST_DATABASE_URL` 时数据库用例会 skip，覆盖率会虚低。
- Redis 不可用时必须走「降级直查 DB」分支，并有测试覆盖（迭代 3 起已生效）。
- 每轮实际执行结果（用例、请求、响应、结论）记录在 [test-report.md](test-report.md)。

## 三、各迭代测试用例

### 迭代 0 — MVP

- auth 注册：注册成功；重复用户名/邮箱 409（统一文案）；大小写变体 409；trim 后入库；用户名非法字符 400；密码 <6 或 >72 字节 400；邮箱格式错误 400；非法 JSON 400；密码入库是 bcrypt；查询错误不当成可注册；未知唯一冲突 500；响应不含 password
- auth 登录：username/email 登录 200；大小写与首尾空格归一化；响应含 token + user、无 password、带 `Cache-Control: no-store`；错密码、用户名不存在、邮箱不存在三种情况 401 且 body 逐字节相同（带 Request-ID 后，测试需让两次请求使用同一个 `X-Request-ID`）；缺字段/非法 JSON/password >72 字节 400；72 字节密码可登录；数据库断开 500
- 单端登录：连续两次登录版本 1→2，旧 token 401、新 token 放行；失败登录不改变版本；并发登录只有较高版本有效
- token：签发/解析往返；过期、错密钥、篡改、`alg=none`、缺 exp、错 issuer、`user_id=0` 全部拒绝
- middleware：合法 token 放行并注入 user_id/username；缺头、格式错、过期、错密钥、版本旧、用户已删 → 401；数据库断开 → 503；压测对比“挂 / 不挂”中间件的单请求耗时与并发吞吐，P99 附加开销目标 ≤ 1ms
- bodylimit：超过 1MB 的请求体返回 4xx，进程不退出，随后正常请求成功
- post service：创建成功（标题 trim、内容保留原文、作者取自入参）；空/空白/201 字符标题与空白内容 400；列表空结果为非 nil 空切片、按时间倒序；详情存在/不存在；局部更新只改标题、只改内容、两个都传、两个都不传 400；非作者 403、不存在 404 优先；作者删除、非作者 403、重复删除 404；数据库断开时五个方法返回错误且不误判 404
- post handler：创建 201 与字段集合（含 `username`、无内部字段、伪造 `user_id` 被忽略）；非法 JSON/缺字段/空标题/201 字符/空内容 400；列表未登录 200、空列表 `[]`；详情 200/404、id 0/负数/非数字 400；更新局部语义与 403/404；删除 200、重复删除 404、403；无 token 401、旧 token 401、新 token 放行；数据库断开 500 且不泄露细节
- handler 通用：非法 JSON 400；缺必填字段 400
- 冒烟：`docs/api.md` 的 curl 脚本；自动化版本 `go test -tags smoke ./smoke`（需先起服务），文章流程见第 8 条

### 迭代 1 — 评论 + 生产基线

- 评论 service 创建：成功写 `pending`（迭代 4 起；迭代 1–3 为 `approved`）并返回作者名；内容 trim 后存储；1000 字符成功、1001 字符 400；空白/缺失 400 且不写库；文章不存在 404；内容非法且文章不存在时 400 优先；检查后文章被删的 `23503` 映射 404；数据库断开返回错误
- 评论 service 列表：空结果为非 nil 空切片；只返回 `approved` 且未软删除；按 `created_at ASC, id ASC`；软删除后 API 不可见但原始行仍存在；文章不存在 404
- 评论 service 删除：作者软删除成功；非作者 403；不存在/重复删除 404；`RowsAffected=0` 竞态按 404；数据库断开返回错误
- 评论级联：删除带评论的文章成功，评论随之删除
- 评论 handler：发表 201 与九字段（含 `status`，无 `deleted_at`/`email`/`role` 等内部字段）、伪造 `user_id`/`status` 被忽略；400/401/403/404/500 全矩阵；公开列表无 token 200、带坏 token 仍 200；旧 token 401；删除 200/403/404
- 迁移：空库 up 后三张表、外键、索引、CHECK 齐全；已有库接管不丢数据；down 1 可回退；再 up 一致；未迁移时应用启动快速失败
- request-id：合法入站值原样回显（响应头、响应体、日志一致）；未带时生成 32 位 hex 且两次不同；非法/超长/空格/尖括号/重复头被替换，响应头只有一个值
- 结构化日志：`pkg/logger` 的级别/格式解析（非法值报错）、context 往返与回退、`Discard`；访问日志 200 Info、4xx Warn、500 Error，字段含 method/path/status/latency/client_ip/size/request_id；handler 从 context 取到的 logger 带同一 rid。日志敏感信息与异步并发写入在迭代 2 的 logqueue 用例中覆盖
- 统一错误出口：未知路由 404/40400、已知路径错误方法 405/40500、panic 500/50000，均为统一 JSON 且带 `request_id`；panic 前已写响应时不重复写 body，panic 后 handler 只执行一次（验证 `Abort`）
- GORM 日志：同一 slog handler，GORM 构建的 SQL 含 `$1` 占位符不含参数值；`Raw(...).Scan` 的 Row 路径会把参数拼进日志，因此 `Trace` 统一对邮箱（`a***@example.com`）与 bcrypt 哈希（保留 `$2a$10$` 前缀）做脱敏；dev Info 输出快查询、prod Warn 静默快查询，`pg_sleep(0.25)` 记 Warn，失败记 Error
- `23503` 映射：表驱动覆盖文章外键、用户外键、非 PG 错误；确定性 FK 竞态用例（临时 callback/trigger，不用 sleep）返回 404 而不是 500
- 探针：DB 正常时 healthz 200；关闭 DB 后 healthz 503/50301；免鉴权，带坏 token 仍按探针处理
- 优雅关闭：SIGTERM 后停止接收新请求、在途请求完成、进程 10s 内退出；`ErrServerClosed` 不记为错误
- 冒烟：评论流程（发表、公开列表顺序、401、400、404、非作者 403、作者软删除、重复删除 404、删带评论文章 200）、healthz（200、坏 token 200、错误方法 405）、Request-ID 回显、未知路由 404、错误方法 405；503 需停库后单跑 `SMOKE_HEALTHZ_DOWN=1 go test -tags smoke -run TestHealthzDatabaseDown ./smoke`
- 回归：迭代 0 全部用例；登录枚举与冒烟使用固定 `X-Request-ID`，避免响应体随生成值变化

### 迭代 2 — 文章生命周期

执行前提：`TEST_DATABASE_URL` 指向独立库 `blog_test`；各包 schema 隔离见 2.2；数据库用例不加 `t.Parallel()`；统一 `go test -race -count=1 ./...`，加 `-v` 确认没有 skip。以下「断言」均指测试中的显式断言，不是人工观察。

**正例**

- 创建：不带 `status` 或显式 `null` → 201 且落 `draft`；`published` 创建后直接公开；响应 9 个字段（`id/title/content/user_id/username/status/view_count/created_at/updated_at`）逐字段断言类型，无多余键
- 发布：作者草稿 → 200 且 `status=published`；作者已发布重复 publish → 200 幂等，不重复写 `updated_at`
- 公开读：列表/详情只返回 `published` 且未删，按 `created_at DESC, id DESC`；空列表 `[]`
- 作者读：`/users/me/posts` 含自己的草稿与已发布，按 `created_at DESC, id DESC`，空 `[]`；`/users/me/posts/:id` 能读自己的草稿
- 更新：只改 title / 只改 content / 两者都传；删除后行仍在且 `deleted_at` 非空
- 评论回归：公开列表只含 `approved` 未删，`created_at ASC, id ASC`，空 `[]`
- 浏览量：详情响应 `view_count = DB 值 + 进程内 pending`，flush 后仍等于总增量
- 迁移：空库 up 建三列、两 CHECK、三索引；存量文章回填 `published`、新行默认 `draft`；up→down→up 一致
- 基础组件单元：counter 100 goroutine × 1000 次求和；logqueue 投递数 = drain 数；config 默认值与环境变量覆盖（迭代 7 第 1 项另补 1 万并发与分片测试，见下文）

**反例**

- 可见性矩阵：草稿对非作者列表不含/详情 404；已发布非作者更新/删除/publish 403；已删一律 404；公开详情带作者 token 仍按公开语义返回
- 坏输入：`status` 为 `archived`/空串/类型错误 400；id 为 0/负数/非数字/超大数 400 且不查库；请求体非 JSON、超长 title 400
- 更新伪造 `user_id`/`status` 被忽略，作者与状态不变
- 公开列表/详情、评论列表带无效或过期 token 仍 200
- 非作者给 draft 发评论 404；对 draft/软删/不存在文章评论均 404
- 重复删除 404；作者不能更新已删文章
- 分页：迭代 2 时 `limit=2` 仍返回全量；迭代 3 已落地分页，见下节

**并发**

- 20 goroutine 同时 publish 同一草稿：恰好一个 `RowsAffected=1`，全部 200，无 500
- 100 goroutine 并发访问同一已发布详情：最终 `view_count` 增加 100（`-race`）
- 两个 goroutine 同时更新同文章不同字段，50 轮：两个字段都是新值
- 并发 delete 同一文章：一个 200、其余 404、无 500，评论行保留
- 并发交叉（≥50 轮，屏障同步）：publish+delete、update+delete 不出现 500；delete 200 后最终 404；publish/update 返回 200 不得让已删文章复活
- 评论创建与文章软删竞态：不 500；201 时评论不可通过已删文章接口访问；后续创建 404
- logqueue 队列满：投递不阻塞、drop 计数增加；counter `-race` 无竞争

**异常/故障**

- 业务查询（publish/update/公开读/作者读/评论）连接池关闭 → 500/50000，不误判 404/401，响应不含 SQL
- 鉴权查询故障 → 503/50301，不当作未登录返回 401
- 浏览量 flush 失败：整批 `Add` 回加，下一周期重试成功，最终值不丢不重；flush 跳过已删文章
- 超时与客户端断开：下游查询随 context 返回 `context.Canceled`/`DeadlineExceeded`；超时返回 504/50400 且只写一次响应
- 异步日志：队列满时 5xx/panic 日志仍同步写出；`access_log_dropped_total` 按周期累计输出
- 配置：`REQUEST_TIMEOUT <= 0`、`>= WriteTimeout(15s)` 或 `>= Shutdown(10s)`，以及非法 `LOG_LEVEL`/`LOG_FORMAT` 时启动失败

**生命周期**

- SIGTERM：在途慢请求完成、访问日志 drain、计数 `FlushAll`、退出码 0
- SIGKILL 于 flush 周期内：重启后结构完好，计数为最后一次 flush 值、永不为负，丢失不超过一个周期（≤5s）
- 队列关闭后 worker 退出、channel 不 panic；关闭等待超时（10s）后强制退出

**数据量**

- 10 万篇混合状态文章：公开列表命中 `idx_posts_status_created_at_id`、作者列表命中 `idx_posts_user_id_created_at_id`，`EXPLAIN (ANALYZE, BUFFERS)` 无 seq scan，耗时记录进 test-report
- 迭代 2 时公开列表与作者列表无分页；迭代 3 已落地，响应改为六字段信封

**安全**

- IDOR：用户 B 用 A 的 id 执行 PUT/DELETE/publish → 403/404，响应不泄露标题/内容；遍历 `/users/me/posts/:id` 读他人文章 → 404；公开详情带 A 的 token 读 A 的草稿 → 404
- token：新接口对 `alg=none`、签名篡改、已过期、改密码前旧 token 均 401
- SQL 注入：`title`/`content`/`id` 传 `' OR 1=1 --`、`'; DROP TABLE posts; --`，按业务错误处理、不 500、表结构不变（与迭代 3 搜索的 `%`/`_` 转义区分）
- 日志：`grep -i 'password\|authorization\|token'` 无敏感值，不记录请求体
- 响应：成功响应无 `password`；500 不泄露 SQL、连接串或堆栈

已知边界：浏览量是近似计数（SIGKILL 丢 ≤5s）；000004 down 有损并连带删除已软删文章的评论；公开列表与作者列表在迭代 2 时未分页（迭代 3 已落地）。

### 迭代 3 — 规模与查询

执行前提同迭代 2，另有三个约定：

- **Redis 可选**：缓存单测用 fake store 或 `cache.Noop`，不连真实 Redis；`TestCacheDownDegradesToDatabase` 连死端口验证降级。跑 `go test` 不需要启动 Redis，真实容器行为只在手工联调时验证。
- **限流隔离**：限流器是进程内 map，同一 IP 会共享令牌桶。测试用 `req.RemoteAddr` 指定不同 IP（`TestRateLimiterDifferentIPsIndependent`、`TestRouterRateLimitOnlyPublic`），需要复现 429 的用例故意用同一 IP（`TestBuildRateLimitEnabled`）。不要用默认 IP 连打多个用例。每个限流器最多保留 `rate_limit_max_entries` 条记录，满了淘汰最久未出现的 key，被淘汰 key 重新计数。
- **大表数据**：10 万文章/20 万评论用脚本单独准备，不放进 `go test`；脚本只许指向独立测试库。

**正例**

- 公开列表分页：`TestListPagedAndSearch`、`TestPostRepositoryListPublishedPaged`；`page` 归一化、`total/total_pages/has_next` 正确、空页 `items=[]`
- 作者列表分页：`TestListMinePaged`；只统计本人未删除文章，信封与公开列表一致
- 搜索：`TestPostRepositoryListPublishedSearch`；命中/不命中/大小写；`%`、`_`、`\` 按字面量处理
- 热门：`TestPostRepositoryListHot`、`TestHotPostsHandler`；只含 published 未删，按 `view_count DESC, id DESC`
- 评论分页：`TestListCommentsPaged`、`TestListCommentsHandlerPaged`；只含 approved 未删，顺序 `created_at ASC, id ASC`
- 缓存：`TestPostCacheMissThenHit`（首次回库、二次命中）、`TestCacheStaleAfterUpdate`、`TestCacheHitDeletedPostReturnsNotFound`
- 布隆：`TestBloomNoFalseNegative`、`TestPublishAddsToFilter`、`TestCreatePublishedAddsToFilter`、`TestGetFilterRejectsMissingID`
- 限流：`TestRateLimiterBurstPlusOne`、`TestBuildRateLimitDisabled`、`TestRateLimiterEvictsOldest`；burst 内放行，第 burst+1 个 429；上限内保留最近访问 key 并淘汰最旧 key

**反例**

- 分页参数：`page=0/负数` 归一化为 1，`size<=0` 用默认值，`size>100` 截到 100；非数字参数 400 且不查库（handler 用例断言）
- 搜索空串/超长/非法 UTF-8：空 `q` 等价于不搜索；非法 UTF-8、NUL、超过 200 rune 返回 400；不出现 500
- 缓存坏数据：`TestCacheCorruptJSONFallsBackToDatabase`；坏 JSON 按 miss 回库并重写
- 布隆误判：`TestGetFilterStalePositiveFallsThrough`；过滤器说“可能存在”但库里没有，最终 404
- 限流：`TestRateLimiterBurstPlusOne` 断言 429/`42900` 与 `Retry-After >= 1`；`TestRouterRateLimitOnlyPublic` 断言受保护写、OPTIONS、healthz 不被限；`TestRateLimiterEvictedKeyStartsFresh` 验证被淘汰 key 按新桶重新放行；`TestLoadValidation` 拒绝 `rate_limit_max_entries <= 0`

**并发**

- 同 ID 首访：`TestCachePenetrationConcurrentSameID`，50 并发 → DB 1 次（singleflight）
- 缓存读写：`TestCacheConcurrentReadsAndUpdate`，50×20 读 + 1 更新，`-race`
- 布隆：`TestBloomConcurrent`
- 限流 map：`TestRateLimiterConcurrentAllow`、`TestRateLimiterMaxEntriesConcurrent`，多 IP 并发打点与并发清理/淘汰无 race，记录数不超过上限
- 分页与写入交叉：见 9.1（集成验收）

**异常/故障**

- Redis 报错/超时：`TestCacheErrorDegradesToDatabase`、`TestCacheErrorNotFoundStillNotFound`、`TestCacheDownDegradesToDatabase`；按 miss 查库，不返回 5xx
- 失效失败：`TestCacheDelErrorDoesNotFailUpdate`；写操作仍成功，只 warn
- 启动 Ping 失败：`TestBuildCacheDisabledWhenPingFails`、`TestBuildCacheDisabledWithoutAddr`；降级为 `Noop` 照常启动
- 限流关闭：`TestBuildRateLimitDisabled`；连续请求不出现 429

**生命周期**

- 详情/负缓存过期：`TestDetailCacheExpires`、`TestNegativeCacheExpires`
- 停机：`TestDepsCloseClosesCache`、`TestDepsCloseTwiceNoPanic`；limiter/cache 只关一次，重复 close 不 panic
- 限流 ticker：`TestRateLimiterCleanupRemovesIdle`；空闲 IP 被回收；`TestRateLimiterCloseWaitsNoLeak` 验证重复/并发 `Close()` 安全且清理 goroutine 退出后 goleak 无残留

**数据量**

- 准备 10 万文章 + 20 万评论：

  ```bash
  export TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable'
  make seed-large SEED_DATABASE_URL="$TEST_DATABASE_URL"
  # 自定义数量：POSTS=50000 COMMENTS=100000 make seed-large ...
  ```

  脚本只写 `blog_test` 的 `public` schema；跑 `go test ./...` 后 `public` 会被清空，容量检查要放在测试之后单独做。
- 用 `EXPLAIN (ANALYZE, BUFFERS)` 检查公开列表、作者列表、搜索、热门、评论分页的索引命中，结果记录到 [test-report.md](test-report.md)；不自动断言执行计划

**安全**

- 搜索注入：`q=' OR 1=1 --`、`%`、`_`、`\` 不改变查询语义、不 500
- 随机 ID 穿透：`TestGetFilterRejectsMissingID` 在布隆层直接 404，不读缓存、不查库
- 限流只按 `ClientIP()` 计数；伪造 `X-Forwarded-For` 不影响（`TestRouterClientIPIgnoresForwardedHeaders`）；`TestRateLimiterMaxEntriesConcurrent` 验证大量唯一 key 下记录数有硬上限，配置错误仅输出数值、不打印 key/IP

### 迭代 3.5 — 文件上传、HLS 与转码 Kafka

执行前提：

- **外部依赖全部 fake**：service/handler 用内存版 `fakeFileRepo`/`uploadFakeStore`；worker 用 `fakeRepo`/`fakeStore`/`fakeMedia`；repository 用真实 `blog_test` schema。跑 `go test` 不需要 R2、Kafka 或 ffmpeg。
- **真实链路**在 11/13 组的 compose 集成验证：Kafka 收到任务、worker 真跑 ffmpeg、manifest 可在 HLS.js/Safari 播放。单元测试只证明分支与状态机，不证明 ffmpeg 兼容性。
- 数据库用例集中在 `repository/`（`repository_test` schema）与 `service/`（`public`）；`cmd/transcode-worker`、`cmd/outbox-relay` 的测试不连库。
- 进程生命周期（11.4）：`./scripts/check-graceful-shutdown.sh` 用 compose 起一次性 relay/worker 容器（独立名字、relay 指向 `blog_test`、worker 用独立 consumer group），等启动日志出现后 `docker stop` 发 SIGTERM，断言退出码 0、10s 内退出、日志含停止标记；不碰正在运行的 `blog-outbox-relay` / `blog-transcode-worker`。

**测试样例准备**（手工生成，放 `/tmp`，不进仓库；需要本机安装 ffmpeg）：

```bash
# H.264 + AAC：走 remux，秒级完成
ffmpeg -y -f lavfi -i testsrc2=size=640x360:rate=30 \
  -f lavfi -i sine=frequency=440 -t 5 \
  -c:v libx264 -pix_fmt yuv420p -c:a aac /tmp/sample-h264.mp4

# VP9：走重编码，验证 720p 缩放
ffmpeg -y -f lavfi -i testsrc2=size=1280x720:rate=30 \
  -f lavfi -i sine=frequency=440 -t 5 \
  -c:v libvpx-vp9 -b:v 500k -c:a libopus /tmp/sample-vp9.webm

# 纯音频：预期 no_video_stream 永久失败
ffmpeg -y -f lavfi -i sine=frequency=440 -t 3 -c:a aac /tmp/audio-only.mp4

# 损坏文件：截断头部，预期 ffprobe 失败（可重试）
head -c 1024 /tmp/sample-h264.mp4 > /tmp/truncated.mp4
```

| 样例 | 预期 |
|---|---|
| `sample-h264.mp4` | `-c copy` remux，HLS ready，尺寸与原片一致 |
| `sample-vp9.webm` | 重编码 H.264/AAC，高度 ≤720 |
| `audio-only.mp4` | `no_video_stream`，直接 `failed` + DLQ |
| `truncated.mp4` | `ffprobe_failed`，按退避重试，耗尽后 `failed` |
| 时长超过 `transcode_max_duration` | `duration_exceeded`，不调用 ffmpeg |

**正例**

- 上传：`TestFileServicePresign*`、`TestFileServiceComplete*`、`TestUploadHandlerPresign*`、`TestUploadHandlerComplete*`、`TestUploadHandlerMeta*`、`TestUploadHandlerDownload*`、`TestUploadHandlerDelete*`
- 转码状态机：`TestTranscodeRepositoryClaimJob`、`TestTranscodeRepositoryMarkReady`、`TestTranscodeRepositoryFailJob`
- worker：`TestWorkerTranscodesAndMarksReady`（上传 3 个对象、manifest 最后、`hls/7/42`、`output_bytes` 求和）、`TestWorkerRemuxesH264AAC`、`TestFFmpegArgs`、`TestOutputDimensions`
- manifest：`TestFileServiceHLSManifest`、`TestUploadHandlerHLSManifest`（200、`application/vnd.apple.mpegurl`、`no-store`）

**反例**

- 上传校验：`TestFileServicePresignRejectsInvalidInput`、`TestFileServiceCompleteSize`、`TestFileServiceCompleteContentTypeMismatch`、`TestFileServiceCompleteMagicMismatch`、`TestFileServiceCompleteImageDimension`
- 转码：`TestWorkerRejectsNonVideoFile`、`TestWorkerRejectsTooLongVideo`、`TestWorkerMarksNoVideoStreamPermanent`、`TestWorkerSkipsPoisonMessage`
- manifest：`TestFileServiceHLSManifestStatus`（queued/processing/failed/无工单）、`TestFileServiceHLSManifestRejectsIllegalLines`（绝对 URL、`../`、非 `seg_NNNNN.ts`、`URI=` 标签）、`TestUploadHandlerHLSManifestErrors`、`TestUploadHandlerHLSManifestIllegalLine`

**并发**

- 重复投递：`TestWorkerSkipsDuplicateMessage`；`ClaimJob` 0 行只提交 offset
- 同时 complete：`TestFileServiceCompleteRaceLostToComplete`（对方已 ready，保留 final）、`...LostToDelete`（行被删，删掉自己复制的 final）、`...LostToJanitor`（行变 rejected，删除 final）、`TestFileServiceCompleteVideoRaceLostToDelete`（视频事务分支同样补偿）；真实 R2 复现记录见 `openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 第 13 组
- 多 consumer：11 组 compose 起 2 个 worker，观察两个分区并行、同一 `file_id` 不被同时处理（`ClaimJob` 条件更新兜底）
- 删除与转码竞争：转码中 `DELETE` 返回 409；ready 后删除清理原文件、`hls/` 前缀与转码行

**异常/故障**

- 上传：`TestFileServiceCompleteObjectMissing`、`TestFileServiceCompleteCopyFailure`、`TestFileServiceCompleteDBFailureRollback`、`TestFileServiceCompleteVideoDBFailure`
- worker：`TestWorkerRetriesFFmpegFailure`（可重试 + 退避 outbox）、`TestWorkerCleansHLSWhenUploadFails`（清理 `hls/7/42/`）
- relay：`cmd/outbox-relay` 测试覆盖发布失败保留行、`SKIP LOCKED` 不重复领取、stale 回收
- 停机：`TestWorkerDoesNotFailJobDuringShutdown`（宽限到期不写 failed/MarkReady，留给 stale 回收）
- 真实故障注入放 13 组：Kafka 停机时 complete 仍成功、broker 重启后 outbox 追平、ffmpeg 超时/磁盘不足

**生命周期**

- 迁移：`migrations` 包断言 5 → 6 up/down/up，新增 `files`/`video_transcodes`/`outbox` 与索引
- 文件：`pending → ready/rejected → deleted`，janitor 清理过期 pending；`attached_at` 阻止删除
- 转码：`queued → processing → ready/failed`，重试写未来 `available_at`，耗尽进 DLQ，stale lock 回收
- 进程：worker SIGTERM 退出码 0（11 组 compose 验证）；relay 停止后未发布行下轮继续

**数据量**

- 100 MB 视频：13 组手工上传，确认 API RSS 不随文件大小增长（字节不经过 API）
- 1M `files`/`outbox`/`video_transcodes` 行：脚本单独准备，`EXPLAIN (ANALYZE, BUFFERS)` 检查配额统计、outbox 领取、stale 回收的索引；不放进 `go test`
- worker：转码后检查临时目录已删除、`hls/` 对象总数与 `output_bytes` 一致

**安全**

- IDOR：manifest 只有本人可读，他人 404（`TestUploadHandlerHLSManifestErrors`）
- 路径穿越/注入：`TestFileServiceHLSManifestRejectsIllegalLines`；ffmpeg 用参数数组、不经 shell
- 凭据：日志中不出现预签名 URL、Authorization、R2 密钥、Kafka 消息体；用 `grep -i 'X-Amz-Signature\|Authorization'` 抽查测试日志
- 签名 URL：过期后 R2 返回 403；manifest 响应 `no-store`

### 迭代 4 — 用户体系

执行前提同迭代 2，另有四个约定：

- **文件服务用 fake，不启动 R2**：`go test` 不读 `R2_*`，头像用例直接用 `mustCreateAvatarFile` 往 `files` 表写 ready 行，service 层注入内存版 `fakeStore`（记录 `Delete` 调用）或 `storage.Disabled{}`；handler 用例走 `newTestEngine`（默认文件服务启用），关闭场景用 `newTestEngineWithFilesDisabled`。`UPLOAD_ENABLED` 只影响启动装配，测试里用 `WithFileServiceEnabled(false)` 构造关闭态，不需要改环境变量；真实启动验证见 8.1。
- **缓存同样不连 Redis**：资料一致性用例用 `newTestEngineWithCache(t, newMemCache())`，断言改资料后详情缓存命中、作者字段取库里的新值。
- **schema 与并发**：service 用 `public`，handlers 用 `handlers_test`（见 2.2）；同一包内数据库用例不加 `t.Parallel()`，不要并行跑两次 `go test ./service`。
- **命令**：

  ```bash
  export TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable'
  go test -race -count=1 ./service ./handlers ./repository ./migrations
  # 只跑本迭代用例
  go test -race -count=1 -v \
    -run 'TestBindAvatar|TestReplaceAvatar|TestDeleteAvatar|TestChangePassword|TestAdmin|TestReviewComment|TestProfile|TestUserHandler|TestUserRepository|TestCommentRepository|TestPostRepositoryAdminOps|TestRequireAdmin' \
    ./service ./handlers ./repository ./middleware
  ```

**正例**

- 资料读写：`TestFindProfileByIDService`、`TestUpdateNicknameService`、`TestUserRepositoryFindProfileByID`、`TestUserRepositoryUpdateNickname`、`TestUserRepositoryUpdateProfile`、`TestUserHandlerGetProfile`、`TestUserHandlerUpdateProfile`；GET/PUT `/users/me` 200，返回八字段视图，昵称 trim 后入库
- 改密：`TestChangePasswordService`、`TestUserHandlerChangePassword`；成功后新密码可登录、旧密码失败、`token_version + 1`、`password_updated_at` 写入
- 头像绑定/换头像/解绑：`TestBindAvatarService`、`TestReplaceAvatarService`、`TestDeleteAvatarService`、`TestUserRepositoryBindAvatar`、`TestUserRepositoryClearAvatar`、`TestUserHandlerUpdateProfileBindAvatar`、`TestUserHandlerUpdateProfileNicknameAndAvatar`、`TestUserHandlerDeleteAvatar`、`TestUserHandlerReplaceAvatarLeavesSingleAttachment`；用户两列与 `files.attached_at` 一致，换头像清旧 `attached_at`，换完后同一用户只剩 1 个非空 `attached_at`
- 资料一致性：`TestProfileUpdateVisibleInPostReads` 改昵称/头像后详情（缓存命中）、列表、热门、评论作者字段立即为新值
- RBAC：`TestPostUpdateDeleteAsAdmin`、`TestPostRepositoryAdminOps`、`TestRequireAdmin`；admin 改删他人文章 200，role 每次请求从数据库读取，旧 token 不含 role 仍按库里角色鉴权
- 评论审核：`TestAdminCommentQueue`、`TestAdminCommentQueueEmpty`、`TestAdminCommentReview`、`TestCommentRepositoryListByStatus`、`TestCommentRepositoryReview`；新评论默认 `pending`、公开列表不可见，approve 后可见
- 迁移：`TestMigration000007Backfill`、`TestUsersRoleCheck`、`TestUsersEmailLowerUnique`；见下方「数据量」的准备步骤

**反例**

- 资料：`TestUserHandlerUpdateProfileValidation`（空昵称/超长/控制符/非法 JSON）、`TestUserHandlerUpdateProfileIgnoresProtectedFields`（username/email/role/avatar_url 被忽略）、`TestUserHandlerUpdateProfileEmptyBody`
- 头像：`TestUserHandlerUpdateProfileAvatarInvalid`（他人文件/已软删/伪造 `file_id=0` 404，attachment/pending/rejected 400，且每个失败子用例都不改 nickname/avatar_file_id）、`TestUserHandlerDeleteBoundAvatarFileConflict`（已绑定头像的文件走 `/files/:id` 删除返回 409）
- 改密：`TestUserHandlerChangePasswordWrongOld`、`TestUserHandlerChangePasswordInvalid`（旧密码错 400；新密码 <6、>72 字节、与原密码相同 400）
- RBAC：`TestRequireAdminWithoutRole`、`TestAdminCommentRoutesRequireAdmin`（未登录 401、user 403，含不存在的 id）
- 审核：`TestAdminCommentReview` 非法 status/id 400、不存在 404、重复审核与终态互转 409、文章软删后 404；`TestReviewCommentLifecycle` 评论/文章先软删后审核 404 与队列排除；`TestAdminCommentQueue` 非法 page 400
- 邮箱唯一：`TestUsersEmailLowerUnique`；`Test@A.com` 与 `test@a.com` 冲突

**并发**

- 改密：`TestChangePasswordService` 的「50 并发改密只有一个成功」，goroutine 同一 start channel；`TestUserRepositoryChangePassword` 断言条件更新、`TestUserRepositoryIncrementTokenVersionConcurrent`
- 头像绑定：`TestUserRepositoryBindAvatarConcurrent`（最终只有一个文件 attached 且与 users 行一致）、`TestUserRepositoryBindAvatarVsDelete`
- 审核：`TestReviewCommentConcurrent` 用 20 goroutine × 50 轮同 start channel 并发审核，断言每轮恰好一个成功；`TestReviewCommentConcurrentMixed` 与 `TestAdminCommentReviewConcurrentMixed` 并发提交 approve/reject 混合，service 层每轮一个成功其余 `ErrCommentAlreadyReviewed`、handler 层每轮 1 个 200 其余 409，终态等于赢家且不能再互转；`TestReviewCommentLifecycle` 覆盖软删与审核交错
- admin 写：`TestAdminUpdateConcurrent50Rounds`；并发更新同一文章不丢字段

**异常/故障**

- 文件服务关闭：`TestBindAvatarWhenFileServiceDisabled`、`TestUpdateProfileWhenFileServiceDisabled`、`TestDeleteAvatarWhenFileServiceDisabled`、`TestUpdateProfileAvatarWhenFileServiceDisabled`；绑定或带 `avatar_file_id` 更新返回 503/50301 且无半截写入；只改昵称、解绑头像不受影响
- 数据库不可用：`TestUserHandlerGetProfileDatabaseUnavailable`、`TestUserHandlerUpdateProfileDatabaseUnavailable`、`TestUserHandlerChangePasswordDatabaseUnavailable` 返回 503/50301（鉴权中间件先失败），不泄露细节；`TestUserHandlerAuthDatabaseFailureThenRecovers` 用 GORM 查询回调临时让 `users` 报错，移除回调后同一 token 立即恢复 200
- 文件仓库不可用：`TestUserHandlerAvatarFileRepoUnavailableThenRecovers` 只让 `files` 表查询报错 → 500/50000，昵称、头像与 `attached_at` 都不变；移除故障后同一请求 200 并成功绑定
- bcrypt 极端输入：`TestUserHandlerPasswordExtremes`；10KB 密码与 25 个汉字（75 字节）登录、注册、改密全部 400/40000，不出现 500，也不泄露 `bcrypt`/`72`/`bytes`
- 事务回滚：`TestUserRepositoryBindAvatar` 的「不合法的文件整体回滚」、`TestUserRepositoryUpdateProfile` 的「文件非法时昵称一起回滚」；用户两列与两个文件状态都不变
- 旧头像清理失败：`TestReplaceAvatarService`、`TestDeleteAvatarService` 让 `fakeStore.Delete` 报错，主流程仍 200，只记 warn

**生命周期**

- 改密后旧 token：`TestChangePasswordService` 断言版本递增与 `password_updated_at`；旧 token 401 复用迭代 0 的登录/中间件用例
- 绑定/解绑 `attached_at`：`TestUserRepositoryBindAvatar`、`TestUserRepositoryClearAvatar`、`TestUserRepositoryBindAvatarVsDelete`；重复绑定同一文件不把自己清掉
- 解绑后再删文件：`TestUserHandlerDeleteAvatarThenDeleteFile`；解绑已把文件软删，随后 `/files/:id` 连删两次都按幂等 200，不会因 `attached_at` 已清空而误报 409
- 迁移 6↔7：`TestMigration000007Backfill` 先 down 1（五列消失、版本回 6），再 up 回填 `nickname=username`、`role=user`、可选列为空；`nickname` NOT NULL；完整 6↔7 生命周期已在 9.4 演练（空库 up、有数据 up、重复邮箱失败、`CONCURRENTLY` 中断恢复、down/up，见下）
- 迁移演练实测（2026-12-10，独立库）：空库全量 up → 7 干净；2 用户/1 文章/3 评论从 6 up → 7 用时 0.136s；`Dup@Example.com` 与 `dup@example.com` 让 up 失败为 `version=7 dirty=true` + 坏索引，去重并按 runbook 恢复后干净；10 万用户 + 20 万 pending 评论下用 `pg_cancel_backend` 中断 `CREATE UNIQUE INDEX CONCURRENTLY`，恢复后两索引 `indisvalid=t`、行数不变；完整 6→7 计时 1.713s
- 进程退出：`TestRunGracefulShutdownWithInFlightProfileWrites`（8.2）；在途改密/资料/头像写请求在 SIGTERM 后全部 200、退出码 0、无 panic

**数据量**

- 10 万用户 + 20 万评论的迁移准备（1.6），只对独立演练库执行，**绝不连 `blog`**：

  ```bash
  # 1) 建演练库（容器名按 docs/runbook.md）
  docker exec blog-db psql -U blog -d postgres -c "DROP DATABASE IF EXISTS blog_mig007;"
  docker exec blog-db psql -U blog -d postgres -c "CREATE DATABASE blog_mig007;"
  export DRILL_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_mig007?sslmode=disable'

  # 2) 升到最新再退一步，得到 000007 之前的版本 6
  DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate up
  DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate down 1
  DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate version   # version=6 dirty=false

  # 3) 造 10 万用户 + 1 篇文章 + 20 万评论
  psql "$DRILL_DATABASE_URL" -v ON_ERROR_STOP=1 <<'SQL'
  INSERT INTO users (username, email, password)
  SELECT 'm7_user_' || g, 'm7_user_' || g || '@example.com', 'hash'
  FROM generate_series(1, 100000) g;

  INSERT INTO posts (title, content, user_id, status, view_count, created_at, updated_at)
  SELECT 'm7 post', 'content', (SELECT min(id) FROM users), 'published', 0, now(), now();

  INSERT INTO comments (post_id, user_id, content, status, created_at, updated_at)
  SELECT (SELECT min(id) FROM posts),
         (SELECT min(id) FROM users) + (g % 100000),
         'comment ' || g, 'pending',
         now() - (g || ' seconds')::interval,
         now() - (g || ' seconds')::interval
  FROM generate_series(1, 200000) g;
  SQL

  # 4) 计时迁移到 7
  time DATABASE_URL="$DRILL_DATABASE_URL" go run ./cmd/migrate up

  # 5) 两个索引必须有效
  psql "$DRILL_DATABASE_URL" -qAt -c "
    SELECT c.relname, i.indisvalid
    FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
    WHERE c.relname IN ('users_email_lower_uidx', 'idx_comments_pending_created_at_id')
    ORDER BY 1;"
  ```

- 迁移前删掉演练库即可重跑；耗时与 `indisvalid=true` 记入 [test-report.md](test-report.md)。
- 验证 `CREATE INDEX CONCURRENTLY` 不阻塞写入：第 4 步执行时另开终端跑下面的循环，`up` 返回后停掉；每条插入的耗时应保持毫秒级。回填后 `SET NOT NULL` 会短暂持排他锁，这是收紧约束的预期代价，不属于索引阻塞。

  ```bash
  while :; do
    psql "$DRILL_DATABASE_URL" -qAt -c \
      "INSERT INTO users (username, email, password, nickname)
       VALUES ('m7_probe_' || clock_timestamp()::text,
               'm7_probe_' || clock_timestamp()::text || '@example.com',
               'hash', 'probe')" >/dev/null 2>&1 || true   # 加列前失败可忽略
    sleep 0.05
  done
  ```
- 20 万 pending 评论的审核队列 `EXPLAIN (ANALYZE, BUFFERS)` 与响应字节在 9.5 实测：数据查询命中 `Index Scan using idx_comments_pending_created_at_id`（20 行，0.090ms，`shared hit=6`）；`count(*)` 走 `Parallel Seq Scan`（20.378ms，200k pending 全量计数）；HTTP `size=20` 返回 4313 bytes / 23.9ms，`size=1000` 被夹到 100，返回 20953 bytes / 16.0ms、`total=200000`、`items=100`；同一请求固定 4 条 SQL（鉴权、count、`users` 预加载、列表），无 N+1。这些是手工 drill，不放进 `go test`。

**安全**

- 公开投影：`TestUserQueryOnlySelectsPublicColumns`、`TestUserRepositoryFindProfileByID`；响应与 SQL 日志不出现 password、token_version、role、avatar_file_id、email
- 越权：`TestUserHandlerUpdateProfileIgnoresProtectedFields`（不能自改 username/email/role/avatar_url）、`TestAdminCommentRoutesRequireAdmin`、`TestPostUpdateDeleteAsAdmin`（user 删他人文章 403）
- 头像归属：`TestUserHandlerUpdateProfileAvatarInvalid` 他人文件按 404，不泄露文件是否存在
- 头像 URL：`TestUserHandlerReplaceAvatarLeavesSingleAttachment` 断言 `avatar_url` 只含公开 CDN 前缀与对象键，不含 `incoming/` 临时键、`X-Amz` 签名参数或查询串，响应不暴露对象存储 endpoint/凭据
- 密码：改密/登录响应不含密码字段，日志不出现明文密码（复用迭代 0 登录用例的断言）

**观测**

- request_id 贯穿：`TestUserObservabilityForbiddenRequestID`、`TestUserObservabilityConflictRequestID`、`TestUserObservabilityUnavailableRequestID`、`TestUserObservabilityPasswordChangeRequestID` 用固定 `X-Request-ID` 驱动 403/409/503/200，断言响应头、响应体、访问日志三处 `request_id` 一致，访问日志级别分别为 WARN/WARN/ERROR/INFO
- 错误日志：`TestUserObservabilityInternalErrorRequestID` 让 `files` 表查询失败 → 500/50000，`msg=internal_error` 错误日志与访问日志共用同一 `request_id`，响应不含底层错误细节
- 日志脱敏：上述用例断言日志不含 `secret123`/`newsecret123`、JWT token、`Authorization`/`Bearer`、`old_password`/`new_password`，以及 `incoming/`/`avatars/`/`X-Amz` 等文件凭据

### 迭代 4.5 — 通知投递链路与邮件

- 链路：业务事务内写 `notification_deliveries` + `outbox`；relay 只发 `delivery_id`；worker 领取后渲染模板并发送。单元测试覆盖到模板与 mailer，不连真实 SMTP。
- **fake mailer 约定**：worker/service 测试注入 `pkg/mailer/mailertest.Fake`，不读 `SMTP_*` 环境变量。
  - `Send` 记录 `Message` 的副本，`Sent()` 返回副本切片，测试可安全并发读取；`FailWith(err)` 让后续发送失败且不记录；`Reset()` 清空记录与错误。
  - 注入错误的断言：可重试错误用普通 `errors.New`，不可重试用 `mailer.Permanent(err)`；fake 不替调用方分类，分类逻辑在 worker。
  - `Fake` 本身有独立测试：`TestFakeRecordsSentMessages`、`TestFakeConcurrentSends`、`TestFakeFailWithRecordsNothing`、`TestFakeReset`。
- **SMTP 实现不连真实服务器**：`pkg/mailer/smtp_test.go` 起进程内 `fakeSMTPServer`，用 `TestSMTPRcpt5xxIsPermanent`、`TestSMTPRcpt4xxIsRetryable`、`TestSMTPTimesOutOnSilentServer` 等钉住错误分类与超时；真实 Mailpit 只在手工联调时验证。
- **模板测试**（`pkg/mailer/template_test.go`）：
  - 四类事件渲染：`TestRenderRegisterWelcome`、`TestRenderLoginAlert`、`TestRenderPasswordChanged`、`TestRenderCommentModeration`；断言主题、正文包含必需字段、`To`/`Message-ID` 透传。
  - 审核状态映射：approved → 已通过、rejected → 未通过；原始状态值不进正文。
  - 非法输入：`TestRenderRejectsUnknownEventType`、`TestRenderRejectsMissingOrInvalidPostID`、`TestRenderRejectsUnknownModerationStatus`。
  - 隐私白名单：`TestRenderIgnoresSensitiveExtraData` 在模板数据里塞入 `password`/`token`/评论正文，断言它们不出现在主题、纯文本和 HTML 中。
  - 确定性：`TestMessageIDForIsDeterministic` 断言同一 `delivery_id` 生成固定 `<notification-<id>@blog.local>`。
- **mail-worker 测试**（`cmd/mail-worker/worker_test.go`）：仓库、Kafka、SMTP 全部用 fake，不连数据库或 broker。
  - 正例：`TestWorkerSendsAndMarksSent` 断言领取、渲染、发送、`MarkSent`、offset 提交各一次；`TestWorkerDuplicateMessageIsCommitted` 断言领取不到时只提交。
  - 反例/毒消息：`TestWorkerMalformedMessageIsCommitted`（坏 JSON、`delivery_id=0` 直接提交，不调用 Claim）。
  - 退避：`TestWorkerRetryBackoffSequence` 覆盖 attempts=1/2/3 → 1m/5m/15m，并断言 `fail` 带上可重试标记。
  - 耗尽与永久错误：`TestWorkerExhaustedAttemptsGoesToDLQ`、`TestWorkerPermanentFailureGoesToDLQ`、`TestWorkerRenderErrorIsPermanent`。
  - 停机与写库失败：`TestWorkerShutdownDoesNotConsumeAttempts`（不调 `Fail`）、`TestWorkerClaimFailureReturnsError`、`TestWorkerMarkSentFailureReturnsError`、`TestWorkerFailWriteErrorReturnsError`（均不提交 offset）。
  - 安全：`TestWorkerLogsDoNotLeakSensitiveData` 断言日志不含收件邮箱与模板数据。
  - janitor 的两个分支由仓库测试钉住：`TestNotificationRepositoryRecoverStale`、`TestNotificationRepositoryDeleteTerminalBefore`。
- **配置测试**（`config/config_test.go`）：`TestLoadMailDefaults`、`TestLoadMailEnvOverride`、`TestLoadMailValidation`、`TestLoadMailDisabledAllowsBlankSMTP`、`TestMailRetrySchedule` 覆盖默认值、环境变量覆盖与非法组合。

### 迭代 5 — 标签

- 标签：创建文章带新/旧标签；重复标签去重；按 tag 筛选；未知 tag 空
- 并发建同名标签：唯一冲突后 upsert 成功（`-race`）
- 级联：删文章后 post_tags 清理
- 迁移：up/down 后关联表结构正确

计划测试落点（实现时按下述名字补齐）：

- 归一化与校验：`TestNormalizeTagNames` 表驱动覆盖首尾空白、Unicode 小写、内部空白折叠、1/30/31 rune、NUL/控制字符、去重保序
- 事务原子性：`TestCreatePostWithTagsAtomic`、`TestUpdatePostWithTagsRollbackOnFailure` 断言失败后文章、标签与关联均无部分状态
- 并发：`TestConcurrentTagUpsertSameName`（≥50 轮只产生一行 `tags`）、`TestConcurrentTagReplace`（同一文章并发替换，最终为某一完整集合，无 500、无部分写入）
- 读路径：`TestPostReadPreloadsTagsWithoutNPlusOne` 断言一页文章的标签查询条数固定；`TestPostDetailCacheIncludesTags`、`TestPostDetailCacheInvalidatedAfterTagUpdate` 覆盖缓存命中与写后失效
- 筛选：`TestListPostsFilteredByTag`、`TestListPostsTagAndSearchCombined`、`TestListPostsTagTotalMatchesItems`；软删除与草稿不计入 `TestTagFilterExcludesDraftsAndDeleted`
- 标签列表：`TestTagListCountsOnlyPublished`、`TestListTagsOrderByCountThenName`、`TestListTagsEmptyReturnsEmptySlice`
- 数据量：`TestTagFilterQueryPlanUsesIndex`（`-tags=perf`，10 万篇文章，`EXPLAIN (ANALYZE, BUFFERS)` 断言使用 `idx_post_tags_tag_id`）、`TestListPostsQueryCountBounded`
- 安全：`TestTagResponseNoInternalFields`（无 `tag_id`/`post_id`）、`TestTagFilterInvalidParamNoQuery`（非法参数不查库）、公开接口忽略无效 token

两条固定口径：

- 列表 Preload 避免 N+1：用 `openLoggedSession` 把 SQL 写进内存，同一页在 `limit=1` 与 `limit=5` 下访问 `post_tags` 的 SQL 条数都必须**恰好 1 条**（越多说明退化成逐篇查询）；同时断言每篇文章的 `Tags` 非空。对应 `TestPostReadPreloadsTagsWithoutNPlusOne`。
- 并发 upsert 同名标签：≥50 轮并发 `UpsertByNames` 同一个标签名，结束后 `tags` 表里该名字只有一行，所有调用返回同一个 `ID`；`-race` 下无数据竞争、无失败。对应 `TestConcurrentTagUpsertSameName`。

### 迭代 6 — 生产化

- 全量回归：迭代 0–5 所有用例
- 6a 接口生产化：
  - Swagger 文档与路由：`TestSwaggerDocCoversRegisteredRoutes` 解析 `blog/docs/swagger` 注册的生成文档，与 Gin 实际注册的 `METHOD path` 集合互查，漏记或多记都会失败；测试用真实 handler 构造函数（service 传 nil，只取路由表）且不注册 `/swagger/*any`。
  - Swagger 示例安全：`TestSwaggerDocNoSensitiveExamples` 扫描全部 `example`/`default` 值，禁止 JWT 形态（`eyJ`）、仓库密钥片段与非 `example.com` 邮箱，并检查响应模型不含 `password`、`password_hash`、`token_version`。
  - Swagger 注解完整性：`TestSwaggerDocOperationsComplete` 要求每个操作都有 `@Summary`、`@Tags`、2xx/3xx 成功响应；路径里的每个 `{param}` 都必须在 `parameters` 中声明且 `required`；`/api/v1/admin/` 下的操作必须带 `@Security Bearer`。这样「路由有了但注解漏项」也会失败，而不只是路径缺失。
  - Swagger 开关：`TestRouterSwaggerEnabledServesUIAndDoc`（开启后 `/swagger/index.html` 为 HTML、`/swagger/doc.json` 含代表性路径）、`TestRouterSwaggerDisabledReturns404`（默认与显式关闭都返回 404/`40400`）。
  - 文档生成物口径：`docs/swagger/` 是提交进仓库的生成物，只能由 `make swagger`（`go tool swag init -g main.go -o docs/swagger --parseInternal`）产生，不得手改；改了注解必须重新生成并一起提交。swag 版本由 `go.mod` 的 `tool` 项钉死；CI 的 lint job 会执行 `make swagger` 后检查 `git diff --exit-code -- docs/swagger` 与 `git status --porcelain -- docs/swagger` 为空。
  - 归属包：以上五个测试都在 `router` 包（`router/swagger_test.go`，外部测试包 `router_test`），因为需要同时访问真实路由表与 gin-swagger 路由。
  - 可信代理：`TestRouterTrustedProxiesDefaultIgnoresForwardedFor`（未配置/空列表/非法列表回退）、`TestRouterTrustedProxiesConfiguredUsesForwardedFor`（回环 CIDR、单 IP、多级 XFF、X-Real-IP）、`TestRouterTrustedProxiesRejectsUntrustedSource` 均在 `router` 包（`router/router_test.go`），通过 `/api/v1/client-ip` 回显 `ClientIP()` 并设置不同 `RemoteAddr` 验证。
  - CORS：`middleware/cors_test.go` 覆盖允许来源预检 204 与头齐全（`TestCORSAllowListPreflight`）、预检不触发鉴权（`TestCORSPreflightSkipsAuth`）、不允许来源无 CORS 头（`TestCORSDisallowedOriginNoHeaders`）、无凭据头（`TestCORSNoCredentialsHeader`）、空允许列表不启用（`TestCORSDisabledWhenEmpty`）、50 并发预检无竞争（`TestCORSConcurrentPreflightIsStateless`，需 `-race`）；`router/cors_test.go` 的 `TestRouterCORSPreflightBypassesAuthAndRateLimit` 验证真实路由上预检不消耗限流桶、不触发 401。
- 6b-1 应用指标（`add-metrics`）：
  - 指标包（`internal/metrics/metrics_test.go`）：`TestMetricsHandlerServesRegistry`（200、文本格式、含 `http_requests_total` 与 Go/进程指标）、`TestMetricsNewRegistriesAreIndependent`、`TestMetricsObserveRequest`（计数与直方图样本）、`TestMetricsInflightGauge`、`TestMetricsRegistryExposesSeries`（连接池 5 项与 `access_log_dropped_total`）、`TestMetricsDroppedCounterFunc`（每次抓取读最新值）。
  - 中间件（`middleware/metrics_test.go`）：`TestMetricsMiddlewareRecordsRequest`（计数/耗时/inflight）、`TestMetricsRouteLabelUsesTemplate`（1000 个不同文章 ID 只产生 `/api/v1/posts/:id` 一个 `route` 值；未匹配记 `unmatched`）、`TestMetricsMiddlewareConcurrentRequests`（100 并发计数精确为 100、inflight 回 0，`-race`）、`TestMetricsNoSensitiveLabels`（标签不含邮箱、token、原始路径、请求体）。
  - 路由隔离（`router/metrics_test.go`）：`TestRouterMetricsNotExposedOnMainPort`（主端口 `/metrics` 404 且无指标文本；指标端口正常；业务路由仍计入指标）。
  - 配置（`config/config_test.go`）：`TestLoadMetricsDefaults`、`TestLoadMetricsEnvOverride`、`TestValidateMetricsBindRejectsInvalid`（缺端口、越界、带 `http://` 前缀均启动失败；关闭时允许空地址）。
  - 进程生命周期（`internal/app/metrics_test.go`）：`TestStartMetricsServer`（启动并抓取）、`TestStartMetricsServerPortInUse`（端口占用返回错误）、`TestMetricsServerShutdown`（端口释放、`Serve` 返回 `http.ErrServerClosed`、重复 Shutdown 安全）、`TestMetricsDisabledNoListener`（关闭时不监听）、`TestHeartbeat`（按周期输出 `msg=heartbeat` 与 `uptime`，停止后退出不再输出）。
  - 装配（`internal/app/build_test.go`）：`TestBuildWiresDependencies` 断言 `d.metrics` 非 nil。
- 6b-2 日志与告警（`add-log-alerting`，不改 Go 代码/迁移）：
  - 配置静态校验：`scripts/check-observability-config.sh`（`make observability-config`，CI lint job 必跑）用 `docker compose config --format json` 解析根与 deploy 组合，断言观测服务与 `observability` profile、所有发布端口 `host_ip=127.0.0.1` 且无 `0.0.0.0`、观测 bind 挂载源存在、告警名齐全、`runbook_url` 锚点、Loki 7 天/Prometheus 15 天保留、Grafana 数据源与看板、Alertmanager 模板仅变量引用且开启 resolved/ApiDown 抑制。迭代 6d 起扩展为六服务（含 `kafka-exporter`）、worker 标签/网络/指标环境、Prometheus 五任务映射、13 条告警与 WorkerDown 抑制、两张看板、Alloy 通用标签规则与无真实凭据检查（见下）。
  - 反例：临时副本中把 Loki 端口改为 `0.0.0.0` 或重命名 `ApiDown`，脚本必须非零退出并指出原因（不改工作区）。迭代 6d 的 14 个负例由 `scripts/test-observability-config.sh` 固定在临时副本中执行。`deploy.sh` 部署预检缺观测变量/认证变量不成对时非零退出，输出只含变量名不含值。
  - 本地端到端与故障演练（记录在 `docs/drills/2026-12-14-observability-alerting.md`）：`--profile observability` 起栈并验证 `8081/healthz`、`9091/metrics`、Prometheus/Grafana 就绪与数据源健康、Loki 能查 `{service="api"}` JSON 日志、看板面板有数据；`xargs -P 50` 发 500 并发请求核对 `http_requests_total` 增量、`http_inflight_requests` 回 0、Loki 日志条数与标签无原始 ID/路径、日志无密码/token 明文；kill api 触发 `ApiDown` 并确认恢复 resolved；向 api stdout 注入 `panic recovered` 触发 `ApiPanic`；`LOG_QUEUE_SIZE=1` 并发触发 `AccessLogDropped`；停 api/日志链路等待 10 分钟验证 `ApiLogSilence`；每步核对 Alertmanager `/api/v2/alerts` 与 Mailpit 收件/恢复邮件。
  - 生命周期与保留：`down`（不带 `-v`）再 `up` 后 Loki/Prometheus 卷与 Grafana provisioning/规则仍在；正常关闭 api 无 panic 噪音；核对 Loki `retention_period=168h`、compactor 清理与 Prometheus `--storage.tsdb.retention.time=15d` 运行时参数，最近 24h 日志/指标可查。
- 6d worker / Kafka / 邮件可观测性（`add-worker-observability`）：
  - 共享指标库与生命周期（`internal/metrics/server_test.go`）：`TestServerOnlyExposesGetMetrics`、`TestServerPortInUseAndDisabled`、`TestServerShutdownIdempotent` 复用/验证仅 `GET /metrics`、禁用不监听、端口占用失败、幂等关闭；既有 `internal/app/metrics_test.go` 的 `TestStartMetricsServer`/`TestStartMetricsServerPortInUse`/`TestMetricsServerShutdown`/`TestMetricsDisabledNoListener`/`TestHeartbeat` 不回归。
  - `internal/workerobs` 指标契约（`internal/workerobs/metrics_test.go`）：`TestMetricsStandardContract`（标准指标/标签/枚举六值与长桶）、`TestMetricsEnumsAndAccessors`（白名单外忽略）、`TestMetricsConcurrentInflightAndCounts`（并发计数精确、inflight 归零，`-race`）、`TestMetricsLabelAllowlistAndNoSensitiveStrings`（无 ID/邮箱/token/password/错误文本标签与值）；`heartbeat_test.go` 的 `TestHeartbeatImmediateTimestamp`、`TestHeartbeatUpdatesGaugeAndLogs`。
  - 运行时与关闭（`internal/workerobs/runtime_test.go`）：`TestRuntimeStartsScrapeAndHeartbeatAndStops`、`TestRuntimeScrapeDoesNotTriggerSampler`（scrape 不查库）、`TestRuntimeDisabledDoesNotListen`、`TestRuntimePortInUseFails`、`TestRuntimeInvalidBindFails`、`TestRuntimeSamplerErrorClosesServer`。
  - 积压采样与 SQL（`internal/workerobs/backlog_test.go`、`sampler_test.go`）：`TestSamplerSuccessAndScrapeDoesNotQueryDB`、`TestSamplerFailureSetsNaNCountsAndRateLimitsLog`、`TestSamplerSlowQueryDoesNotOverlapAndStops`、`TestSamplerTimeoutAndParentCancel`、`TestSamplerMissingGaugeIsFailure`、`TestSamplerRejectsInvalidInputs`；`TestSampleOutboxBacklogEmptyAndBoundaries`、`TestSampleMailBacklogBoundaries`、`TestSampleTranscodeBacklogBoundaries`（未来 `next_run_at` 不计 due、stale 边界、DB `now()`）、`TestBacklogQueriesDoNotReadSensitiveColumns`、`TestBacklogVolumeValuesThresholdsAndExplain`（临时测试库批量行、阈值口径与 EXPLAIN）、`TestBacklogSamplerDBFailureSetsNaNAndScrapeStaysAvailable`。
  - 三个 worker 接入：`cmd/outbox-relay/observability_test.go` 的 `TestRelayObservabilityPublishOutcomes`、`TestRelayObservabilityStaleRecoveredAndErrors`；`cmd/transcode-worker/observability_test.go` 的 `TestTranscodeWorkerObservabilityOutcomes`、`TestTranscodeWorkerConcurrentInflightZero`、`TestTranscodeWorkerLoopErrorsAndStructuredLogs`；`cmd/mail-worker/observability_test.go` 的 `TestMailWorkerObservabilityOutcomes`、`TestMailJanitorObservability`、`TestMailWorkerStructuredLogsAndRedaction`、`TestSanitizeLogReason`。各 worker 原有行为测试保持通过。
  - 配置静态校验（`scripts/check-observability-config.sh`，`make observability-config`）：断言六个观测服务与 profile、exporter 无宿主端口且同时接入观测/broker 网络、Kafka 不加入观测网络、worker `blog_logs`/观测网络/JSON 与指标环境、Prometheus 五任务（dev `outbox-relay`/`transcode-worker` 与 prod `relay`/`worker` 映射及 `service` 标签）、13 条告警名/级别/`runbook_url` 锚点、WorkerDown 抑制且不抑制 Kafka 告警、worker 看板、Alloy 通用标签规则、无密码字面量/真实凭据；固定镜像 `grafana/alloy:v1.7.5` 配置经 `alloy fmt --test` 与 `alloy run` 图加载校验，Prometheus/Alertmanager 配置经 `promtool`/`amtool` 校验。
  - 负例与安全回归（`scripts/test-observability-config.sh`）：14 个临时副本负例（worker 缺标签/错网络/漏指标环境、目标映射错误、告警缺失/锚点错误、端口 `0.0.0.0`、exporter 发布宿主端口、Kafka 误入观测网络、看板/Alloy 规则损坏、凭据字面量等）均非零退出并指明原因，且不改工作区；部署预检缺变量/认证不成对仍非零且不输出值。
  - 隔离演练（记录在 `docs/drills/2026-12-15-worker-observability.md`）：独立 Compose project/卷/回环端口/假 env，服务 `/metrics`、Prometheus `up=1`、Loki 按逻辑 `service` 查询、worker 看板；正常注册验证邮件 outbox→Kafka→mail-worker→Mailpit 与计数/积压/lag；停 mail-worker 触发 `WorkerDown`/积压/lag 与抑制、重启恢复；临时缩短退避并断 SMTP 验证 retry→DLQ/`WorkerDlqAdded`、日志脱敏；并发事件、采样 SQL 失败/超时置 NaN 且 scrape 稳定、SIGTERM 生命周期与重启；批量积压/多分区 lag、EXPLAIN、无按 ID series 与敏感扫描；演练后仅清理临时项目并确认共享容器/卷未变。
- CI：`go test -race` + golangci-lint + `make observability-config` 通过；`scripts/test-observability-config.sh` 作为本地/交付前负例回归（未接入 CI）
- 覆盖率：service ≥ 70%
- 发布演练：迁移后跑旧版本接口用例，验证向后兼容

### 迭代 7 — 并发与高负载

并发测试的硬要求：全部跑在 `-race` 下；用 channel/`WaitGroup`/屏障同步，不用 `sleep` 猜时序，失败可复现；goroutine 泄漏用 goleak 在 `TestMain` 或单个测试后检查；压测与 pprof 报告不入 CI，作为迭代验收材料单独存放。

| 场景 | 用例 | 断言 |
|---|---|---|
| 0 基线 | `BenchmarkGetPost`、`BenchmarkCreateComment`、pprof 采样脚本 | 记录 p50/p99、QPS、连接池占用；goleak 无残留 |
| 1 阅读计数 | 1 万 goroutine 并发 `Inc`；flush 前后读 DB；关闭时 flush | 计数精确；落库次数远小于请求数；停机不丢 |
| 2 详情聚合 | 4 个可控延迟依赖（如 `time.After` 100ms）；一个依赖阻塞；ctx 取消 | 总耗时接近单依赖耗时；阻塞时按超时返回；取消传导、无 race |
| 3 缓存击穿 | 1000 goroutine 同时读过期 key（用屏障同时放行）；更新后读；Redis 断开 | 回源次数为 1；更新后读到新值；Redis 故障降级 DB 仍 200 |
| 4 限流 | 突发 N 次 + 第 N+1 次；多 key 并发打点与清理；满上限淘汰最旧 key；`Close` 后 goleak | N 次放行、第 N+1 次 429 + Retry-After；无 race；空闲 limiter 被回收；记录数不超过 `rate_limit_max_entries`；无残留 goroutine |
| 5 事件队列 | 入队 N 条并 drain；队列满；重复幂等键；关闭 10s 内排空 | 成功入队不丢；满时策略明确且可观测；重复只处理一次；drain 完成 |
| 6 点赞分片（可选） | 同一用户并发重复点赞；并发点赞后 flush | 唯一约束幂等；计数不丢；分片 flush 正确 |

顺序建议：先补 0 的基线，再做 1/3/4 的加固测试，然后 2、5；每个场景先写失败用例（竞态或泄漏）再改实现。

### 迭代 7 基线（第 0 项：压测与观测基线）

**已实现**：真实基线结果与边界见 [benchmarks/2026-12-15-iteration7-baseline.md](benchmarks/2026-12-15-iteration7-baseline.md)。以下命令均为按需执行，不进入 `make verify`、`make test` 或 CI。

- 基准与辅助：
  - `service/bench_helper_test.go`：`TestLatencyRecorderQuantiles`（延迟数组、p50/p99 最近秩、并行原子游标）；`reportLatencyMetrics`/`reportPoolStats`（`p50-ms`、`p99-ms`、`qps`、`pool-*`）。
  - `service/post_bench_test.go`：`BenchmarkGetPost`（`serial`/`parallel`）、`TestGetPostBaselineConcurrent`。
  - `service/comment_bench_test.go`：`BenchmarkCreateComment`（`serial`/`parallel`）、`TestCreateCommentBaselineConcurrent`。
- 生命周期：`internal/app/build_test.go` 的 `TestDepsCloseNoGoroutineLeak` 在 `drainLogs` + `close` 后用 `goleak.VerifyNone(t)` 检查无残留 goroutine；保留 `TestDepsCloseStopsBackgroundGoroutines`。
- 并发正确性（需 `TEST_DATABASE_URL` 指向独立测试库）：

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
    go test -race -run 'TestGetPostBaselineConcurrent|TestCreateCommentBaselineConcurrent' -count=1 -v ./service
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
    go test -race -run TestDepsCloseNoGoroutineLeak -count=1 -v ./internal/app
  ```

- 基准与 pprof（脚本校验 `TEST_DATABASE_URL` 必须以 `_test` 结尾、拒绝回退 `DATABASE_URL`、输出脱敏 DSN；不调用 Docker/Compose）：

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=cpu
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=heap TARGET=BenchmarkCreateComment
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=block
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=mutex
  ```

  可用变量：`COUNT`（默认 3）、`BENCHTIME`（默认 1s）、`PROFILE=cpu|heap|block|mutex`（默认 cpu）、`TARGET=BenchmarkGetPost|BenchmarkCreateComment`（默认 BenchmarkGetPost）。基线日志写入 `tmp/bench/baseline-<timestamp>.log`；profile 与测试二进制写入 `tmp/bench/profiles/`，脚本结束后自动打印 `go tool pprof -top` 命令与摘要。Go 1.27 下 `-blockprofile`/`-mutexprofile` 默认将采样率设为 1（`go help testflag`），脚本不额外传采样率参数；详细边界见报告。

### 迭代 7 第 1 项：热帖阅读计数

`pkg/counter.Counter` 每篇文章使用 16 个分片 `atomic.Int64`：`Inc` 已有文章走读锁并随机分片 +1，首次创建才升级写锁；`Pending`/`TakeBatch` 汇总 16 片，`TakeBatch` 在写锁内清零并删 key。ticker 批量落库、失败整批 `Add` 回加与停机 `FlushAllViews` 保持原有行为。

- 单元并发（无需数据库）：`TestCounterConcurrentInc`（100 goroutine × 1000 次）、`TestCounterConcurrent10000`（1 万个 goroutine 对同一文章 +1，`Pending` 与 `TakeBatch` 均为 10000）、`TestCounterConcurrentTakeBatchNoLoss`（`Inc` 与 `TakeBatch` 并发，取走值 + 剩余 pending 守恒）。
- 批量写库（需 `TEST_DATABASE_URL` 指向独立测试库）：`TestPostServiceFlushViewsBatchesManyRequests` 统计 `BatchIncrementViewCount` 调用次数，1000 次浏览量只写库 1 次，再次 flush 不调用且不重复累加；既有 `TestPublicGetConcurrent100CountsExactly`、`TestFlushViewsFailureRequeuesBatch`、`TestFlushAllViewsDrainsEverything` 回归不变。

```bash
go test -race ./pkg/counter -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./service -run 'TestPublicGetConcurrent100CountsExactly|TestFlushViews|TestPostServiceFlushViewsBatchesManyRequests' -count=1 -v
```

### 迭代 7 第 2 项：详情页并发聚合

公开详情缓存未命中时，`PostService.Get` 的 `singleflight` 闭包用 `runParallelTasks`（`context.WithTimeout` 300ms + `errgroup.WithContext`）并发执行 `FindPublishedWithAuthor`（posts JOIN users 一条 SQL）和 `FindPostTags`，成功后才合并标签并回填缓存；任一步失败不写正常缓存，文章不存在仍写负缓存并返回 404。缓存命中仍只走 `FindPublishedMeta`。`FindPublishedWithAuthor` 的 users 投影由 `TestPreloadUserSelectsPublicColumns` 继续检查（同时识别单独查 users 和 JOIN users）。

- 通用聚合（无需数据库）：`service/detail_parallel_test.go` 的 `TestRunParallelTasksFourDependencies`（4×100ms 并发）、`TestRunParallelTasksTimeoutCancelsAll`（100ms 上游超时取消全部任务）、`TestRunParallelTasksRequiredErrorCancelsOthers`、`TestRunParallelTasksOptionalFailureDegrades`、`TestRunParallelTasksParentCancelPropagates`，均带 goleak。
- 详情接入（无需数据库）：`TestGetDetailParallelQueries` 用 fake repository 验证两个 100ms 查询并发返回、作者/标签完整、缓存回填；第二次请求命中缓存只调用 `FindPublishedMeta`。
- repository（需 `TEST_DATABASE_URL` 指向独立测试库）：`TestFindPublishedWithAuthor`（已发布返回作者；草稿/已删/不存在返回 `ErrNotFound`；ctx 取消返回错误）、`TestFindPostTags`（按名称排序；无标签返回非空空切片；ctx 取消返回错误）。

```bash
go test -race ./service -run 'TestRunParallelTasks|TestGetDetailParallelQueries' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./repository -run 'TestFindPublishedWithAuthor|TestFindPostTags' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./service ./repository -count=1
```

### 迭代 7 第 3 项：缓存击穿与一致性

公开详情写入缓存后增加全局版本号 `cacheEpoch`：`invalidatePostCache` 先递增版本再双删 detail/miss，读未命中在 `singleflight` 闭包查库前记录版本，回填成功后版本变化就删除刚写的 key。缓存版本号为单个 `uint64`，不新增 map、goroutine 或持久化状态；缓存命中路径、TTL、负缓存时长和 Redis 降级语义不变。

- 确定性竞态（需 `TEST_DATABASE_URL`）：`TestDetailBackfillSkippedAfterUpdate` 用阻塞 repository 让读拿到旧标题后暂停，更新成功后再放行，断言 detail 缓存不残留旧快照；`TestNegativeCacheBackfillSkippedAfterPublish` 验证草稿读回填遇发布不残留负缓存。
- 单飞回源（无需数据库）：`TestCacheBreakdown1000ConcurrentOneSource` 用计数缓存信号确认 1000 个请求都在回填前到达，断言 `FindPublishedWithAuthor` 与 `FindPostTags` 各调用 1 次、响应完整。
- 并发与生命周期（无需数据库）：`TestCacheEpochConcurrentInvalidateAndFill` 在 `-race` 下并发回填与失效；`TestCacheConcurrentReadsAndUpdate` 改为首次查询信号触发更新，不再依赖 `time.Sleep`。
- 既有回归：`TestCachePenetrationConcurrentSameID`（同 ID 并发 miss 合并）、`TestInvalidationDeletesBothKeys`、`TestDetailCacheExpires`、`TestNegativeCacheExpires`、`TestCacheDownDegradesToDatabase`、`TestCacheWarnHasNoContent`。

```bash
go test -race ./service -run 'TestCacheEpochConcurrentInvalidateAndFill|TestCacheBreakdown1000ConcurrentOneSource' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./service -run 'TestDetailBackfillSkippedAfterUpdate|TestNegativeCacheBackfillSkippedAfterPublish|TestCacheConcurrentReadsAndUpdate|TestCachePenetrationConcurrentSameID' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./service ./repository -count=1
```


### 迭代 7 第 5 项：异步事件队列

`pkg/eventqueue.Queue` 用有界 `chan queuedEvent` + N 个 worker 承载非关键异步事件：`Submit(key, ev)` 非阻塞入队并记录幂等键（TTL 10 分钟、上限 10000 条，满时先清过期再淘汰最早过期项），满返回 `ErrFull`、关闭后返回 `ErrClosed`、TTL 内重复键返回 `ErrDuplicate`；handler 返回错误或 panic 按 100ms/200ms 指数退避最多尝试 3 次，仍失败计 failed 并写不含载荷的 error 日志；`Close(ctx)` 先关 channel 并排空，ctx 超时时取消 `runCtx`、等 worker 退出、把在途与未取走事件计入 `Abandoned`。`CommentService.ReviewComment` 仅在审核成功（approved/rejected）后提交 `comment_moderation_audit` 事件，载荷只含 `comment_id`/`post_id`/`status`；`internal/app` 用 `event_queue_size`/`event_queue_workers` 创建队列并注入 service，关闭时在 HTTP 停止后、limiter/cache/DB 前最多等待 10 秒，`internal/metrics` 暴露 `event_queue_*` 指标。

- 队列单元、并发与生命周期（无需数据库）：`TestQueueProcessesAcceptedEvents`、`TestQueueRetriesWithBackoff`、`TestQueueFailsAfterMaxAttempts`（失败日志不含载荷）、`TestQueueRecoversHandlerPanic`、`TestQueueRejectsWhenFull`、`TestQueueRejectsAfterClose`、`TestQueueDuplicateKeySkipped`、`TestQueueDedupMapBounded`（10001 个键验证淘汰）、`TestQueueConcurrentSubmit`（1000 goroutine、容量 32、满时重试无丢失）、`TestQueueConcurrentDuplicateKey`（100 goroutine 同键只处理一次）、`TestQueueCloseDrains`、`TestQueueCloseTimeoutCancels`（取消在途与积压计入 abandoned）、`TestQueueCloseIdempotent`、`TestQueueNoGoroutineLeak`（goleak）。
- 审核接入与安全（需 `TEST_DATABASE_URL`，日志用例无需数据库）：`TestReviewEnqueuesModerationAuditEvent`（approved/rejected 幂等键与载荷）、`TestReviewSkippedWhenInvalidOrDuplicate`（400/409/404 不提交）、`TestReviewSucceedsWhenEventQueueRejects`（队列失败不影响审核）、`TestModerationAuditLogNoSensitiveContent`（审计日志字段齐全且不含正文/邮箱/密码/token，非法载荷不回显）。
- 指标与装配：`internal/metrics` 的 `TestMetricsEventQueueStats` 验证 `event_queue_enqueued_total`/`processed`/`retries`/`failed`/`duplicates`/`abandoned`、`event_queue_rejected_total{reason="full|closed"}`、`event_queue_pending`、`event_queue_inflight` 按抓取快照输出；`internal/app` 的 `TestBuildWiresDependencies`/`TestDepsClose*` 验证队列装配与关闭无 goroutine 泄漏。

```bash
go test -race ./pkg/eventqueue ./internal/metrics -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./service -run 'TestReview|TestModerationAudit' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./internal/app -count=1 -v
```

### 迭代 7 第 6 项：点赞与计数分片

新增迁移 `000011_post_likes`：`posts.like_count bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0)`，`post_likes(user_id, post_id, created_at)` 以 `(user_id, post_id)` 复合主键保证同一用户重复点赞幂等，两个外键 `ON DELETE CASCADE`，并建 `idx_post_likes_post_id`。`LikeService` 复用 `pkg/counter.Counter` 的 16 分片原子计数，只对首次插入点赞行的请求 `Inc`；`FlushLikes` 用一条 `UPDATE ... FROM (VALUES ...)` 批量累加，失败整批回加内存；`LikeHandler` 提供受保护接口 `POST /api/v1/posts/:id/like`，只返回 `post_id/liked/like_count`；`internal/app` 按 `like_flush_*` 配置周期落库，停机先停 ticker，再在超时内 `FlushAllLikes`。

- 迁移与 schema（需 `TEST_DATABASE_URL`）：`TestPostLikesMigrationUpDownUp` 验证 up/down/再 up、`like_count` 默认值、嵌套数据清除与 posts 保留；`TestPostLikesPrimaryKeyAndCascade` 验证复合主键拒绝重复及删文章/删用户级联；`TestPostsLikeCountCheck` 验证负数被 CHECK 拒绝；`TestCheckSchemaMissingPostLikesTable`、`TestCheckSchemaMissingPostColumn/like_count` 验证启动 schema 检查。
- Repository（需 `TEST_DATABASE_URL`）：`TestLikeRepositoryAddIsIdempotent`、`TestLikeRepositoryAddConcurrentSameUser`、`TestLikeRepositoryAddForeignKeyRace`、`TestLikeRepositoryPublishedLikeCountRejectsUnavailable`、`TestLikeRepositoryBatchIncrementLikeCount`、`TestLikeRepositoryBatchIncrementLikeCountCanceled`。
- Service（需 `TEST_DATABASE_URL`）：`TestLikeRepeatedBySameUserIsIdempotent`、`TestLikeConcurrentSameUserCountsOnce`、`TestLikeConcurrentDistinctUsersNoLoss`（100 个不同用户并发点赞）、`TestLikeConcurrentWithFlushNoLoss`（并发点赞与 flush 交错总量守恒）、`TestLikeRejectsUnavailablePost`、`TestLikeInvalidInput`、`TestLikeResultCountIncludesPending`、`TestFlushLikesFailureRequeuesBatch`、`TestFlushLikesBatchLimit`、`TestFlushAllLikesDrainsEverything`、`TestFlushLikesNoPending`、`TestFlushLikesContextCanceledRequeues`、`TestFlushLikesSkipsDeletedPosts`。
- Handler（需 `TEST_DATABASE_URL`）：`TestLikePostHandler`（首次/重复/第二人点赞与三字段响应、flush 后 DB 计数）、`TestLikePostHandlerRequiresAuth`、`TestLikePostHandlerRejectsInvalidAndMissing`（非法 ID、草稿、已删、不存在）、`TestLikePostHandlerConcurrentSameUser`。
- 后台循环与装配：`internal/app` 的 `TestRunLikeFlushTicksAndStops`（无需数据库，验证周期触发与 stop 退出）与 `TestBuildWiresDependencies`。

```bash
go test -race ./config ./pkg/counter ./internal/app -run 'TestRunLikeFlushTicksAndStops' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./migrations ./repository ./service ./handlers \
  -run 'TestPostLikes|TestPostsLikeCount|TestMigration|TestTagsMigration|TestLike|TestFlushLikes|TestFlushAllLikes' -count=1 -v
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race ./internal/app -run 'TestCheckSchema|TestBuildWiresDependencies|TestRunLikeFlushTicksAndStops' -count=1 -v
```

已知边界：点赞计数是单实例内存近似值，`like_count` 响应包含尚未落库的 pending；进程被强杀会丢失一个 `like_flush_interval` 内的未落库计数，重复点赞不会补加；不提供取消点赞、点赞列表，也不在现有文章 DTO 增加 `like_count` 字段。

### 迭代 7 最终压测报告与并发测试归档

**已完成**：最终真实压测数据、与基线对比、pprof 摘要、并发/生命周期用例归档及已知边界见 [benchmarks/2026-12-15-iteration7-final.md](benchmarks/2026-12-15-iteration7-final.md)。最终报告对应提交 `77a626a`，使用与基线相同的夹具和口径，原始日志在 `tmp/bench/`（不提交、不进 CI）。

- 最终基准与 pprof（需独立测试库 `TEST_DATABASE_URL`）：

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=cpu
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=heap
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=block
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make bench-profile PROFILE=mutex
  ```

- 全量并发与生命周期归档（需独立测试库；按包串行避免重负载下既有 300ms 详情超时用例抖动）：

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
    go test -race -p 1 ./... -count=1
  ```

  本次结果：`PASS`，32 个包级 `ok`，无 `FAIL`、无 `WARNING: DATA RACE`；覆盖 `pkg/counter`、`pkg/eventqueue`、`pkg/logqueue`、`middleware`、`service`、`repository`、`handlers`、`internal/app` 的并发/幂等/关闭/goleak 用例。最终报告记录：GetPost 串行/并行较基线约 2.5–2.7 倍，CreateComment 基本持平；默认包级并发 `go test -race ./...` 时既有 `TestCachePenetrationManyDistinctIDs` 曾触达 300ms 详情超时，单跑与 `-p 1` 全量通过。后续 CI 修复将该用例改为固定 8 个 worker 池 + 即时返回 `repository.ErrNotFound` 的计数假仓储处理 1000 个不同 ID（仍断言返回 `ErrPostNotFound` 且每个 ID 都回源 1000 次），避免真实数据库在 CI 重负载下偶发慢查询触达 300ms 详情超时。

## 四、命名规范

`TestRegisterDuplicateUsername`、`TestUpdatePostNonAuthor403`：行为 + 场景 + 期望，Go 习惯不加下划线，和现有测试保持一致。

## 五、自动化测试怎么写

注册功能的测试就是模板，新增接口照着骨架改。完整代码见 [service/auth_test.go](../service/auth_test.go) 与 [handlers/auth_test.go](../handlers/auth_test.go)。

### 5.1 表驱动 + 子测试

同一函数的多组输入写成切片，每个元素一个 `t.Run`：失败只报具体子用例，新增用例只加一行。

```go
cases := []struct {
	name     string
	username string
	wantErr  error
}{
	{"用户名太短", "ab", ErrInvalidInput},
	{"用户名含中文", "用户", ErrInvalidInput},
}
for _, tc := range cases {
	t.Run(tc.name, func(t *testing.T) {
		_, err := svc.Register(context.Background(), tc.username, "a@b.com", "123456")
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("err = %v, want %v", err, tc.wantErr)
		}
	})
}
```

### 5.2 helper 负责“准备 + 清理”

每个测试文件顶部放一个 `newXxx(t)`，做四件事：

1. `t.Helper()`：失败行号指向调用处，而不是 helper 内部
2. 读 `TEST_DATABASE_URL`，为空就 `t.Skip`，保证没配环境也能 `go test`
3. 建连接、执行 `migrations.Up`、`TRUNCATE`，让用例从空表开始（迁移失败用 `t.Fatalf`）；各包的 schema 与 middleware 的 AutoMigrate 例外见 2.2–2.4
4. `t.Cleanup` 收尾，用例中途失败也能清

参考 `newTestAuthService`（[service/auth_test.go:31](../service/auth_test.go#L31)）和 `newTestEngine`（[handlers/auth_test.go:41](../handlers/auth_test.go#L41)）。

### 5.3 service 层：用真实数据库，不 mock

- 直接 `db.New(TEST_DATABASE_URL)`，把 repository 注入 service，不 mock GORM：注册依赖唯一索引，mock 掉就测不到并发冲突
- service 测试 helper 返回嵌入 service 的 fixture（如 `authTestEnv{*AuthService; db *gorm.DB}`），既保留 `svc.db` 造数据，也保留 `svc.Register(ctx, ...)` 这类调用点
- 断言用 `errors.Is`，不比字符串
- 并发用例：两个 goroutine 同时注册同名，`WaitGroup` 等齐后断言恰好 1 个成功、1 个 `ErrUsernameTaken`，再查 `COUNT(*)=1`；必须带 `-race`
- 模拟数据库故障：从 `svc.db.DB()` 拿到 `*sql.DB` 后 `Close()`，断言返回错误而不是“可注册”

### 5.4 handler 层：httptest 走完整链路

- 文件用 `package handlers_test`：测试要 import `router`，而 `router` import `handlers`，用内部测试包会循环依赖
- helper 按 `internal/app.build` 的顺序组装 `db → service → handler → router.New`，测到的是真实路由与中间件
- 发请求不用起服务器：

```go
req := httptest.NewRequest(http.MethodPost, "/api/v1/register", strings.NewReader(body))
req.Header.Set("Content-Type", "application/json")
w := httptest.NewRecorder()
engine.ServeHTTP(w, req)
```

- 断言两层：HTTP 状态码 + 响应 JSON 的 `code`
- 再断言“不该出现的东西”：成功响应没有 `password`；500 不泄露内部错误

### 5.5 断言与失败

- 准备工作失败（连不上库、迁移失败）用 `t.Fatalf`，后面没意义
- 业务断言用 `t.Errorf`，让同组其他检查继续跑
- 不引入断言库，标准库 `testing` 够用
- 每个用例自己准备数据，不依赖执行顺序

### 5.6 新增一个测试的步骤

0. 先过 [adversarial-checklist.md](adversarial-checklist.md)：并发 100、数据 10 万、进程被 kill 三问，以及权限、坏输入、依赖故障等适用项；把结论写进对应 tasks，不适用项写明原因
1. 选层：纯规则 → service；状态码/参数绑定/响应结构 → handler
2. 复制最近的同类测试，按第四节改名
3. 用 helper 拿依赖，表驱动列输入
4. `-run` 单跑看红绿，全量 `-race` 回归（命令见 [runbook.md](runbook.md) 2.4）
5. 覆盖率下限：`make check-tests` 要求 service ≥ 70%，生成命令见 runbook 2.7。覆盖率只回答“有没有测到”，不回答“断言能不能抓错”；后者见 §5.9。

### 5.7 功能完成的测试门槛

功能算完成，必须同时满足这四件，缺一件都会被门禁或核对脚本拦下：

1. **测试文件存在**：新增包必须有 `*_test.go`；只加实现不加测试不算完成。
2. **包级门禁通过**：`make check-tests`（需要 `TEST_DATABASE_URL`）
   - 每个 `go list ./...` 包都有测试；`blog/smoke`（只有 `//go:build smoke`）与 `blog/docs/swagger`（swag 生成物，由 `router/swagger_test.go` 间接覆盖）例外；
   - 没有 `[no test files]`，没有 `0.0%` 覆盖率；
   - `blog/service` ≥ 70%（当前 85.9%）；
   - 测试本身是否通过由 `make test` 负责，本门禁只回答「有没有测试」。
3. **矩阵可定位**：`make check-matrix` 要求每条「覆盖」行写测试名/命令/tasks 编号；已开工变更（至少一个 `- [x]`）里的 `TestXxx` 必须真实存在，编造测试名会失败。
4. **报告可核对**：测试报告的数字只能来自日志，不能手抄：
   ```bash
   # 1) 跑全量并保存日志
   make test TEST_FLAGS=-v 2>&1 | tee /tmp/full.log
   # 2) 生成统计块，粘贴到 docs/test-report.md 的 stats 标记之间
   ./scripts/test-report-stats.sh /tmp/full.log
   # 3) 核对：统计块逐字一致、日志里的用例都出现、报告里的测试名都存在
   make check-report TEST_LOG=/tmp/full.log
   ```

`make verify` 已包含矩阵与包级门禁；设置了 `TEST_LOG=/tmp/full.log` 时会额外核对报告。CI 用同一套命令：先跑 `make test TEST_FLAGS=-v | tee /tmp/ci-test.log`，再跑 `make check-tests` 和 `make check-report TEST_LOG=/tmp/ci-test.log`（即使测试红也会核对报告，确保报告没有漏写跑过的用例）。

### 5.8 跨层时序的验证

单测和 `-race` 证明「逻辑对」，证明不了跨层事件的「顺序对」：双写、缓存回填、超时预算、关闭顺序这四类既不触发数据竞态，也不会让同步 fake 出错。它们靠三类工具验证：

| 工具 | 用来证明 | 本项目例子 |
|---|---|---|
| 故障注入 | 一个组件失败或被 kill 后，系统不丢不乱 | [scripts/check-graceful-shutdown.sh](../scripts/check-graceful-shutdown.sh)、关闭连接池、断 Kafka |
| 受控交错 | 两个事件按最坏顺序发生时，结果仍然正确 | fake 的 `Set`/`Send` 阻塞在 channel 上，测试手动放行 |
| 启动期断言 | 配置本身不可能越界 | `config/validate.go` 的上传超时预算 |

写法要求：

- 受控交错用 channel / 屏障，不用 `sleep` 猜时序；
- 故障注入脚本放 `scripts/`，用 compose 起真组件，断言退出码与日志；
- 预算断言放在配置解析，纯单测即可，越界必须让启动失败。

现有资产与未验证缺口见 [timing.md](timing.md) §4；设计前自检流程见 §3。

### 5.9 AI 编码闭环下的测试质量

测试由 AI 起草时，`go test` 全绿只证明“实现符合 AI 理解的规格”，不证明规格对，也不证明断言能抓住错误。完整闭环见 [development-loop.md](development-loop.md)，这里只列对测试的要求。

**完成定义**

功能算完成，不是测试绿，而是：每条验收标准都有测试名或命令作为证据，L2 变更还有运行时探针记录。证据表模板见 [development-loop.md](development-loop.md) §六。

**AI 测试默认是草稿**

reviewer 必问三句，有一问答不上来就不算证据：

1. 把实现改坏，这条断言会不会红？
2. 失败路径（404/403/409/超时/回滚）有没有用例？
3. 并发用例是真并发（goroutine + 同一 start channel）还是顺序跑？

**覆盖率与 mutation**

- 覆盖率只用于发现“没测到”，不作为“测得好”的结论。
- `make check-tests` 的 70% 是包级下限，不能拿它证明断言有判别力。
- 需要证明测试能抓错时，跑 `make mutation PKG=./repository`。脚本用固定版本 gremlins，默认阈值 100%，有任何存活变异体就退出非零；按需降低阈值或缩小包范围。

**L2 运行时探针**

鉴权、事务/并发、缓存一致性、文件存储、部署与关停类变更，单测之外还要跑运行时探针，清单见 [adversarial-checklist.md](adversarial-checklist.md) §3。

**测试断言的修改**

修改已有断言（阈值、期望状态码、期望错误）时，PR 必须写清“为什么是测试错了而不是实现错了”。reviewer 核对；只改测试让 CI 变绿，按阻塞项处理。
