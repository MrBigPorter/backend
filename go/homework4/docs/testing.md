# 测试方案

## 一、测试分层

| 层 | 工具 | 测什么 | 何时写 |
|---|---|---|---|
| 单元 | 标准库 testing + 表驱动 | service 业务规则 | 写 service 时 |
| 组合根 | 标准库 testing + `net.Listen` / `httptest` | `internal/app` 的启动顺序、结构检查、优雅关闭 | 改启动/关闭流程时 |
| 集成 | httptest + 测试库 | 路由、中间件、状态码 | 每个接口 |
| 迁移 | golang-migrate + information_schema | up/down/回填/索引 | 每个迁移文件 |
| 并发 | `go test -race` + 多 goroutine | 计数器、日志队列、缓存 | 并发代码 |
| 基准 | `go test -bench` + `b.RunParallel` | 中间件附加开销、热点查询 | 性能相关改动 |
| 冒烟 | `go test -tags smoke ./smoke`（需先起服务） / Postman | 端到端业务流 | 每轮结束 |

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
- `make test-unit` 只跑 `./config ./pkg/...`，不包含 `internal/app`；本地验证用 `go test -race ./internal/app`。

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
- `TestUserQueryOnlySelectsPublicColumns` 用 `db.WithSlogLogger` + `bytes.Buffer` 捕获 SQL：文章和评论的作者查询必须出现 `username`，不能出现 `password`、`email`、`*`。第三个子用例故意用未加投影的 `Preload("User")`，断言检查函数能识别出 `SELECT *`，防止测试本身失效。
- 数据库故障用例主动关闭连接池，断言错误原样上抛，不被误判成 404/403/400；唯一约束冲突仍保留 `23505`，由 service 映射成业务错误。

### 2.7 其它测试约定

- service 覆盖率目标 ≥ 70%；不带 `TEST_DATABASE_URL` 时数据库用例会 skip，覆盖率会虚低。
- Redis 不可用时必须走「降级直查 DB」分支，并有测试覆盖（迭代 3 引入 Redis 后生效）。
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

- 评论 service 创建：成功写 `approved` 并返回作者名；内容 trim 后存储；1000 字符成功、1001 字符 400；空白/缺失 400 且不写库；文章不存在 404；内容非法且文章不存在时 400 优先；检查后文章被删的 `23503` 映射 404；数据库断开返回错误
- 评论 service 列表：空结果为非 nil 空切片；只返回 `approved` 且未软删除；按 `created_at ASC, id ASC`；软删除后 API 不可见但原始行仍存在；文章不存在 404
- 评论 service 删除：作者软删除成功；非作者 403；不存在/重复删除 404；`RowsAffected=0` 竞态按 404；数据库断开返回错误
- 评论级联：删除带评论的文章成功，评论随之删除
- 评论 handler：发表 201 与六字段（无 `status`/`deleted_at`）、伪造 `user_id`/`status` 被忽略；400/401/403/404/500 全矩阵；公开列表无 token 200、带坏 token 仍 200；旧 token 401；删除 200/403/404
- 迁移：空库 up 后三张表、外键、索引、CHECK 齐全；已有库接管不丢数据；down 1 可回退；再 up 一致；未迁移时应用启动快速失败
- request-id：合法入站值原样回显（响应头、响应体、日志一致）；未带时生成 32 位 hex 且两次不同；非法/超长/空格/尖括号/重复头被替换，响应头只有一个值
- 结构化日志：`pkg/logger` 的级别/格式解析（非法值报错）、context 往返与回退、`Discard`、并发写 `-race`；访问日志 200 Info、4xx Warn、500 Error，字段含 method/path/status/latency/client_ip/size/request_id；handler 从 context 取到的 logger 带同一 rid；日志不含密码/token/Authorization/请求体
- 统一错误出口：未知路由 404/40400、已知路径错误方法 405/40500、panic 500/50000，均为统一 JSON 且带 `request_id`；panic 前已写响应时不重复写 body，panic 后 handler 只执行一次（验证 `Abort`）
- GORM 日志：同一 slog handler，SQL 含 `$1` 占位符不含参数值；dev Info 输出快查询、prod Warn 静默快查询，`pg_sleep(0.25)` 记 Warn，失败记 Error
- `23503` 映射：表驱动覆盖文章外键、用户外键、非 PG 错误；确定性 FK 竞态用例（临时 callback/trigger，不用 sleep）返回 404 而不是 500
- 探针：DB 正常时 healthz 200；关闭 DB 后 healthz 503/50301；免鉴权，带坏 token 仍按探针处理
- 优雅关闭：SIGTERM 后停止接收新请求、在途请求完成、进程 10s 内退出；`ErrServerClosed` 不记为错误
- 冒烟：评论流程（发表、公开列表顺序、401、400、404、非作者 403、作者软删除、重复删除 404、删带评论文章 200）、healthz（200、坏 token 200、错误方法 405）、Request-ID 回显、未知路由 404、错误方法 405；503 需停库后单跑 `SMOKE_HEALTHZ_DOWN=1 go test -tags smoke -run TestHealthzDatabaseDown ./smoke`
- 回归：迭代 0 全部用例；登录枚举与冒烟使用固定 `X-Request-ID`，避免响应体随生成值变化

### 迭代 2 — 文章生命周期

- 状态机：draft 仅作者可见；发布后公开；非法 status 400；草稿不可评论
- 软删除：删除后列表/详情不可见；作者不能更新已删文章；恢复流程（如实现）
- 浏览量：100 个 goroutine 并发 +1 最终为 100（`-race`）；Ticker 落库正确；退出前 flush
- 异步日志：投递条数 = 文件条数；队列满丢弃计数增长；close 后 worker 退出
- 超时：慢接口 504；正常请求不受影响
- 迁移：老数据 status 回填 published；down 删列（测试库）后再 up

### 迭代 3 — 规模与查询

- 分页：page=0/负数/size>100 归一化；total 正确；空页返回 `[]`
- 搜索：命中/不命中/大小写/`%` `_` 转义/SQL 注入串不报错
- 缓存：首次 miss、第二次 hit；更新/删除失效；Redis 不可用降级不 500
- 限流：第 N+1 次 429，窗口过后恢复
- 索引：`EXPLAIN ANALYZE` 结果记录进文档（不自动断言）

### 迭代 4 — 用户体系

- 资料：更新昵称/头像；空昵称 400
- 改密码：旧密码错 400；新密码可登录、旧密码失败
- RBAC：user 删他人 403；admin 删他人 200；无 role 旧 token 按 user 处理
- 邮箱唯一：`Test@A.com` 与 `test@a.com` 冲突
- 迁移：老用户回填 nickname=username、role=user；重复邮箱查重步骤生效

### 迭代 5 — 标签

- 标签：创建文章带新/旧标签；重复标签去重；按 tag 筛选；未知 tag 空
- 并发建同名标签：唯一冲突后 upsert 成功（`-race`）
- 级联：删文章后 post_tags 清理
- 迁移：up/down 后关联表结构正确

### 迭代 6 — 生产化

- 全量回归：迭代 0–5 所有用例
- 指标：请求后 `/metrics` 增长
- Swagger：`swag init` 无错，UI 可访问
- CI：`go test -race` + golangci-lint 通过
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
| 4 限流 | 突发 N 次 + 第 N+1 次；多 key 并发打点；清理 ticker 后 map 大小 | N 次放行、第 N+1 次 429 + Retry-After；无 race；空闲 limiter 被回收 |
| 5 事件队列 | 入队 N 条并 drain；队列满；重复幂等键；关闭 10s 内排空 | 成功入队不丢；满时策略明确且可观测；重复只处理一次；drain 完成 |
| 6 点赞分片（可选） | 同一用户并发重复点赞；并发点赞后 flush | 唯一约束幂等；计数不丢；分片 flush 正确 |

顺序建议：先补 0 的基线，再做 1/3/4 的加固测试，然后 2、5；每个场景先写失败用例（竞态或泄漏）再改实现。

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
5. 覆盖率目标 ≥ 70%，生成命令见 runbook 2.7
