# Tasks

## 1. 迁移、模型与启动自检

- [x] 1.1 新增 `migrations/000004_post_lifecycle.up.sql`：按「可空无默认 → 回填 published → 设默认 draft/NOT NULL → CHECK → 三个部分索引」顺序执行；配套 down 先 `DELETE FROM posts WHERE deleted_at IS NOT NULL` 再删列/索引/约束。验证：测试库 `make migrate-up` 成功，`\d posts` 显示三列、两个 CHECK、三个索引。
- [x] 1.2 迁移回填验证：在已有一篇旧文章的库上执行 `up`，旧文章 `status='published'`；新插入且不指定 status 的行 `status='draft'`。验证：SQL 查询结果与预期一致。
- [x] 1.3 `models.Post` 增加 `Status string`、`ViewCount int64`、`DeletedAt gorm.DeletedAt`，并集中定义 `PostStatusDraft` / `PostStatusPublished`。验证：`go build ./...` 通过，后续 repository 使用常量而非字面量。
- [x] 1.4 启动自检增加 `HasColumn` 检查 `status`、`view_count`、`deleted_at`（已随启动层重构移到 `internal/app/check.go`）。验证：临时在测试库删掉 `status` 列后启动，进程快速失败并提示执行迁移；恢复列后启动成功。
- [x] 1.5 更新 `migrations/migrate_test.go`：版本断言 3→4，补列、CHECK、索引、存量回填断言，以及 up→down→up。验证：`go test ./migrations` 通过；down 前给软删文章插一条评论，down 后断言文章行与评论行都被物理删除（外键级联），这一有损行为有注释与断言。
- [x] 1.6 更新 `docs/database.md`：000004 的 up/down、回填顺序陷阱、down 数据丢失说明。验证：文档中的 SQL 与迁移文件一致。

## 2. Repository 数据访问

- [x] 2.1 `repository/post.go` 新增 `ListPublished`、`FindPublishedByID`，只返回 `status='published'` 且未删除。验证：集成测试插入 draft/published/软删三类数据，公开方法只返回 published；`ListPublished`/`FindPublishedByID` 在已取消 context 下返回 `context.Canceled`，连接池关闭时返回错误、不误判 `ErrNotFound`、不返回半截数据。
- [x] 2.2 新增 `ListByAuthor`、`FindByIDForAuthor`，按 `user_id` 过滤且包含草稿。验证：测试断言只返回该作者的文章，不含他人与已删除文章；列表按 `created_at DESC, id DESC`、空结果返回 `[]`；两个方法都覆盖 context 取消与连接池关闭。
- [x] 2.3 新增 `Publish` 条件 UPDATE（`id + user_id + status='draft' + deleted_at IS NULL`），返回 `RowsAffected`。验证：并发测试 20 个 goroutine 同时发布，只有一个 `RowsAffected=1`，其余为 0 且无 500。
- [x] 2.4 `Delete` 改为软删除；`UpdateFields` 的 WHERE 保持 `id AND user_id AND deleted_at IS NULL`。验证：删除后行仍存在且 `deleted_at` 非空；再次更新/删除返回 0 行。
- [x] 2.5 新增 `BatchIncrementViewCount`，单条 `UPDATE ... FROM (VALUES ...)`，跳过已删除文章。验证：批量 3 个 id 计数分别正确增加；已删 id 不增加。
- [x] 2.6 公开读路径收口检查：`handlers` 与 `service` 不得直接拼 `status='published'` 查询，统一走 repository 的公开方法。验证：`grep -rn "status" handlers service repository` 结果符合分层约定。
- [x] 2.7 发布预查询与 403/404 区分：新增只按 `id + deleted_at IS NULL` 读取 `user_id` 与 `status` 的预查询；条件 UPDATE 仍带 `id + user_id + status='draft'`。验证：表驱动覆盖「不存在/已删 404、草稿非作者 404、已发布非作者 403、作者已发布 200」四条路径；并发发布后 `RowsAffected=0` 重读按 200；不得把他人已发布误判为 404，也不得把他人草稿暴露为 403。

## 3. Service 状态机与业务规则

- [x] 3.1 `service/post.go` 新增 `Publish`：不存在/已删 404、已发布幂等 200、草稿执行条件 UPDATE、并发下 `RowsAffected=0` 重读后按 200。验证：状态机测试覆盖七个路径——draft→published、已发布幂等、非作者草稿 404、非作者已发布 403、不存在/已删 404、未登录 401、非法 id 400；其中 401/400 由 handler 层断言。→ handler 层 `TestPublishPostHandlerSuccess/Visibility/Auth/InvalidIDNoQuery` 覆盖 401/400 与状态机。
- [x] 3.2 `Create` 增加 `status` 校验，只接受 `draft`/`published`，其余返回 `ErrInvalidStatus`；未传或显式 `null` 默认 `draft`，显式空串仍非法。验证：表驱动测试 `""`、`archived`、`DRAFT` 均返回错误，缺失与 `null` 成功为 draft，合法值成功。
- [x] 3.3 `Get`/`List` 拆分为公开与作者路径；`Update`/`Delete` 接入可见性规则（草稿对非作者 404、已发布非作者 403、已删一律 404）。验证：可见性矩阵测试逐行断言状态码；更新请求体带 `user_id`/`status` 时两个字段被忽略，作者与状态保持不变。（service 侧 `ListMine`/`GetMine` + `checkAuthor` 已完成，测试 `TestListMine`/`TestGetMine`/`TestUpdatePostVisibility`/`TestDeletePostVisibility`；请求体字段忽略由 4.1/4.4 handler 层覆盖）
- [x] 3.4 修复 `service/post.go` 回查 miss 误映射：`ErrCommentNotFound` → `ErrPostNotFound`。验证：回归测试 `TestCreatePostRequeryNotFound` 用 GORM 查询回调模拟回查 miss，断言返回 `ErrPostNotFound`；handler 对 `ErrPostNotFound` 已有 404 映射。
- [x] 3.5 `service/comment.go` 的 `Create`/`ListByPost` 存在性检查改用 `FindPublishedByID`。验证：`TestCreateCommentPostNotFound`、`TestListCommentsPostNotFound` 表驱动覆盖 draft、软删、不存在三种文章，Create 断言不落库、List 在草稿上预置 approved 评论仍返回 404；`TestCommentPostQueryDatabaseError` 断言连接池关闭时返回错误而非 `ErrPostNotFound`。
- [x] 3.6 并发回归：两个 goroutine 同时更新同文章 title/content，循环 50 轮。验证：`TestUpdatePostConcurrent` 每轮重建文章并同时放行，断言两个字段都是新值；`-race` 无 DATA RACE。
- [x] 3.7 评论列表排序与过滤回归：准备 `created_at` 相同/不同、`pending`/`rejected`/软删/`approved` 的评论。验证：`TestListCommentsByPost` 覆盖 approved/pending/rejected/软删/跨文章过滤；`TestListCommentsOrder` 覆盖 `created_at` 不同时 ASC；`TestListCommentsSameCreatedAtOrder` 按 3、1、2 显式 id 插入，断言同一时间下按 id ASC；`TestListCommentsEmpty` 断言空结果为 `[]`；`TestListCommentsPostNotFound` 覆盖 draft/软删/不存在文章 404。
- [x] 3.8 评论创建与文章软删除竞态（建议）：用测试包装 repository 或临时 trigger，在存在性检查后、插入前软删文章。验证：不返回 500；返回 201 时评论不可通过已删文章接口访问；后续创建返回 404；外键/CHECK 错误按 404 映射。→ `deleteAfterFindPostRepo` 包装 `FindPublishedByID`，测试 `TestCreateCommentPostSoftDeletedAfterCheck`（软删：创建成功但不可见、后续 404）与 `TestCreateCommentPostGoneBeforeInsert`（行真删：23503 映射 `ErrPostNotFound`、不落库）
- [x] 3.9 改写 `service/comment_test.go` 的 `TestDeletePostCascadesComments`：软删后文章行与评论行都保留、API 不可见；删除「硬删带走评论」的旧断言。验证：`go test ./service` 通过。→ 走 `PostService.Delete`，断言 `DeletedAt.Valid`、评论 2 条仍在、`Get`/`ListByPost` 均 `ErrPostNotFound`

## 4. Handlers、路由与响应码

- [x] 4.1 `handlers/post_dto.go`：`postResponse` 7→9 字段（加 `status`、`view_count`），`createPostRequest` 的 `status` 用指针或自定义解码，区分「缺失/null」与「显式空串」。验证：handler 测试逐字段断言九个键名与类型、额外键为 0；缺失/null 创建为 draft，空串返回 400。→ `postBody`/`authorPost` 9 字段，`TestCreatePostHandler` 与 `TestGetMineHandler` 断言九个键。
- [x] 4.2 `handlers/post.go` 新增 `Publish`、`ListMine`、`GetMine`，错误映射补 `ErrInvalidStatus→400/40001`、`context.DeadlineExceeded→504/50400`。验证：handler 测试覆盖成功与各错误分支；PUT/DELETE/作者详情的 id 为 0/负数/非数字/超大数时返回 400/40000 且不查询数据库。→ `handlers/params.go` 统一 `pathID`/`currentUserID`；`TestPostHandlerInvalidIDNoQuery` 用 GORM 查询回调断言 posts 表 0 次查询。
- [x] 4.3 `router/router.go` 注册：公开组 `GET /posts`、`GET /posts/:id`；保护组 `PATCH /posts/:id/publish`、`GET /users/me/posts`、`GET /users/me/posts/:id`。验证：路由测试断言未登录访问 `/users/me/posts` 返回 401，公开接口无需 token。→ `TestAuthorRoutesRequireAuth`、`TestPublicPostRoutesIgnoreBadToken`。
- [x] 4.4 `pkg/response` 新增 `Timeout`（504/50400）与 `BusinessBadRequest`（400/40001）。验证：单元测试断言状态码、code 与 message。→ `TestTimeoutWrites504`、`TestBusinessBadRequestWrites40001`。
- [x] 4.5 更新现有 handler 测试 helper：默认创建 `published` 文章，另加 `draft` helper；`wantKeys` 7→9。验证：`go test ./handlers` 全绿。→ `createPostByToken` 显式 published，新增 `createDraftPostByToken`，`go test ./handlers` 通过。
- [x] 4.6 更新 `docs/api.md` 与 `docs/errors.md`：新接口、9 字段响应、40001/50400、默认 draft 与可见性；作者列表本迭代全量返回，注明分页在迭代 3 落地。验证：文档中的示例字段与 handler 测试一致。→ 新增发布/作者列表/作者详情三节与九字段契约；错误矩阵扩为八列并补 403/404 可见性行。

## 5. 基础设施：计数、异步日志、超时、SQL 日志

- [x] 5.1 新增 `pkg/counter`：`map[uint]*atomic.Int64` + RWMutex，提供 `Inc`/`Pending`/`TakeBatch`/`Add`。验证：100 goroutine × 1000 次 `Inc` 后总和为 100000，`-race` 无竞争。→ `TestCounterConcurrentInc`、`TestCounterConcurrentTakeBatchNoLoss`（取走 + 剩余 = 总 Inc）等 8 个用例全绿；笔记见 `docs/learning-notes.md`
- [x] 5.2 接入浏览量：公开详情成功后 `Inc`，响应值 = DB 值 + `Pending`；后台 ticker 5s flush（批量上限 500、超时 2s），失败整批 `Add` 回加。验证：ticker 到点后 DB 值正确；响应值在 flush 前包含 pending；已删除文章的 pending 被消费但不增加 DB、不回加；注入 DB 故障后计数回加，下一轮重试成功。→ `service/post_views_test.go` 10 个用例全绿（含失败回加、批量上限、软删跳过、ctx 取消）；`Get` 只对公开详情 `Inc`，`GetMine`/列表不计数，未接 counter 时 nil 安全；`internal/app` 的 `runViewFlush` + 关停 defer 已装配，`go test ./...` 全绿；全链路图见 `docs/views-flow.md`。
- [x] 5.3 `main.go` 关闭顺序：`Shutdown` 返回 → drain 访问日志（带超时）→ `FlushAll` → `sqlDB.Close()`。验证：在途慢请求进行中 `kill -TERM`，请求完成、计数落库、退出码 0。→ `pkg/logqueue.CloseTimeout`（`TestQueueCloseTimeoutDrains`、`TestQueueCloseTimeoutReturnsFalseWhenWorkerStuck`），`deps.close` 用 5s 超时排空并告警；进程探针：20 次详情后立即 SIGTERM，`exit_code=0`、`shutdown_ms=22`、`db_view_count=20`、20 条访问日志全部落盘；顺带修复 `build` 漏装 `d.postSvc`（5s ticker 与停机 `FlushAllViews` 均 nil panic），回归 `TestBuildWiresDependencies`。
- [x] 5.4 新增 `pkg/logqueue`：有界 `chan func()`（容量 1024）、单 worker、非阻塞投递、满则 `atomic` 丢弃计数。验证：投递 N 条后 drain 计数为 N；填满队列后 drop 计数增加且投递不阻塞；关闭后 worker 退出、channel 不 panic。→ `TestQueueDeliversAll`（按序执行全部）、`TestQueueDropsWhenFull`（容量 1 时满队列不阻塞、dropped 递增）、`TestQueueConcurrentEnqueue`（50×40 并发不丢）；`Close` 等 `done` 保证 drain 完成后返回
- [x] 5.5 接入异步访问日志：仅访问日志入队（`AccessLog(base, q)`，先拷贝 gin.Context 上的字段再入队），错误/panic/启停日志同步；`internal/app/logdrops.go` 按固定周期输出累计 `access_log_dropped_total`；`deps.close` 先 `queue.Close()` 排空再关连接池。验证：日志测试断言访问日志字段齐全；队列满时请求仍成功且 drop 计数增加并周期性输出；队列满时 5xx/panic 错误日志仍同步写出；日志不含密码、token、Authorization 头与请求体。→ `TestAccessLogAsyncEnqueued`、`TestAccessLogDroppedWhenQueueFull`、`TestAccessLogServerErrorSyncWhenQueueFull`、`TestReportDroppedLogs`、`TestReportDroppedLogsNilQueue`；原 `TestAccessLogLevels`/`HandlerUsesSameLogger` 回归通过
- [x] 5.6 新增 `middleware/timeout.go`（3s，BodyLimit 之后、Auth 之前），超时且未写出时返回 504/50400；所有 `response.*` 写前检查 `c.Writer.Written()`。验证：慢 handler 测试返回 504、响应体只出现一次、访问日志 `status=504`。→ `TestTimeoutSlowHandlerReturns504`（504/50400 + 日志 `status=504`）、`TestTimeoutFastHandlerUnaffected`、`TestTimeoutKeepsHandlerFirstWrite`（先写 200 不被覆盖）、`TestTimeoutHandlerWritten504NotDuplicated`（handler 先写 504，body 只一段）、`TestWriteSkipsSecondWrite`（`response.write` 守卫）、`TestRespondInternalMapsDeadlineExceeded`（handler 映射 504/500）
- [x] 5.7 在 `db/db.go` 包一层 `gormlogger.Interface`（`ctxLogger`：`Trace` 优先取 `logger.FromContextIfPresent(ctx)`，并转发 `ParamsFilter` 防止参数值拼接进 SQL）；`pkg/logger` 新增 `FromContextIfPresent`；`middleware/auth.go` 查询补 `.WithContext(c.Request.Context())`。验证：带固定 `X-Request-ID` 发请求，SQL 日志含同一 `request_id`；超时与客户端断开（`context.Canceled`）都让查询随 context 取消；`pg_sleep(0.25)` 记 warn，prod 快查询静默，执行失败记 error，SQL 不含参数值。→ `TestSQLLogUsesRequestLogger`、`TestSQLLogFallsBackWithoutRequestLogger`、`TestQueryCanceledByContext`（Canceled/DeadlineExceeded 两子例）、`TestRequireAuthSQLLogCarriesRequestID`、`TestFromContextIfPresent`；原 `TestWithSlogLoggerParameterizedSQL`/`SlowQuery`/`Error` 回归通过
- [x] 5.8 `config/config.go` 新增 `RequestTimeout`、`ViewFlushInterval`、`ViewFlushTimeout`、`ViewFlushBatchSize`、`LogQueueSize`，Viper 支持环境变量覆盖。验证：默认值与覆盖测试通过；`REQUEST_TIMEOUT <= 0`、`>= WriteTimeout(15s)` 或 `>= Shutdown(10s)` 时启动失败；非法 `LOG_LEVEL`/`LOG_FORMAT` 启动失败。→ `TestLoadTaskDefaults`、`TestLoadTaskEnvOverride`、`TestLoadValidation` 新增 5 个非法值子用例；`internal/app/app_test.go` 已有 bad level/bad format 用例
- [x] 5.9 更新 `docs/architecture.md` 与 `docs/environment.md`：中间件顺序、关闭顺序、新配置项与默认值。验证：文档描述与 `router`/`main`/`config` 实际一致。→ `architecture.md` §3.6 改为实际关闭顺序（Shutdown → 停 ticker → FlushAllViews → 停丢弃上报 → 日志 CloseTimeout 5s → sqlDB.Close），§3.7 补 `REQUEST_TIMEOUT`/`VIEW_FLUSH_*`/`LOG_QUEUE_SIZE`/`DB_*`，§4 中间件链改为 `RequestID → AccessLog → Recovery → BodyLimit → Timeout → [Auth]`，§8 异步日志改为 1 worker；`environment.md` §3 补 yaml 默认值与启动校验，`.env.example` 同步可选变量；`git diff --check` 通过。
- [x] 5.10 连接池有界：`config` 新增 `DBMaxOpenConns`（默认 25）、`DBMaxIdleConns`（默认 10）、`DBConnMaxLifetime`（默认 30m）、`DBConnMaxIdleTime`（默认 10m），支持环境变量覆盖并在越界时启动失败；`db.WithPool` 在 `gorm.Open` 后设置底层 `sql.DB`；`internal/app/build.go` 装配。验证：`TestLoadPoolDefaults`、`TestLoadPoolEnvOverride`、`TestLoadValidation` 的非法值用例通过；`TestWithPoolSetsLimit` 断言 `MaxOpenConnections`；`TestWithPoolQueuesConcurrentQueries` 在上限 1 时 10 并发全部成功且 `WaitCount > 0`；`newTestPostService` cleanup 关闭连接池。

## 6. 集成验收与对抗性反查

### 测试矩阵

> 每行对应 `specs/posts/spec.md`、`specs/comments/spec.md` 的 Scenario 或具体测试；第三列写测试名、命令或 tasks 编号。

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 发布、可见性、作者列表、迁移回填；tasks 3.1、3.3、4.3、6.9 |
| 反例 | 覆盖 | 非法 status/id、403/404 矩阵、重复删除；tasks 3.2、3.3、6.5、6.6 |
| 并发 | 覆盖 | 20 并发发布、100 并发浏览、50 轮更新、并发交叉、连接池排队；tasks 6.1、6.12、5.10 |
| 异常故障 | 覆盖 | 连接池关闭、超时/客户端断开、flush 失败回加、504 单次响应、日志队列满丢弃计数；tasks 5.2、5.5、5.6、5.7、6.7 |
| 生命周期 | 覆盖 | SIGTERM 落库、SIGKILL 丢 ≤5s；tasks 5.3、6.4 |
| 数据量 | 覆盖 | 10 万行 `EXPLAIN`、`limit=2` 现状；tasks 6.2、6.3 |
| 安全 | 覆盖 | IDOR、坏 token、SQL 注入、日志敏感值；tasks 6.5、6.8、6.13 |

**测试环境前提（6.1–6.13 共用）**：`TEST_DATABASE_URL` 必须指向独立测试库 `blog_test`，禁止指向 `blog`/`postgres`/`template0`/`template1`；各包使用独立 schema（`public`、`handlers_test`、`repository_test`、`middleware_test`、`migrations_test`、`app_test`），避免 `go test ./...` 并行包之间互删数据；数据库相关用例不加 `t.Parallel()`；统一用 `go test -race -count=1 ./...` 执行。无 `TEST_DATABASE_URL` 时对应用例会 skip，验收必须加 `-v` 确认用例真的执行而非 skip。

- [ ] 6.1 并发 100：100 个 goroutine 同时访问同一已发布文章详情，最终 `view_count` 增加 100；20 个 goroutine 同时 publish 只迁移一次；lost-update 50 轮回归。验证：假设第 6 节环境前提成立，断言计数、状态与字段值，`-race` 通过。
- [ ] 6.2 数据量 10 万：插入 10 万篇混合状态文章，公开列表与作者列表各跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：分别命中 `idx_posts_status_created_at_id` 与 `idx_posts_user_id_created_at_id`，无 seq scan，响应时间记录到测试报告。
- [ ] 6.3 分页现状：本变更未新增分页，公开列表仍可能返回全部已发布文章。验证：用 `limit=2` 请求确认当前行为，并在 `docs/test-report.md` 标注「未修复，遗留到迭代 3」；不把分页写成已支持。
- [ ] 6.4 进程生命周期：flush 周期内 `kill -9`，重启后结构完好、计数为最后一次 flush 值、不为负；最多丢失一个 flush 周期（≤5s）内的增量。慢请求中 `kill -TERM`，请求完成且退出码 0。验证：真实进程 probe，记录输出；SIGKILL 丢失量不超过一个周期。
- [ ] 6.5 权限/IDOR：用户 B 用 A 的 id 执行 PUT/DELETE/publish；公开详情带 A 的 token 读 A 的草稿；遍历 `/users/me/posts/:id` 读他人文章；非作者给 draft 发评论。验证：分别返回 403 或 404，响应不泄露标题/内容。
- [ ] 6.6 坏输入：`status` 为 `archived`/空串/类型错误；id 为 0/负数/非数字/超大数；请求体非 JSON；超长 title。验证：全部返回 400（40000 或 40001），不写库、不返回 500；`status` 字段缺失或显式 `null` 不属坏输入，返回 201 且落为 `draft`。
- [ ] 6.7 依赖故障：publish/update/公开读取/作者读取/评论查询时关闭连接池，返回 500/50000 且不泄露 SQL；鉴权查询超时或故障返回 503/50301（或超时 504），而不是 401；flush 失败整批回加后下一周期重试成功。验证：故障注入测试逐路径断言，不把数据库故障误判成 400/403/404。
- [ ] 6.8 观测：带固定 `X-Request-ID` 请求，比对响应头、响应体、访问日志、SQL 日志；队列打满时 drop 计数增加；504 请求日志 `status=504`；日志中 `grep -i 'password\|authorization\|token'` 无敏感值。验证：命令输出记录到测试报告。
- [ ] 6.9 冒烟：更新 `smoke/` 显式创建 `published` 文章，覆盖草稿不可见、发布后可见、作者列表、软删后文章 404、软删后评论行保留但评论接口 404、公开列表与公开详情都忽略无效 token。验证：起服务后 `go test -tags smoke ./smoke` 全绿。
- [ ] 6.10 `docs/test-report.md` 新增迭代 2 一节，写入上述测试与 probe 的真实输出、已知边界（近似计数、分页未做、down 有损）。验证：报告中的数字与命令可复现。
- [ ] 6.11 不适用项说明：死锁（无多行加锁顺序）、外部服务超时/重试（无外部依赖）、缓存降级（无缓存）、SSRF/命令注入（无相关入口）。SQL 注入属适用项，由 6.13 覆盖，不列入不适用清单。验证：在测试报告中写明不适用原因，不伪造 probe。
- [ ] 6.12 并发交叉回归：≥50 轮屏障同步执行「并发 publish 同一草稿」「并发 delete 同一文章」「publish 与 delete 并发」「update 与 delete 并发」。验证：任何组合都不出现 500；delete 成功（200）后最终读为 404；publish/update 返回 200 不得让已删文章复活（数据库 `deleted_at` 仍非空）；`-race` 无数据竞争。
- [ ] 6.13 安全复验：对新接口（publish、`/users/me/posts`、`/users/me/posts/:id`）分别用 `alg=none`、签名被篡改、已过期、改密码前的旧 token 请求，均返回 401/40100；用含 `' OR 1=1 --`、`'; DROP TABLE posts; --` 等 payload 作为 title/content/id 参数，均按业务错误处理、不返回 500、不改变表结构。验证：probe 输出记录到测试报告。

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-post-lifecycle`，再归档并同步三个主 spec。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
