# Tasks

## 1. 迁移、模型与启动自检

- [x] 1.1 新增 `migrations/000004_post_lifecycle.up.sql`：按「可空无默认 → 回填 published → 设默认 draft/NOT NULL → CHECK → 三个部分索引」顺序执行；配套 down 先 `DELETE FROM posts WHERE deleted_at IS NOT NULL` 再删列/索引/约束。验证：测试库 `make migrate-up` 成功，`\d posts` 显示三列、两个 CHECK、三个索引。
- [x] 1.2 迁移回填验证：在已有一篇旧文章的库上执行 `up`，旧文章 `status='published'`；新插入且不指定 status 的行 `status='draft'`。验证：SQL 查询结果与预期一致。
- [x] 1.3 `models.Post` 增加 `Status string`、`ViewCount int64`、`DeletedAt gorm.DeletedAt`，并集中定义 `PostStatusDraft` / `PostStatusPublished`。验证：`go build ./...` 通过，后续 repository 使用常量而非字面量。
- [x] 1.4 启动自检增加 `HasColumn` 检查 `status`、`view_count`、`deleted_at`（已随启动层重构移到 `internal/app/check.go`）。验证：临时在测试库删掉 `status` 列后启动，进程快速失败并提示执行迁移；恢复列后启动成功。
- [x] 1.5 更新 `migrations/migrate_test.go`：版本断言 3→4，补列、CHECK、索引、存量回填断言，以及 up→down→up。验证：`go test ./migrations` 通过；down 后软删行被删除这一有损行为有注释与断言。
- [x] 1.6 更新 `docs/database.md`：000004 的 up/down、回填顺序陷阱、down 数据丢失说明。验证：文档中的 SQL 与迁移文件一致。

## 2. Repository 数据访问

- [ ] 2.1 `repository/post.go` 新增 `ListPublished`、`FindPublishedByID`，只返回 `status='published'` 且未删除。验证：集成测试插入 draft/published/软删三类数据，公开方法只返回 published。
- [ ] 2.2 新增 `ListByAuthor`、`FindByIDForAuthor`，按 `user_id` 过滤且包含草稿。验证：测试断言只返回该作者的文章，不含他人与已删除文章。
- [ ] 2.3 新增 `Publish` 条件 UPDATE（`id + user_id + status='draft' + deleted_at IS NULL`），返回 `RowsAffected`。验证：并发测试 20 个 goroutine 同时发布，只有一个 `RowsAffected=1`，其余为 0 且无 500。
- [ ] 2.4 `Delete` 改为软删除；`UpdateFields` 的 WHERE 保持 `id AND user_id AND deleted_at IS NULL`。验证：删除后行仍存在且 `deleted_at` 非空；再次更新/删除返回 0 行。
- [ ] 2.5 新增 `BatchIncrementViewCount`，单条 `UPDATE ... FROM (VALUES ...)`，跳过已删除文章。验证：批量 3 个 id 计数分别正确增加；已删 id 不增加。
- [ ] 2.6 公开读路径收口检查：`handlers` 与 `service` 不得直接拼 `status='published'` 查询，统一走 repository 的公开方法。验证：`grep -rn "status" handlers service repository` 结果符合分层约定。

## 3. Service 状态机与业务规则

- [ ] 3.1 `service/post.go` 新增 `Publish`：不存在/已删 404、已发布幂等 200、草稿执行条件 UPDATE、并发下 `RowsAffected=0` 重读后按 200。验证：状态机测试覆盖六条路径。
- [ ] 3.2 `Create` 增加 `status` 校验，只接受 `draft`/`published`，其余返回 `ErrInvalidStatus`；未传默认 `draft`。验证：表驱动测试 `""`、`archived`、`DRAFT` 均返回错误，合法值成功。
- [ ] 3.3 `Get`/`List` 拆分为公开与作者路径；`Update`/`Delete` 接入可见性规则（草稿对非作者 404、已发布非作者 403、已删一律 404）。验证：可见性矩阵测试逐行断言状态码。
- [ ] 3.4 修复 `service/post.go` 回查 miss 误映射：`ErrCommentNotFound` → `ErrPostNotFound`。验证：回归测试模拟回查失败，service 返回 `ErrPostNotFound`，handler 映射 404 而非 500。
- [ ] 3.5 `service/comment.go` 的 `Create`/`ListByPost` 存在性检查改用 `FindPublishedByID`。验证：对 draft、软删、不存在文章评论，均返回 `ErrPostNotFound`。
- [ ] 3.6 并发回归：两个 goroutine 同时更新同文章 title/content，循环 50 轮。验证：每轮两个字段都是新值，`-race` 无 DATA RACE。

## 4. Handlers、路由与响应码

- [ ] 4.1 `handlers/post_dto.go`：`postResponse` 7→9 字段（加 `status`、`view_count`），`createPostRequest` 加可选 `status`。验证：handler 测试断言响应字段集合恰好九个。
- [ ] 4.2 `handlers/post.go` 新增 `Publish`、`ListMine`、`GetMine`，错误映射补 `ErrInvalidStatus→400/40001`、`context.DeadlineExceeded→504/50400`。验证：handler 测试覆盖成功与各错误分支。
- [ ] 4.3 `router/router.go` 注册：公开组 `GET /posts`、`GET /posts/:id`；保护组 `PATCH /posts/:id/publish`、`GET /users/me/posts`、`GET /users/me/posts/:id`。验证：路由测试断言未登录访问 `/users/me/posts` 返回 401，公开接口无需 token。
- [ ] 4.4 `pkg/response` 新增 `Timeout`（504/50400）与 `BusinessBadRequest`（400/40001）。验证：单元测试断言状态码、code 与 message。
- [ ] 4.5 更新现有 handler 测试 helper：默认创建 `published` 文章，另加 `draft` helper；`wantKeys` 7→9。验证：`go test ./handlers` 全绿。
- [ ] 4.6 更新 `docs/api.md` 与 `docs/errors.md`：新接口、9 字段响应、40001/50400、默认 draft 与可见性。验证：文档中的示例字段与 handler 测试一致。

## 5. 基础设施：计数、异步日志、超时、SQL 日志

- [ ] 5.1 新增 `pkg/counter`：`map[uint]*atomic.Int64` + RWMutex，提供 `Inc`/`Pending`/`TakeBatch`/`Add`。验证：100 goroutine × 1000 次 `Inc` 后总和为 100000，`-race` 无竞争。
- [ ] 5.2 接入浏览量：公开详情成功后 `Inc`，响应值 = DB 值 + `Pending`；后台 ticker 5s flush（批量上限 500、超时 2s），失败整批 `Add` 回加。验证：ticker 到点后 DB 值正确；注入 DB 故障后计数回加，下一轮重试成功。
- [ ] 5.3 `main.go` 关闭顺序：`Shutdown` 返回 → drain 访问日志（带超时）→ `FlushAll` → `sqlDB.Close()`。验证：在途慢请求进行中 `kill -TERM`，请求完成、计数落库、退出码 0。
- [ ] 5.4 新增 `pkg/logqueue`：有界 `chan func()`（容量 1024）、单 worker、非阻塞投递、满则 `atomic` 丢弃计数。验证：投递 N 条后 drain 计数为 N；填满队列后 drop 计数增加且投递不阻塞；关闭后 worker 退出、channel 不 panic。
- [ ] 5.5 接入异步访问日志：仅访问日志入队，错误/panic/启停日志同步；周期性输出 `access_log_dropped_total`。验证：日志测试断言访问日志字段齐全；队列满时请求仍成功且 drop 计数增加。
- [ ] 5.6 新增 `middleware/timeout.go`（3s，BodyLimit 之后、Auth 之前），超时且未写出时返回 504/50400；所有 `response.*` 写前检查 `c.Writer.Written()`。验证：慢 handler 测试返回 504、响应体只出现一次、访问日志 `status=504`。
- [ ] 5.7 在 `db/db.go` 包一层 `gormlogger.Interface`，从 `logger.FromContext(ctx)` 取请求 logger；修复 `middleware/auth.go` 查询补 `.WithContext`。验证：带固定 `X-Request-ID` 发请求，SQL 日志含同一 `request_id`；超时后查询随 context 取消。
- [ ] 5.8 `config/config.go` 新增 `RequestTimeout`、`ViewFlushInterval`、`ViewFlushTimeout`、`ViewFlushBatchSize`、`LogQueueSize`，Viper 支持环境变量覆盖。验证：默认值与覆盖测试通过；非法超时（≤0）启动失败。
- [ ] 5.9 更新 `docs/architecture.md` 与 `docs/environment.md`：中间件顺序、关闭顺序、新配置项与默认值。验证：文档描述与 `router`/`main`/`config` 实际一致。

## 6. 集成验收与对抗性反查

- [ ] 6.1 并发 100：100 个 goroutine 同时访问同一已发布文章详情，最终 `view_count` 增加 100；20 个 goroutine 同时 publish 只迁移一次；lost-update 50 轮回归。验证：断言计数、状态与字段值，`-race` 通过。
- [ ] 6.2 数据量 10 万：插入 10 万篇混合状态文章，公开列表与作者列表各跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：分别命中 `idx_posts_status_created_at` 与 `idx_posts_user_id_created_at`，无 seq scan，响应时间记录到测试报告。
- [ ] 6.3 分页现状：本变更未新增分页，公开列表仍可能返回全部已发布文章。验证：用 `limit=2` 请求确认当前行为，并在 `docs/test-report.md` 标注「未修复，遗留到迭代 3」；不把分页写成已支持。
- [ ] 6.4 进程生命周期：flush 周期内 `kill -9`，重启后结构完好、计数为最后一次 flush 值、不为负；慢请求中 `kill -TERM`，请求完成且退出码 0。验证：真实进程 probe，记录输出。
- [ ] 6.5 权限/IDOR：用户 B 用 A 的 id 执行 PUT/DELETE/publish；公开详情带 A 的 token 读 A 的草稿；遍历 `/users/me/posts/:id` 读他人文章；非作者给 draft 发评论。验证：分别返回 403 或 404，响应不泄露标题/内容。
- [ ] 6.6 坏输入：`status` 为 `archived`/空串/`null`/类型错误；id 为 0/负数/非数字/超大数；请求体非 JSON；超长 title。验证：全部返回 400（40000 或 40001），不写库、不返回 500。
- [ ] 6.7 依赖故障：publish/update 时关闭连接池返回 500/50000 且不泄露 SQL；鉴权查询超时返回 503/504 而不是 401；flush 失败回加后重试成功。验证：故障注入测试。
- [ ] 6.8 观测：带固定 `X-Request-ID` 请求，比对响应头、响应体、访问日志、SQL 日志；队列打满时 drop 计数增加；504 请求日志 `status=504`；日志中 `grep -i 'password\|authorization\|token'` 无敏感值。验证：命令输出记录到测试报告。
- [ ] 6.9 冒烟：更新 `smoke/` 显式创建 `published` 文章，覆盖草稿不可见、发布后可见、作者列表、软删后 404、公开接口忽略坏 token。验证：起服务后 `go test -tags smoke ./smoke` 全绿。
- [ ] 6.10 `docs/test-report.md` 新增迭代 2 一节，写入上述测试与 probe 的真实输出、已知边界（近似计数、分页未做、down 有损）。验证：报告中的数字与命令可复现。
- [ ] 6.11 不适用项说明：死锁（无多行加锁顺序）、外部服务超时/重试（无外部依赖）、缓存降级（无缓存）、SSRF/命令注入（无相关入口）。验证：在测试报告中写明不适用原因，不伪造 probe。

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-post-lifecycle`，再归档并同步三个主 spec。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
