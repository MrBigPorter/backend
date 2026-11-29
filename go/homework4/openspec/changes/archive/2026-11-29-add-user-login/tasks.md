# Tasks

> 约定：文档与测试由助手产出，生产代码由用户实现；每个阶段结束先通过验证再进入下一阶段。

## 1. 规格与文档

- [x] 1.1 完成 `proposal.md`、`design.md`、`specs/user-auth/spec.md`、`tasks.md`；验证方式：`openspec validate add-user-login --strict` 通过
- [x] 1.2 新建 `docs/errors.md`：响应结构、code 总表（含 40000/40100/50000/50301）、触发条件与固定 message；验证方式：表中每个 code 都能在 `pkg/response` 找到对应函数
- [x] 1.3 更新 `docs/api.md`：登录改为 `account` 字段，补成功响应（token + user）、错误表链接 `errors.md`、单端登录说明；验证方式：curl 示例与 spec 场景逐条对照无矛盾
- [x] 1.4 更新 `docs/database.md`：`users.token_version` 列与 ER 图，注明改密码也需 +1；验证方式：与 `models.User` 字段一致
- [x] 1.5 更新 `docs/architecture.md`：claims 改为 `user_id/username/ver`，标注鉴权中间件“已实现未挂载”，补“已知安全风险”与独立的“迭代 4 关联项”小节；验证方式：文档中 role 只出现在迭代 4 小节
- [x] 1.6 更新 `docs/testing.md` 迭代 0 登录用例与 `README.md` 实施状态；验证方式：用例覆盖 spec 的全部场景类别（成功/校验/枚举/单端/token/中间件/限流）

## 2. 请求体上限（先做，便于理解中间件）

> 完成：2026-11-29（2.1–2.3 全部通过）

- [x] 2.1 【用户】实现 `middleware/bodylimit.go`：`http.MaxBytesReader`，上限 1MB；验证方式：单元测试对超限 body 返回 4xx
- [x] 2.2 【用户】在 `router.New` 全局挂载 `BodyLimit`；验证方式：对 `/api/v1/register` 发 2MB JSON，返回 4xx 且进程不退出
- [x] 2.3 【助手】补 bodylimit 测试；验证方式：超限请求与随后正常注册都符合预期

## 3. 基础件

> 完成：2026-11-29（3.1–3.5 全部通过）

- [x] 3.1 【用户】`go get github.com/golang-jwt/jwt/v5`；验证方式：`go build ./...` 通过，`go.mod` 出现直接依赖
- [x] 3.2 【用户】新建 `service/errors.go`，迁入三个注册哨兵并新增 `ErrInvalidCredentials`，`validate.go` 删除 `errors` 导入；验证方式：`go build ./...` 与现有注册测试全绿
- [x] 3.3 【用户】`models.User` 增加 `TokenVersion uint`（`not null;default:0`）；验证方式：启动后 psql 可见新列，存量用户值为 0
- [x] 3.4 【用户】实现 `pkg/token`：`Claims`、`Sign`、`Parse`、`TokenTTL`，解析带 `WithValidMethods`/`WithIssuer`/`WithExpirationRequired`/`WithIssuedAt`，并拒绝 `UserID == 0` 或 `IssuedAt == nil`；验证方式：签发/解析往返成功
- [x] 3.5 【助手】补 `pkg/token` 单测：往返、过期、错密钥、篡改、`alg=none`、缺 `exp`、缺 `iat`、错 issuer、`user_id=0`；验证方式：`go test ./pkg/token` 全绿

## 4. service 登录

> 完成：2026-11-29（4.1–4.4 全部通过，service 覆盖率 94.4%）

- [x] 4.1 【用户】实现 `Login`：归一化 → 72 字节检查 → 单条 OR 查询 → 未找到时 dummy bcrypt → 密码比较 → 原子自增版本 → 签发；验证方式：`go build ./...` 通过
- [x] 4.2 【用户】版本更新使用 `UPDATE ... RETURNING`，`RowsAffected == 0` 时不签发；验证方式：单测断言每次成功登录版本 +1，失败登录版本不变
- [x] 4.3 【用户】写 service 测试，助手提供用例清单与 review：username/email 成功、大小写与空格归一化、错密码、用户不存在、账号枚举三种路径同一错误、>72 字节拒绝、72 字节成功、版本 1→2、数据库断开；验证方式：`go test -race ./service` 全绿
- [x] 4.4 【助手】核对 service 覆盖率；验证方式：带 `TEST_DATABASE_URL` 跑覆盖率，`./service` ≥ 70%

## 5. HTTP 登录接口

- [x] 5.1 【用户】`pkg/response` 增加 `Unavailable`（503 / 50301）；验证方式：单测或 curl 返回预期 code
- [x] 5.2 【用户】DTO：`loginRequest{Account,Password}`、共用 `userResponse`、`loginResponse{Token,User}` 与转换函数；验证方式：响应 key 为 snake_case 且无 password
- [x] 5.3 【用户】实现 `handlers.Login`：绑定失败/`ErrInvalidInput` → 400，`ErrInvalidCredentials` → 401，其他 → 日志 + 500；成功设置 `Cache-Control: no-store`；验证方式：httptest 覆盖 200/400/401/500
- [x] 5.4 【用户】`RegisterRoutes` 注册 `POST /login`；验证方式：`go run .` 启动日志出现该路由
- [x] 5.5 【助手】补 handler 测试：200 含 token 与 user、无 password、no-store；两类 401 body 逐字节相同；缺字段/非法 JSON/超长密码 400；500 不泄露内部信息；验证方式：`go test ./handlers` 全绿（2026-11-29）
- [x] 5.6 【助手】核对 `docs/api.md`、`docs/errors.md` 与实际响应；验证方式：curl 五种情况（username/email/错密码/缺字段/超长密码）与文档一致（2026-11-29）

## 6. 鉴权中间件

> 完成：2026-11-29（6.1–6.5 全部通过；中间件串行 P99 0.43ms，低于 1ms 目标）

- [x] 6.1 【用户】实现 `middleware.RequireAuth`：Bearer 解析 → 版本查询 → 比对 → 注入 `user_id`/`username`；查无用户 401，数据库错误 503；验证方式：`go build ./...` 通过
- [x] 6.2 【用户】本轮不挂业务路由，仅提供构造函数；验证方式：启动日志中受保护路由未出现，现有接口行为不变
- [x] 6.3 【助手】补中间件测试：合法放行、缺头、格式错、过期、错密钥、版本旧、用户已删 → 401；停库 → 503；验证方式：`go test ./middleware` 全绿
- [x] 6.4 【助手】核对 `docs/architecture.md` 的 401/503 区分与“未挂载”说明；验证方式：与代码行为一致
- [x] 6.5 【助手】压测鉴权中间件：基准对比“挂/不挂”的单请求耗时与并发吞吐，记录 P50/P99 到 `docs/test-report.md`，给出“保持现状”或“列入迭代 3 Redis 缓存”的结论；验证方式：`go test -bench` 通过且数据可复现

## 7. 集成验收

- [x] 7.1 全量回归：`TEST_DATABASE_URL=... go test -race -count=1 ./...` 全部通过（2026-11-29：handlers/middleware/pkg/token/service 全绿，无 DATA RACE）
- [ ] 7.2 冒烟：username/email 登录 200、连续两次登录旧 token 401 新 token 放行、2MB body 4xx、`Cache-Control: no-store` 存在（2026-11-29 部分完成：`smoke/` 已覆盖注册、username/email 登录、no-store、枚举防护、缺字段与 2MB 4xx，见 `docs/test-report.md` 第九节；旧 token 401 待中间件挂业务路由）
- [x] 7.3 枚举时间采样：存在账号错密码与不存在账号各 20 次，中位数差异不构成稳定信号；验证方式：记录结果到 `docs/test-report.md`（2026-11-29：51.134 ms vs 51.235 ms）
- [x] 7.4 psql 检查 `token_version` 每次成功登录 +1、失败登录不变；验证方式：SQL 结果符合预期（2026-11-29：0 → 失败仍 0 → 1 → 2）
- [x] 7.5 更新 `docs/test-report.md` 登录部分与 `README.md` 状态；验证方式：`openspec validate add-user-login --strict` 与文档链接检查通过（2026-11-29）

## Workflow follow-up

- 全部任务完成、评审通过后执行 `openspec archive add-user-login --yes`，把规格并入 `openspec/specs/user-auth/`。
- 归档后运行 `openspec validate --specs` 确认归档结果。
