# 迭代 0 测试报告

- 测试日期：2026-11-28（注册）、2026-11-29（请求体上限、JWT、登录 service）、2026-11-30（文章 CRUD）
- 测试对象：`POST /api/v1/register`、全局 1MB 请求体限制（BodyLimit）、JWT 签发与解析（`pkg/token`）、登录 service（`AuthService.Login`）、登录 HTTP 接口、鉴权中间件、文章 CRUD（`PostService`、`/api/v1/posts`）、端到端冒烟（`smoke/`）
- 环境：macOS (arm64) / Go 1.27.4 / PostgreSQL 18.7（Docker，宿主端口 5433）/ Gin 1.12.0 / GORM 1.31.2
- 服务地址：`http://localhost:8080`
- 测试方式：curl 冒烟（手工，模拟 Postman 请求）+ Go 自动化测试（`go test`）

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

## 四、请求体上限（BodyLimit，2026-11-29）

### 4.1 自动化测试

执行：

```bash
go test -count=1 ./middleware -run TestBodyLimit -v
```

结果：

```
=== RUN   TestBodyLimit
=== RUN   TestBodyLimit/正常大小
=== RUN   TestBodyLimit/超过1MB
=== RUN   TestBodyLimit/超限后恢复
--- PASS: TestBodyLimit (0.00s)
    --- PASS: TestBodyLimit/正常大小 (0.00s)
    --- PASS: TestBodyLimit/超过1MB (0.00s)
    --- PASS: TestBodyLimit/超限后恢复 (0.00s)
PASS
ok  	blog/middleware	0.330s
```

| 子用例 | 请求体 | 期望 | 实际 | 结果 |
|---|---|---|---|---|
| 正常大小 | `{"name":"porter"}` | 200 | 200 | 通过 |
| 超过1MB | `{"pad":"<2MB 的 a>"}` | 400 | 400 | 通过 |
| 超限后恢复 | `{"name":"porter"}` | 200 | 200 | 通过 |

测试使用独立的 Gin engine 和 `/test` 路由，handler 内调用 `ShouldBindJSON` 触发读取；不依赖数据库，也不需要 `TEST_DATABASE_URL`。最后一个子用例证明超限请求后服务仍能处理正常请求。

### 4.2 手工冒烟

生成约 2MB 的 JSON 并发送：

```bash
python3 -c 'import json; print(json.dumps({"username":"biguser","password":"123456","email":"big@example.com","pad":"a"*2000000}))' > /tmp/big.json

curl -si -X POST http://localhost:8080/api/v1/register \
  -H 'Content-Type: application/json' \
  --data-binary @/tmp/big.json
```

实际响应头（节选）：

```http
Content-Length: 42
Connection: close
```

实际响应体：

```json
{"code":40000,"message":"参数不合法"}
```

随后发送正常注册请求，返回 `code=0` 和 `id=8`，服务未退出、仍可正常处理请求。

- `400 / 40000`：超过 1MB，绑定失败被映射为参数不合法
- `Connection: close`：`MaxBytesReader` 超限后通知服务器关闭连接，属预期行为
- `Content-Length: 42`：正好是上述错误 JSON 的字节数

### 4.3 结论

全局 BodyLimit 已通过 `router.New` 挂载，正常请求不受影响；超过 1MB 的请求返回 4xx，且不会拖垮后续请求。

## 五、JWT 签发与解析（pkg/token，2026-11-29）

### 5.1 自动化测试

执行：

```bash
go test -count=1 ./pkg/token -v
```

结果：

```
=== RUN   TestSignParseRoundTrip
--- PASS: TestSignParseRoundTrip (0.00s)
=== RUN   TestParseRejectsInvalid
=== RUN   TestParseRejectsInvalid/错误密钥
=== RUN   TestParseRejectsInvalid/篡改_token
=== RUN   TestParseRejectsInvalid/已过期
=== RUN   TestParseRejectsInvalid/issuer_不符
=== RUN   TestParseRejectsInvalid/缺少_exp
=== RUN   TestParseRejectsInvalid/缺少_iat
=== RUN   TestParseRejectsInvalid/user_id_为_0
=== RUN   TestParseRejectsInvalid/alg_none
=== RUN   TestParseRejectsInvalid/非法格式
--- PASS: TestParseRejectsInvalid (0.00s)
    --- PASS: TestParseRejectsInvalid/错误密钥 (0.00s)
    --- PASS: TestParseRejectsInvalid/篡改_token (0.00s)
    --- PASS: TestParseRejectsInvalid/已过期 (0.00s)
    --- PASS: TestParseRejectsInvalid/issuer_不符 (0.00s)
    --- PASS: TestParseRejectsInvalid/缺少_exp (0.00s)
    --- PASS: TestParseRejectsInvalid/缺少_iat (0.00s)
    --- PASS: TestParseRejectsInvalid/user_id_为_0 (0.00s)
    --- PASS: TestParseRejectsInvalid/alg_none (0.00s)
    --- PASS: TestParseRejectsInvalid/非法格式 (0.00s)
PASS
ok  	blog/pkg/token	0.351s
```

| 用例 | 覆盖点 | 结果 |
|---|---|---|
| `TestSignParseRoundTrip` | 签发后解析，`user_id`/`username`/`ver`/`iss` 一致，`exp` 约 24 小时后 | PASS |
| 错误密钥 | 换一把密钥验签失败 | PASS |
| 篡改 token | 尾部追加字符，签名校验失败 | PASS |
| 已过期 | `exp` 在过去，解析失败 | PASS |
| issuer 不符 | `iss=other`，被 `WithIssuer("blog")` 拒绝 | PASS |
| 缺少 exp | 无过期时间，被 `WithExpirationRequired()` 拒绝 | PASS |
| 缺少 iat | 无签发时间，自定义检查拒绝 | PASS |
| user_id 为 0 | 自定义检查拒绝 | PASS |
| alg none | 无签名 token，被 `WithValidMethods` 拒绝 | PASS |
| 非法格式 | `not-a-token`，解析失败 | PASS |

### 5.2 结论

`pkg/token` 的签发/解析契约符合设计：只接受 HS256、`issuer=blog`、带 `exp`/`iat` 且 `user_id != 0` 的 token；过期、篡改、换密钥、`alg=none` 均无法通过。测试只依赖字符串密钥，不连接数据库，也不需要 `TEST_DATABASE_URL`。

## 六、登录 service（2026-11-29）

### 6.1 自动化测试

执行：

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./service
```

结果：

```text
ok  	blog/service	16.995s
```

覆盖率：

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -count=1 -cover ./service
```

```text
ok  	blog/service	2.488s	coverage: 94.4% of statements
```

### 6.2 用例

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestLoginSuccess` | username 登录成功、token 非空、用户信息正确、版本 0 → 1 | PASS |
| `TestLoginFail` | 用户名存在密码错、邮箱存在密码错、用户名不存在、邮箱不存在，四种均返回 `ErrInvalidCredentials` 且无结果（4 个子用例） | PASS |
| `TestLoginSuccessVariants` | username、email、带空格和大写、邮箱带空格和大写（4 个子用例） | PASS |
| `TestLoginInvalidInput` | 空账号、空密码、73 字节密码均返回 `ErrInvalidInput`（3 个子用例） | PASS |
| `TestLoginPassword72` | 正好 72 字节密码可注册并登录成功 | PASS |
| `TestLoginVersionIncrement` | 注册版本 0、失败不变、连续两次成功 1 → 2 | PASS |
| `TestLoginDatabaseError` | 关闭连接池后登录返回数据库错误，不误判为 401 | PASS |

### 6.3 结论

登录 service 覆盖成功、凭据失败、输入校验、版本递增和数据库故障五类路径；账号枚举的四种失败返回同一错误，未知账号也执行 dummy bcrypt。test 使用 `blog_test` 库并在每个用例前清表，不触碰开发库。

## 七、登录 handler（2026-11-29）

### 7.1 自动化测试

执行：

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./handlers
```

结果：

```text
ok  	blog/handlers	7.946s
```

### 7.2 用例

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestLoginHandlerSuccess` | 200、`code=0`、token 非空、user 仅 id/username/email/created_at、无 password、`Cache-Control: no-store`、account 带空格和大写仍能登录 | PASS |
| `TestLoginHandlerIndistinguishableFailures` | 用户名存在密码错、邮箱存在密码错、用户名不存在、邮箱不存在，四种均 401/40100 且响应体逐字节相同（4 个子用例） | PASS |
| `TestLoginHandlerBadRequest` | 非法 JSON、缺 account、缺 password、空 account、密码 73 字节（5 个子用例）→ 400/40000 | PASS |
| `TestLoginHandlerInternalError` | 关闭连接池 → 500/50000，响应不含 `sql`/`closed` 等内部细节 | PASS |

### 7.3 手工冒烟（任务 5.6）

对运行中的服务用 curl 验证文档与实际响应一致：

| 用例 | 请求 | 实际 | 结果 |
|---|---|---|---|
| username 登录 | `{"account":"curltest8479","password":"secret123"}` | 200，`Cache-Control: no-store`，返回 token + user | 通过 |
| email 登录（大写+空格） | `{"account":"curltest8479@EXAMPLE.com ","password":"secret123"}` | 200 | 通过 |
| 密码错误 | `{"account":"curltest8479","password":"wrong"}` | 401 `{"code":40100,"message":"用户名或密码错误"}` | 通过 |
| 缺字段 | `{"account":"curltest8479"}` | 400 `{"code":40000,"message":"参数不合法"}` | 通过 |
| 密码 73 字节 | 73 个 `a` | 400 `{"code":40000,"message":"参数不合法"}` | 通过 |

### 7.4 结论

登录接口的 HTTP 契约与 [api.md](api.md)、[errors.md](errors.md) 一致：成功响应带 token 与用户信息且不泄露密码，失败响应不区分账号是否存在，内部错误只记日志。handler 测试同样使用独立 schema（`handlers_test`），与 service 测试并行时不互相清表。

## 八、鉴权中间件（RequireAuth，2026-11-29）

### 8.1 自动化测试

执行：

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./middleware
```

结果：

```text
ok  	blog/middleware	2.778s
```

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestRequireAuthPass` | 合法 token 放行，handler 拿到 `user_id`/`username` | PASS |
| `TestRequireAuthRejects` | 缺头、非 Bearer、只有 Bearer、篡改、错密钥、过期、版本旧、用户已删，8 个子用例均 401/40100 且响应体逐字节相同 | PASS |
| `TestRequireAuthDatabaseError` | 关闭连接池 → 503/50301，不误判为 401 | PASS |
| `TestRequireAuthLatency` | 串行 1000 次，P99 < 5ms 的宽松阈值 | PASS |
| `TestBodyLimit` | 原有请求体上限用例未受影响 | PASS |

### 8.2 压力测试

执行：

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -run '^$' -bench 'Benchmark(RequireAuth|NoAuth|VersionQuery)$' \
  -benchtime=2s -cpu 1,4 ./middleware
```

| 基准 | 1 CPU | 4 CPU | 说明 |
|---|---|---|---|
| `BenchmarkRequireAuth` | 224 µs/op | 127 µs/op | 完整中间件 + 空 handler，并发 |
| `BenchmarkNoAuth` | 2.4 µs/op | 1.1 µs/op | 基线：同样 handler 不挂中间件 |
| `BenchmarkVersionQuery` | 234 µs/op | 245 µs/op | 只跑 `SELECT token_version WHERE id = ?` |

串行延迟（`TestRequireAuthLatency`，1000 次）：

```text
P50=226.208µs P99=434.792µs max=841.958µs
```

解读：

- 中间件附加开销基本等于那次版本查询（约 0.23ms），验签和上下文注入在微秒级
- 串行 P99 0.43ms，低于设计目标 1ms；4 并发下吞吐翻倍，没有明显锁争用
- 结论：**保持每请求查库**，不引入缓存；若后续受保护接口 QPS 增大，按 design 记录把 `token_version` 缓存列入迭代 3 的 Redis 项

### 8.3 结论

中间件行为符合 spec：身份注入正确，401 与 503 语义分开，数据库错误不会伪装成登录失效。性能数据支持当前“每请求一次主键查询”的方案。

## 九、登录集成验收（第 7 阶段，2026-11-29）

### 9.1 冒烟测试

服务用 `go run .`（或 `air`）启动、连开发库；冒烟用 Go 测试直连真实 HTTP 与数据库：

```bash
SMOKE_BASE_URL=http://localhost:8080 \
  go test -tags smoke -count=1 -v ./smoke
```

结果：

```text
--- PASS: TestSmoke (0.28s)
    --- PASS: TestSmoke/注册 (0.06s)
    --- PASS: TestSmoke/重复注册 (0.00s)
    --- PASS: TestSmoke/username_登录 (0.05s)
    --- PASS: TestSmoke/邮箱登录 (0.06s)
    --- PASS: TestSmoke/枚举防护 (0.10s)
    --- PASS: TestSmoke/缺字段 (0.00s)
    --- PASS: TestSmoke/超过_1MB (0.00s)
PASS
ok  	blog/smoke	0.725s
```

| # | 检查 | 期望 | 结果 |
|---|---|---|---|
| 1 | 注册（首尾空格 + 大写） | 201，用户名/邮箱归一化，响应无 password | 通过 |
| 2 | 重复注册 | 409 / 40900，统一文案 | 通过 |
| 3 | username 登录 | 200，`Cache-Control: no-store`，token 非空 | 通过 |
| 4 | 邮箱登录（大写 + 空格） | 200 | 通过 |
| 5 | 枚举防护 | 用户存在密码错、用户不存在，均 401/40100 且 body 逐字节相同 | 通过 |
| 6 | 缺 password | 400 / 40000 | 通过 |
| 7 | 2MB 请求体 | 400 / 40000 | 通过 |

每次运行使用唯一用户名 `smoke_<UnixNano>`，不会和历史数据冲突；冒烟在开发库留下 `smoke_*` 用户，属预期。默认 `go test ./...` 不编译、不运行冒烟，必须显式 `-tags smoke` 并先启动服务。

### 9.2 枚举时间采样（7.3）

对运行中的服务，分别用「已存在账号 + 错密码」和「不存在账号 + 错密码」各请求 20 次，记录 `curl -o /dev/null -w '%{time_total}'`：

| 场景 | 中位数 | 最小 | 最大 |
|---|---|---|---|
| 账号存在、密码错 | 51.134 ms | 50.844 ms | 52.912 ms |
| 账号不存在 | 51.235 ms | 50.888 ms | 78.798 ms |

中位数相差约 0.1 ms（0.2%），在噪声范围内。不存在账号也会执行 dummy bcrypt，耗时与真实密码比较基本一致，不构成稳定的账号枚举信号；单次最大值受调度影响，不能作为通道依据。

### 9.3 token_version 校验（7.4）

新注册用户后，每次操作再用 psql 查 `users.token_version`：

```bash
docker exec blog-db psql -U blog -d blog -tAc \
  "SELECT token_version FROM users WHERE username='enum_1795961432'"
```

| 步骤 | token_version |
|---|---|
| 注册后 | 0 |
| 失败登录后（密码错） | 0 |
| 第一次成功登录 | 1 |
| 第二次成功登录 | 2 |

只有成功登录才原子自增，失败登录不影响已有 token，与单端登录规格一致。

### 9.4 结论

注册与登录链路在真实进程、真实数据库上通过：归一化、错误码、枚举防护、`no-store` 与 1MB 上限均符合 [api.md](api.md) 与 [errors.md](errors.md)。

未覆盖：连续两次登录后旧 token 401、新 token 放行——需要中间件挂到业务路由，已在文章 CRUD 阶段补齐，见第十节。

## 十、文章 CRUD（2026-11-30）

### 10.1 自动化测试

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./...
```

结果：`handlers`、`service`、`middleware`、`pkg/token` 全部 ok，无 DATA RACE。文章相关覆盖：

| 层 | 覆盖 |
|---|---|
| service | `post.go` 五个方法 100%；标题 trim/长度、内容原文、空列表、404/403、重复删除、并发删除、数据库故障 |
| handler | 创建 201（7 字段、username、伪造 user_id 被忽略）、400 矩阵、列表 `[]` 与倒序、详情 404/非法 id 400、局部更新、删除与重复删除、401/403/404/500、受保护接口数据库故障 503 |

### 10.2 冒烟测试

服务用 `go run .` 启动、连开发库：

```bash
SMOKE_BASE_URL=http://localhost:8080 \
  go test -tags smoke -count=1 -v ./smoke
```

结果：

```text
--- PASS: TestSmoke (0.46s)
    --- PASS: TestSmoke/注册 (0.08s)
    --- PASS: TestSmoke/重复注册 (0.00s)
    --- PASS: TestSmoke/username_登录 (0.05s)
    --- PASS: TestSmoke/邮箱登录 (0.05s)
    --- PASS: TestSmoke/枚举防护 (0.10s)
    --- PASS: TestSmoke/缺字段 (0.00s)
    --- PASS: TestSmoke/超过_1MB (0.00s)
    --- PASS: TestSmoke/文章流程 (0.17s)
PASS
ok  	blog/smoke	0.918s
```

第 8 条「文章流程」检查项：

| # | 检查 | 期望 | 结果 |
|---|---|---|---|
| 1 | 无 token 创建 | 401 / 40100 | 通过 |
| 2 | 旧 token（第 3 条登录后已被挤掉）创建 | 401 / 40100 | 通过 |
| 3 | 新 token 创建，请求体伪造 `user_id` | 201，`user_id`/`username` 均为作者，title trim、content 原文 | 通过 |
| 4 | 公开列表 | 200，包含刚创建的文章 | 通过 |
| 5 | 公开详情 | 200 | 通过 |
| 6 | 非作者更新 / 删除 | 403 / 40300 | 通过 |
| 7 | 作者局部更新 title | 200，title 更新、content 不变 | 通过 |
| 8 | 2MB 请求体创建 | 400 / 40000 | 通过 |
| 9 | 作者删除 | 200；再查 404；重复删除 404 | 通过 |

### 10.3 结论

文章 CRUD 在真实进程与真实数据库上通过：作者只取自 token（伪造 `user_id` 无效）、公开读不要求登录、404 先于 403、局部更新语义、删除后重复操作 404，均符合 [api.md](api.md) 与文章错误矩阵。冒烟会在开发库留下 `smoke_*` 用户与文章数据，属预期。

## 十一、未覆盖说明

- 500 分支没有放进 curl 冒烟：需要停掉数据库才能触发，属于破坏性操作；由 `TestRegisterHandlerInternalError`、`TestPostHandlerReadInternalError`、`TestCommentHandlerInternalError`、`TestListCommentsHandlerInternalError`、`TestPostWriteInternalError` 自动化覆盖。
- 注册限流不在迭代 0 范围（见 `openspec/changes/add-user-registration/proposal.md` 的 Non-Goals）；请求体上限已在登录迭代落地，见第四节。
- 受保护文章接口在数据库故障时返回 503（中间件行为），由 `TestPostHandlerAuthDBUnavailable` 覆盖；公开读接口的 500 由 `TestPostHandlerReadInternalError` 覆盖。

## 十二、错误处理与日志记录（2026-12-01）

### 12.1 自动化测试

```bash
cd go/homework4
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 -p 1 ./...
```

结果：

```text
ok  	blog/db	1.661s
ok  	blog/handlers	35.167s
ok  	blog/middleware	2.292s
ok  	blog/migrations	1.564s
ok  	blog/pkg/logger	1.446s
ok  	blog/pkg/token	1.449s
ok  	blog/router	1.624s
ok  	blog/service	18.373s
```

无 `DATA RACE`。业务表测试建表统一走 `migrations.Up`：service 的 auth/post/comment helper 清空 `comments, posts, users`；handler 每次重建 `handlers_test` schema 后跑迁移；middleware 只依赖 `users`，仍在独立 schema 中用 `AutoMigrate`。

本轮新增覆盖：

| 层 | 测试 | 覆盖点 | 结果 |
|---|---|---|---|
| `pkg/logger` | `TestParseFormat` / `TestParseLevel` | text/json、debug/info/warn/error，非法值返回错误 | PASS |
| `pkg/logger` | `TestNewText` / `TestNewJSON` / `TestNewInvalidFormat` | 两种 handler 输出格式、非法格式报错 | PASS |
| `pkg/logger` | `TestNewLevelFilter` | 低于级别的日志被丢弃 | PASS |
| `pkg/logger` | `TestContextRoundTrip` / `TestFromContextFallback` / `TestDiscard` | context 往返、无 logger 回退 `slog.Default()`、Discard 静默 | PASS |
| `middleware` | `TestRequestIDUsesValidHeader` | 合法 `X-Request-ID` 原样沿用 | PASS |
| `middleware` | `TestRequestIDGeneratesWhenMissing` | 缺失时生成 32 位 hex，两次不同 | PASS |
| `middleware` | `TestRequestIDReplacesInvalid` | 空格、尖括号、65 字符、空值都替换 | PASS |
| `middleware` | `TestRequestIDReplacesDuplicateHeaders` | 重复头视为非法，只回一个值 | PASS |
| `middleware` | `TestAccessLogLevels` | 200 Info、404 Warn、500 Error，字段齐全 | PASS |
| `middleware` | `TestAccessLogHandlerUsesSameLogger` | handler 从 context 取到的 logger 带同一 `request_id` | PASS |
| `middleware` | `TestRecoveryReturnsUnifiedJSON` | panic → 500/`50000`，日志含 panic 与 stack，请求 ID 三处一致 | PASS |
| `middleware` | `TestRecoveryAfterResponseWritten` | 已写响应不重复写 body，访问日志记 500 | PASS |
| `middleware` | `TestRecoveryAbortsFollowingHandlers` | panic 后的 handler 执行 0 次（`Abort` 生效） | PASS |
| `router` | `TestRouterNoRoute` | 未知路由 404/`40400`，带 `request_id` | PASS |
| `router` | `TestRouterMethodNotAllowed` | 路径存在、方法错误 405/`40500` | PASS |
| `router` | `TestRouterPanicIsUnifiedJSON` | panic 500/`50000` | PASS |
| `db` | `TestWithSlogLoggerParameterizedSQL` | 日志含 `component=gorm` 与 `$1`，不含真实参数值 | PASS |
| `db` | `TestWithSlogLoggerSlowQuery` | Warn 级别快查询静默，`pg_sleep(0.25)` 记 WARN | PASS |
| `db` | `TestWithSlogLoggerError` | SQL 错误记 ERROR | PASS |
| `service` | `TestMapCommentCreateError` | 文章外键 → `ErrPostNotFound`；用户外键、23505、非 PG 错误原样返回；包装错误可识别（6 个子用例） | PASS |
| `service` | `TestMapCommentCreateErrorWithRealForeignKey` | 真实约束名验证文章/用户外键区分 | PASS |
| `service` | `TestCreateCommentMapsForeignKeyRace` | GORM 回调模拟「查完文章后被删」，返回 `ErrPostNotFound` | PASS |
| `migrations` | `TestMigrationUpDownUp` | 独立 schema `migrations_test`：表、级联外键、4 个索引、2 个 CHECK、`status` 默认值；up → down 1 → up | PASS |

### 12.2 手工验证

未知路由与错误方法：

```bash
curl -si -H 'X-Request-ID: trace-404' localhost:8080/api/v1/nope
curl -si -H 'X-Request-ID: trace-405' -X DELETE localhost:8080/api/v1/login
```

```http
HTTP/1.1 404 Not Found
X-Request-Id: trace-404
{"code":40400,"message":"资源不存在","request_id":"trace-404"}

HTTP/1.1 405 Method Not Allowed
Allow: POST
X-Request-Id: trace-405
{"code":40500,"message":"方法不允许","request_id":"trace-405"}
```

对应访问日志（同一个请求 ID）：

```text
level=WARN msg=http_request request_id=trace-404 component=http method=GET path=/api/v1/nope status=404 ...
level=WARN msg=http_request request_id=trace-405 component=http method=DELETE path=/api/v1/login status=405 ...
```

GORM 同 logger：

```text
level=INFO msg="SQL executed" component=gorm trace.duration=1.121ms trace.sql="SELECT * FROM \"users\" WHERE \"users\".\"id\" = $1$" trace.rows=1
```

慢查询超过 200ms 记 WARN；dev 为 text/info，prod 为 JSON/warn，可通过 `LOG_LEVEL`/`LOG_FORMAT` 覆盖。

### 12.3 冒烟测试

```bash
SMOKE_BASE_URL=http://localhost:8080 go test -tags smoke -count=1 -v ./smoke
```

结果：

```text
--- PASS: TestSmoke (0.49s)
    --- PASS: TestSmoke/未知路由统一_404 (0.00s)
    --- PASS: TestSmoke/错误方法统一_405 (0.00s)
```

冒烟所有请求现在固定携带 `X-Request-ID: smoke-request-id`，新增两条断言：404/405 的响应头 `X-Request-Id` 与响应体 `request_id` 均等于入站值。

### 12.4 已知边界

- SQL 日志暂不带 `request_id`：service 尚未接收 `context.Context`，列为迭代 2。
- prod `LOG_LEVEL=warn` 会隐藏 2xx 访问日志；需要全量访问日志时临时设 `LOG_LEVEL=info`。
- panic 的 HTTP 路径未放进 curl 冒烟（需要专门路由），由 `router`/`middleware` 自动化测试覆盖。
- 评论、`/healthz`、优雅关闭的测试结果见第十三、十四节；`/readyz` 留到迭代 6。

## 十三、评论 CRUD（2026-12-01）

### 13.1 自动化测试

```bash
cd go/homework4
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 -p 1 ./...
```

本轮相关包结果（全量包均 ok，无 `DATA RACE`）：

```text
ok  	blog/handlers	44.674s
ok  	blog/service	18.234s
```

service 层（`service/comment_test.go`，11 个）：

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestCreateComment` | 内容 trim、状态固定 `approved`、ID/CreatedAt 回填、落库一致 | PASS |
| `TestCreateCommentInvalidContent` | 空串、纯空白、换行制表符、1001 字符 → `ErrInvalidInput`，均不落库 | PASS |
| `TestCreateCommentLengthBoundary` | 1000 个汉字（rune 计数）允许 | PASS |
| `TestCreateCommentPostNotFound` | 文章不存在 → `ErrPostNotFound`，不落库 | PASS |
| `TestListCommentsByPost` | 只返回 `approved` 且未软删除；按文章隔离；`Preload("User")` 带回 username | PASS |
| `TestListCommentsOrder` | 按 `created_at ASC` 返回 | PASS |
| `TestListCommentsEmpty` | 空结果是 `[]` 而非 `null` | PASS |
| `TestListCommentsPostNotFound` | 文章不存在 → `ErrPostNotFound` | PASS |
| `TestDeleteComment` | 非作者 403；作者软删除且 `deleted_at` 写入；重复删除/不存在 404 | PASS |
| `TestDeleteCommentConcurrent` | 两个 goroutine 同时删除，恰好一个成功、一个 404 | PASS |
| `TestDeletePostCascadesComments` | 硬删除文章后评论被 `ON DELETE CASCADE` 带走 | PASS |

handler 层（`handlers/comment_test.go` + `handlers/handler_edge_test.go`，15 个）：

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestCreateCommentHandler` | 201、六字段响应、trim、作者取自 token、不暴露 `status` | PASS |
| `TestCreateCommentHandlerBadRequest` | 路径 id 非数字/0/负数、缺 content、空白、1001 字符、非法 JSON、空体、内容校验先于文章存在性（10 个子用例） | PASS |
| `TestCreateCommentHandlerUnauthorized` | 无 token → 401/`40100` | PASS |
| `TestCreateCommentHandlerPostNotFound` | 文章不存在 → 404/`40400` | PASS |
| `TestListCommentsHandler` | 公开可读、只含 approved、按时间排序、username 正确、每条不带 `status` | PASS |
| `TestListCommentsEmptyHandler` | `data` 为 `[]` | PASS |
| `TestListCommentsHandlerBadRequest` | 路径 id 非法 → 400/`40000` | PASS |
| `TestListCommentsHandlerPostNotFound` | 文章不存在 → 404/`40400` | PASS |
| `TestDeleteCommentHandler` | 未登录 401、id 非法 400、非作者 403、作者 200 且无 `data`、库内为软删除 | PASS |
| `TestPublicReadIgnoresBadToken` | 文章/评论公开读带坏 token 仍 200 | PASS |
| `TestCreateCommentIgnoresForgedFields` | 请求体伪造 `user_id`/`post_id`/`status`/`username` 全部忽略，作者与状态由服务端决定 | PASS |
| `TestCommentHandlerOldToken` | 二次登录后旧 token 因 `token_version` 递增返回 401，新 token 201 | PASS |
| `TestCommentHandlerInternalError` | 重命名 comments 表制造 DB 故障：创建/删除 → 500 且文案为「服务器内部错误」 | PASS |
| `TestListCommentsHandlerInternalError` | 关闭连接池后公开列表 → 500 | PASS |
| `TestPostWriteInternalError` | 重命名 posts 表：文章创建/更新/删除 → 500 | PASS |

### 13.2 冒烟测试

```bash
SMOKE_BASE_URL=http://localhost:18081 go test -tags smoke -count=1 -v ./smoke
```

结果：

```text
--- PASS: TestSmoke (0.64s)
    --- PASS: TestSmoke/评论流程 (0.18s)
    --- PASS: TestSmoke/健康检查 (0.00s)
    ...（全部 12 个子用例 PASS）
```

评论冒烟覆盖：无 token 401、空白内容 400、1001 字符 400、文章不存在 404、两条评论按发表顺序返回、伪造 `user_id`/`status` 被忽略、非作者删除 403、作者删除 200、删除后列表不可见、重复删除 404、删除带评论文章 200 且评论级联消失。

### 13.3 结论

评论三个接口的成功与失败矩阵全部有自动化覆盖；service 并发删除、外键竞态和 handler DB 故障路径均已验证。已知边界：`status` 审核流未开放（40900 预留），评论列表暂不分页，均按 roadmap 留到后续迭代。

## 十四、生产基线：健康检查与优雅关闭（2026-12-02）

### 14.1 健康检查自动化

`handlers/health_test.go`（3 个）：

| 测试 | 覆盖点 | 结果 |
|---|---|---|
| `TestHealthHandlerOK` | DB 正常 → 200、`code=0`、`data.status=ok` | PASS |
| `TestHealthHandlerDatabaseDown` | 关闭连接池 → 503/`50301`、无 `data`、响应不含内部错误 | PASS |
| `TestHealthHandlerIgnoresAuthorization` | 带伪造 Bearer → 仍 200（healthz 不挂鉴权） | PASS |

### 14.2 健康检查冒烟

正常路径随 `TestSmoke/健康检查` 一起跑：200、`request_id` 响应头与响应体一致、伪造 token 仍 200、`POST /healthz` → 405/`40500`、带查询参数仍 200。

故障路径（与正常冒烟互斥，停库单跑）：

```bash
docker compose stop db
SMOKE_BASE_URL=http://localhost:18081 SMOKE_HEALTHZ_DOWN=1 \
  go test -tags smoke -count=1 -run TestHealthzDatabaseDown -v ./smoke
docker compose start db
```

结果：

```text
--- PASS: TestHealthzDatabaseDown (0.00s)
```

断言 503/`50301`、`message=服务器不可用`、无 `data`、响应中不含 `sql`/`dial`/`connection`/`refused`/`postgres`/`gorm`/`password`；恢复数据库后 `/healthz` 回到 200。

### 14.3 优雅关闭复现

用同一份慢上传请求（900KB）在请求进行中发送 `SIGTERM`，对比改前（8.1 之前）与改后：

| 观察点 | 改前（普通 `ListenAndServe`） | 改后（`http.Server` + `Shutdown`） |
|---|---|---|
| 在途请求 | `curl` 退出码 55（Broken pipe），HTTP 000 | `curl` 退出码 0，HTTP 201 |
| 进程退出码 | 143（128+15，被信号直接杀掉） | 0 |
| 日志 | 无关闭记录 | 「收到退出信号，开始优雅关闭」→「server 已退出」 |

改后实际输出（节选）：

```text
[new] curl 退出码=0
[new] curl=201
[new] app 退出码=0
time=... level=INFO msg=收到退出信号，开始优雅关闭
time=... level=INFO msg="server 已退出"
```

验证顺序符合设计：停止接收新连接 → 等在途请求完成 → 最多 10 秒 → 关闭数据库连接池 → 正常退出。演示用的二进制和脚本放在 `/tmp`，不入库。

### 14.4 结论

`/healthz` 的 200/503 两条路径、免鉴权与不泄露内部细节均有自动化与冒烟双重覆盖；优雅关闭从「请求被切断、退出码 143」变为「在途请求完成、退出码 0」。

已知边界：`/readyz` 留到迭代 6；8.2 的 `serve(ctx, srv)` 抽取为可选任务，未做。

## 十五、迭代 2 回归与对抗性验收（2026-12-04）

- 测试对象：文章生命周期（`draft`/`published`、软删除、浏览量）、`/users/me/posts`、文章与评论的可见性、观测链路、进程生命周期
- 环境：macOS (arm64) / Go 1.27.4 / PostgreSQL 18.7（Docker，宿主端口 5433）/ 服务连独立测试库 `blog_test`（schema version 4）
- 数据隔离：`TEST_DATABASE_URL` 与探针的 `DATABASE_URL` 都只指向 `blog_test`；probe 脚本与输出放 `/tmp`，不入库

### 15.1 全量自动化回归（6.1、6.7、6.12）

```text
$ TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make verify
ok  	blog/config	1.481s
ok  	blog/db	3.077s
ok  	blog/handlers	62.409s
ok  	blog/internal/app	3.210s
ok  	blog/middleware	4.686s
ok  	blog/migrations	3.703s
ok  	blog/models	3.871s
ok  	blog/pkg/counter	4.258s
ok  	blog/pkg/logger	3.924s
ok  	blog/pkg/logqueue	2.658s
ok  	blog/pkg/response	2.394s
ok  	blog/pkg/token	2.292s
ok  	blog/repository	7.053s
ok  	blog/router	2.660s
ok  	blog/service	22.997s
```

- **6.1 并发计数与发布**：`TestPublicGetConcurrent100CountsExactly`（100 并发详情 → pending=100，flush 后 DB=100）、`TestPublishPostConcurrent`（20 并发只迁移一次）、`TestUpdatePostConcurrent`（50 轮不丢字段），`-race` 通过。
- **6.7 依赖故障**：`service.TestPostDatabaseError` 扩到 Create/List/Get/Update/Delete/Publish/GetMine/ListMine，关池后不误判 404/403/400；`handlers.TestPostHandlerAuthDBUnavailable` 对六条受保护路径断言 503/50301 且不泄露 SQL；`TestPostWriteInternalError` 含 publish 的 500/50000；`TestFlushViewsFailureRequeuesBatch` 验证 flush 失败整批回加、下轮不丢不重。
- **6.12 并发交叉**：`service/post_crossover_test.go` 四个用例各 50 轮屏障同步，publish/delete、update/delete 只允许 nil 或 `ErrPostNotFound`；delete 成功后 `deleted_at` 非空、公开读 404，写操作不让文章复活。

### 15.2 进程生命周期（6.4）

`/tmp/termprobe/probe64.sh` 真实进程探针（数据来自输出摘要）：

```text
db_after_first_flush=10
db_after_kill=10
lost=5
exit_kill9=137
restart_detail_view=11
exit_restart=0
slow_request_code=201
exit_term=0
```

- flush 周期内 `kill -9`：最后一次落库为 10，再 5 次浏览未落库即被杀，丢失 5（≤ 一个 5s 周期），库中计数不为负；重启通过启动 schema 检查，详情返回 11（DB 10 + 本次 1）。
- 慢 INSERT 在途时 `kill -TERM`：请求正常完成（201），进程退出码 0，日志出现「收到退出信号，开始优雅关闭」→「server 已退出」。

### 15.3 可见性、坏输入与安全复验（6.5、6.6、6.13）

`/tmp/secprobe/probe656613.sh` 共 73 项检查，`PASS=73 FAIL=0`。

| 项目 | 实测结论 |
|---|---|
| IDOR | B 改/删/发布 A 的草稿均 404/40400；A 的已发布均 403/40300；B 走 `/users/me/posts/:id` 读 A 的文章 404；B 给 A 的草稿发评论 404 |
| 可见性控制组 | A 读自己草稿 200；匿名/带 A token 读已发布 200；草稿对外 404 |
| 信息泄露 | 所有 403/404 响应 grep 不到草稿标题/内容标记 |
| 坏输入 | `status` 为 `archived`/空串 → 400/40001；`status` 类型错误、超长 title、空 content、非 JSON → 400/40000；缺失或 `null` → 201 `draft` |
| 坏 id | 0/-1/abc/21 位超大数 × 五条路径共 20 次请求 → 全部 400/40000 |
| token 攻击 | 无 token、`alg=none`、签名篡改、已过期、首次登录旧 token 对三个新接口共 15 次 → 全部 401/40100；有效 token 控制组 200 |
| SQL 注入 | `'; DROP TABLE posts; --` 作 title 原样存储（201）、作 status → 400/40001、作 id → 400/40000；`' OR 1=1 --` 登录 → 401；探测后 `posts` 表仍存在 |

### 15.4 观测链路（6.8）

`/tmp/obsprobe/probe68.sh`，`LOG_FORMAT=json`、`LOG_QUEUE_SIZE=1`，`PASS=16 FAIL=0`：

- 固定 `X-Request-ID` 同时出现在响应头、响应体 `request_id`、访问日志 `http_request`、SQL 日志 `SQL executed`。
- 事务锁 `posts` 5s 制造慢请求：3s 超时返回 504/50400，访问日志 `status=504` 且 request_id 一致。
- 400 并发打满容量 1 的队列：出现 `access_log_dropped_total`，最后一次 `total=4`。
- 日志中没有密码值、token 值或 `Authorization` 头；`password|token` 关键词只命中 SQL 列名。

本轮探针发现并修复一个真实 bug：pgx 的超时错误不满足 `errors.Is(err, context.DeadlineExceeded)`，慢请求被映射成 500。`respondInternal` 增加「请求 ctx 已超时」判断，新增 `TestRespondInternalMapsDeadlineFromRequestContext`，详见 `docs/bugs.md`。

### 15.5 端到端冒烟（6.9）

服务连 `blog_test` 监听 18088，执行：

```text
$ SMOKE_BASE_URL=http://127.0.0.1:18088 go test -tags smoke -count=1 -v ./smoke
--- PASS: TestSmoke (0.64s)
    --- PASS: TestSmoke/文章流程 (0.18s)
    --- PASS: TestSmoke/评论流程 (0.17s)
    ...（注册、登录、枚举防护、错误路由等共 11 个子用例全 PASS）
ok  	blog/smoke	1.085s
```

覆盖：草稿默认不可见（公开列表不含、公开详情 404）、发布后公开可见、作者列表/详情、非作者对草稿 404 / 对已发布 403、软删后文章 404、软删后评论接口 404（评论行保留由 `service.TestDeletePostCascadesComments` 断言）、公开列表与详情带无效 token 仍正常返回。`TestHealthzDatabaseDown` 按设计 SKIP，需停库后单独运行。

### 15.6 数据量（6.2）

基线：先清空上一轮种子并 `VACUUM (FULL, ANALYZE)`，再插入 100 个用户、每用户 1000 篇，共 10 万篇，其中 2 万篇 `published`、8 万篇 `draft`。

公开列表：

```text
Sort  (actual time=5.578..6.083 rows=20000)
  ->  Bitmap Heap Scan on posts (actual time=0.699..3.494 rows=20000)
        ->  Bitmap Index Scan on idx_posts_status_created_at_id
              (actual time=0.602..0.602 rows=20000)
Execution Time: 6.813 ms
```

作者列表（现状：接口没有 `LIMIT`，全量返回）：

```text
Sort  (actual time=1.259..1.283 rows=1000)
  ->  Bitmap Heap Scan on posts (actual time=0.165..1.128 rows=1000)
        ->  Bitmap Index Scan on idx_posts_user_id
              (actual time=0.085..0.085 rows=1000)
Execution Time: 1.342 ms
```

对照：给作者列表加 `LIMIT 20`（模拟迭代 3 的分页形态）：

```text
Limit  (actual time=0.018..0.038 rows=20)
  ->  Index Scan using idx_posts_user_id_created_at_id
        (actual time=0.017..0.036 rows=20)
Execution Time: 0.056 ms
```

结论：两条列表查询都没有 `Seq Scan`；公开列表使用 `idx_posts_status_created_at_id`。作者列表现状没有 `LIMIT`，规划器认为「`idx_posts_user_id` 位图扫描 + 排序 1000 行」比按复合索引顺序随机回表更便宜，因此没有选 `idx_posts_user_id_created_at_id`；分页形态下复合索引被选中并省掉 Sort（0.056ms）。该差异登记为迭代 3 分页落地时复核的项，不把当前计划写成「已命中复合索引」。

### 15.7 分页现状（6.3）

```text
公开列表总数（DB）= 10
GET /posts                    -> data 条数 = 10
GET /posts?limit=2            -> data 条数 = 10
GET /posts?limit=2&offset=1   -> data 条数 = 10
FAIL limit=2 未生效（返回 10 条，等于全量 10）
```

结论：**未修复，遗留到迭代 3**。本变更不宣称支持分页，`limit`/`offset` 当前被忽略。

### 15.8 已知边界

| 边界 | 说明 |
|---|---|
| 浏览量是近似值 | 内存计数每 5s 落库一次；`SIGKILL` 最多丢一个周期（实测丢 5）；响应 `view_count` = DB 值 + 内存 pending，重启后可能回退到上次 flush 值 |
| 未做分页 | 公开列表返回全部已发布文章，`limit`/`offset` 被忽略（6.3），迭代 3 处理 |
| 作者复合索引 | 无 `LIMIT` 的当前查询不选 `idx_posts_user_id_created_at_id`，改用 `idx_posts_user_id` + 排序（6.2），分页落地后复核 |
| down 有损 | `000004` 回滚会物理删除已软删文章，并丢弃 `status`/`view_count`/`deleted_at` 三列的数据 |
| healthz 故障态 | `TestHealthzDatabaseDown` 需要停库后单独执行，冒烟主流程中 SKIP 属预期 |

### 15.9 不适用项（6.11）

| 项 | 不适用原因 |
|---|---|
| 死锁 | 本变更没有多行或多表的加锁顺序：写路径都是单行 `UPDATE`/软删，发布是单行状态迁移；并发交叉已由 6.12 的 50 轮屏障用例覆盖 |
| 外部服务超时/重试 | 系统没有外部 HTTP/RPC 依赖，唯一的依赖是 PostgreSQL；数据库超时由 504 与 6.7 覆盖 |
| 缓存降级 | 未引入缓存；浏览量计数是进程内聚合后批量落库，不是缓存层 |
| SSRF / 命令注入 | 没有 URL 抓取、shell 调用、文件路径拼接等入口 |
| SQL 注入 | **适用**，由 6.13 覆盖：注入 payload 作 title/status/id 均按业务错误处理，表结构不变，不列入不适用清单 |

## 十六、迭代 3：singleflight 合并前后对比（2026-12-05）

目的：在接入 6.10 之前先固定「没有 singleflight」的基线，再用隔离 demo 验证「有 singleflight」的效果，形成可复测的对照。

- 环境：macOS (arm64) / Go 1.27.4 / PostgreSQL 18.7（Docker，宿主端口 5433）
- 测试库：独立 `blog_test`，不触碰开发库
- 场景：50 个并发请求同一个不存在的 ID（`999999`），统计 `posts` 表查询次数

### 16.1 基线：当前 service 未接入 singleflight

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./service -run '^TestCachePenetrationConcurrentSameID$' -v -count=1
```

```text
=== RUN   TestCachePenetrationConcurrentSameID
    post_cache_penetration_burst_test.go:105: 同 ID 并发穿透：50 个请求，数据库 posts 查询 50 次
    post_cache_penetration_burst_test.go:107: 数据库查询 50 次，期望合并为 1 次（singleflight）
--- FAIL: TestCachePenetrationConcurrentSameID (0.08s)
FAIL
```

| 指标 | 实测 | 期望 | 结果 |
|---|---|---|---|
| 数据库查询次数 | 50 | 1 | FAIL（符合当前未接入的现状） |

### 16.2 隔离 demo：接入 `x/sync/singleflight` 后

demo 位于 `/tmp/sfdemo2`，不入库；50 并发，每次回源模拟 50ms。

```text
不用 singleflight：50 个并发 -> 查库 50 次，耗时 51ms
同 key 合并：      50 个并发 -> 查库 1 次（50 个等待者共享结果），耗时 51ms
不同 key：        50 个并发 -> 查库 50 次，耗时 51ms
```

| 场景 | 数据库查询次数 | 耗时 | 说明 |
|---|---|---|---|
| 不用 singleflight | 50 | 51ms | 基线 |
| 同 key + singleflight | 1 | 51ms | 合并生效 |
| 不同 key + singleflight | 50 | 51ms | key 不同，合并不发生 |

### 16.3 接入 service 后实测（6.10 完成后）

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./service -run 'TestCachePenetrationConcurrentSameID' -race -v -count=1
```

```text
=== RUN   TestCachePenetrationConcurrentSameID
    post_cache_penetration_burst_test.go:105: 同 ID 并发穿透：50 个请求，数据库 posts 查询 1 次
--- PASS: TestCachePenetrationConcurrentSameID (0.05s)
```

| 指标 | 接入前 | 接入后 | 期望 |
|---|---|---|---|
| 数据库查询次数 | 50 | **1** | 1 |

全量 service `-race` 通过（`ok blog/service 24.8s`）。

### 16.4 对比结论

- 同一个 ID：**50 次 → 1 次**，数据库负载降下来。
- 耗时仍是 51ms：singleflight 不减少等待时间（请求本来就并行），只减少回源次数。
- 不同 ID：仍是 **50 次**，singleflight 挡不住随机 ID；那部分要靠布隆过滤器（6.11）和限流（7.x）。

## 十七、迭代 3：布隆过滤器前后对比（2026-12-05）

目的：用同一批「1000 个不同的不存在 ID」对比开/关布隆过滤器的数据库访问次数。测试用 `fakeFilter` 隔离 service 逻辑；真实布隆的位数组行为另由 `pkg/bloom` 的 4 个用例覆盖。

- 环境与测试库同第十六节
- 场景：1000 个并发请求，每个请求一个不同的、不存在的 ID（`9_000_000` 起）

### 17.1 没有布隆：1000 个不同 ID

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./service -run '^TestCachePenetrationManyDistinctIDs$' -v -count=1
```

```text
=== RUN   TestCachePenetrationManyDistinctIDs
    post_cache_penetration_burst_test.go:64: 不同 ID 并发穿透：1000 个请求，数据库 posts 查询 1000 次
--- PASS: TestCachePenetrationManyDistinctIDs (0.17s)
```

这是缓存的结构性边界：每个 ID 都是首次 miss，负缓存挡不住。

### 17.2 有布隆：同样的 1000 个不同 ID

```bash
TEST_DATABASE_URL='postgres://blog:blog@127.0.0.1:5433/blog_test?sslmode=disable' \
  go test ./service -run '^TestCachePenetrationManyDistinctIDsWithFilter$' -v -count=1
```

```text
=== RUN   TestCachePenetrationManyDistinctIDsWithFilter
    post_cache_penetration_burst_test.go:147: 不同 ID + 布隆：1000 个请求，数据库查询 0 次，缓存 gets=0 sets=0 dels=0
--- PASS: TestCachePenetrationManyDistinctIDsWithFilter (0.04s)
```

### 17.3 对比

| 场景 | 请求数 | 数据库查询 | 缓存访问（get/set/del） | 结果 |
|---|---|---|---|---|
| 无布隆，1000 个不同 ID | 1000 | 1000 | 0 / 0 / 0 | 基线 |
| 有布隆，1000 个不同 ID | 1000 | **0** | 0 / 0 / 0 | 全部在 service 层被拒 |
| 有布隆，误判放行（`TestGetFilterStalePositiveFallsThrough`） | 1 | 1 | 走缓存后回源 | 结果仍为 404，正确 |
| 有布隆，单 ID 拒绝（`TestGetFilterRejectsMissingID`） | 1 | 0 | 0 / 0 / 0 | 404 |

补充数据：`pkg/bloom` 在 1 万 ID、1% 目标误判率下实测误判 99/10000 = 0.99%，无假阴性；并发 `Add`/`Test` 在 `-race` 下通过。

结论：布隆把「1000 个不同 ID → 1000 次查库」压到 **0 次**，且不碰缓存。代价是启动时全量加载 ID、新建/发布后补 `Add`；它只适用于单实例，多实例会因看不到其他实例的发布而误拒。

## 十八、迭代 3 不适用项（9.10）

以下项目在迭代 3 的代码与部署形态下不适用；**没有运行对应的容量或故障 probe**，只记录原因与留待的迭代，避免把「未实现」写成「已验证」。

| 项 | 不适用原因 | 留待 |
|---|---|---|
| 分布式锁 | 当前是单实例部署。同一 ID 的并发回源由进程内 `singleflight` 合并；写路径的正确性由数据库唯一约束、条件更新与事务保证，不依赖跨进程锁。多实例时 `singleflight` 只能合并本实例请求，需要 Redis 锁或 `SET NX` 才能避免跨实例重复回源。 | 多实例部署时（迭代 4 及以后）引入 |
| 消息队列 | 系统没有跨服务的异步事件：缓存失效在写请求内同步 `DEL`；浏览量是进程内计数 + 每 5s 批量落库；评论审核（迭代 4）也只需单库事务。引入 MQ 会增加投递、幂等、积压与运维成本，当前没有消费者。 | 出现异步通知、审核回调或跨服务事件时 |
| 跨实例缓存一致性 | 迭代 3 只运行一个应用实例，写后 `DEL` 能覆盖本实例的读路径；多实例下别的实例仍可能读到旧缓存，直到 TTL（60s + 0–15s 抖动）过期。当前不实现 Redis Pub/Sub 失效广播或版本号。 | 多实例部署时 |
| 多机房 | 本地/单区域部署，PostgreSQL 与 Redis 都是单点；没有跨机房复制、就近读或冲突合并的需求。跨机房会引入复制延迟与「读己之写」问题，超出本迭代范围。 | 多区域部署时 |
| 缓存预热 | 详情缓存采用 cache-aside，首次请求回源并回填即可；热门列表直接查库（`idx_posts_hot`，10 万行实测 2ms），没有必须在启动时预热的强热点。预热需要额外维护「哪些 key 值得预热」和启动失败降级，当前收益不足。 | 出现稳定热点或冷启动 SLA 时 |
| UV 去重 | `view_count` 统计的是浏览量（PV）：同一用户/同一 IP 重复访问都会累加，没有按用户或 IP 去重。去重需要 Redis `HyperLogLog`/集合或布隆过滤器，并处理跨天窗口与内存上限，属于独立功能。 | 产品需要 UV 指标时（迭代 4 及以后） |

以上均不进入七行测试矩阵的「覆盖」；对应能力未实现，因此也不存在可复现的 probe 数字。

## 十九、迭代 3 集成验收（9.1–9.11，2026-12-05）

环境：macOS (arm64) / Go 1.27.4 / PostgreSQL 18.7（Docker，宿主端口 5433）/ Redis 7（Docker，宿主端口 6380）。所有数据库用例只连独立 `blog_test`；容量与迁移演练使用一次性库 `blog_mig005`、`blog_mig_empty`；probe 使用一次性 `JWT_SECRET`，不读取 `.env` 中的真实密钥。

### 19.1 全量自动化回归

```bash
# 只传 TEST_DATABASE_URL，不要把 .env 整个 source 进测试进程
# （CONFIG_ENV 等变量会覆盖 config 测试的期望）
TEST_DATABASE_URL='postgres://blog:<password>@localhost:5433/blog_test?sslmode=disable' \
  make test
```

```text
ok  blog/config 1.484s
ok  blog/db 3.156s
ok  blog/handlers 84.687s
ok  blog/internal/app 7.242s
ok  blog/middleware 7.399s
ok  blog/migrations 4.943s
ok  blog/models 3.809s
ok  blog/pkg/bloom 4.242s
ok  blog/pkg/cache 4.379s
ok  blog/pkg/counter 3.118s
ok  blog/pkg/logger 1.373s
ok  blog/pkg/logqueue 1.412s
ok  blog/pkg/pagination 1.301s
ok  blog/pkg/response 1.423s
ok  blog/pkg/token 1.620s
ok  blog/repository 11.295s
ok  blog/router 1.800s
ok  blog/service 33.820s
```

`go build ./...`、`go vet ./...` 均无输出（通过）。

### 19.2 并发分页/写入与并发详情

| 用例 | 场景 | 实测 |
|---|---|---|
| `TestConcurrentPaginationAndWrites` | 10 读协程 × 20 轮翻页 + 100 写协程（34 创建/33 发布/33 删除）同屏障起跑 | PASS（1.74s，`-race`）；收尾公开 `total=53`、作者 `total=87`，无丢写、无复活 |
| `TestCacheConcurrentReadsAndUpdate` | 50 读协程 × 20 次读 + 1 次更新 | PASS（0.26s，`-race`）；只读到旧/新标题，`view_count` 不回退 |

### 19.3 10 万数据容量与接口耗时（9.3）

数据：`100000 posts / 200000 comments`（`scripts/seed-large.sh`），`ANALYZE` 后执行 `EXPLAIN (ANALYZE, BUFFERS)`。

| 查询 | 实际计划/索引 | 耗时 |
|---|---|---|
| 热门 `ORDER BY view_count DESC, id DESC LIMIT 20` | `idx_posts_hot` | 0.096ms |
| 标题搜索 `ILIKE '%...%'` | `Bitmap Index Scan on idx_posts_title_trgm` + 10 行 Sort | 5.856ms |
| 评论基线（每篇 2 条） | `idx_comments_post_id` + 小 Sort | 0.082ms |
| 公开列表（10% published 分布探针） | `idx_posts_status_created_at_id` | 0.045ms |
| 作者列表（5000 篇归属临时作者） | `idx_posts_user_id_created_at_id` | 0.024ms |
| 评论列表（2 万条集中到一篇） | `idx_comments_post_status_created_id` | 0.018ms |

基线分布（90% published、单一作者拥有全部文章）下，规划器选择更便宜的 `idx_posts_created_at_id` 有序扫描，不是索引失效；分布探针在事务内改数据并 `ANALYZE` 后 `ROLLBACK`，证明三份复合/部分索引在选择性足够时生效。

接口实测（字节 / 耗时）：公开列表 2173B/13ms、深页 `page=5000` 2273B/17ms、`page=9000` 2274B/30ms、搜索 2263B/9ms、热门 2213B/2ms、作者列表 2171B/9ms、评论 423B/21ms。响应体只含列表列，不随 `total` 线性增长。

无 N+1：一次 `size=50` 公开列表只产生 3 条 SQL（posts count、1 条 users、posts 列表），没有逐条查作者。

### 19.4 搜索、缓存、限流对抗（9.4–9.6）

- 搜索：`%`、`_`、`\` 按字面量匹配；`' OR 1=1 --` 不改变表；大小写不敏感；草稿/软删排除；空 `q` 不过滤；200 rune 可搜、201 拒绝；NUL 与非法 UTF-8 在查库前返回 400/`40000`。
- 缓存：首次 miss/二次 hit、写后失效、负缓存后发布、Redis 故障降级、损坏 JSON 按 miss 回库、50×20 并发读全部 PASS；地址为空或 Ping 失败时启动降级。
- 限流：同 IP burst+1 → 429/`42900` + `Retry-After`；55 并发恰好 5 个 200、50 个 429；等待 `Retry-After` 后恢复 200；IP 间独立；受保护写、OPTIONS、`/healthz` 不受限；开关关闭后无 429。

### 19.5 进程生命周期（9.7）

真实进程 probe：锁住 `posts` 让列表请求阻塞 → 发 SIGTERM → 进程仍存活且新连接被拒绝（监听已关闭，`Shutdown` 等待在途请求）→ 释放锁后请求返回 **200**，退出码 0，端口释放，无 panic，日志顺序为「收到退出信号，开始优雅关闭」→「server 已退出」。

关闭路径覆盖：HTTP Shutdown → 排空访问日志 → 停浏览量 ticker 并 `FlushAllViews` → limiter `Close` → Redis `Close` → `sqlDB.Close`。`TestDepsCloseStopsBackgroundGoroutines` 断言 build 后 goroutine 增加，`close` 后 3s 内回落到基线；`TestDepsCloseTwiceNoPanic` 验证重复 `Close()`。

### 19.6 迁移生命周期（9.8）

| 场景 | 结果 |
|---|---|
| 空库全量 up（`blog_mig_empty`） | 238ms，`version=5 dirty=false`，三索引 `indisvalid=true` |
| 10 万行 4→5（`blog_mig005`） | 676ms，三索引 `indisvalid=true` |
| down 1 | `version=4 dirty=false`，`pg_trgm=1`（扩展保留），三索引 0 份，行数仍 `100300/200000` |
| 再 up | `version=5 dirty=false`，三索引 `true`，行数不变 |
| 100ms 语句超时中断 `CONCURRENTLY` | 迁移失败，状态 `5\|t`，`idx_posts_title_trgm=f` |
| 按 runbook 3.2 恢复 | `DROP INDEX CONCURRENTLY` + `migrate force 4` + `up` → `5\|f`，三索引 `true`，行数不变 |

### 19.7 观测链路（9.9）

固定 `X-Request-ID` 打四类请求，响应头、响应体、访问日志、SQL/错误日志使用同一个 ID：

| 场景 | 结果 |
|---|---|
| 正常分页 `obs-normal-1` | 200；头/体一致；`http_request` INFO |
| 缓存故障 `obs-cache-1`（真停 Redis） | 200 降级查库；`WARN 缓存操作失败` 带 `request_id`、`op`、`post_id`、`err`；无正文 |
| 非法分页 `obs-400-1`（`page=abc`） | 400/`40000`；头/体一致；访问日志 WARN |
| 触发限流 `obs-429-1` | 429/`42900`，`Retry-After=1000`；头/体一致；访问日志 WARN |

`sensitive_hits=0`（无 password/`JWT_SECRET`/正文标题）。缓存告警原先不带 `request_id`，本轮改为优先使用 context 中的请求级 logger，并由 `TestCacheWarnHasNoContent` 回归。

### 19.8 不适用项

分布式锁、MQ、跨实例缓存一致性、多机房、缓存预热、UV 去重均未实现，原因与留待迭代见第十八节；没有对应的 probe 数字。

### 19.9 已知边界

| 边界 | 说明 |
|---|---|
| OFFSET 深分页 | `page/size` 底层仍是 `OFFSET`；10 万行 `page=9000` 实测 30ms，数据再大或页更深会线性变慢。游标分页留待后续迭代。 |
| 热门近似排序 | `/posts/hot` 直接按 `view_count` 排序；浏览量每 5s 批量落库，最多 5s 延迟，且不是实时 UV。 |
| 限流单实例 | 令牌桶在进程内存，多实例各算各的；按 IP 限流对 NAT/代理后的共享出口 IP 不精确。 |
| 布隆单实例 | 启动全量载入已发布 ID；多实例看不到其他实例新发布的文章，会误拒，多实例部署需关闭或跨实例同步。 |
| 缓存为加速层 | Redis 故障时全部请求回源；详情缓存 TTL 60s + 0–15s 抖动，写后 `DEL` 只覆盖本实例。 |
| 迁移 down 有损 | `000004` down 会物理删除已软删文章并丢三列数据；`000005` down 只删索引、保留扩展。 |

### 19.10 结论

迭代 3 的分页、索引、缓存、限流、布隆与观测链路均通过自动化与真实进程/真实数据库 probe；并发、10 万数据、进程被 SIGTERM、迁移中断恢复四类场景有可复现输出。剩余边界已登记，不把未实现能力写成已验证。
