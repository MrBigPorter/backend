# Design

## Context

见 [proposal.md](proposal.md) 的 Why。当前约束：

- handler 已全部转 DTO，响应层没有密码泄露；问题在查询层。
- 唯一必须读密码的是登录 `service/auth.go:92`；`middleware/auth.go:38` 已经只查 `token_version`。
- service 直接持有 `*gorm.DB`，没有 repository；service 测试大量直接使用 `svc.db`（约 40 处）。
- 10 个 HTTP 接口、10 个 service 方法，接口面不大，适合一次性贯通 context。

## Goals / Non-Goals

**Goals:**

- 展示查询在类型上就拿不到密码，而不是靠每处记得写 `Select`。
- 用户数据访问收口到 repository，service 不再拼 SQL。
- 请求取消/超时能传到数据库。
- 三层测试能发现回归：序列化、SQL 列、HTTP 响应。

**Non-Goals:**

- 不改 API 契约；不引入分页、连接池、优雅关闭、事务抽象。
- 不改 middleware 的鉴权查询。
- 不做数据库列级权限或独立只读账号。

## Decisions

### 1. `UserPublic` 类型隔离，而不是只在每处加 `Select`

新增：

```go
type UserPublic struct {
    ID       uint   `gorm:"primaryKey" json:"id"`
    Username string `gorm:"size:50" json:"username"`
}

func (UserPublic) TableName() string { return "users" }
```

`Post.User`、`Comment.User` 改为 `UserPublic`，并显式写 `gorm:"foreignKey:UserID;references:ID"`。这样任何展示代码写 `post.User.Password` 都会编译失败；登录仍使用完整 `models.User`。

**注意：** GORM 的 `Preload` 默认生成 `SELECT * FROM "users"`，`UserPublic` 只保证密码不映射进 Go 结构体，不保证不传输。第 1 阶段仍需加 `preloadPublicUser`（`Select("id", "username")`）替换 7 处 Preload，第 2 阶段移入 repository。

**为什么不只用 `Preload("User", Select(...))`：** 那仍然依赖每个调用点记得写。类型隔离是编译期保证，`Select` 是运行期约定；两者叠加：类型保证 + repository 统一投影。

**为什么不拆 DTO 到 service：** handler 已经有 DTO，再在 service 造一层重复的 `PostDetail` 收益低；本次先把密码挡在模型关联层。

### 2. repository 层收口 SQL

新增 `repository` 包，按资源拆：

- `UserRepository`：`FindByAccount`（唯一读密码，返回完整行；登录 DTO 还需要 `email`、`created_at`）、`FindByUsernameOrEmail`（只选公开/查重所需列）、`Create`、`IncrementTokenVersion`（`UPDATE ... RETURNING`）。
- `PostRepository`：创建、查询、列表、存在性、局部更新、删除。
- `CommentRepository`：创建、查询、列表、删除。

实现内部统一使用：

```go
func selectUserPublic(db *gorm.DB) *gorm.DB {
    return db.Select("id", "username")
}
```

作者 Preload 写成 `Preload("User", selectUserPublic)`。

**错误约定：** repository 把 `gorm.ErrRecordNotFound` 转成 `repository.ErrNotFound`，service 再映射成现有哨兵错误；唯一键/外键错误（23505/23503）保持原样上抛，让现有 `mapUniqueViolation`、`mapCommentCreateError` 继续工作。这样 service 的 400/403/404 判断顺序不变。

**查询细节：** 单篇查询先构造 `models.Post{ID: id}` / `models.Comment{ID: id}` 再 `First`，保持现有测试回调依赖 `Dest.ID` 的行为；`IncrementTokenVersion` 用 `Raw(...).Scan` 时，`RowsAffected` 的 0/1 语义由 repository 测试固定。

**为什么保留接口：** 后续可以替换实现或做 fake；本次不引入 mock 框架，测试仍连真实测试库。

### 3. context 一次贯通

handler → service → repository 全部加 `ctx context.Context` 首参，repository 用 `db.WithContext(ctx)`。handler 传 `c.Request.Context()`。

**为什么不放下一轮：** 只有 10 个接口，现在改签名是一次性成本；repository 建好后再加 ctx 会把同样的调用点改两遍。

### 4. 分两步实施

1. `UserPublic` + `json:"-"`：先拿到编译期保证，改动小，可立即跑测试。
2. repository + ctx：再收口 SQL 和调用链。

每步结束都要求 `go build ./...` 和全量测试通过，避免一次性大 diff 难以定位。

### 5. 测试三层防线

- **models**：`json.Marshal(models.User{Password:"x"})` 不含 password。
- **repository**：捕获 GORM SQL，断言用户查询只出现 `id`、`username`，不出现 `password`、`email`。
- **handler**：沿用现有响应断言，确认 JSON 无 password。

另外用 `grep -rn 'Preload("User")'` 检查：只允许命中 `repository/`。

**测试环境：** service 测试 helper 返回嵌入 service 的 fixture（`*PostService` + `db *gorm.DB`），保留 `svc.db`、`mustCreateUser` 等现有调用点，避免机械改约 40 处；repository 测试使用独立 schema（如 `repository_test`），因为 `go test ./...` 会并行跑不同包，共用一个 schema 会互相 TRUNCATE。

## Risks / Trade-offs

- **GORM 关联类型改变可能影响 Preload** → 显式 `foreignKey`/`references`，第一步完成后立即跑 service/handlers 测试。
- **`UserPublic.TableName()` 固定 `users`** → 项目不用 AutoMigrate，迁移仍由 SQL 管理，不会新建表；单测固定 `TableName()`，避免 Preload 查询 `user_publics`。
- **Preload 忘记投影** → `UserPublic` 不代表 SQL 不选密码；第 1 阶段就加 `Select("id", "username")`，SQL 日志测试覆盖。
- **测试回调依赖 `Dest.ID`** → repository 单篇查询预置主键，保留 `TestCreatePostRequeryError`、`TestDeletePostConcurrentDelete` 的行为。
- **测试 helper 改动面大** → 用 fixture 嵌入 service，保留 `svc.db` 与 helper 调用点；逐文件改完即跑该包测试。
- **repository 测试与 service/handlers 并行** → 使用独立 schema，避免互相 TRUNCATE。
- **repository 接口显得重** → 只保留 service 实际需要的方法，不设计通用查询。
- **ctx 改动所有签名** → 按 10 个接口逐一改，保持错误映射和状态码不变。

## Migration Plan

无数据库迁移。代码按两步合并；每步可独立回滚：

1. 回滚 `UserPublic`：恢复 `Post.User`/`Comment.User` 为 `models.User`。
2. 回滚 repository：恢复 service 构造函数接收 `*gorm.DB`，删除 `repository/`。

## Open Questions

无。context 与两步顺序已在讨论中确定。
