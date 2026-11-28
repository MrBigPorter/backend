# 接口文档

统一前缀 `/api/v1`。业务接口的完整形态在迭代 4–5 稳定，下表标注引入迭代。

## 一、通用约定

**认证**：需要登录的接口带请求头 `Authorization: Bearer <token>`。JWT 24 小时有效，载荷含 `user_id`、`username`、`role`。

**成功返回**：

```json
{"code":0,"message":"ok","data":{...}}
```

**失败返回**：

```json
{"code":40300,"message":"只有作者可以修改","request_id":"..."}
```

| code | HTTP | 含义 |
|---|---|---|
| 40000 | 400 | 参数错误 |
| 40100 | 401 | 未认证 / token 无效 |
| 40300 | 403 | 无权限 |
| 40400 | 404 | 资源不存在 |
| 40900 | 409 | 唯一约束冲突 |
| 42900 | 429 | 限流 |
| 50000 | 500 | 内部错误 |
| 50301 | 503 | 依赖不可用 |
| 50400 | 504 | 请求超时 |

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

{"username":"porter","password":"123456"}
```

```json
{"code":0,"message":"ok","data":{"token":"eyJ..."}}
```

- 401 用户名或密码错误（不区分具体原因）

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
  -d '{"username":"porter","password":"123456"}' | jq -r '.data.token')

curl -s $BASE/posts
curl -s -X POST $BASE/posts -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"第一篇","content":"hello"}'
curl -s $BASE/posts/1
curl -s -X PUT $BASE/posts/1 -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"改标题","content":"改内容"}'
curl -s -X DELETE $BASE/posts/1 -H "Authorization: Bearer $TOKEN"
```
