# Design

## Context

迭代 0 的注册、登录、JWT 与 `middleware.RequireAuth` 已完成；`models.Post` 已存在（`id/title/content/user_id/created_at/updated_at`，`user_id` 有索引），`pkg/response` 已提供 `Ok/Created/BadRequest/Forbidden/NotFound/Internal`。规划时 `router.New(h Handlers)` 只挂公开路由，鉴权中间件尚未挂到任何业务路由；本次变更负责接入。

本设计只确定契约与实现方式，代码按 `tasks.md` 分阶段实现；生产代码与测试由用户编写，助手负责文档、用例清单与 review。

## Goals / Non-Goals

**Goals:**

- 用一套稳定的 service / handler / DTO 契约覆盖 5 个文章接口
- 作者校验、404/403 优先级、局部更新语义在实现前定死
- 鉴权中间件第一次挂到真实路由，同时不破坏公开读接口
- 每个 spec 场景都能在测试矩阵中找到落点

**Non-Goals:**

- 抽象 repository 层：GORM 即数据访问层，迭代 0 不额外包装
- 列表摘要 DTO、分页、搜索、草稿、软删除、浏览量
- 修改 `models.Post` 或新增迁移
- 在文档阶段写任何生产代码或测试

## Decisions

### 1. 文件与职责边界

| 文件 | 职责 |
|---|---|
| `service/post.go` | 文章业务：校验、查存在、判作者、读写库 |
| `service/errors.go` | 新增 `ErrPostNotFound`、`ErrForbidden` |
| `handlers/post.go` | 绑定、解析 id、调 service、映射错误 |
| `handlers/post_dto.go` | 请求/响应 DTO 与转换函数 |
| `router/router.go` | 公开/受保护路由组、挂 `RequireAuth` |
| `main.go` | 构造 `PostService`、`PostHandler`，传 db 与密钥给 router |

handler 不判断作者，也不查库；作者校验属于业务规则，放在 service。这样 handler 测试只关心状态码映射，service 测试覆盖权限逻辑。

### 2. Service 契约

```go
type PostService struct {
    db *gorm.DB
}

func NewPostService(db *gorm.DB) *PostService

func (s *PostService) Create(userID uint, title, content string) (*models.Post, error)
func (s *PostService) List() ([]models.Post, error)
func (s *PostService) Get(id uint) (*models.Post, error)
func (s *PostService) Update(userID, id uint, title, content *string) (*models.Post, error)
func (s *PostService) Delete(userID, id uint) error
```

- `Update` 用 `*string` 表示“字段是否提供”，`nil` 表示不改；两个都 `nil` 返回 `ErrInvalidInput`
- 返回 `*models.Post` 时已带 `User`（`Preload`），handler 直接取 `post.User.Username`
- 哨兵错误：`ErrPostNotFound`、`ErrForbidden`、`ErrInvalidInput`（复用）
- 数据库错误原样上抛，只有 `gorm.ErrRecordNotFound` 映射成 `ErrPostNotFound`

判断顺序固定为：**校验入参 → 查文章 → 判作者 → 写库**。文章不存在先返回 404，避免非作者通过 403/404 差异探测文章是否存在；这条顺序同时决定了 spec 中“更新不存在的文章优先 404”的场景。

### 3. 校验规则

| 字段 | 规则 |
|---|---|
| `title` | `strings.TrimSpace` 后按 rune 计 1–200；存 trim 后的值 |
| `content` | `strings.TrimSpace` 后非空；存原值，不 trim |
| `:id` | `strconv.ParseUint(..., 10, 64)`，错误或 0 → 400，不查库 |

标题按 rune 而不是 `len()`，否则 67 个中文就会超过 200 字节被误拒。内容只对“空白检测”做 trim，落库保留用户原文（包括换行和首尾空格）。

### 4. 查询与写入

- 列表：`s.db.Preload("User").Order("created_at DESC, id DESC").Find(&posts)`；`posts` 先初始化为 `make([]models.Post, 0)`，保证空结果 JSON 是 `[]`
- 详情：`Preload("User").First(&post, id)`，`ErrRecordNotFound` → `ErrPostNotFound`
- 创建：先写 `Post{UserID, Title, Content}`，再按新 ID `Preload("User").First` 取回作者信息，保证 201 响应带 `username`
- 更新：查文章（含作者）→ 判作者 → 只覆盖提供的字段 → `Save`
- 删除：查文章 → 判作者 → `Where("id = ? AND user_id = ?", id, userID).Delete(...)`；`RowsAffected == 0` 说明校验后文章被并发删除，返回 `ErrPostNotFound`

删除用条件 `WHERE` 而不是仅按 id，是为了即使作者校验和删除之间发生竞态，也不会删到别人的文章。

### 5. Handler 与 DTO 契约

```go
type PostHandler struct {
    post *service.PostService
}

func NewPostHandler(post *service.PostService) *PostHandler

// public: GET /posts、GET /posts/:id
// protected: POST /posts、PUT /posts/:id、DELETE /posts/:id
func (h *PostHandler) PostRoutes(public, protected *gin.RouterGroup)
```

```go
type createPostRequest struct {
    Title   string `json:"title" binding:"required"`
    Content string `json:"content" binding:"required"`
}

type updatePostRequest struct {
    Title   *string `json:"title"`
    Content *string `json:"content"`
}

type postResponse struct {
    ID        uint      `json:"id"`
    Title     string    `json:"title"`
    Content   string    `json:"content"`
    UserID    uint      `json:"user_id"`
    Username  string    `json:"username"`
    CreatedAt time.Time `json:"created_at"`
    UpdatedAt time.Time `json:"updated_at"`
}

func toPostResponse(p *models.Post) postResponse
```

- 创建成功用 `response.Created`，列表/详情/更新用 `response.Ok`，删除用 `response.Ok(c, nil)`
- 请求体里的 `user_id` 不会进入 DTO，Gin 默认忽略未知字段；作者只取 `c.GetUint("user_id")`
- 两个更新字段都没提供（`{}` 或均为 `null`）→ 400；`title`/`content` 指向空串或空白 → 400

### 6. 路由装配

`router.New` 改为：

```go
func New(h Handlers, db *gorm.DB, jwtSecret string) *gin.Engine
```

`Handlers` 增加 `Post PostRouter`；`PostRouter` 契约为 `PostRoutes(public, protected *gin.RouterGroup)`。装配顺序：

```go
v1 := r.Group("/api/v1")
h.Auth.AuthRoutes(v1)

public := v1.Group("")
protected := v1.Group("", middleware.RequireAuth(db, jwtSecret))
h.Post.PostRoutes(public, protected)
```

备选方案是让 `main` 构造中间件再传给 router，但中间件顺序属于 router 的职责，且 `RequireAuth` 只需要 db 与密钥，传原始依赖更直接。代价是现有 handler 测试要改调用签名；测试本来就有测试库，可直接传。

公开路由不挂中间件，因此携带坏 token 或旧 token 访问 `GET /posts` 仍返回 200——这是有意行为，读接口不依赖登录态。

### 7. 错误映射矩阵

| 情况 | 创建 | 列表 | 详情 | 更新 | 删除 | HTTP / code |
|---|---|---|---|---|---|---|
| 参数绑定失败 | ✓ | — | — | ✓ | — | 400 / 40000 |
| 标题/内容非法 | ✓ | — | — | ✓ | — | 400 / 40000 |
| id 非法 | — | — | ✓ | ✓ | ✓ | 400 / 40000 |
| 未登录 / token 失效 | ✓ | — | — | ✓ | ✓ | 401 / 40100 |
| 鉴权时数据库故障 | ✓ | — | — | ✓ | ✓ | 503 / 50301 |
| 文章不存在 | — | — | ✓ | ✓ | ✓ | 404 / 40400 |
| 非作者 | — | — | — | ✓ | ✓ | 403 / 40300 |
| 数据库错误 | ✓ | ✓ | ✓ | ✓ | ✓ | 500 / 50000 |

401/503 由中间件返回，handler 不重复处理。403/404 文案按 `docs/errors.md`：`无权限`、`资源不存在`。

### 8. 测试矩阵（用户编写，助手 review）

**service 层**

| 测试 | 覆盖 |
|---|---|
| `TestCreatePost` | 成功；标题 trim；内容保留原文；`UserID` 来自入参 |
| `TestCreatePostInvalid` | 空/空白/201 字符标题；空白内容（4 个子用例） |
| `TestListPosts` | 空列表返回非 nil 空切片；多条按时间倒序 |
| `TestGetPost` | 存在；不存在 → `ErrPostNotFound` |
| `TestUpdatePostPartial` | 只改标题；只改内容；两个都传；未提供字段保持不变 |
| `TestUpdatePostInvalid` | 两个都 nil；提供的标题/内容为空 |
| `TestUpdatePostForbidden` | 非作者 → `ErrForbidden`；文章不变 |
| `TestUpdatePostNotFound` | 不存在 → `ErrPostNotFound`，优先于作者判断 |
| `TestDeletePost` | 作者删除；非作者；不存在；重复删除 |
| `TestPostDatabaseError` | 关闭连接池后五个方法都返回错误，不误判为 404 |

**handler 层**

| 测试 | 覆盖 |
|---|---|
| `TestCreatePostHandler` | 201；字段集合；`username`；无内部字段；伪造 `user_id` 被忽略 |
| `TestCreatePostHandlerBadRequest` | 非法 JSON、缺字段、空标题、201 字符标题、空内容 |
| `TestListPostsHandler` | 未登录 200；空列表 `[]`；倒序 |
| `TestGetPostHandler` | 200；404；id 为 0/负数/非数字 → 400 |
| `TestUpdatePostHandler` | 只改标题/只改内容；{} → 400；403；404 |
| `TestDeletePostHandler` | 200；重复删除 404；403 |
| `TestPostHandlerAuth` | 无 token 401；旧 token 401；新 token 放行 |
| `TestPostHandlerInternalError` | 关闭连接池 → 500/50000，不泄露内部细节 |

**冒烟层（第 8 条起）**

- 注册两个用户并登录
- A 创建 → 列表含文章与 `username` → 详情一致
- B 更新/删除 A 的文章 → 403
- A 只改标题，内容不变；A 删除 → 200，详情 404
- 无 token 写 → 401
- A 再次登录后用旧 token 写 → 401，新 token 写 → 201
- 2MB 请求体 → 400

### 9. 反向校验记录

写完 spec/design 后按“接口 × 认证、输入 × 边界、状态 × 并发、错误码闭环、响应契约、文档一致性”六向反推，发现并处理：

| # | 反推发现 | 处理决定 | 落点 |
|---|---|---|---|
| R1 | 404 与 403 谁先判未定义，非作者可借状态码探测文章是否存在 | 先查文章：不存在 404，存在再判作者 403 | spec 更新/删除场景；design §2 |
| R2 | 公开接口带坏 token / 旧 token 的行为未定义 | 公开路由不挂中间件，忽略 `Authorization`，正常返回 200 | spec「公开读取」；design §6 |
| R3 | 请求体伪造 `user_id` 可能造成越权创建 | DTO 不含 `user_id`，作者只取鉴权上下文 | spec「创建」；design §5 |
| R4 | 空列表直接序列化切片可能得到 `null` | 列表初始化 `make([]models.Post, 0)` | spec「空列表」；design §4；测试矩阵 |
| R5 | 标题按 `len()` 计字节会误拒中文 | 按 rune 计 1–200 | spec「标题按字符计数」；design §3 |
| R6 | “内容不 trim”与“空白内容拒绝”冲突 | 用 `TrimSpace` 只做空判断，存储保留原值 | spec「内容保留原文」；design §3 |
| R7 | 局部更新的“没传 / 传 null / 传空串”三态未定义 | `*string` + 至少一个非 nil + 非 nil 值必须非空 | spec「局部更新」；design §2、§5 |
| R8 | 作者校验与删除之间的竞态可能误删 | 条件删除 `WHERE id = ? AND user_id = ?`，`RowsAffected=0` → 404 | design §4 |
| R9 | 创建后直接返回模型拿不到 `username` | 创建成功再按 ID `Preload("User")` 查询一次 | design §4 |
| R10 | id 为 0、负数、非数字、超大值的行为未定义 | `ParseUint` + 拒绝 0，失败即 400，不查库 | spec「id 非法」；design §3 |
| R11 | `errors.md` 把 40300/40400 标为“待文章接口使用” | 改为已使用，补文章错误矩阵 | `docs/errors.md` |
| R12 | “旧 token 401”只在中间件单测里覆盖 | 冒烟第 8 条做真实 HTTP 端到端验证 | `smoke/smoke_test.go`、tasks |
| R13 | 未知 JSON 字段是否拒绝未说明 | Gin 默认忽略，迭代 0 接受，不启用严格模式 | design §5；风险节 |
| R14 | 数据库错误可能被误映射成 404 | 只有 `gorm.ErrRecordNotFound` 映射 404，其他原样上抛 | design §2；service 测试 |
| R15 | 列表全量返回且带 content，文章多时响应过大 | 记录为已知风险，分页留迭代 3 | proposal 风险；design 风险 |

## Risks / Trade-offs

- 列表无分页且每条都带 `content` → 数据量大时响应膨胀；迭代 3 加分页后再考虑摘要 DTO
- 每次列表 `Preload("User")` 多一次查询 → 迭代 0 文章量小，可接受；将来可用 join 或缓存
- 公开接口忽略 `Authorization` → 客户端不能靠“带 token”获得额外可见性；这是当前产品语义
- 局部更新依赖请求体字段是否存在，`null` 与未传等价 → JSON 客户端需避免显式 `null`
- 未知字段被静默忽略 → 拼错字段名不会报错，靠测试和文档约束
- 删除返回 200 而不是 204 → 客户端统一按 `code` 判断，不依赖 HTTP 语义

## Migration Plan

无数据库变更，不需要迁移或回滚脚本。上线顺序：先合文档与任务；再按 tasks 实现 service → handler/DTO → router/中间件 → 测试与冒烟。每阶段独立可回滚。

## Open Questions

无。所有影响行为的选择已在上文与 spec 中定稿。
