# 接口文档

统一前缀 `/api/v1`。业务接口的完整形态在迭代 4–5 稳定，下表标注引入迭代。

## 一、通用约定

**认证**：需要登录的接口带请求头 `Authorization: Bearer <token>`。JWT 24 小时有效，claims 含 `user_id`、`username`、`ver`（token 版本）；`role` 不入 JWT，迭代 4 起鉴权时从数据库读取当前角色。每次成功登录会使该用户之前签发的 token 失效。

**请求体**：上限 1MB，超过返回 400。

**成功返回**：

```json
{"code":0,"message":"ok","data":{...}}
```

**失败返回**：

```json
{"code":40100,"message":"用户名或密码错误"}
```

错误码含义、401 的两种文案、503 与 401 的区别见 **[errors.md](errors.md)**，本文不重复。

**请求追踪**：响应头带 `X-Request-ID`，响应体带同值的 `request_id`。客户端可自带 `X-Request-ID`（1–64 位字母、数字、`.`、`_`、`-`）；不符合规则时服务端会重新生成，日志使用同一个值。

**全局兜底**：未知路由返回 404/`40400`，已知路径使用不支持的方法返回 405/`40500`，panic 返回 500/`50000`；均为统一 JSON，带 `request_id`。

**健康检查**：`GET /healthz`，不在 `/api/v1` 下，免鉴权。数据库可连接返回 200；不可用返回 503/`50301`。

**API 文档（Swagger）**：非生产环境默认开启，访问 `/swagger/index.html` 查看交互式文档，`/swagger/doc.json` 返回 OpenAPI JSON。开关为配置项 `swagger_enabled`（环境变量 `SWAGGER_ENABLED`）：dev/test 默认 `true`，prod 默认 `false`（生产默认不暴露管理端接口说明，需要时显式打开）；关闭时这两个路径按未知路由返回 404/`40400`。文档内容由 `handlers/*` 与 DTO 上的 swag 注解生成，执行 `make swagger` 更新到 `docs/swagger/`；生成物提交进仓库，请勿手改。

**跨域（CORS）**：默认关闭。配置 `cors_allowed_origins`（环境变量 `CORS_ALLOWED_ORIGINS`，逗号分隔的完整 origin）后，只对列表内 origin 精确匹配返回 `Access-Control-Allow-Origin: <origin>`、`Vary: Origin`、`Access-Control-Expose-Headers: X-Request-ID`；允许 `Authorization`、`Content-Type`、`X-Request-ID`、`Range`，不启用 `Access-Control-Allow-Credentials`。预检 `OPTIONS` 在鉴权与限流之前直接 204；不在列表的 origin 不发 CORS 头，普通请求照常处理。

```bash
curl -i -X OPTIONS http://127.0.0.1:8080/api/v1/posts \
  -H 'Origin: https://app.example.com' \
  -H 'Access-Control-Request-Method: POST'
# HTTP/1.1 204 No Content
# Access-Control-Allow-Origin: https://app.example.com
# Access-Control-Allow-Methods: GET, POST, PUT, PATCH, DELETE, OPTIONS
# Access-Control-Allow-Headers: Authorization, Content-Type, X-Request-ID, Range
```

## 二、接口清单

| 迭代 | 方法 | 路径 | 认证 | 说明 |
|---|---|---|---|---|
| 0 | POST | /api/v1/register | 否 | 注册 |
| 0 | POST | /api/v1/login | 否 | 登录，返回 JWT |
| 0 | GET | /api/v1/posts | 否 | 文章列表 |
| 0 | GET | /api/v1/posts/:id | 否 | 文章详情 |
| 0 | POST | /api/v1/posts | 是 | 创建文章 |
| 0 | PUT | /api/v1/posts/:id | 是 | 更新，仅作者（迭代 4 起 admin 可操作） |
| 0 | DELETE | /api/v1/posts/:id | 是 | 删除，仅作者（迭代 4 起 admin 可操作） |
| 1 | GET | /api/v1/posts/:id/comments | 否 | 某文章评论列表（迭代 3 起分页） |
| 1 | POST | /api/v1/posts/:id/comments | 是 | 发表评论 |
| 1 | DELETE | /api/v1/comments/:id | 是 | 删除评论，仅评论作者 |
| 2 | PATCH | /api/v1/posts/:id/publish | 是 | 草稿发布，重复发布幂等 |
| 2 | GET | /api/v1/users/me/posts | 是 | 作者文章列表，含草稿（迭代 3 起分页） |
| 2 | GET | /api/v1/users/me/posts/:id | 是 | 作者文章详情，含草稿 |
| 3 | GET | /api/v1/posts?page=&size=&q= | 否 | 分页/搜索 |
| 3 | GET | /api/v1/posts/hot?limit= | 否 | 热门文章，按浏览量近似排序 |
| 3.5 | POST | /api/v1/uploads/presign | 是 | 创建预签名上传（已实现） |
| 3.5 | POST | /api/v1/uploads/:id/complete | 是 | 完成确认（已实现） |
| 3.5 | GET | /api/v1/files/:id | 是 | 文件元数据（已实现） |
| 3.5 | GET | /api/v1/files/:id/download | 是 | 302 到签名下载（已实现） |
| 3.5 | GET | /api/v1/files/:id/stream | 是 | 302 到 inline 播放（已实现） |
| 3.5 | GET | /api/v1/files/:id/hls/index.m3u8 | 是 | HLS manifest，ready 后（规划） |
| 3.5 | DELETE | /api/v1/files/:id | 是 | 删除文件（已实现） |
| 4 | GET | /api/v1/users/me | 是 | 当前用户资料 |
| 4 | PUT | /api/v1/users/me | 是 | 更新昵称/绑定或更换头像 |
| 4 | DELETE | /api/v1/users/me/avatar | 是 | 解绑头像（无头像幂等 200） |
| 4 | PUT | /api/v1/users/me/password | 是 | 修改密码 |
| 4 | GET | /api/v1/admin/comments/pending | 是（admin） | 待审核评论队列 |
| 4 | PATCH | /api/v1/admin/comments/:id/status | 是（admin） | 审核评论：通过/拒绝 |
| 4.5b | GET | /api/v1/auth/verify-email?token= | 否 | 点击邮件链接完成邮箱验证 |
| 4.5b | POST | /api/v1/auth/resend-verification | 否 | 重发验证邮件，凭据正确 + 60 秒冷却 |
| 5 | POST | /api/v1/posts | 是 | 创建文章，可带 `tags: ["go","gorm"]`（已实现） |
| 5 | GET | /api/v1/posts?tag= | 否 | 按标签精确筛选，可与 `q`/分页组合（已实现） |
| 5 | GET | /api/v1/tags | 否 | 公开只读标签列表与已发布文章数（已实现） |
| 7 | POST | /api/v1/posts/:id/like | 是 | 文章点赞（同一用户重复点赞幂等，返回 `post_id`/`liked`/`like_count`） |

**迭代 4.5b（邮箱验证）新增两个公开接口，并改变登录语义。** 未验证邮箱的用户密码正确也不能登录，返回 403/`40301`。注册响应结构不变；验证邮件由 mail-worker 在发送时才生成 token，明文只出现在邮件链接里。

**迭代 4.5a（通知邮件）不新增 HTTP 接口。** 注册、登录、改密、评论审核的请求与响应保持不变；邮件由服务端在业务事务里写 `notification_deliveries` + `outbox`，再经 `outbox-relay → Kafka → mail-worker → SMTP` 异步发送。发送失败不会改变本次 HTTP 状态码，也不会回滚已提交的业务。链路细节见 [mail-flow.md](mail-flow.md)。

## 三、关键接口示例

### 注册

```http
POST /api/v1/register
Content-Type: application/json

{"username":"porter","password":"123456","email":"porter@example.com"}
```

字段规则：

| 字段 | 规则 |
|---|---|
| username | trim + 转小写后 3–50 个字符，仅允许 `a-z0-9_` |
| email | trim + 转小写，合法邮箱格式（含 `@` 与带 `.` 的域名），≤254 字节 |
| password | 6–72 字节（bcrypt 上限），不 trim、不改写 |

成功返回 201：

```json
{"code":0,"message":"ok","data":{"id":1,"username":"porter","email":"porter@example.com","nickname":"porter","avatar_url":"","role":"user","created_at":"2026-11-28T10:00:00Z","updated_at":"2026-11-28T10:00:00Z"}}
```

注册成功后 `nickname` 默认等于 `username`，`avatar_url` 为空字符串，`role` 为 `user`。同一事务会登记一封 `register_verify` 投递，mail-worker 随后发送验证邮件；在用户点击链接前，登录会返回 403/`40301`（详见下文「邮箱验证」）。

- 400 缺字段 / 长度或字符不合法 / 邮箱格式错误 / body 不是合法 JSON（`code=40000`）
- 409 用户名或邮箱已被注册，统一提示「用户名或邮箱已被注册」，不区分具体字段（`code=40900`）
- 500 数据库错误（`code=50000`）

### 登录

```http
POST /api/v1/login
Content-Type: application/json

{"account":"porter","password":"123456"}
```

`account` 可以是 username 或 email，service 统一 trim + 转小写后查询；password 原样，不 trim。

| 字段 | 规则 |
|---|---|
| account | 必填，trim + 转小写后匹配 username 或 email |
| password | 必填，≤72 字节（bcrypt 上限；超长拒绝，不截断） |

成功返回 200，响应头带 `Cache-Control: no-store`：

```json
{"code":0,"message":"ok","data":{
  "token":"eyJ...",
  "user":{"id":1,"username":"porter","email":"porter@example.com","nickname":"porter","avatar_url":"","role":"user","created_at":"2026-11-28T10:00:00Z","updated_at":"2026-11-28T10:00:00Z"}
}}
```

登录与注册返回同一份八字段用户视图；`role` 只用于前端展示，JWT 中没有该字段，鉴权时以数据库为准。

错误：

- 400 缺字段 / 非法 JSON / password 超过 72 字节 / body 超过 1MB（`code=40000`）
- 401 账号不存在或密码错误，统一「用户名或密码错误」，不区分原因（`code=40100`）
- 403 密码正确但邮箱未验证（`code=40301`，message「邮箱未验证，请先完成邮箱验证」）；不签发 token，不递增 `token_version`，现有 token 不受影响
- 500 数据库或 token 签发失败（`code=50000`）

**单端登录**：同一账号再次登录成功后，之前签发的 token 立即失效（受保护接口返回 401「登录已失效，请重新登录」）。登录失败不会影响现有 token。

完整错误码见 [errors.md](errors.md)。

### 邮箱验证（迭代 4.5b）

两个接口都免鉴权，挂在公开组，受 IP 限流与 3s 超时约束。注册成功后 mail-worker 会发一封验证邮件，链接形如：

```text
{mail_verify_base_url}/api/v1/auth/verify-email?token=<32 字节随机串>
```

token 只出现在邮件正文里：数据库只存 SHA-256 哈希，outbox 与日志都没有明文，24 小时过期、单次使用。

#### 点击验证链接

```http
GET /api/v1/auth/verify-email?token=abc123...
```

成功返回 200，`data` 为 `null`：

```json
{"code":0,"message":"ok","data":null}
```

错误：

- 400 `token` 缺失/空串/不存在/已使用/已过期/已被重发替换，统一 message「验证链接无效或已过期」（`code=40000`）
- 500 数据库故障（`code=50000`）

同一链接只能成功一次。验证成功后用户仍需用账号密码重新登录；此时 `email_verified_at` 已写入，登录不再返回 403。

#### 重发验证邮件

```http
POST /api/v1/auth/resend-verification
Content-Type: application/json

{"email":"porter@example.com","password":"123456"}
```

| 字段 | 规则 |
|---|---|
| email | 必填，trim + 转小写，合法邮箱格式 |
| password | 必填，≤72 字节；用于证明是账号本人，防止替他人刷信 |

成功返回 200，`data` 为 `null`：

```json
{"code":0,"message":"ok","data":null}
```

- 邮箱已验证：同样返回 200，但不登记投递、不发信，避免通过响应差异判断验证状态
- 账号不存在或密码错误：401/`40100`「用户名或密码错误」；账号不存在时也执行 dummy bcrypt，抹平时间差
- 60 秒冷却内重复请求：429/`42900`「操作过于频繁，请稍后再试」，`Retry-After: 60`
- 400 字段缺失/空串/非法 JSON/密码超 72 字节（`code=40000`）；500 数据库或事件登记失败（`code=50000`）

重发只登记一条 `register_verify:<user_id>:<uuid>` 投递事件，真正生成新 token 是在 mail-worker 发送时；发送事务会作废旧 token，因此旧链接在重发成功后立即失效。冷却由数据库最近签发时间（60 秒）与 Redis `SetNX` 两层组成：数据库是重启不丢的兜底，Redis 只拦并发双发。

### 当前用户资料（迭代 4）

三个接口都需要 `Authorization: Bearer <token>`。用户对象恰好八个字段，和注册/登录返回的结构一致：

| 字段 | 类型 | 说明 |
|---|---|---|
| id | 整数 | 用户 ID |
| username | 字符串 | 归一化后的用户名 |
| email | 字符串 | 归一化后的邮箱 |
| nickname | 字符串 | 昵称，默认等于 username |
| avatar_url | 字符串 | 头像地址；无头像时为空字符串，不是 null |
| role | 字符串 | `user` 或 `admin`；不入 JWT，鉴权时查库 |
| created_at | 时间字符串 | 创建时间 |
| updated_at | 时间字符串 | 最后更新时间 |

响应不包含 `password`、`token_version`、`avatar_file_id`、`deleted_at`。

#### 获取资料

```http
GET /api/v1/users/me
```

成功返回 200，响应头带 `Cache-Control: no-store`：

```json
{"code":0,"message":"ok","data":{"id":1,"username":"porter","email":"porter@example.com","nickname":"porter","avatar_url":"","role":"user","created_at":"2026-11-28T10:00:00Z","updated_at":"2026-12-09T12:00:00Z"}}
```

#### 更新资料（昵称/头像）

```http
PUT /api/v1/users/me
Content-Type: application/json

{"nickname":"Porter","avatar_file_id":42}
```

| 字段 | 规则 |
|---|---|
| nickname | 可选；trim 后 1–50 个 rune；拒绝 NUL、换行等控制字符 |
| avatar_file_id | 可选；必须是本人、`purpose=avatar`、`status=ready` 且未删除的文件 |

两个字段至少传一个，空体 `{}` 返回 400/`40000`；`username`、`email`、`role`、`avatar_url` 等字段不参与更新。成功返回 200 和更新后的八字段资料（`avatar_url` 为公共桶地址）。

**头像 `file_id` 从哪来**：先走「文件上传」流程，`purpose` 传 `avatar`——`POST /uploads/presign` → 客户端 PUT `upload_url` → `POST /uploads/{id}/complete`，成功响应里的 `file_id` 就是这里要的 `avatar_file_id`。只有 `ready` 的头像文件能绑定。

**绑定事务**：昵称与头像在同一个数据库事务里完成——锁定 `users` 行 → 新的 `files` 行写 `attached_at` → 旧的 `files` 行清空 `attached_at` → 更新 `users.avatar_file_id` 与 `avatar_url`。任何一步失败整体回滚，不会出现「昵称改了、头像没换上」。

**换头像后的清理**：事务提交后，旧头像的文件记录与公开桶对象会被 best-effort 删除；删除失败只记 warn 日志（`cleanup old avatar failed`，带 `file_id`），不影响本次请求结果，旧文件 `attached_at` 已清空、可再手动删除。重复绑定同一个文件不会把它删掉。

**上传功能关闭时**（`upload_enabled=false`）：请求里带 `avatar_file_id` 返回 503/`50301`，校验在事务之前失败，昵称也不会被半截更新；只改昵称、解绑头像不依赖对象存储，照常可用。

字段错误：

| 状态 | code | 场景 |
|---|---|---|
| 400 | 40000 | 空请求体、昵称长度/空白/控制字符非法 |
| 400 | 40001 | 文件用途不是 `avatar`，或状态不是 `ready` |
| 401 | 40100 | 未登录或 token 已失效 |
| 404 | 40400 | 用户不存在；文件不存在、非本人或已删除 |
| 409 | 40900 | 文件正在使用或转码中，无法绑定 |
| 503 | 50301 | 请求带 `avatar_file_id` 但上传功能已关闭；鉴权时数据库不可用 |

#### 解绑头像

```http
DELETE /api/v1/users/me/avatar
Authorization: Bearer <token>
```

成功 200，`data` 为更新后的八字段资料，`avatar_url` 为空字符串。没有头像时同样返回 200（幂等）。服务端先在一个事务里清空 `users.avatar_file_id`、`users.avatar_url` 和旧文件的 `attached_at`，提交后再 best-effort 软删文件记录并删除公开桶对象；对象删除失败只记 warn，不影响响应。

失败返回：

| 状态 | code | 场景 |
|---|---|---|
| 401 | 40100 | 未登录或 token 已失效 |
| 404 | 40400 | 用户不存在 |
| 409 | 40900 | 文件正在使用或转码中，无法删除 |
| 503 | 50301 | 鉴权时数据库不可用 |

#### 修改密码

```http
PUT /api/v1/users/me/password
Content-Type: application/json

{"old_password":"123456","new_password":"654321"}
```

| 字段 | 规则 |
|---|---|
| old_password | 必填；只校验非空，是否匹配交给 bcrypt |
| new_password | 必填；6–72 字节；不能与旧密码相同 |

成功返回 200，`data` 为 `null`，响应头带 `Cache-Control: no-store`。服务端会把 `token_version` 加 1，**包括当前 token 在内的所有旧 token 立即失效**；客户端应清除本地 token 并重新登录。

常见错误：

- 400 昵称超出 1–50 个 rune 或含控制字符、密码长度不合法、新旧密码相同（`code=40000`）
- 400 旧密码不正确，message 为 `旧密码不正确`（`code=40000`）
- 401 未登录或 token 已失效（`code=40100`）
- 404 用户不存在（`code=40400`）
- 503 鉴权时数据库不可用（`code=50301`）

完整矩阵见 [errors.md](errors.md) 的「用户资料与改密错误矩阵」。

### 文章响应字段（迭代 5 起 12 字段）

创建、公开详情、更新和作者详情成功返回的 `data` 恰好包含十二个字段，多一个都没有（发布与删除成功时只返回 `code`/`message`，不带 `data`）：

| 字段 | 类型 | 说明 |
|---|---|---|
| id | 整数 | 文章 ID |
| title | 字符串 | 标题 |
| content | 字符串 | 正文；列表类接口不返回 |
| user_id | 整数 | 作者用户 ID |
| username | 字符串 | 作者归一化后的用户名 |
| nickname | 字符串 | 作者当前昵称（实时读取 `users.nickname`，不取 JWT 里的旧值） |
| avatar_url | 字符串 | 作者当前头像公开地址；未设置时为空字符串 |
| status | 字符串 | `draft` 或 `published` |
| view_count | 整数 | 浏览量 |
| tags | 字符串数组 | 标签名，按名称升序；无标签为 `[]`，不会是 `null` |
| created_at | 时间字符串 | 创建时间 |
| updated_at | 时间字符串 | 更新时间 |

列表类接口（公开列表、作者列表、搜索、热门）返回不含 `content` 的十一段摘要。响应不包含 `email`、`password`、`token_version`、`role`、`avatar_file_id`、`deleted_at`。

### 文章列表（迭代 3，公开，分页 + 搜索）

```http
GET /api/v1/posts?page=1&size=10&q=并发
```

成功返回 200，`data` 是[分页信封](#分页迭代-3)：`items` 为当前页摘要，按 `created_at` 倒序、同一时间按 `id` 倒序；无数据时 `items` 是 `[]`。**BREAKING**：迭代 2 的 `data` 是裸数组，客户端改为从 `data.items` 取列表。

列表只返回摘要字段，**不包含 `content`**；正文只在详情接口返回。只包含 `status=published` 且未软删除的文章，草稿和已删除文章一律不可见。

`q` 是可选标题搜索词：先 trim，空串等于不过滤；按字符计最多 200 个，超长、含 NUL 或非法 UTF-8 返回 400/`40000`。`%`、`_`、`\` 按字面匹配，不会被当成通配符（`LIKE` 转义在 repository 完成）。

`tag` 是可选标签筛选（迭代 5）：按标签名精确匹配，可与 `q`、`page`、`size` 同时使用。参数先按与写入相同的规则归一化（trim、连续空白折叠、小写），再查库；空值或纯空白等于不筛选，超长或含控制字符返回 400/`40000`，未知标签返回空 `items` 与 `total=0`。

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"id":2,"title":"第二篇","user_id":1,"username":"porter","nickname":"Porter","avatar_url":"https://img.example.com/avatars/1/1.png","status":"published","view_count":12,"tags":["go","并发"],"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}
  ],
  "page":1,
  "size":10,
  "total":1,
  "total_pages":1,
  "has_next":false
}}
```

- 400 `page`/`size` 非法，或 `q`/`tag` 超长/含 NUL/非法 UTF-8（`code=40000`），不查库
- 500 数据库错误（`code=50000`）

公开接口不读取 `Authorization`：带上无效或旧 token 仍返回 200。

### 热门文章（迭代 3，公开）

```http
GET /api/v1/posts/hot?limit=10
```

- 200：`data` 为 `{items, limit}`，`items` 是不含 `content` 的十一段摘要（含 `tags`），按 `view_count` 倒序、同浏览量按 `id` 倒序
- 只包含 `status=published` 且未软删除的文章；没有数据时 `items` 是 `[]`，不是 404
- `limit`：默认 10；空或 `<1` 归一化为 10；`>50` 截断为 50；非整数（`abc`、`2.5`、超大数）返回 400/`40000`，不查库
- 500：数据库错误（`code=50000`）

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"id":9,"title":"最热","user_id":1,"username":"porter","nickname":"Porter","avatar_url":"https://img.example.com/avatars/1/1.png","status":"published","view_count":100,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}
  ],
  "limit":10
}}
```

`view_count` 是近似值：浏览量先累加在内存，由 Ticker 每 5 秒批量落库（迭代 2 tasks 5.2），因此热门排序最多滞后约一个刷新周期，刚产生的浏览可能尚未体现。热门接口不参与分页，只按 `limit` 取 Top N。

### 文章详情（迭代 0，公开）

```http
GET /api/v1/posts/1
```

- 200：data 为单个文章，比列表多一个 `content` 字段，包含 `status`、`view_count`、`tags` 与作者 `nickname`/`avatar_url`
- 400：`:id` 为 `0`、负数、非数字或超大数（`code=40000`），不查库
- 404：文章不存在、已软删除，或目标是草稿（`code=40400`，「资源不存在」）
- 500：数据库错误（`code=50000`）

公开接口只返回 `published` 且未删除的文章；即使带上作者本人的 token，草稿仍返回 404，公开语义不因身份改变。浏览量计数在 tasks 5.2 接入：公开详情成功返回时计数，作者入口和 404 不计数。

**缓存说明（迭代 4）**：详情读取经过 Redis 快照 `blog:v1:post:detail:<id>`，快照只存标题、正文等不常变字段。`view_count` 与作者 `username`/`nickname`/`avatar_url` 在缓存命中时用一条 `posts JOIN users` 实时查询，所以用户改昵称/头像后，下一次详情请求立即返回新值，不需要等快照过期；标题/正文的修改仍由写成功后删除快照保证。列表、热门、评论本来就直接查库，不受快照影响。

### 标签（迭代 5，已实现）

- 创建与更新文章请求体增加可选 `tags: ["go", "并发"]`；服务端归一化后按名字新建或复用标签，每篇最多 5 个
- 更新时 `tags` 缺失或 `null` 表示不改，`[]` 表示清空，非空数组表示整体替换
- 文章详情、列表、搜索与热门响应增加 `tags` 字符串数组（按名称升序，无标签为 `[]`）；详情的 12 字段与摘要的 11 字段见上文「文章响应字段」
- `GET /api/v1/posts?tag=go`：按标签精确筛选，可与 `q`、`page`、`size` 组合；未知标签返回空 `items`/`total=0`，非法标签返回 400/`40000`
- `GET /api/v1/tags`：公开只读，返回 `{"items":[{"name":"go","post_count":3}]}`，按 `post_count` 倒序、同数按 `name` 升序；不分页，匿名可访问

标签由文章写入时自动创建/复用，没有独立的增删改接口；删除文章或清空标签不会自动删除 `tags` 表里的行，`post_count=0` 的标签仍会出现在列表中，供前端保留可选筛选项。

#### 标签列表

```http
GET /api/v1/tags
```

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"name":"go","post_count":3},
    {"name":"并发","post_count":1},
    {"name":"gorm","post_count":0}
  ]
}}
```

`post_count` 只统计 `status=published` 且未软删除的文章；草稿上的标签计为 0。没有标签时 `items` 是 `[]`，不是 404。公开接口不读取 `Authorization`，带上无效 token 仍返回 200。

### 创建文章（迭代 0，需登录）

```http
POST /api/v1/posts
Authorization: Bearer <token>

{"title":"第一篇","content":"hello","tags":["go","GORM"]}
```

| 字段 | 规则 |
|---|---|
| title | 必填；trim 后按字符（rune）计 1–200；存 trim 后的值 |
| content | 必填；trim 后非空；存原值，不 trim |
| status | 可选；缺失或 `null` 默认为 `draft`；显式只接受 `draft` / `published`，其他值（含空串、`archived`、`DRAFT`）返回 400/`40001` |
| tags | 可选；字符串数组。归一化：trim、连续空白折叠、Unicode 小写、去重保序；单个 1–30 字符，最多 5 个。空名/控制字符/超长 → 400/`40000`；超过 5 个 → 400/`40001` |
| user_id | 不接受，传了也忽略；作者取自 token |

成功返回 201，data 为十二字段完整文章结构（含归一化后的 `tags`）。显式 `published` 的文章立刻出现在公开列表；默认 `draft` 只在作者入口可见。

```json
{"code":0,"message":"ok","data":{
  "id":1,"title":"第一篇","content":"hello","user_id":1,"username":"porter",
  "status":"draft","view_count":0,"tags":["go","gorm"],
  "created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"
}}
```

- 400 缺字段 / 非法 JSON / 标题为空或超过 200 字符 / 内容为空 / body 超过 1MB（`code=40000`）
- 400 `status` 非法（`code=40001`，「状态不合法」），不写库
- 400 标签超过 5 个（`code=40001`，「标签最多 5 个」），不写库；标签本身非法（空名、超长、控制字符）走 `code=40000`
- 401 无 token / token 无效、过期、版本失效（`code=40100`，「登录已失效，请重新登录」）
- 503 鉴权时数据库不可用（`code=50301`）
- 500 数据库错误（`code=50000`）

### 更新文章（迭代 0，需登录，作者或 admin）

```http
PUT /api/v1/posts/1
Authorization: Bearer <token>

{"title":"新标题","tags":["go","gorm"]}
```

局部更新：`title`、`content`、`tags` 至少传一个；传了就必须合法。未传的字段保持不变。请求体里的 `user_id`、`status`、`role` 一律忽略，作者、状态和权限不会被改写。

`tags` 三态：字段缺失或 `null` 表示**不改**；`[]` 表示**清空**；非空数组表示**整体替换**（先归一化，再在同一事务里删除旧关联、写入新关联）。替换是 last-write-wins，并发修改同一篇文章时后提交的标签集合生效。标签非法返回 400/`40000`，超过 5 个返回 400/`40001`。

迭代 4 起 `role=admin` 的用户可以更新任意未删除文章（包括他人已发布文章和他人草稿）；普通用户仍只能改自己的文章。判断顺序不变：先查文章（不存在/已软删 404），再交给作者校验；admin 跳过作者校验。

- 200：data 为更新后的十二字段文章（含 `tags`）
- 400 三个字段都没传 / 传了空值 / 标签非法 / 非法 JSON / `:id` 为 `0`、负数、非数字或超大数（`code=40000`），数据不变
- 400 标签超过 5 个（`code=40001`），标签与字段都不变
- 401 未登录或 token 失效（`code=40100`）
- 403 普通用户改他人已发布文章（`code=40300`，「无权限」），数据不变
- 404 文章不存在、已软删除（优先于作者判断），或普通用户改他人草稿（返回 404 避免探测）
- 500 数据库错误（`code=50000`）

### 删除文章（迭代 0，需登录，作者或 admin）

```http
DELETE /api/v1/posts/1
Authorization: Bearer <token>
```

软删除：数据行保留并写入 `deleted_at`；删除后公开列表、公开详情和作者入口都不再可见，评论行保留。重复删除返回 404。迭代 4 起 `role=admin` 可删除任意未删除文章（含他人草稿）；判断顺序同样是先 404、再作者校验，admin 跳过作者校验。

- 200：`{"code":0,"message":"ok"}`，统一结构，不使用 204
- 400 `:id` 为 `0`、负数、非数字或超大数（`code=40000`）
- 401 未登录或 token 失效（`code=40100`）
- 403 普通用户删他人已发布文章（`code=40300`，「无权限」）
- 404 文章不存在、已删除，或普通用户删他人草稿（`code=40400`）
- 500 数据库错误（`code=50000`）

### 发布文章（迭代 2，需登录，仅作者）

```http
PATCH /api/v1/posts/1/publish
Authorization: Bearer <token>
```

把草稿置为 `published`。只接受状态迁移 `draft → published`；对已发布文章重复调用返回 200，不报 409。发布不属于 admin 的越权范围：admin 也不能发布他人的草稿（仍按非作者返回 404）。

成功返回 200、`code=0`，响应体只有 `code`/`message`（`data` 省略，与删除接口一致）。发布后文章立即出现在公开列表与公开详情。

- 200 发布成功，或文章本来就是 `published`（幂等）
- 400 `:id` 为 `0`、负数、非数字或超大数（`code=40000`），不查库
- 401 未登录或 token 失效（`code=40100`）
- 403 文章已发布但不是作者（`code=40300`，「无权限」）
- 404 文章不存在、已软删除，或目标是他人的草稿（`code=40400`），不泄露草稿存在
- 500 数据库错误（`code=50000`）

### 文章点赞（迭代 7，需登录）

```http
POST /api/v1/posts/1/like
Authorization: Bearer <token>
```

```json
{"code":0,"message":"ok","data":{
  "post_id":1,
  "liked":true,
  "like_count":1
}}
```

- 只允许登录用户对已发布且未软删除的文章点赞；草稿、已删或不存在文章返回 404/`40400`
- 同一用户重复点赞幂等：返回 200，`liked` 恒为 `true`，`like_count` 不重复增加
- `like_count` 为数据库已落库值加上尚未落库的内存增量（每 5 秒批量落库；正常停机排空）
- 400 参数不合法（`40000`）；401 未登录或 token 失效（`40100`）；500 数据库错误（`50000`）

### 作者文章列表（迭代 3，需登录，分页）

```http
GET /api/v1/users/me/posts?page=1&size=10
Authorization: Bearer <token>
```

返回当前用户未删除文章，**包含草稿**，不包含他人文章。`data` 是[分页信封](#分页迭代-3)，按 `created_at DESC, id DESC` 排序；无文章时 `items` 为 `[]`。**BREAKING**：迭代 2 的 `data` 是裸数组，客户端改为从 `data.items` 取列表。

每项是不含 `content` 的十一段摘要，包含 `status`、`view_count`、`tags` 与作者 `nickname`/`avatar_url`：

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"id":3,"title":"草稿","user_id":1,"username":"porter","nickname":"Porter","avatar_url":"https://img.example.com/avatars/1/1.png","status":"draft","view_count":0,"tags":[],"created_at":"2026-11-29T11:00:00Z","updated_at":"2026-11-29T11:00:00Z"}
  ],
  "page":1,
  "size":10,
  "total":1,
  "total_pages":1,
  "has_next":false
}}
```

- 200 成功；页越界时 `items: []`，`total` 为真实总数
- 400 `page`/`size` 非法（`code=40000`），不查库；未登录仍优先 401
- 401 未登录或 token 失效（`code=40100`）
- 503 鉴权时数据库不可用（`code=50301`）
- 500 数据库错误（`code=50000`）

### 作者文章详情（迭代 2，需登录）

```http
GET /api/v1/users/me/posts/1
Authorization: Bearer <token>
```

作者查看自己的文章，草稿也返回完整十二字段内容。访问他人文章一律 404，响应不包含标题或内容；发布与查看作者详情都不增加 `view_count`。

- 200：data 为十二字段完整文章，含 `status`、`tags`、作者 `nickname`/`avatar_url`；已发布文章还带当前 `view_count`
- 400 `:id` 为 `0`、负数、非数字或超大数（`code=40000`），不查库
- 401 未登录或 token 失效（`code=40100`）
- 404 文章不存在、已软删除，或属于他人（`code=40400`）
- 500 数据库错误（`code=50000`）

### 评论列表（迭代 3，公开，分页）

```http
GET /api/v1/posts/1/comments?page=1&size=10
```

成功返回 200，`data` 是[分页信封](#分页迭代-3)：`items` 按 `created_at` 升序、同一时间按 `id` 升序；无评论时 `items` 是 `[]`。只返回已通过（`status=approved`）且未删除的评论。**BREAKING**：迭代 1 的 `data` 是裸数组，客户端改为从 `data.items` 取列表。

每项是九字段评论 DTO，含作者昵称头像与审核状态（迭代 4 起）：

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"id":1,"post_id":1,"user_id":2,"username":"alice","nickname":"Alice","avatar_url":"https://cdn.example.com/avatars/2/2.png","content":"写得不错","status":"approved","created_at":"2026-11-30T10:00:00Z"}
  ],
  "page":1,
  "size":10,
  "total":1,
  "total_pages":1,
  "has_next":false
}}
```

公开列表的 `status` 恒为 `approved`；不包含 `deleted_at`、`email`、`role`、`avatar_file_id`、`password` 等内部字段。

- 200：公开接口，不读取 `Authorization`；带无效或旧 token 仍返回 200；页越界时 `items: []`，`total` 仍是真实总数
- 400：`:id` 为 `0`、负数或非数字，或 `page`/`size` 非法（`code=40000`），不查库
- 404：文章不存在、草稿或已软删除（`code=40400`，「资源不存在」）；文章不可见优先于返回空列表
- 500：数据库错误（`code=50000`）

### 发表评论（迭代 1，需登录）

```http
POST /api/v1/posts/1/comments
Authorization: Bearer <token>

{"content":"写得不错"}
```

| 字段 | 规则 |
|---|---|
| content | 必填；trim 后按字符（rune）计 1–1000；存 trim 后的值 |
| user_id / status | 不接受，传了也忽略；作者取自 token，状态由服务端决定 |

迭代 1 创建即记为 `approved`；迭代 4 起创建记为 `pending`，**不会**出现在公开列表，管理员在审核队列通过后才可见。成功返回 201，`data` 为九字段评论 DTO：

```json
{"code":0,"message":"ok","data":{"id":1,"post_id":1,"user_id":2,"username":"alice","nickname":"Alice","avatar_url":"https://cdn.example.com/avatars/2/2.png","content":"写得不错","status":"pending","created_at":"2026-11-30T10:00:00Z"}}
```

- 400 内容为空/超长/非法 JSON / `:id` 非法 / body 超过 1MB（`code=40000`）；内容校验先于文章存在性
- 401 无 token / token 无效、过期、版本失效（`code=40100`）
- 404 文章不存在（`code=40400`）
- 503 鉴权时数据库不可用（`code=50301`）
- 500 数据库错误（`code=50000`）

### 删除评论（迭代 1，需登录，仅评论作者）

```http
DELETE /api/v1/comments/1
Authorization: Bearer <token>
```

软删除：接口返回后评论从公开列表消失，数据库保留该行并写入 `deleted_at`。

- 200：`{"code":0,"message":"ok"}`，统一结构，不使用 204
- 400 `:id` 非法（`code=40000`）
- 401 未登录或 token 失效（`code=40100`）
- 403 评论存在但不是作者（`code=40300`，「无权限」）
- 404 评论不存在或已删除（`code=40400`）
- 500 数据库错误（`code=50000`）

### 待审核评论队列（迭代 4，需 admin）

```http
GET /api/v1/admin/comments/pending?page=1&size=10
Authorization: Bearer <admin-token>
```

成功返回 200，`data` 复用[分页信封](#分页迭代-3)，`items` 为九字段评论 DTO。过滤与排序：

- 只含 `status=pending`、评论未软删除、所属文章未软删除的评论
- 按 `created_at ASC, id ASC`，先提交的排在前面
- 无数据时 `items` 是 `[]`，`total` 为 0

```json
{"code":0,"message":"ok","data":{
  "items":[
    {"id":7,"post_id":1,"user_id":2,"username":"alice","nickname":"Alice","avatar_url":"","content":"待审核","status":"pending","created_at":"2026-12-10T10:00:00Z"}
  ],
  "page":1,
  "size":10,
  "total":1,
  "total_pages":1,
  "has_next":false
}}
```

- 200：管理员查询成功
- 400：`page`/`size` 非法（`code=40000`），不查库
- 401：未登录或 token 失效（`code=40100`）
- 403：已登录但不是 admin（`code=40300`），鉴权先于任何资源判断
- 500：数据库错误（`code=50000`）

### 审核评论（迭代 4，需 admin）

```http
PATCH /api/v1/admin/comments/7/status
Authorization: Bearer <admin-token>

{"status":"approved"}
```

| 字段 | 规则 |
|---|---|
| status | 必填；只能是 `approved` 或 `rejected`；`pending` 与其他值一律 400 |

成功返回 200，`data` 为更新后的九字段评论 DTO（`status` 已是终态）：

```json
{"code":0,"message":"ok","data":{"id":7,"post_id":1,"user_id":2,"username":"alice","nickname":"Alice","avatar_url":"","content":"待审核","status":"approved","created_at":"2026-12-10T10:00:00Z"}}
```

- 200：审核成功；`approved` 后立即出现在公开列表，`rejected` 永不出现
- 400：`:id` 非法、JSON 非法或 `status` 不是 `approved`/`rejected`（`code=40000`），不查库
- 401：未登录或 token 失效（`code=40100`）
- 403：已登录但不是 admin（`code=40300`）；即使评论 id 不存在也先 403
- 404：评论不存在、评论已软删，或所属文章已软删（`code=40400`）
- 409：评论已是终态（重复审核、approved↔rejected 互转，`code=40900`，「评论已审核」）
- 500：数据库错误（`code=50000`）

状态流转用条件更新完成：`WHERE id=? AND status='pending'` 且文章未软删；两个管理员同时审核同一条评论时只有一个返回 200，其余 409。判断顺序固定：鉴权（401/403）→ 参数（400）→ 资源与状态（404/409）。

### 文件上传（迭代 3.5）

上传走 R2 预签名直传，文件字节不经过 Go：

1. `POST /api/v1/uploads/presign` 拿到 `file_id`、`upload_url`、`expires_at`
2. 客户端直接 `PUT upload_url`，请求头 `Content-Type` 必须与申请时一致
3. `POST /api/v1/uploads/{id}/complete`，服务端 HEAD + CopyObject 校验后置为 `ready`

#### 创建预签名（已实现）

```http
POST /api/v1/uploads/presign
Authorization: Bearer <token>

{"purpose":"avatar","filename":"me.png","content_type":"image/png","size_bytes":524288}
```

| 字段 | 规则 |
|---|---|
| purpose | 必填；`avatar` 或 `attachment` |
| filename | 必填；只用于展示名清洗：去路径（`/`、`\`）、控制字符，trim 后 1–255 字节，超长按 UTF-8 rune 边界截断；**不进入对象 key** |
| content_type | 必填；小写、无参数，必须精确命中下表允许列表 |
| size_bytes | 必填；`> 0` 且不超过对应类型上限；实际大小在 complete 再核 |

允许的类型与上限：

| purpose | content_type | 上限 |
|---|---|---|
| avatar | `image/jpeg`、`image/png`、`image/webp` | 2 MiB |
| attachment | `image/jpeg`、`image/png`、`image/webp` | 10 MiB |
| attachment | `video/mp4`、`video/webm` | 100 MiB |
| attachment | `application/pdf`、`application/zip` | 25 MiB |

成功返回 201，响应头 `Cache-Control: no-store`：

```json
{"code":0,"message":"ok","data":{
  "file_id":42,
  "upload_url":"https://<account>.r2.cloudflarestorage.com/<private-bucket>/incoming/7/42?X-Amz-SignedHeaders=content-length%3Bcontent-type%3Bhost&X-Amz-Signature=...",
  "method":"PUT",
  "headers":{"Content-Type":"image/png"},
  "expires_at":"2026-12-05T15:10:00Z"
}}
```

- 上传方式是普通 PUT，`Content-Type` 必须与 `headers` 一致
- `size_bytes` 作为 **Content-Length 参与签名**：请求实际字节数必须恰好等于声明值，多传或少传 R2 都返回 403 `SignatureDoesNotMatch`
- 请求不能使用 chunked 编码（会没有 Content-Length）；浏览器 `fetch(file)`、`curl --data-binary @file` 都会自动带上正确的 Content-Length
- 不能改用 S3 POST policy：R2 实测返回 `501 NotImplemented`（presigned post 未实现），所以用「签名 Content-Length」这个等价机制
- 服务端只签自己生成的 `incoming/{userID}/{fileID}`，客户端无法指定 key
- 同一用户可同时存在 `pending` 上限 20 个；配额按 `pending + ready` 的原始文件大小合计
- 失败返回：
  - 400/`40000`：JSON 绑定失败、purpose 非法、`size_bytes ≤ 0`、文件名不合法
  - 401/`40100`：未登录（`user_id` 缺失）
  - 413/`41300`：声明大小超过该类型上限
  - 415/`41500`：类型不在允许列表
  - 429/`42900`：pending 数或总配额超限，带 `Retry-After: 60`
  - 503/`50301`：上传功能未配置或 R2 不可用
  - 500/`50000`：数据库等其他错误

> `upload_url` 与 `Authorization`、R2 access key/secret 一律不写日志；排障只记 `request_id`、`user_id`、`file_id`、`size`、`status`。

预签名有效期：

| 类型 | 默认 | 配置 |
|---|---|---|
| 图片 / PDF / ZIP | 15m | `UPLOAD_PRESIGN_TTL` |
| 视频（mp4/webm） | 1h | `UPLOAD_PRESIGN_TTL_VIDEO` |

客户端约定（视频上传失败大多出在这里）：

- 不要给 PUT 设 30s 之类的总超时；100 MB 慢网可能超过 15 分钟
- 用上传进度判断卡死：连续 30–60s 无进度再取消，不要按总时长取消
- 失败后先重试同一个 `upload_url`；PUT 覆盖同一 `incoming` key，天然幂等
- 只有收到 403（URL 过期）才重新 presign，旧 pending 记录由 janitor 清理
- complete 的客户端超时应大于服务端的 30s

后端只对 presign/complete 施加 30s 超时；直传 PUT 不经过后端，服务端超时不会中断文件字节。

#### 完成确认（已实现）

```http
POST /api/v1/uploads/42/complete
Authorization: Bearer <token>

{}
```

服务端依次执行：查行与归属 → pending/未过期 → HEAD（404 时 200ms 退避，最多 3 次）→ 实际大小 ≤ 声明且 ≤ 类型上限 → 读前 256 KiB 探测真实类型 → 图片只解头部取宽高 → CopyObject 到最终 key → 条件更新 `pending → ready`。

- 图片/文档：一条 `WHERE status='pending'` 的条件更新，抢到才删暂存对象。
- 视频：同一事务写 `files`、`video_transcodes(queued)`、`outbox`；任一失败全部回滚，`files` 保持 pending。
- 最终对象只由服务端 CopyObject 写入；客户端预签名 URL 只能写 `incoming/`。

成功返回 200，响应头 `Cache-Control: no-store`：

```json
{"code":0,"message":"ok","data":{
  "file_id":42,
  "purpose":"attachment",
  "status":"ready",
  "filename":"demo.mp4",
  "content_type":"video/mp4",
  "size_bytes":10485760,
  "width":null,
  "height":null,
  "hls_status":"queued",
  "created_at":"2026-12-05T15:00:00Z"
}}
```

| 字段 | 说明 |
|---|---|
| size_bytes | R2 实际大小；必须 ≤ 申请时声明值 |
| width / height | 仅图片有值；视频、文档为 `null` |
| hls_status | 视频入队为 `queued`；非视频、`transcode_enabled=false` 为 `null` |

幂等语义：

- 已 `ready` 再调用返回 200 和相同元数据，不重复复制，也不重复写工单/outbox。
- 并发 complete 同一文件只有一个条件更新能命中；失败方重读后返回 ready，不删对方已定稿的对象。
- 重复调用不消耗配额，不改变 `created_at`。

失败返回：

| 状态 | code | 场景 |
|---|---|---|
| 400 | 40000 | 路径 `id` 非正整数、请求体绑定失败 |
| 401 | 40100 | 未登录 |
| 404 | 40400 | 文件不存在、非本人、暂存对象不存在 |
| 409 | 40900 | 已过期（需重新 presign）、已 rejected/deleted、并发状态冲突 |
| 413 | 41300 | 实际大小为 0、超过声明值或类型上限 |
| 415 | 41500 | HEAD Content-Type 与声明不符、魔法字节不符、图片解码失败或尺寸超限 |
| 503 | 50301 | 上传功能未配置或 R2 不可用 |
| 504 | 50400 | 超过上传组 30s 超时 |
| 500 | 50000 | 数据库、CopyObject 等其他错误 |

> complete 只返回元数据；附件下载地址由 `GET /api/v1/files/{id}`（第 6 组）提供短时签名 URL。失败响应同样不返回桶名、endpoint 或密钥。

> 实现状态：presign、complete、元数据、下载/流与删除已实现（第 4、5、6 组）；HLS 播放待后续组。

#### 文件元数据（已实现）

```http
GET /api/v1/files/42
Authorization: Bearer <token>
```

仅本人可读，返回文件信息与一个前端可直接使用的地址。成功 200，响应头 `Cache-Control: no-store`：

```json
{"code":0,"message":"ok","data":{
  "file_id":42,
  "purpose":"attachment",
  "status":"ready",
  "filename":"demo.mp4",
  "content_type":"video/mp4",
  "size_bytes":10485760,
  "width":null,
  "height":null,
  "url":"https://...X-Amz-Signature=...",
  "url_expires_at":"2026-12-05T15:15:00Z",
  "hls_status":"queued",
  "hls_url":null,
  "created_at":"2026-12-05T15:00:00Z"
}}
```

| 字段 | 说明 |
|---|---|
| status | 原样返回 `files.status`；`pending` 时没有可访问对象 |
| url | `ready` 才有值。头像为公开桶永久 URL（`url_expires_at=null`）；附件为短时签名 GET；未 ready 为 `null` |
| url_expires_at | 附件签名过期时间；头像、未 ready 为 `null` |
| hls_status | 仅视频有值，取自 `video_transcodes.status`（`queued`/`processing`/`ready`/`failed`）；非视频、无工单为 `null` |
| hls_url | 仅视频转码完成时给出 `/api/v1/files/{id}/hls/index.m3u8`，其余为 `null` |

失败返回：

| 状态 | code | 场景 |
|---|---|---|
| 400 | 40000 | 路径 `id` 非正整数 |
| 401 | 40100 | 未登录 |
| 404 | 40400 | 文件不存在、非本人、已删除 |
| 503 | 50301 | 附件签名时上传功能未配置或 R2 不可用 |
| 500 | 50000 | 数据库等其他错误 |

> 非视频文件不会查询 `video_transcodes`；头像不会调用 `PresignGet`。响应不返回桶名、endpoint 或密钥。

#### 下载与流（已实现）

两个接口都只接受**本人、已 ready 的附件**，成功时返回 `302`，`Location` 是短时预签名 GET；后端不读取、不转发文件字节。

```http
GET /api/v1/files/42/download
GET /api/v1/files/42/stream
Authorization: Bearer <token>
```

| 接口 | 签名参数 | 浏览器行为 |
|---|---|---|
| `/download` | `response-content-disposition=attachment` | 弹出保存框，PDF/ZIP 强制下载 |
| `/stream` | `response-content-disposition=inline` | `<video>` 直接播放，拖动进度条由 R2 返回 `206` |

响应头带 `Cache-Control: no-store`，签名 URL 不进日志。失败返回：

| 状态 | code | 场景 |
|---|---|---|
| 400 | 40000 | 路径 `id` 非正整数 |
| 401 | 40100 | 未登录 |
| 404 | 40400 | 文件不存在、非本人、已删除 |
| 409 | 40900 | 文件仍为 `pending`/`rejected`；或头像（只有公开桶地址，不走签名下载） |
| 503 | 50301 | 上传功能未配置或 R2 不可用 |
| 500 | 50000 | 数据库、签名等其他错误 |

#### 删除文件（已实现）

```http
DELETE /api/v1/files/42
Authorization: Bearer <token>
```

仅本人可删。成功 200，`data` 为 `null`；重复删除同一文件仍返回 200（幂等）。

服务端在一个事务里软删 `files`（`status=deleted`、写 `deleted_at`）并硬删对应 `video_transcodes` 行；随后尽力删 R2 对象，失败只记日志、不影响响应：

| 文件状态 | 删除的对象 |
|---|---|
| `pending` | `incoming/{userID}/{fileID}` |
| `ready` 附件 | 私有桶 `files/{userID}/{fileID}` |
| `ready` 头像 | 公开桶 `avatars/{userID}/{fileID}` |
| `ready` 视频 | 再删前缀 `hls/{userID}/{fileID}/` |

失败返回：

| 状态 | code | 场景 |
|---|---|---|
| 400 | 40000 | 路径 `id` 非正整数 |
| 401 | 40100 | 未登录 |
| 404 | 40400 | 文件不存在、非本人、已删除但删除未成功（已删除按幂等 200 处理） |
| 409 | 40900 | 头像已绑定（`attached_at` 非空），或转码状态为 `queued`/`processing` |
| 500 | 50000 | 数据库错误 |

> 头像文件的删除保护由 `files.attached_at` 决定：头像仍绑定在用户身上时删除返回 409。先 `DELETE /users/me/avatar` 解绑，或在 `PUT /users/me` 换一个新头像（旧文件 `attached_at` 会被清空），之后即可删除。解绑和换头像都会由服务端自动清理旧文件与对象，通常不需要再手动删。

### 分页（迭代 3）

公开文章列表、作者文章列表、评论列表共用同一套参数与响应信封。**BREAKING**：迭代 2 的列表 `data` 是裸数组，迭代 3 起改为下面的对象，客户端必须从 `data.items` 取列表。

请求参数：

| 参数 | 默认 | 合法范围 | 非法时 |
|---|---|---|---|
| page | 1 | 1–1000000，越界自动归一化 | `abc`、`1.5`、超出 int64 → 400/`40000`，不查库 |
| size | 10 | 1–100，越界自动归一化 | 同上 |
| q | 空 | trim 后 1–200 个字符；仅公开文章列表支持 | 超长、含 NUL、非法 UTF-8 → 400/`40000`，不查库 |
| tag | 空 | 归一化后 1–30 个字符；仅公开文章列表支持；空值等于不筛选 | 超长、含控制字符 → 400/`40000`，不查库 |

`page=0`、`page=-1`、`size=0`、`size=101` 这类整数不做报错，按最近合法值处理（1 / 1 / 10 / 100）。`q` 的 `%`、`_`、`\` 按字面匹配，由 repository 做 `LIKE` 转义；空白 `q` 等价于不传。`tag` 与写入走同一套归一化，`?tag=GO` 与 `?tag=go` 等价。

```http
GET /api/v1/posts?page=2&size=10
```

成功返回 200，`data` 恰好六个字段：

```json
{"code":0,"message":"ok","data":{
  "items":[{"id":20,"title":"第二十篇","user_id":1,"username":"porter","status":"published","view_count":12,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}],
  "page":2,
  "size":10,
  "total":25,
  "total_pages":3,
  "has_next":true
}}
```

| 字段 | 类型 | 说明 |
|---|---|---|
| items | 数组 | 当前页数据；无数据时是 `[]`，不是 `null` |
| page | 整数 | 当前页码，从 1 开始 |
| size | 整数 | 每页条数 |
| total | 整数 | 过滤后的总条数，来自数据库 `count(*)` |
| total_pages | 整数 | 总页数，向上取整；`total=0` 时为 0 |
| has_next | 布尔 | 当前页之后是否还有数据，等价于 `page*size < total` |

排序与过滤不变：公开列表只含 `published` 且未软删除的文章，按 `created_at DESC, id DESC`；作者列表含本人 `draft` 与 `published`，同样排序；评论只含 `approved` 且未删除，按 `created_at ASC, id ASC`。热门接口不走分页，只有 `limit`（见[热门文章](#热门文章迭代-3公开)）。

- 200 成功；页越界时 `items: []`，`total` 仍是真实总数
- 400 `page`/`size` 不是整数或超出 int64，或 `q` 非法（`code=40000`），不查询数据库
- 其他错误（401、404、500）与各列表接口原有约定一致

> 实现状态：公开文章列表、作者列表、热门文章、评论列表均已接入（迭代 3 第 3–5 组）。

## 四、迭代 0 冒烟脚本

```bash
BASE=http://localhost:8080/api/v1

curl -s -X POST $BASE/register -H 'Content-Type: application/json' \
  -d '{"username":"porter","password":"123456","email":"porter@example.com"}'

TOKEN=$(curl -s -X POST $BASE/login -H 'Content-Type: application/json' \
  -d '{"account":"porter","password":"123456"}' | jq -r '.data.token')

# 邮箱登录、错误密码
curl -s -X POST $BASE/login -H 'Content-Type: application/json' \
  -d '{"account":"PORTER@example.com ","password":"123456"}' | jq '.code'
curl -s -X POST $BASE/login -H 'Content-Type: application/json' \
  -d '{"account":"porter","password":"wrong"}' | jq '.code,.message'

curl -s $BASE/posts
curl -s -X POST $BASE/posts -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"第一篇","content":"hello"}'
curl -s $BASE/posts/1
curl -s -X PUT $BASE/posts/1 -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"改标题","content":"改内容"}'
curl -s -X DELETE $BASE/posts/1 -H "Authorization: Bearer $TOKEN"
```

自动化版本（失败时非零退出，推荐每轮执行）：

```bash
# 先在另一个终端起服务（air 或 go run .）
SMOKE_BASE_URL=http://localhost:8080 go test -tags smoke -count=1 -v ./smoke
```

服务默认开启限流，冒烟串行请求可能触发 429；测试客户端会按 `Retry-After` 自动重试（最多 5 次），无需额外配置。想跑得更快，可在启动服务时设 `RATE_LIMIT_ENABLED=false`。

覆盖注册、重复注册、username/email 登录、枚举防护、缺字段、1MB 请求体上限；第 8 条覆盖文章全流程与受保护接口 401/旧 token/403/404；第 9、10 条覆盖未知路由 404、错误方法 405 与 `X-Request-ID`/`request_id` 回显。评论流程、`/healthz` 冒烟待实现后补入。默认 `go test ./...` 不会运行冒烟。
