# Tasks

## 1. UserPublic 类型隔离

- [x] 1.1 在 `models/models.go` 新增 `UserPublic`（`ID`、`Username`，`TableName()` 返回 `users`）；`User.Password`、`User.TokenVersion` 加 `json:"-"`；`Post.User`、`Comment.User` 改为 `UserPublic` 并写显式 `foreignKey`/`references`；验证方式：`go build ./...` 通过，`grep -rn 'User.Password' service handlers` 无命中
- [x] 1.2 新增 `models/models_test.go`：`json.Marshal(models.User{Password:"x", TokenVersion:1})` 的结果不含 `Password`、`password`、`TokenVersion`、`token_version`；`UserPublic{}.TableName() == "users"`；序列化 `Post`/`Comment` 的作者只出现 `id`、`username`；验证方式：`go test -race -count=1 ./models` 通过
- [x] 1.3 新增 `service/preload.go` 的 `preloadPublicUser`（`Select("id", "username")`），替换文章 5 处与评论 2 处 `Preload("User")`；第 2 阶段把 helper 移入 `repository/` 并删除该文件；验证方式：新增 SQL 日志测试断言用户查询含 `username`、不含 `password`、不是 `SELECT *`
- [x] 1.4 回归文章与评论现有行为：`Preload("User")` 在关联类型改成 `UserPublic` 后仍能取到 `Username`；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./service ./handlers` 全绿

## 2. Repository 层

- [x] 2.1 新增 `repository/errors.go` 与 `repository/user.go`：`ErrNotFound`；`UserRepository` 的 `FindByAccount`（唯一读密码，返回完整行，登录 DTO 还需要 `email`/`created_at`）、`FindByUsernameOrEmail`（只选 `id`、`username`、`email`）、`Create`、`IncrementTokenVersion`（`UPDATE ... RETURNING`），全部带 `ctx`；唯一冲突与外键错误保持原样上抛；验证方式：repository 测试覆盖命中/未命中/唯一冲突，以及 `IncrementTokenVersion` 的 `RowsAffected` 0/1，`TEST_DATABASE_URL=... go test -race -count=1 ./repository` 通过
- [x] 2.2 新增 `repository/post.go`：`PostRepository` 的创建、普通查询、带作者查询、列表、存在性、局部更新、删除；作者 Preload 统一 `selectUserPublic`（只选 `id`、`username`）；查询方法先构造 `models.Post{ID: id}` 再 `First`，保持现有测试回调依赖 `Dest.ID` 的行为；验证方式：repository 集成测试覆盖 CRUD 与 `ErrNotFound`
- [x] 2.3 新增 `repository/comment.go`：`CommentRepository` 的创建、普通查询、带作者查询、按文章列表、删除；复用 `selectUserPublic`；验证方式：repository 集成测试覆盖创建、列表、软删除与 `ErrNotFound`
- [x] 2.4 新增 SQL 列测试：用 `db.New` + `WithSlogLogger` + `bytes.Buffer` 捕获查询，断言用户查询只出现 `id`、`username`，不出现 `password`、`email`；repository 测试使用独立 schema（如 `repository_test`），避免与 service/handlers 并行跑时互相 TRUNCATE；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 -run TestUserQueryColumns ./repository` 通过
- [x] 2.5 新增 context 取消测试：传入已取消 context 调用 repository 查询，断言返回 `context.Canceled` 且无业务数据；验证方式：`go test -race -count=1 -run TestContextCanceled ./repository` 通过

## 3. Service 与 Handler 迁移

- [x] 3.1 `AuthService` 改为注入 `repository.UserRepository`，所有方法加 `ctx`；登录走 `FindByAccount`，注册查重走 `FindByUsernameOrEmail`，token_version 走 repository；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 -run TestAuth ./service` 全绿
- [x] 3.2 `PostService` 改为注入 `repository.PostRepository`，所有方法加 `ctx`；保留 400 → 404 → 403 顺序、`Update` 的 `RowsAffected == 0` 语义和重新查询；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 -run TestPost ./service` 全绿，含 `TestUpdatePostConcurrent` 50 轮
- [x] 3.3 `CommentService` 改为注入 `repository.CommentRepository` 与 `repository.PostRepository`，所有方法加 `ctx`；文章存在性判断和评论错误映射保持不变；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 -run TestComment ./service` 全绿
- [x] 3.4 handler 的所有 service 调用传 `c.Request.Context()`；DTO、状态码、错误映射不变；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./handlers` 全绿，现有「响应无 password」断言仍通过

## 4. 装配、测试迁移与回归

- [x] 4.1 `main.go` 先构造三个 repository，再注入 service；`handlers/auth_test.go` 的装配同步修改；验证方式：`go build ./...` 通过，应用可启动到连接数据库阶段
- [x] 4.2 迁移 service 测试 helper：返回嵌入 service 的 fixture（`*AuthService` + `db *gorm.DB`），保留 `svc.db`、`mustCreateUser` 等现有调用点；所有 service 调用补 `context.Background()`（并发测试用提前捕获的 `t.Context()`）；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./service` 全绿，回调、关闭连接池等故障测试仍生效
- [x] 4.3 全量回归：`TEST_DATABASE_URL=... go test -race -count=1 ./...`；验证方式：0 FAIL、0 SKIP、无 DATA RACE
- [x] 4.4 静态检查与边界：`grep -rn 'Preload("User")' --include='*.go' .` 只命中 `repository/`；service 生产代码不再出现 `gorm.DB`；`go vet ./...`、`gofmt -l .`、`go mod tidy -diff` 干净
- [x] 4.5 对照 `docs/adversarial-checklist.md` 自查：并发（保留 50 轮更新测试）、数据量（本次不涉及，列表仍全量，已登记迭代 3）、生命周期（ctx 取消测试）、权限（A 改 B 文章仍 403、登录仍需密码）、坏输入（现有校验测试）、依赖故障（repository 错误原样上抛）、观测（日志/响应无密码）；验证方式：逐项在 tasks 或测试中找到对应项，不适用项写明原因

### 4.5 自查记录

| 反查项 | 对应证据 | 结论 |
|---|---|---|
| 并发 | `TestUpdatePostConcurrent`（50 轮）、`TestUserRepositoryIncrementTokenVersionConcurrent`、`TestCommentRepositoryConcurrentDelete`、`TestRegisterConcurrent` | 通过 |
| 数据量 | 本次不改列表与分页；`List`/`ListApprovedByPost` 仍全量，已登记迭代 3 | 不适用，原因如上 |
| 生命周期 | `TestPostRepositoryContextCanceled`、`TestCommentRepositoryContextCanceled`、`TestUserRepositoryFindByAccount` 的取消子用例；本次不新增后台任务与进程生命周期改动 | 通过 / 部分不适用 |
| 权限 | `TestUpdatePostForbidden`、`TestDeletePost`、`TestDeleteComment`、handler 层越权与 403/404 顺序测试；登录仍必须比对 bcrypt | 通过 |
| 坏输入 | `TestCreatePostInvalid`、`TestCreateCommentInvalidContent`、`TestRegisterInvalidInput`、repository SQL 注入用例；校验失败不写库 | 通过 |
| 依赖故障 | `TestPostDatabaseError`、`TestLoginDatabaseError`、各 repository 的 `DatabaseUnavailable` 用例；唯一冲突 23505 原样上抛，外键竞态映射 404 | 通过 |
| 观测 | handler「响应无 password」断言、`TestUserJSONOmitsSensitiveFields`、`TestUserQueryOnlySelectsPublicColumns`；密码不进入展示查询与响应 | 通过 |

## 5. 文档与收尾

- [x] 5.1 在 `fix-audit-findings/tasks.md` 的 3.3/3.4 注明「由 harden-user-data-access 覆盖」，避免重复执行；验证方式：两项仍为未勾选但带覆盖说明，或改为指向本 change
- [x] 5.2 更新 `docs/architecture.md` 的请求链路/分层说明，加入 repository 与 `UserPublic`；更新 `docs/testing.md` 的 repository 测试说明；验证方式：文档中的分层图与代码目录一致
- [x] 5.3 `openspec validate harden-user-data-access --strict` 与 `openspec validate --specs` 通过；验证方式：命令输出无错误

## Workflow follow-up

- 全部任务完成、评审通过后执行 `openspec archive harden-user-data-access --yes`。
- 归档后运行 `openspec validate --specs` 确认结果。
