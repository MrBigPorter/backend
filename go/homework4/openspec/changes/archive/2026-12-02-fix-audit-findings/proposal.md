# Proposal

## Why

2026-12-01 的 hw4 自查发现一个已复现的并发数据正确性缺陷：`PostService.Update` 用 `Save()` 全列写，50 轮并发里 title 被覆盖 27 次、content 被覆盖 22 次；同时还有 Preload 读回密码哈希、列表排序缺索引、gin debug、信任所有代理、`make test` 静默跳过数据库用例、启动校验不足等未登记问题。这些问题目前只存在于 `/tmp` 的审计报告和口头讨论里，仓库没有一份可执行的修复清单。

另一个缺口是流程：每个新功能只验证「正常路径」，没有固定反问「并发 100 个、数据 10 万条、进程被 kill 会怎样」。本次把缺陷写成 OpenSpec 变更，并把反面清单固化成项目规则。

## What Changes

- **文章并发更新**：`PostService.Update` 不再 `Save()` 全列写，改为 `Updates(map[string]any{...})` 只写请求提供的字段；保留 400 → 404 → 403 判断顺序，更新后重新 `Preload("User")` 返回。
- **关联用户最小投影**：文章与评论的 `Preload("User")` 只选 `id`、`username`，不再把 `users.password` 哈希读进内存；响应字段不变。
- **列表排序索引**：新增迁移 `000003_posts_created_at_id`，为 `posts (created_at DESC, id DESC)` 建索引；down 可回滚。
- **运行模式与代理信任**：新增配置项 `env`；prod 启动前 `gin.SetMode(gin.ReleaseMode)`；`router.New` 默认 `SetTrustedProxies(nil)`，不再信任任意 `X-Forwarded-For`。
- **测试入口不空转**：`make test` 缺少 `TEST_DATABASE_URL` 时直接失败；保留 `make test-unit` 走不依赖数据库的单元测试。
- **启动校验**：端口必须在 1–65535；prod 拒绝默认 JWT 密钥；数据库 URL 去空白后必须非空。日志级别/格式已在 `main.go` 校验，不重复。
- **P3 清理**：删除死代码 `deletePostRequest`；`ErrForbidden` 文案改为 `forbidden`；`handlers/post.go` 的 400 响应统一固定中文；`go mod tidy` 修正 `golang-migrate` 的 `// indirect`；配置目录支持 `CONFIG_DIR`；`.env` 取消 Git 跟踪并保留 `.env.example`。
- **流程规则**：新增 `docs/adversarial-checklist.md`（并发、数据量、生命周期、权限、坏输入、依赖故障、观测、验收），并在 `docs/testing.md`、`README.md`、`openspec/config.yaml` 挂接，要求每个新功能/变更的 tasks 覆盖适用项。
- **测试补充**：并发更新 50 轮不丢字段；Preload 投影后 `User.Password == ""`；迁移测试断言索引存在且可回滚；端口/密钥启动校验表驱动测试；无 `TEST_DATABASE_URL` 时 `make test` 非零退出。

## Capabilities

### New Capabilities

- `runtime-hardening`: 启动配置校验、gin 运行模式、可信代理边界与测试入口完整性，保证「配置错误快速失败、生产日志不被 debug 污染、客户端 IP 不可伪造、测试不会静默跳过」。

### Modified Capabilities

- `posts`: 文章局部更新从「读整行再写回整行」改为「只写请求提供的字段」，并发更新不同字段时不得互相覆盖；判断顺序与响应契约保持不变。

## Impact

**接口**：文章/评论接口的请求与响应字段不变；并发更新同一文章不同字段不再丢字段。`make test` 的入口行为变化：缺少 `TEST_DATABASE_URL` 时失败。

**代码**：修改 `service/post.go`、`service/comment.go`、`config/config.go`、`router/router.go`、`main.go`、`Makefile`、`handlers/post.go`、`handlers/post_dto.go`、`service/errors.go`、`go.mod`；新增 `migrations/000003_posts_created_at_id.{up,down}.sql`、`docs/adversarial-checklist.md`、config/迁移/并发相关测试；`.env` 取消跟踪（本地文件保留）。

**数据库**：新增一个复合索引，不改变表结构与数据；已有小表直接创建，迭代 3 再评估 `CONCURRENTLY`。

**依赖/仓库**：`go mod tidy` 只修正直接依赖标记，不新增依赖；`.gitignore` 增加 `.env`。

**BREAKING**（开发入口）：`make test` 不再在缺少测试库时显示「全绿」；`.env` 不再随仓库分发，新克隆需复制 `.env.example`。

**Non-Goals**（已登记，不重复排期）：
- 连接池上限与调优：`docs/roadmap.md` 迭代 7。
- 文章分页、列表不返回正文、评论分页：`docs/roadmap.md` 迭代 3。
- `GET /healthz`：`add-comments-and-production-baseline` tasks 5.1/5.2。
- 优雅关闭与 HTTP 超时：同一变更 tasks 8.1。
- CI：`docs/roadmap.md` 迭代 6。
- 评论冒烟与 handler 500/旧 token 用例：同一变更 tasks 7.4/9.1。
- 不修改 hw1–hw3；不把审计报告写入仓库；本规划阶段不改产品代码。
