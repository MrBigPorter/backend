# 注册接口测试报告

- 测试日期：2026-11-28
- 测试对象：`POST /api/v1/register`
- 环境：macOS (arm64) / Go 1.27.4 / PostgreSQL 18.7（Docker，宿主端口 5433）/ Gin 1.12.0 / GORM 1.31.2
- 服务地址：`http://localhost:8080`
- 测试方式：curl 冒烟（手工，模拟 Postman 请求）+ Go 自动化测试（`go test -race`）

## 一、接口冒烟测试

启动服务后逐条发送请求，记录实际状态码与响应体。

| # | 用例 | 请求体 | 期望 | 实际状态 | 实际响应体 | 结果 |
|---|---|---|---|---|---|---|
| 1 | 正常注册（含大写和首尾空格） | `{"username":" Smoke_Porter ","email":" Smoke@Example.com ","password":"secret123"}` | 201，用户名/邮箱归一化为小写 | 201 | `{"code":0,"message":"ok","data":{"id":2,"username":"smoke_porter","email":"smoke@example.com","created_at":"2026-11-28T21:56:25.017796+08:00"}}` | 通过 |
| 2 | 重复用户名 | `{"username":"smoke_porter","email":"other@example.com","password":"secret123"}` | 409 | 409 | `{"code":40900,"message":"用户名或邮箱已被注册"}` | 通过 |
| 3 | 重复邮箱 | `{"username":"other_name","email":"smoke@example.com","password":"secret123"}` | 409 | 409 | `{"code":40900,"message":"用户名或邮箱已被注册"}` | 通过 |
| 4 | 大小写变体 | `{"username":"SMOKE_PORTER","email":"x@example.com","password":"secret123"}` | 409 | 409 | `{"code":40900,"message":"用户名或邮箱已被注册"}` | 通过 |
| 5 | 缺必填字段 | `{"username":"tester"}` | 400 | 400 | `{"code":40000,"message":"参数不合法"}` | 通过 |
| 6 | 非法 JSON | `not-json` | 400（统一格式，非 Gin 默认响应） | 400 | `{"code":40000,"message":"参数不合法"}` | 通过 |
| 7 | 密码过短 | `{"username":"tester","email":"t@example.com","password":"123"}` | 400 | 400 | `{"code":40000,"message":"参数不合法"}` | 通过 |
| 8 | 用户名含非法字符 | `{"username":"<script>","email":"t@example.com","password":"secret123"}` | 400 | 400 | `{"code":40000,"message":"参数不合法"}` | 通过 |
| 9 | 邮箱格式错误 | `{"username":"tester","email":"not-an-email","password":"secret123"}` | 400 | 400 | `{"code":40000,"message":"参数不合法"}` | 通过 |

复现命令（用例 1）：

```bash
curl -i -X POST http://localhost:8080/api/v1/register \
  -H 'Content-Type: application/json' \
  -d '{"username":" Smoke_Porter ","email":" Smoke@Example.com ","password":"secret123"}'
```

9 条冒烟用例全部符合预期。

## 二、数据库验证

注册成功后直连数据库检查落库结果：

```sql
SELECT id, username, email, left(password, 7) AS hash_prefix, length(password) AS hash_len
FROM users WHERE username = 'smoke_porter';
```

```
 id |   username   |       email       | hash_prefix | hash_len
----+--------------+-------------------+-------------+----------
  2 | smoke_porter | smoke@example.com | $2a$10$     |       60
```

结论：

- 用户名、邮箱已归一化（trim + 小写）
- password 列存的是 bcrypt 哈希（`$2a$10$` 前缀，60 字符），不是明文
- 同一用户名只有一条记录

## 三、自动化测试

执行：

```bash
cd go/homework4
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./...
```

结果：`blog/service` 与 `blog/handlers` 全部通过（`ok`），无 `DATA RACE`。

### 3.1 service 层（含数据库）

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestRegisterSuccess` | 注册成功、归一化、密码哈希可校验 | PASS |
| `TestRegisterDuplicateUsername` | 用户名重复 → `ErrUsernameTaken` | PASS |
| `TestRegisterDuplicateEmail` | 邮箱重复 → `ErrEmailTaken` | PASS |
| `TestRegisterCaseInsensitive` | 大小写变体视为同一用户 | PASS |
| `TestRegisterTrimmedVariant` | 首尾空格归一化后冲突 | PASS |
| `TestRegisterInvalidInput` | 用户名太短/含中文、邮箱无 `@`/域名无点、密码过短/超 72 字节（6 个子用例） | PASS |
| `TestRegisterConcurrent` | 两 goroutine 同名并发，恰好 1 成功 1 冲突（唯一索引兜底） | PASS |
| `TestRegisterQueryError` | 连接池关闭后返回错误，不误判为可注册 | PASS |
| `TestMapUniqueViolation` | 23505 按约束名映射 username/email/未知约束/非 23505（5 个子用例） | PASS |
| `TestValidateRegisterInput` | 校验函数表驱动 11 个子用例 | PASS |

### 3.2 handler 层（httptest 走完整链路）

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestRegisterHandlerSuccess` | 201、`code=0`、字段仅 id/username/email/created_at、无 password | PASS |
| `TestRegisterHandlerDuplicate` | 先 201 后 409、`code=40900`、统一文案 | PASS |
| `TestRegisterHandlerBadRequest` | 非法 JSON/缺字段/短密码/非法用户名/邮箱格式错误（5 个子用例）→ 400/40000 | PASS |
| `TestRegisterHandlerInternalError` | 关闭连接池 → 500/50000，响应不含内部细节 | PASS |

## 四、未覆盖说明

- 500 分支没有放进 curl 冒烟：需要停掉数据库才能触发，属于破坏性操作；由 `TestRegisterHandlerInternalError` 自动化覆盖。
- 注册限流、请求体大小限制不在迭代 0 范围（见 `openspec/changes/add-user-registration/proposal.md` 的 Non-Goals）。
