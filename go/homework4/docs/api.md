# 接口文档

统一前缀 `/api/v1`。业务接口的完整形态在迭代 4–5 稳定，下表标注引入迭代。

## 一、通用约定

**认证**：需要登录的接口带请求头 `Authorization: Bearer <token>`。JWT 24 小时有效，claims 含 `user_id`、`username`、`ver`（token 版本）；`role` 在迭代 4 加入。每次成功登录会使该用户之前签发的 token 失效。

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
| 1 | GET | /api/v1/posts/:id/comments | 否 | 某文章评论列表 |
| 1 | POST | /api/v1/posts/:id/comments | 是 | 发表评论 |
| 1 | DELETE | /api/v1/comments/:id | 是 | 删除评论，仅评论作者 |
| 2 | PATCH | /api/v1/posts/:id/publish | 是 | 草稿发布 |
| 3 | GET | /api/v1/posts?page=&size=&q=&tag= | 否 | 分页/搜索/标签筛选 |
| 4 | GET | /api/v1/users/me | 是 | 当前用户资料 |
| 4 | PUT | /api/v1/users/me | 是 | 更新昵称/头像 |
| 4 | PUT | /api/v1/users/me/password | 是 | 修改密码 |
| 5 | POST | /api/v1/posts | 是 | 创建文章时带 `tags: ["go","gorm"]` |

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
{"code":0,"message":"ok","data":{"id":1,"username":"porter","email":"porter@example.com","created_at":"2026-11-28T10:00:00Z"}}
```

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
  "user":{"id":1,"username":"porter","email":"porter@example.com","created_at":"2026-11-28T10:00:00Z"}
}}
```

错误：

- 400 缺字段 / 非法 JSON / password 超过 72 字节 / body 超过 1MB（`code=40000`）
- 401 账号不存在或密码错误，统一「用户名或密码错误」，不区分原因（`code=40100`）
- 500 数据库或 token 签发失败（`code=50000`）

**单端登录**：同一账号再次登录成功后，之前签发的 token 立即失效（受保护接口返回 401「登录已失效，请重新登录」）。登录失败不会影响现有 token。

完整错误码见 [errors.md](errors.md)。

### 文章列表（迭代 0，公开）

```http
GET /api/v1/posts
```

成功返回 200，data 为数组，按 `created_at` 倒序、同一时间按 `id` 倒序；无数据时是 `[]`，不是 `null`。迭代 0 不分页。

列表只返回摘要字段，**不包含 `content`**（数据库也不会查询正文列）；正文只在详情接口返回。

```json
{"code":0,"message":"ok","data":[
  {"id":2,"title":"第二篇","user_id":1,"username":"porter","status":"published","view_count":12,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}
]}
```

公开接口不读取 `Authorization`：带上无效或旧 token 仍返回 200。数据库错误返回 500。

### 文章详情（迭代 0，公开）

```http
GET /api/v1/posts/1
```

- 200：data 为单个文章，比列表多一个 `content` 字段
- 400：`:id` 为 `0`、负数或非数字（`code=40000`），不查库
- 404：文章不存在（`code=40400`，「资源不存在」）
- 500：数据库错误（`code=50000`）

### 创建文章（迭代 0，需登录）

```http
POST /api/v1/posts
Authorization: Bearer <token>

{"title":"第一篇","content":"hello"}
```

| 字段 | 规则 |
|---|---|
| title | 必填；trim 后按字符（rune）计 1–200；存 trim 后的值 |
| content | 必填；trim 后非空；存原值，不 trim |
| user_id | 不接受，传了也忽略；作者取自 token |

成功返回 201，data 为完整文章结构（含 `user_id`、`username`）。`username` 是注册时归一化后的用户名。

- 400 缺字段 / 非法 JSON / 标题为空或超过 200 字符 / 内容为空 / body 超过 1MB（`code=40000`）
- 401 无 token / token 无效、过期、版本失效（`code=40100`，「登录已失效，请重新登录」）
- 503 鉴权时数据库不可用（`code=50301`）
- 500 数据库错误（`code=50000`）

### 更新文章（迭代 0，需登录，仅作者）

```http
PUT /api/v1/posts/1
Authorization: Bearer <token>

{"title":"新标题"}
```

局部更新：`title`、`content` 至少传一个；传了就必须非空。未传的字段保持不变。

- 200：data 为更新后的文章
- 400 两个字段都没传 / 传了空值 / 非法 JSON / `:id` 非法（`code=40000`），数据不变
- 401 未登录或 token 失效（`code=40100`）
- 403 文章存在但不是作者（`code=40300`，「无权限」），数据不变
- 404 文章不存在（`code=40400`），优先于作者判断
- 500 数据库错误（`code=50000`）

### 删除文章（迭代 0，需登录，仅作者）

```http
DELETE /api/v1/posts/1
Authorization: Bearer <token>
```

- 200：`{"code":0,"message":"ok"}`，统一结构，不使用 204
- 400 `:id` 非法（`code=40000`）
- 401 未登录或 token 失效（`code=40100`）
- 403 文章存在但不是作者（`code=40300`）
- 404 文章不存在或已删除（`code=40400`）
- 500 数据库错误（`code=50000`）

### 评论列表（迭代 1，公开）

```http
GET /api/v1/posts/1/comments
```

成功返回 200，data 为数组，按 `created_at` 升序、同一时间按 `id` 升序；无评论时是 `[]`。只返回已通过（`status=approved`）且未删除的评论。

```json
{"code":0,"message":"ok","data":[
  {"id":1,"post_id":1,"user_id":2,"username":"alice","content":"写得不错","created_at":"2026-11-30T10:00:00Z"}
]}
```

- 200：公开接口，不读取 `Authorization`；带无效或旧 token 仍返回 200
- 400：`:id` 为 `0`、负数或非数字（`code=40000`），不查库
- 404：文章不存在（`code=40400`，「资源不存在」）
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

阶段 1 没有审核流程，创建即记为 `approved`，立即出现在公开列表。成功返回 201：

```json
{"code":0,"message":"ok","data":{"id":1,"post_id":1,"user_id":2,"username":"alice","content":"写得不错","created_at":"2026-11-30T10:00:00Z"}}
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

### 分页（迭代 3）

```http
GET /api/v1/posts?page=2&size=10&q=gorm&tag=go
```

`page` 默认 1，`size` 默认 10、上限 100，越界自动归一化；空结果返回 `[]`。

作者列表复用同一套参数与六字段信封：

```http
GET /api/v1/users/me/posts?page=2&size=10
```

需要登录，只返回当前用户的 `draft` 与 `published` 文章，每项是不含 `content` 的八字段摘要。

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

覆盖注册、重复注册、username/email 登录、枚举防护、缺字段、1MB 请求体上限；第 8 条覆盖文章全流程与受保护接口 401/旧 token/403/404；第 9、10 条覆盖未知路由 404、错误方法 405 与 `X-Request-ID`/`request_id` 回显。评论流程、`/healthz` 冒烟待实现后补入。默认 `go test ./...` 不会运行冒烟。
