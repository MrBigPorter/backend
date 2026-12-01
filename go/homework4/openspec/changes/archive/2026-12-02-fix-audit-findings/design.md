# Design

## Context

见 `proposal.md` 的 Why。当前实现的关键事实：

- `service/post.go:101-120` 先 `Preload("User").First` 读整行，修改字段后 `Omit("User").Save(&post)` 写回整行；审计 probe 50 轮里 title 被覆盖 27 次、content 被覆盖 22 次。
- `service/post.go:42,55,67,101` 与 `service/comment.go:53,89` 的 `Preload("User")` 默认 `SELECT *`，会把 `users.password` 哈希读进内存；响应 DTO 只映射 `id/username`，未出网。
- `migrations/000001_baseline.up.sql:27` 只有 `idx_posts_user_id`；列表按 `created_at DESC, id DESC` 排序没有支撑索引。
- `router/router.go:62` 只 `gin.New()`，没有设置 gin 模式与可信代理；`main.go:87` 直接 `r.Run`。
- `config/config.go:55` 只校验 JWT 密钥非空；`Makefile:18-19` 的 `test` 不注入 `TEST_DATABASE_URL`，无 env 时 77 个数据库用例被跳过但仍显示 `ok`。
- `.env` 被 Git 跟踪，`.env.example` 已存在；`.gitignore` 未忽略 `.env`。
- 已登记技术债：连接池（roadmap 迭代 7）、分页与列表正文（迭代 3）、healthz/优雅关闭/超时（`add-comments-and-production-baseline` tasks 5.x/8.1）、CI（迭代 6）。本变更不重复排期。

规划边界：本阶段只写 OpenSpec 与项目文档，产品代码由后续 apply 阶段按 `tasks.md` 执行。

## Goals / Non-Goals

**Goals:**

- 并发更新不同字段不再互相覆盖，且保留 400 → 404 → 403 的现有错误顺序与响应契约。
- 关联用户读取只取公开字段，响应不变。
- 列表排序有复合索引支撑，迁移可回滚。
- 生产模式不输出 debug 路由表；默认不信任代理头；配置错误在监听前失败。
- 默认测试入口不再把「数据库用例被跳过」报告为成功。
- 清理 P3 卫生问题，并把对抗性反查固化成项目规则。

**Non-Goals:**

- 连接池、分页、healthz、优雅关闭、HTTP 超时、CI：维持原登记，不在本变更实现。
- 乐观锁 / `version` 列：本轮不引入；同一字段并发仍按最后写入生效。
- 把 `Preload` 投影、索引、P3 卫生写成 spec 需求：这些不改变外部可见契约，放在 design/tasks，避免规格膨胀。
- 修改 hw1–hw3；把审计报告写入仓库。

## Decisions

### 1. 并发更新：只写变化列的 `Updates(map)`

**选择**：保留「先读文章做 404/403 判断」，然后构造只含本次提供字段的 `map[string]any`，用 `Model(&models.Post{}).Where("id = ? AND user_id = ?", postID, userID).Updates(updates)` 落库；`RowsAffected == 0` 按 `ErrPostNotFound` 处理（检查后被并发删除）；最后重新 `Preload("User")` 查询并返回。

**为什么不用 `Save`**：`Save` 把整行所有列写回，第二个请求持有的旧 title/content 会覆盖第一个请求刚写的新值。`Updates(map)` 的 SQL 只包含 map 中的列，两个请求分别只写 title 和 content 时不会互相覆盖。

**为什么不用「事务 + `SELECT ... FOR UPDATE`」**：行锁能串行化，但先读后写的整行覆盖问题仍在；若改为锁内重读再局部赋值，逻辑更重、锁持有更久。当前需求只要求不同字段不互相覆盖，`Updates(map)` 是最小改动。

**为什么不上乐观锁**：需要加 `version` 列、迁移、重试与 409 契约，超出本次修 bug 范围；同字段并发仍按最后写入生效，这是可接受的语义。

**边界**：不把作者条件直接当作唯一 `WHERE` 而跳过预查，否则无法区分 404 与 403；预查后仍带 `user_id` 条件作为纵深防御。

### 2. 关联用户最小投影

**选择**：抽一个 `Preload("User", func(db *gorm.DB) *gorm.DB { return db.Select("id", "username") })` 的共享写法，替换文章与评论的 6 处 `Preload("User")`。`id` 必须保留，GORM 靠它把预加载结果关联回主模型。

**替代方案**：单独查用户 DTO 再手工拼装，查询次数与代码都更多；`Joins` 改写查询会改变现有 GORM 行为。投影最小字段即可满足响应契约。

**验证**：service 测试在 List/Get/Update/Create 与评论 Create/ListByPost 后断言 `User.Password == ""`、`User.Email == ""`，并断言响应中的 `username` 仍正确。若将来 DTO 需要更多用户字段，测试会先失败，提醒同步投影。

### 3. 列表排序索引迁移

**选择**：新增 `migrations/000003_posts_created_at_id.up.sql`：

```sql
CREATE INDEX IF NOT EXISTS idx_posts_created_at_id
  ON posts (created_at DESC, id DESC);
```

down 删除同名索引。不修改 `000001_baseline`，因为它在开发库和测试库已经执行过，改历史迁移不会重跑。

**为什么不 `CONCURRENTLY`**：当前数据量小，普通 `CREATE INDEX` 可以接受；`CONCURRENTLY` 不能在事务里执行，需要单独迁移与更多运维步骤，留到迭代 3 与分页一起评估。

**验证**：迁移测试在 up 后查 `pg_indexes` 断言索引存在，down 1 后断言消失；`down → up` 往返通过。

### 4. 环境配置与 gin 模式

**选择**：`Config` 增加 `Env`（`mapstructure:"env"`），默认 `dev`，允许 `dev/test/prod`；`router.New` 增加 `WithEnv(env)` 选项，在 `gin.New()` 之前对 prod 调 `gin.SetMode(gin.ReleaseMode)`，其余保持 debug。

**为什么放在 router**：`gin.SetMode` 是全局状态，engine 由 router 创建；如果只在 `main` 设置，其他入口（测试、未来的 cmd）容易漏掉。选项默认 dev，测试行为不变。

**替代方案**：在 `main` 直接设置，代码更少但与 engine 创建分离；或每个环境一个 `GIN_MODE` 环境变量，增加一套与 `CONFIG_ENV` 并行的配置源，容易冲突。

### 5. 可信代理默认关闭

**选择**：`gin.New()` 后立即 `r.SetTrustedProxies(nil)`，表示不信任任何代理；`ClientIP()` 回退到 `RemoteAddr`。未来接入反向代理时再通过配置传入可信 CIDR。

**原因**：gin 默认信任所有代理，任何客户端都能用 `X-Forwarded-For` 伪造访问日志与限流键。当前部署没有可信代理，关闭是安全默认。`nil` 是合法输入，调用失败只可能是 gin 内部异常；测试用带 `X-Forwarded-For` 的请求断言 `ClientIP()` 仍为连接地址。

### 6. 启动校验

**选择**：在 `config.Load` 内校验：

- `port` 在 1–65535；
- `database_url` 去空白后非空；
- `env` 只能是 `dev/test/prod`；
- `env=prod` 时 `jwt_secret` 不得等于默认值 `dev-secret-change-me-at-least-32-bytes`。

错误从 `Load` 返回，`main` 在连库、监听前退出。日志级别/格式已在 `main.go` 用 `logger.ParseLevel/ParseFormat` 校验，不重复。

**替代方案**：在 `main` 逐项检查，会让 `config` 的测试入口不完整；在 `db.New` 检查数据库 URL 太晚，已经创建连接池。

### 7. 默认测试入口不空转

**选择**：

```make
test:
	@test -n "$$TEST_DATABASE_URL" || { echo "TEST_DATABASE_URL 未设置：数据库集成测试会被跳过" >&2; exit 1; }
	go test -race -count=1 ./...

test-unit:
	go test -race -count=1 ./config ./pkg/...
```

`test-unit` 只跑不依赖数据库的包；需要数据库的 service/handlers/middleware/migrations 只能走 `test`。

**替代方案**：写一个 Go 包装命令，跨平台更稳但多一个入口；Makefile 的 shell 守卫足够，且与现有 `make` 用法一致。`-count=1` 避免缓存把「上次跑过」当成这次通过。

### 8. P3 卫生清理

- 删除 `handlers/post_dto.go` 的 `deletePostRequest`（全仓无引用）。
- `service/errors.go` 的 `ErrForbidden` 文案改为 `forbidden`；只改文案，哨兵身份不变。
- `handlers/post.go:52,130` 的 `response.BadRequest(c, err.Error())` 改为固定中文 `"参数不合法"`，与同文件其他 400 一致；详细校验原因只进日志（或后续统一错误结构，不在本轮）。
- `go mod tidy` 修正 `golang-migrate` 的 `// indirect`。
- `config.Load` 的配置目录改为 `CONFIG_DIR`（默认 `config`），从其他工作目录启动也能找到配置。
- `.env` 执行 `git rm --cached .env`（本地文件保留），`.gitignore` 增加 `.env`；`.env.example` 已有，补充「新克隆先复制」的说明到 README/`docs/environment.md`。

### 9. 对抗性清单与流程接线

新增 `docs/adversarial-checklist.md`，开头「三问」：并发 100 个会怎样、数据 10 万条会怎样、进程被 kill 会怎样；正文按并发、数据量、生命周期、权限、坏输入、依赖故障、观测、验收八类，每类给「问题 / 怎么测 / 验收」。

接线：

- `docs/testing.md` §5.6 增加第 0 步：新功能先过清单，tasks 写明适用项与不适用原因。
- `README.md` 文档表增加链接。
- `openspec/config.yaml` 的 `rules.tasks` 增加一条强制规则。
- 自审 skill 的 `references/checklists.md` 增加 `## H. 新功能反查`，`SKILL.md` 的需求对照步骤引用 H 节。

### 10. 实施顺序

1. 文档与规格（本变更）。
2. 迁移 `000003` + 迁移测试。
3. service 并发更新 + Preload 投影 + 对应测试。
4. 配置、router、main 的运行加固 + 测试。
5. Makefile 测试守卫。
6. P3 卫生与 `.env` 取消跟踪。
7. 全量回归与文档同步。

## Risks / Trade-offs

- [同一字段并发仍是最后写入] → 这是本轮接受的语义；不同字段不再丢。需要强一致时再上乐观锁/行锁，登记为后续项。
- [`Updates(map)` 的 `RowsAffected == 0`] → 预查后被并发删除时映射为 404；测试覆盖该竞态。
- [Preload 投影字段不足] → 测试断言 `username` 正确；未来 DTO 扩字段时测试会失败。
- [索引锁表] → 当前小表直接建；数据量大时改用 `CONCURRENTLY` 单独迁移（迭代 3）。
- [`make test` 变为需要测试库] → 属开发入口破坏性变化；README/runbook 写明 `make test-unit` 的用途。
- [`.env` 取消跟踪] → 已有克隆本地文件保留；新克隆复制 `.env.example`，文档同步。
- [gin 模式是全局状态] → 测试默认 dev，prod 只在启动时设置一次；并行测试不切换模式。
- [固定 400 文案丢失细节] → 与现有接口一致；需要定位时看日志，后续统一错误结构再恢复字段级提示。

## Migration Plan

1. 备份数据库；在测试库执行 `migrate up`，确认版本到 3、`idx_posts_created_at_id` 存在，再执行 `down 1 → up` 往返。
2. 开发库执行 `make migrate-up`；索引对旧版本应用无影响，可先迁移再发布。
3. 发布新应用版本；验证并发更新、生产模式日志、`X-Forwarded-For` 行为与启动校验。
4. 回滚：应用回旧镜像即可；索引可保留（不影响旧代码），确需回滚 schema 时在低峰执行 `down 1`。
5. `.env` 取消跟踪与文档更新随代码一起提交；提醒新克隆复制 `.env.example`。
