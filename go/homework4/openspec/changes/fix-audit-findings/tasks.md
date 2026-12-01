# Tasks

> 本变更分为「规划文档」与「代码修复」两段。规划阶段只写 OpenSpec 与项目文档；代码由后续 apply 阶段按下列任务执行。每个任务都带验证方式，完成后再勾选。

## 1. 文档与反查规则

- [x] 1.1 完成 `proposal.md`、`specs/posts/spec.md`、`specs/runtime-hardening/spec.md`、`design.md`、`tasks.md`；验证方式：`openspec validate fix-audit-findings --strict` 通过
- [x] 1.2 新建 `docs/adversarial-checklist.md`：开头「并发 100 个 / 数据 10 万条 / 进程被 kill」三问，正文覆盖并发、数据量、生命周期、权限、坏输入、依赖故障、观测、验收八类，每类给「问题 / 怎么测 / 验收」；验证方式：逐类能对应到至少一条现有 probe 或测试
- [x] 1.3 接线反查清单：`docs/testing.md` §5.6 增加第 0 步，`README.md` 文档表增加链接，`openspec/config.yaml` 的 `rules.tasks` 增加「每个新功能/变更的 tasks 必须覆盖清单适用项，不适用项写明原因」；验证方式：三处都能用 `grep -n 'adversarial-checklist'` 找到
- [x] 1.4 同步自审 skill：`~/.claude/skills/go-backend-self-audit/references/checklists.md` 增加 `## H. 新功能反查`，`SKILL.md` 需求对照步骤引用 H 节；验证方式：`grep -n '新功能反查'` 在两个文件都命中
- [x] 1.5 更新 `docs/environment.md`：`.env` 不再随仓库分发、新克隆复制 `.env.example`、`CONFIG_DIR` 说明；`docs/testing.md` 与 `docs/runbook.md` 补充 `make test` 需要 `TEST_DATABASE_URL`、`make test-unit` 的范围；验证方式：文档中的命令与实际 `Makefile` 目标一致

## 2. 列表排序索引迁移

- [x] 2.1 新增 `migrations/000003_posts_created_at_id.up.sql` 与 `.down.sql`：up 建 `idx_posts_created_at_id (created_at DESC, id DESC)`，down 删除同名索引；验证方式：`go build ./...` 通过，`migrations.Up` 在测试库执行到版本 3
- [x] 2.2 扩展 `migrations/migrate_test.go`：up 后查 `pg_indexes` 断言索引存在，`down 1` 后断言消失，再 `up` 恢复；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./migrations` 通过
- [x] 2.3 更新 `docs/database.md` 的索引清单与迁移版本说明；验证方式：文档中的索引名与 `000003` SQL 一致

## 3. 并发更新与关联用户投影

- [x] 3.1 改造 `PostService.Update`：保留 400 → 404 → 403 顺序，构造只含本次提供字段的 `map[string]any`，用 `Model(&models.Post{}).Where("id = ? AND user_id = ?", postID, userID).Updates(updates)` 落库；`RowsAffected == 0` 返回 `ErrPostNotFound`；更新后重新 `Preload("User")` 查询返回；验证方式：现有 `TestUpdatePostPartial/Invalid/Forbidden/NotFound` 全绿
- [x] 3.2 新增并发更新测试：两个 goroutine 同时更新同一文章的 title/content，循环 50 轮，断言两个请求都 200 且最终两个字段都是新值；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 -run TestUpdatePostConcurrent ./service` 通过
- [x] 3.3 为文章与评论的 `Preload("User")` 统一加投影 `Select("id", "username")`，覆盖 `service/post.go` 5 处与 `service/comment.go` 2 处；验证方式：启动日志中的用户查询只选 `id`、`username`，不再出现 `SELECT * FROM "users"`（**由 `harden-user-data-access` 第 1 阶段覆盖，不再单独执行**）
- [x] 3.4 新增投影测试：文章 Create/List/Get/Update 与评论 Create/ListByPost 返回后断言 `User.Password == ""`、`User.Email == ""`，同时 `Username` 正确；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./service` 通过（**由 `harden-user-data-access` 第 1 阶段改为类型隔离 + SQL 列测试覆盖；旧断言在新模型下无法编译**）
- [x] 3.5 回归文章与评论全部 service 测试；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./service ./handlers` 全绿

## 4. 启动校验与运行模式

- [x] 4.1 `Config` 增加 `Env`（默认 `dev`，仅允许 `dev/test/prod`）；校验端口 1–65535、数据库 URL 去空白后非空、prod 拒绝默认 JWT 密钥；配置目录支持 `CONFIG_DIR`（默认 `config`）；验证方式：`go build ./...` 通过
- [x] 4.2 新增 `config` 表驱动测试：端口 0/65536、空数据库 URL、非法 env、prod 默认密钥、合法配置；验证方式：`go test -race -count=1 ./config` 通过
- [x] 4.3 `router.New` 增加 `WithEnv` 选项，在 `gin.New()` 前按环境设置 release/debug；`main` 传入 `cfg.Env`；验证方式：prod 启动日志无 debug 路由表，dev 仍保留
- [x] 4.4 `gin.New()` 后 `SetTrustedProxies(nil)`；新增 router 测试：带 `X-Forwarded-For` 的请求，`ClientIP()` 仍为连接地址；验证方式：`go test -race -count=1 ./router` 通过
- [x] 4.5 更新 `docs/environment.md` 与 `docs/architecture.md` 的运行模式、代理信任说明；验证方式：文档与 `Config.Env`、router 选项一致

## 5. 测试入口

- [x] 5.1 `Makefile` 的 `test` 增加 `TEST_DATABASE_URL` 非空守卫，并加 `-count=1`；新增 `test-unit` 只跑 `./config ./pkg/...`；验证方式：无 env 时 `make test` 非零退出并提示，`make test-unit` 可独立通过
- [x] 5.2 用测试库执行 `make test`；验证方式：104+ 用例实际执行，输出中无因缺少环境变量产生的 `SKIP`

## 6. P3 卫生

- [x] 6.1 删除 `handlers/post_dto.go` 的 `deletePostRequest`；`service/errors.go` 的 `ErrForbidden` 文案改为 `forbidden`；`handlers/post.go:52,130` 改为固定中文 `"参数不合法"`；验证方式：`go vet ./...`、`gofmt -l .`、相关 handler/service 测试通过
- [x] 6.2 执行 `go mod tidy`，确认 `golang-migrate` 不再是 `// indirect`；验证方式：`go mod tidy -diff` 无输出
- [x] 6.3 `.gitignore` 增加 `.env`；执行 `git rm --cached .env`（本地文件保留）；确认 `.env.example` 存在并更新 README/`docs/environment.md` 的复制说明；验证方式：`git ls-files .env` 无输出，`git status --short` 显示 `.env` 删除但本地文件仍在

## 7. 集成验证与反查

- [x] 7.1 全量回归：`TEST_DATABASE_URL=... go test -race -count=1 ./...`；验证方式：0 FAIL、0 SKIP、无 DATA RACE
- [x] 7.2 复跑审计中的关键 probe：并发更新 50 轮无丢失、`?limit` 不在本变更范围但列表索引存在、prod 日志无 `[GIN-debug]`、带 `X-Forwarded-For` 的 `ClientIP` 不被伪造；验证方式：每项有命令与输出记录
- [x] 7.3 对照 `docs/adversarial-checklist.md` 自查本变更：并发、数据量、生命周期、权限、坏输入、依赖故障、观测、验收逐项标注「已覆盖 / 不适用 + 原因」；验证方式：清单中本变更相关项都有对应测试或说明
- [x] 7.4 交叉检查导师报告：未登记项都有任务，已登记项只链接不重复排期；验证方式：`docs/roadmap.md` 与 `add-comments-and-production-baseline/tasks.md` 的引用无冲突
- [x] 7.5 `openspec validate fix-audit-findings --strict` 与 `openspec validate --specs` 通过；验证方式：命令输出无错误

## 进度记录（2026-12-02）

- **列表索引**：新增 `000003_posts_created_at_id`，迁移测试覆盖 up → down 1 → up，断言 `pg_indexes` 中索引存在/消失/恢复；`docs/database.md` 同步索引清单，后续迁移版本顺延到 `000004`–`000007`。
- **启动校验**：`Config` 增加 `Env`、`CONFIG_DIR`；校验环境名、端口 1–65535、DB URL 去空白非空、prod 拒绝开发默认 JWT。`config/config_test.go` 覆盖 11 个正反用例。
- **运行模式**：`router.WithEnv` 在 `gin.New()` 前设置 release/debug，`main` 传 `cfg.Env`；prod 启动日志 `[GIN-debug]` 由 13 行降为 0 行。
- **可信代理**：`SetTrustedProxies(nil)`，5 个 router 用例覆盖正常 RemoteAddr、伪造单级/多级 `X-Forwarded-For`、`X-Real-IP` 与 IPv6。
- **投影与依赖**：确认 `Preload("User")` 均使用 `selectUserPublic`；`go mod tidy -diff` 无输出。
- **已验证**：`go test -race -count=1 ./config ./router ./migrations`；`TEST_DATABASE_URL=... go test -race -count=1 ./service ./handlers` 全绿。
- **待办**：1.5、4.5 文档；5.1–5.2 Makefile 守卫；6.1、6.3；7.1–7.5 收尾验证。

## 7.3 / 7.4 自查记录（2026-12-02）

对照 [docs/adversarial-checklist.md](../../../docs/adversarial-checklist.md) 逐类结论：

| 类别 | 结论 | 依据 |
|---|---|---|
| 并发 | 已覆盖 | `TestUpdatePostConcurrent` 50 轮，`-race` 通过 |
| 数据量 | 部分覆盖 | 补了列表排序索引；分页/大表检索在 roadmap 迭代 3，不在本变更 |
| 生命周期 | 不适用 | 优雅关闭与 HTTP 超时在 `add-comments-and-production-baseline` 8.1/8.2 |
| 权限 | 已覆盖 | `UserPublic` + repository 列投影；作者校验测试保持通过 |
| 坏输入 | 已覆盖 | config 11 个正反用例；post 400 统一为固定中文 |
| 依赖故障 | 已覆盖 | repository 错误翻译、鉴权 DB 故障 503、启动配置快速失败 |
| 观测 | 已覆盖 | prod `[GIN-debug]` 0 行；访问日志带 `request_id`；`ClientIP` 不可伪造 |
| 验收 | 已覆盖 | 7.1 全量回归、7.2 probe、7.5 spec 校验均通过 |

7.2 复跑结果：

- `go test -race -count=1 -run '^TestUpdatePostConcurrent$' ./service` → PASS；
- `go test -race -count=1 -run '^TestRouterClientIPIgnoresForwardedHeaders$' ./router` → ok；
- `SELECT indexname ...` → `idx_posts_created_at_id`；
- `CONFIG_ENV=prod` 启动并请求 `GET /api/v1/posts` → 200，`GIN-debug` 0 行；
- 全量 `go test -race -count=1 -v ./...` → `SKIP=0 FAIL=0`。

7.4 交叉检查：

- 审计项全部有落点：丢更新 3.1/3.2；Preload 3.3–3.5；索引 2.x；gin/代理 4.3/4.4；`make test` 5.x；启动校验 4.1/4.2；P3 6.1；`.env` 6.3；`go mod tidy` 6.2；文档 1.5/4.5；反面清单 1.1–1.4。
- 已登记项不重复排期：healthz 在 `add-comments-and-production-baseline` 5.1/5.2；优雅关闭 8.1；handler 500/旧 token 7.4；CI 在 roadmap 迭代 6；连接池与分页在 roadmap 迭代 7/3。

## Workflow follow-up

- 全部任务完成、评审通过后执行 `openspec archive fix-audit-findings --yes`，把 `posts` 增量与 `runtime-hardening` 并入 `openspec/specs/`。
- 归档后运行 `openspec validate --specs` 确认结果。
