# Tasks

> 分工：生产代码与测试由用户编写，助手负责文档、用例清单与 review；每个阶段验证通过再进入下一阶段。

## 1. 文档与规格

- [x] 1.1 完成 `proposal.md`、`specs/comments/spec.md`、`specs/production-baseline/spec.md`、`design.md`、`tasks.md`；验证方式：`openspec validate add-comments-and-production-baseline --strict` 通过
- [x] 1.2 更新 `docs/api.md`：3 个评论接口的请求/响应、字段规则、错误，`request_id` 与 `X-Request-ID` 说明；验证方式：与 `specs/comments` 逐场景对照无矛盾
- [x] 1.3 更新 `docs/errors.md`：评论错误矩阵（40000/40100/40300/40400/50000），预留 40900 给重复审核；验证方式：每个 code 都能在 spec 找到触发场景
- [x] 1.4 更新 `docs/testing.md`：迭代 1 评论与生产基线用例清单，测试建库改为迁移方式；验证方式：service/handler/冒烟三层都有条目
- [x] 1.5 更新 `docs/database.md`：comments 的 `status`/`updated_at`/索引/级联，标注 baseline 时间列可空；验证方式：与 `000002_comments.up.sql` 字段一致
- [x] 1.6 更新 `docs/architecture.md`、`docs/environment.md`、`docs/runbook.md`：迁移命令与启动流程、healthz、Request-ID、优雅关闭；验证方式：命令与 `Makefile` 目标一致
- [x] 1.7 更新 `README.md`：迭代 1 状态、实施清单与目录说明；验证方式：无未解释的空项

## 2. 迁移工具与基线

- [x] 2.1 引入 `golang-migrate/v4`（pgx/v5、iofs）；实现 `migrations/embed.go`、`cmd/migrate`（`up/down/version/force`）与 `Makefile`；验证方式：`go build ./...` 通过，`make migrate-version` 可执行
- [x] 2.2 编写 `000001_baseline.up/down.sql`，精确复刻现有 `users`/`posts`（可空时间列、索引名、外键），up 使用 `IF NOT EXISTS`；验证方式：在已有开发库执行后数据不丢、结构核对查询一致
- [x] 2.3 编写 `000002_comments.up/down.sql`：`post_id` 级联、status/内容 CHECK、四个索引；验证方式：`docker exec blog-db psql -U blog -d blog -c '\d comments'` 与 design §4 一致（已验证，含 down 1 → up 往返）
- [x] 2.4 `main.go` 移除 AutoMigrate，增加 `HasTable(&models.Comment{})` 快速失败；验证方式：未迁移库启动即退出并提示，已迁移库正常启动（已迁移库已验证；未迁移路径未单独演练）

## 3. 迁移测试与测试建库

- [x] 3.1 新增 `migrations/migrate_test.go`：独立 schema 校验表/索引/外键/CHECK，执行 up → down 1 → up；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./migrations` 通过
- [x] 3.2 service/handler 测试 helper 改用 `migrations.Up`，`TRUNCATE` 改为 `comments, posts, users`；验证方式：现有 auth/post 测试全绿
- [x] 3.3 记录测试建库约定到 `docs/testing.md`（见 testing.md §二）；验证方式：文档描述与 helper 实际行为一致

## 4. Request-ID、结构化日志与统一错误出口

- [x] 4.1 新增 `middleware/requestid.go`：只接受恰好一个匹配 `^[A-Za-z0-9._-]{1,64}$` 的 `X-Request-ID`，否则 `crypto/rand` 生成 16 字节 hex；写上下文与响应头；验证方式：合法、缺失、非法、重复头四类 middleware 测试通过
- [x] 4.2 新增 `pkg/requestid` 共享上下文键；`pkg/response` 增加 `request_id,omitempty`，`write` 从上下文读取；验证方式：响应头与响应体一致，未挂中间件的孤立测试响应不变
- [x] 4.3 新增 `pkg/logger` 与 `middleware/accesslog.go`：slog 结构化、dev text/prod JSON、`LOG_LEVEL`/`LOG_FORMAT` 可覆盖、统一 stdout；访问日志记录 method/path/status/latency/client_ip/size/request_id，2xx Info、4xx Warn、5xx Error；验证方式：logger/accesslog 单测通过，日志不含密码/token/请求体
- [x] 4.4 替换运行日志：handler 与鉴权中间件的 `log.Printf` 改为 `logger.FromContext(...)`；GORM 改用 `gormlogger.NewSlogLogger`，保留参数化 SQL、200ms 慢查询与 `IgnoreRecordNotFoundError`，dev Info/prod Warn；验证方式：访问/错误日志带 `request_id`（SQL 日志本轮不带），GORM 输出 `$1` 占位符，prod Warn 静默快 SQL
- [x] 4.5 修正受影响的字节级断言：登录枚举测试与冒烟使用同一个固定 `X-Request-ID`；验证方式：`go test -race ./handlers` 与冒烟全绿
- [x] 4.6 统一错误出口：新增 `response.MethodNotAllowed`（405/40500）；`router` 设置 `HandleMethodNotAllowed`、`NoRoute` 404、`NoMethod` 405；自定义 `Recovery` 把 panic 转 500 JSON，已写响应不重复写，且必须 `Abort`；验证方式：router/middleware 测试覆盖 404/405/panic 与「handler 只执行一次」
- [x] 4.7 `service/comment.go` 的 `23503` 只把文章外键（`comments_post_id_fkey`）映射为 `ErrPostNotFound`，用户外键仍返回 500；验证方式：表驱动单测 + 确定性 FK 竞态测试
- [x] 4.8 助手 review 与文档同步：architecture/runbook/errors/api/testing/environment/roadmap/README；验证方式：文档无矛盾，`openspec validate add-comments-and-production-baseline --strict` 通过

## 5. 健康检查

- [x] 5.1 实现 `GET /healthz`（根路径、免鉴权），2 秒 `PingContext`，成功 200、失败 503/50301，不泄露细节；验证方式：handler 测试覆盖 200、关闭 DB 后 503、无 token 可用
- [x] 5.2 路线文档与 runbook 标注本轮 healthz 含 DB ping、`/readyz` 留到迭代 6；验证方式：`docs/architecture.md` 与 `docs/runbook.md` 无“未实现”矛盾

## 6. 评论 service

- [x] 6.1 `models.Comment` 与状态常量；内容校验（TrimSpace 后 1–1000 rune，返回 trim 值，当前内联在 `Create`）；`service/errors.go` 增加 `ErrCommentNotFound`；验证方式：`go build ./...` 通过
- [x] 6.2 实现 `CommentService.Create`（校验 400 → 文章 404 → 写 `approved`，`23503` 映射 404）；验证方式：成功、1000/1001、空白、文章不存在、优先级、数据库故障测试通过（含 `23503` 映射，见 4.7）
- [x] 6.3 实现 `ListByPost`（文章 404 → approved 且未删除、ASC、空 `[]`、`Preload("User")`）；验证方式：排序、状态过滤、软删除过滤、文章不存在测试通过
- [x] 6.4 实现 `Delete`（404 → 403 → 软删除，`RowsAffected=0` 按 404）；验证方式：作者/非作者/重复删除/竞态测试通过
- [x] 6.5 补「删除带评论的文章」回归测试；验证方式：文章删除成功，评论随之消失
- [x] 6.6 助手 review service 实现与测试；验证方式：`comment.go` 覆盖率 ≥ 70%，用例与 spec 场景对齐（实测 Create 80%、ListByPost 77.8%、Delete 76.9%，service 包总 93.3%）

## 7. 评论 handler 与装配

- [x] 7.1 `handlers/comment_dto.go`：`createCommentRequest`、`commentResponse`（6 字段，不含 status）、转换函数；验证方式：JSON tag 与 spec 响应契约一致（实测命名 `commentRequest`/`commentResponse`）
- [x] 7.2 `handlers/comment.go`：三个 handler、id 解析（0/负数/非数字 → 400）、错误映射（400/401/403/404/500）；验证方式：handler 测试覆盖完整状态码矩阵
- [x] 7.3 `CommentRoutes(public, protected)`、`router.Handlers.Comment`、`main.go` 装配；验证方式：启动日志出现 3 条评论路由，写路由在保护组内
- [x] 7.4 补 handler 测试：201/200/400/401/403/404/500、伪造 user_id/status 被忽略、公开读忽略坏 token、旧 token 401；验证方式：`go test -race -count=1 ./handlers` 全绿（已覆盖 201/200/400/401/403/404 与 status 不暴露；500、伪造字段、坏 token、旧 token 未覆盖）
- [x] 7.5 助手 review handler 测试与 spec 对照；验证方式：错误矩阵无遗漏（缺 500 与旧 token 用例，待补）

## 8. 优雅关闭与 HTTP 超时

- [x] 8.1 `main.go` 改用 `http.Server`（读头 5s/读 10s/写 15s/空闲 60s）+ `signal.NotifyContext` + 10s `Shutdown`，`ErrServerClosed` 视为正常，Shutdown 后再关 DB；验证方式：`kill -TERM` 后进程 10s 内退出，健康请求仍正常
- [ ] 8.2（可选）抽出 `serve(ctx, srv)` 并加单元测试；验证方式：在途请求完成、关闭后无新请求

## 9. 冒烟与回归

- [x] 9.1 `smoke/smoke_test.go` 新增评论流程：两用户、发表/公开列表顺序、无 token 401、空/1001 字符 400、文章不存在 404、非作者 403、作者删除后列表不可见、重复删除 404、删带评论文章 200；验证方式：`go test -tags smoke -count=1 -v ./smoke` 全 PASS
- [x] 9.2 冒烟补 `X-Request-ID` 回显/响应体一致、未知路由 404、错误方法 405；验证方式：断言通过
- [x] 9.3 冒烟补 `GET /healthz`（200/503）；验证方式：断言通过（200 含保活/坏 token 200/查询参数/错误方法 405；503 用 `SMOKE_HEALTHZ_DOWN=1` 停库单跑，断言 50301、无 data、不泄露内部细节）
- [x] 9.4 全量回归：`TEST_DATABASE_URL=... go test -race -count=1 ./...`；验证方式：无失败、无 DATA RACE
- [x] 9.5 助手把评论与生产基线结果写入 `docs/test-report.md`；验证方式：用例、实际输出、结论齐全（第十三节评论、第十四节健康检查与优雅关闭；12.4 过时结论已修正）
- [x] 9.6 助手交叉检查 `docs/` 与 spec/design；验证方式：无矛盾、无“待定”

## 进度记录（2026-12-01）

- 代码：`models.Comment` + 状态常量、`service/comment.go`（Create/ListByPost/Delete）、`handlers/comment.go` + DTO、路由与 `main` 装配、迁移工具与两份迁移、`main.go` 去掉 AutoMigrate。
- 测试：新增 `service/comment_test.go`（11 个）与 `handlers/comment_test.go`（11 个）；`handlers/auth_test.go` 的测试引擎补 Comment 装配与 `comments` 清表。
- 已验证：
  - `make migrate-up` → `version=2 dirty=false`；`down 1 → version=1 → up → version=2` 往返通过；`\d comments` 与 design §4 一致。
  - `TEST_DATABASE_URL=... go test -race -p 1 ./service ./handlers` 全绿（service 18.3s，handlers 35.8s）。
  - 冒烟 8 条全 PASS；评论接口手动流程：401 / 201 / 列表 / 非作者 403 / 作者 200 / 软删除后列表 `[]`，数据库 `deleted_at` 已写入。
- 待办：handler 500/坏 token/旧 token 用例、健康检查、优雅关闭、评论冒烟与测试报告剩余章节。

## 进度记录（2026-12-01，可观测基线）

- 代码：`pkg/logger`、`pkg/requestid`、`middleware/requestid.go`、`middleware/accesslog.go`、`middleware/recovery.go`、`pkg/response` 的 `request_id`/`MethodNotAllowed`、`router` 统一 404/405/panic、`db.WithSlogLogger` + `gormlogger.NewSlogLogger`、handler/鉴权日志改用 `logger.FromContext`、评论 `23503` 映射。
- 测试：`pkg/logger`、`middleware`（Request-ID/AccessLog/Recovery）、`router`（404/405/panic）、`db`（占位符/慢查询/错误）、`service`（`23503` 表驱动 + 真实外键 + 确定性竞态）、冒烟新增 404/405 与 Request-ID 断言。
- 已验证：`TEST_DATABASE_URL=... go test -race -count=1 -p 1 ./...` 全绿；冒烟 10 个子用例全 PASS；curl 未知路由 404/`40400`、错误方法 405/`40500`；访问日志与响应头/响应体 `request_id` 一致；GORM 日志含 `component=gorm` 与 `$1` 占位符。
- 已知边界：SQL 日志暂不带 `request_id`（service 未接收 context，迭代 2）；prod `LOG_LEVEL=warn` 会隐藏 2xx 访问日志，需要时临时调 info。

## 进度记录（2026-12-01，迁移测试与测试建库）

- 测试：新增 `migrations/migrate_test.go`，在独立 `migrations_test` schema 中执行 up → down 1 → up，断言表、级联外键、索引、CHECK 与默认值；service 的 auth/post/comment helper 与 handler helper 改用 `migrations.Up`，清表改为 `comments, posts, users`；handler 每次重建 `handlers_test` schema。
- 文档：`docs/testing.md` 第二节重写为「测试环境与数据库约定」（四包 schema 表、建表/清理/排错），runbook §2.5 去重并链接，design 与 test-report 修正过时的 AutoMigrate 表述；3.3 完成。
- 已验证：`TEST_DATABASE_URL=... go test -race -count=1 ./migrations` 通过；service/handlers 全绿；`openspec validate add-comments-and-production-baseline --strict` 通过。
- 待办：handler 500/坏 token/旧 token 用例、健康检查、优雅关闭、评论冒烟与测试报告评论章节。

## 进度记录（2026-12-02，健康检查、handler 边界与优雅关闭）

- 代码：新增 `handlers/health.go`（2s `PingContext`，200/503）；`router.Handlers.Health` 与根路径装配；`main.go` 改用 `http.Server`（读头 5s/读 10s/写 15s/空闲 60s）+ `signal.NotifyContext` + 10s `Shutdown`，Shutdown 后再关连接池；post/comment handler 的 500 文案统一为「服务器内部错误」。
- 测试：新增 `handlers/health_test.go`（3 个：200、关闭 DB 后 503 且不泄露、坏 token 仍 200）与 `handlers/handler_edge_test.go`（6 个：公开读忽略坏 token、伪造字段被忽略、旧 token 401、评论/文章 DB 故障 500）；`handlers/comment_test.go` 补「内容非法且文章不存在 → 400」；冒烟新增 healthz（200、坏 token 200、查询参数、POST 405）；503 用 `SMOKE_HEALTHZ_DOWN=1` 停库单跑 `TestHealthzDatabaseDown`。
- 文档：runbook/architecture/environment 标注 healthz 与优雅关闭已实现；`docs/testing.md` 冒烟清单补 healthz 与 503 跑法；`docs/test-report.md` 新增第十三节评论、第十四节健康检查与优雅关闭，并修正 12.4 过时结论；README 迭代 1 状态改为「待归档」。
- 已验证：
  - `TEST_DATABASE_URL=... go test -race -count=1 -p 1 ./...` 全绿（handlers 44.674s、service 18.234s），无 `DATA RACE`。
  - 冒烟 12 个子用例全 PASS（含 `评论流程`、`健康检查`）；停库后 `TestHealthzDatabaseDown` PASS，恢复后 `/healthz` 回到 200。
  - 优雅关闭对比：改前慢上传被切断（curl 55、HTTP 000、退出码 143、无关闭日志）；改后请求完成（201、退出码 0、日志「收到退出信号，开始优雅关闭」→「server 已退出」）。
  - `openspec validate add-comments-and-production-baseline --strict` 通过。
- 待办：8.2（可选）抽出 `serve(ctx, srv)`；全部必需任务完成后归档本变更。

## Workflow follow-up

- 全部任务完成、评审通过后执行 `openspec archive add-comments-and-production-baseline --yes`，把两个 capability 并入 `openspec/specs/`。
- 归档后运行 `openspec validate --specs` 确认结果。
