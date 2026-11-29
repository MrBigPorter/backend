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

错误码含义、401 的两种文案、503 与 401 的区别见 **[errors.md](errors.md)**，本文不重复。`request_id` 是迭代 1 的目标字段，当前尚未输出。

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

### 创建文章（迭代 0）

```http
POST /api/v1/posts
Authorization: Bearer <token>

{"title":"第一篇","content":"hello"}
```

- 401 无 token / token 无效
- 400 标题或内容为空

### 更新/删除（迭代 0）

- 作者本人：200
- 其他登录用户：403
- 文章不存在：404
- 未登录：401

### 分页（迭代 3）

```http
GET /api/v1/posts?page=2&size=10&q=gorm&tag=go
```

`page` 默认 1，`size` 默认 10、上限 100，越界自动归一化；空结果返回 `[]`。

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

覆盖注册、重复注册、username/email 登录、枚举防护、缺字段、1MB 请求体上限；受保护接口 401 等中间件挂上业务路由后补。默认 `go test ./...` 不会运行冒烟。
