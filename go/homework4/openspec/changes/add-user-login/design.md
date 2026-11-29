# Design

## Context

见 [proposal.md](proposal.md) 的 Why；行为要求见 [specs/user-auth/spec.md](specs/user-auth/spec.md)。当前代码已有注册链路：`handlers → service → GORM`，`AuthService` 构造时已接收 `jwtSecret` 但未使用；`pkg/response` 统一响应；Viper 读 `config/config.<env>.yaml`；启动时 `AutoMigrate`。`go.mod` 尚无 JWT 依赖，`models.User` 无版本字段，也没有鉴权中间件和请求体上限。

本设计只解决“怎么实现”，需求与验收场景以 spec 为准。

## Goals / Non-Goals

**Goals:**

- 登录逻辑留在 service，handler 只做绑定、错误映射和响应
- 账号不存在与密码错误在响应和时间两个通道上不可区分
- 单端登录语义明确：最新登录有效，旧 token 立即失效
- token 的签发与解析收口到一个可独立测试的包，供中间件复用
- 数据库故障不被误判成“未登录”，错误码可被客户端稳定区分
- 本次落地的安全项（72 字节、body 上限、密钥强度、no-store）不依赖后续迭代

**Non-Goals:**

- 登出、token 黑名单、设备管理
- 限流、验证码、失败登录审计
- role / RBAC、改密码（迭代 4）
- Redis 缓存 `token_version`
- 注册接口防枚举

## Decisions

### 1. 登录标识：一个 `account` 字段 + 单条 OR 查询

`account` 先 `TrimSpace` 再 `ToLower`，password 原样。查询固定为：

```sql
SELECT * FROM users WHERE username = $1 OR email = $1 LIMIT 1;
```

不按是否含 `@` 分支。username 正则不允许 `@`，email 必含 `@`，两类值不会互相命中；`account` 同时是参数值，一条 SQL 就能覆盖两种登录方式。

**备选**：按 `@` 分成两条查询——多一个分支和两套测试；请求里拆 `username`/`email` 两个字段——调用方要自己判断，契约更差。

### 2. 单端登录：`users.token_version` 原子自增

`User` 增加 `TokenVersion uint`（`not null;default:0`）。密码校验通过后执行：

```sql
UPDATE users SET token_version = token_version + 1 WHERE id = $1 RETURNING token_version;
```

拿到新版本号再签发 token，claims 里写 `ver`。鉴权时比较 `claims.ver` 与数据库当前值：相等才放行。失败登录在密码比较处就返回，不触碰该列，因此不会把用户其他设备挤下线。

**为什么不用 token 黑名单**：需要存 token 或 jti，登出才有意义，还得引入 Redis 或新表；作业阶段用“再登录一次挤掉旧的”已满足单端语义。**为什么不在 JWT 里只放签发时间**：时间精度和并发登录下不可靠，版本号是严格单调的。

并发登录都成功时版本各加一次，最后提交者版本最高；先返回的 token 可能立刻失效，这是单端策略的预期行为，写入已知风险。

版本更新用 `RETURNING` 一次往返完成“自增 + 读取”，避免先查后改的竞态。若 `RowsAffected == 0`（查询后用户被删），按凭据错误处理，不签发 token。

### 3. Token 收口到 `pkg/token`

```go
type Claims struct {
    UserID   uint   `json:"user_id"`
    Username string `json:"username"`
    Version  uint   `json:"ver"`
    jwt.RegisteredClaims // iat / exp / iss
}

const TokenTTL = 24 * time.Hour

func Sign(secret string, userID, version uint, username string) (string, time.Time, error)
func Parse(secret, raw string) (*Claims, error)
```

签发固定 `Issuer = "blog"`、`IssuedAt = now`、`ExpiresAt = now + TokenTTL`。解析必须带齐：

- `jwt.WithValidMethods([]string{"HS256"})`：挡 `alg=none` 与算法混淆
- `jwt.WithIssuer("blog")`
- `jwt.WithExpirationRequired()`：没有 `exp` 的 token 一律拒绝
- `jwt.WithIssuedAt()`：校验 `iat` 合法性

解析后再拒绝 `UserID == 0` 与 `IssuedAt == nil`：`WithIssuedAt()` 只在 `iat` 存在时校验，不负责强制其存在。密钥只从配置注入，包内不读环境变量，便于测试。

**为什么不放 role**：`User` 迭代 4 才有 role；现在写死 claim 会让旧 token 语义含糊。迭代 4 加 role 时，解析侧对缺失 role 按 `user` 处理即可向后兼容。

### 4. service 的登录流程与时间抹平

`AuthService.Login(account, password string) (*LoginResult, error)`：

1. 归一化 account；password 原样，先检查 `len(password) > 72` → `ErrInvalidInput`
2. 单条 OR 查询；查询错误（非 record not found）→ 包装后返回内部错误
3. 未找到用户 → 对固定 dummy hash 执行一次 `bcrypt.CompareHashAndPassword` → `ErrInvalidCredentials`
4. 找到用户 → 对真实 hash 比较，失败 → `ErrInvalidCredentials`
5. 原子自增 `token_version` 并取回
6. `token.Sign` 签发；失败 → 内部错误
7. 返回 `LoginResult{Token, ExpiresAt, User}`

dummy hash 是预生成的 bcrypt cost 10 常量，与注册时 `bcrypt.DefaultCost` 一致。两条路径都做一次同 cost 的 bcrypt，主要时间差被抹平；数据库查询两条路径都会执行，不额外制造差异。

**备选**：`time.Sleep` 补到固定时长——受机器负载影响，容易过度或不足；给不存在账号建假记录——污染数据且仍可被其他接口识破。

### 5. 密码长度在 bcrypt 之前拒绝

bcrypt 只取前 72 字节，超长密码会被静默截断，导致“前 72 字节相同即登录成功”。登录入口与注册保持一致：`len([]byte(password)) > 72` 返回 `ErrInvalidInput`，handler 映射 400。正好 72 字节允许。

### 6. 哨兵错误集中与映射

新建 `service/errors.go`，迁入 `ErrInvalidInput`、`ErrUsernameTaken`、`ErrEmailTaken`，新增 `ErrInvalidCredentials`。`validate.go` 只保留校验逻辑，不再声明错误。调用处名字不变，注册行为不受影响。

handler 映射：

| 错误 | HTTP | code | message |
|---|---|---|---|
| 绑定失败 / `ErrInvalidInput` | 400 | 40000 | 参数不合法 |
| `ErrInvalidCredentials` | 401 | 40100 | 用户名或密码错误 |
| 其他（DB、签发） | 500 | 50000 | 服务器内部错误 |

账密错误只有一种文案，不区分“用户不存在”“密码错误”“邮箱不存在”。内部错误只写日志，不回传 SQL 或底层错误。

### 7. 鉴权中间件：401 与 503 分开

`middleware.RequireAuth(db *gorm.DB, secret string) gin.HandlerFunc`：

1. 取 `Authorization`，要求 `Bearer ` 前缀且 token 非空，否则 401
2. `token.Parse`，任何解析失败 → 401
3. 按 `claims.UserID` 只查 `token_version` 一列
4. `gorm.ErrRecordNotFound`（用户已删）→ 401；其他查询错误 → 503 `50301`
5. `claims.ver != 当前版本` → 401「登录已失效，请重新登录」
6. 通过后 `c.Set("user_id", ...)`、`c.Set("username", ...)`，继续

只查一列而不是整行：鉴权是每个受保护请求的固定开销，版本比较不需要其他字段；`username` 直接取自已验签的 `claims.Username`，不再回库。数据库错误返回 503 而不是 401，避免客户端把基础设施抖动当成登录失效而清 token。

**性能验证（本轮）**：版本查询是单端登录的固定成本，必须先量化再谈优化。实现后用基准测试对比“挂中间件 / 不挂中间件”的单请求耗时，并在并发下观察吞吐：

- 目标：中间件附加开销 P99 ≤ 1ms，吞吐随并发线性扩展，无明显锁争用
- 若超出：先检查连接池配置与执行计划（必须走 `users` 主键索引）
- 仍超出：把 `token_version` 缓存列入迭代 3 的 Redis 项；本轮不引入进程内缓存——多实例与重启时缓存不同步，会让旧 token 多活一段，破坏单端语义
- 结果与结论写入 `docs/test-report.md`，作为“保持现状”或“迭代 3 优化”的依据

本轮只实现并测试中间件，不挂到任何路由；文章接口在迭代 0 后半段使用。`pkg/response` 新增 `Unavailable`（503 / 50301）。

### 8. 请求体上限放全局中间件

`middleware.BodyLimit(1 << 20)` 在 `router.New` 中紧随 Logger/Recovery 注册，对所有路由生效：

```go
c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
c.Next()
```

**备选**：只在登录/注册 handler 里包一层——新增接口容易漏；调 Gin 的全局 `MaxMultipartMemory`——只影响 multipart，不管 JSON。

`MaxBytesReader` 在读取时返回错误，现有绑定失败分支会映射为 400；符合 spec 的“4xx”要求。若后续接口直接读 body，必须同样把该错误当 400 处理，不能落到 500。

### 9. 启动时校验 JWT 密钥

`config.Load` 在现有非空校验后增加：

- `len([]byte(cfg.JWTSecret)) < 32` → 返回错误
- `env == "prod"` 且密钥等于开发默认值 `dev-secret-change-me-at-least-32-bytes` → 返回错误

**备选**：只在 prod 校验长度——开发环境用弱密钥形成的习惯会带进生产；自动生成随机密钥——多实例不一致，token 互相不认。轮换策略不在本轮，密钥变更会让全部 token 失效，属于可接受操作。

### 10. 响应 DTO 与缓存头

`handlers/auth_dto.go`：

- `loginRequest{Account, Password}`，两者 `binding:"required"`
- 把注册的 `registerResponse` 提升为共用的 `userResponse{ID, Username, Email, CreatedAt}`，注册与登录都用它，避免两份字段漂移
- `loginResponse{Token string, User userResponse}` + `toLoginResponse`

登录成功由 handler 设置 `Cache-Control: no-store` 再 `response.Ok`，避免 token 被中间缓存或浏览器落盘。不直接返回 `models.User`，理由同注册：防止 password 字段被序列化。

### 11. 文档与错误目录

新增 `docs/errors.md` 作为全局错误码目录，`docs/api.md` 的 code 表改为链接，避免每个接口重复维护同一张表。登录的 401 要分成两类文案：凭据错误（登录接口）与 token 失效（受保护接口），二者 HTTP/code 相同但触发条件不同。

## Risks / Trade-offs

- **无登出** → 只能靠再次登录或等待 24h 过期；记录为已知风险，迭代 3 再评估黑名单。
- **无限流** → 暴力破解与 bcrypt CPU 消耗；迭代 3 加限流，本轮不引入。
- **明文 HTTP** → 密码与 token 可被窃听；生产必须由反向代理终止 TLS，写入 runbook/architecture。
- **注册 409 仍可枚举** → 本轮不修；作为残余风险记录，与登录的枚举防护分开描述。
- **并发登录先返回的 token 可能立即失效** → 单端策略的固有行为；文档写明，不视为 bug。
- **每请求查一次 DB** → 增加数据库读压力；只查一列、走主键，迭代 3 可用 Redis 缓存版本。
- **密钥轮换使全部 token 失效** → 当前无 kid/多密钥；作业阶段接受，文档注明。
- **`AutoMigrate` 补列** → 需要 DDL 权限，多副本启动有竞争；迭代 1 固化进基线迁移。
- **dummy bcrypt 只抹平主要差异** → 网络与查询计划仍可能带来微小抖动；不写 CI 断言，用人工多次采样验证。

## Migration Plan

1. 部署前备份 `users`（生产优先整库），并验证备份可读；命令与恢复演练见 [runbook.md](../../../docs/runbook.md) 3.1。
2. 启动时 `AutoMigrate` 为 `users` 增加 `token_version integer NOT NULL DEFAULT 0`；存量用户自动为 0。
3. 登录成功后版本从 0 开始递增，旧 token 不存在（此前未签发），无需回填。
4. 回滚：停止新版本即可；多出的列对旧代码无影响，可保留。若必须删列，需先确认没有依赖该列的 token。
5. 迭代 1 把该列写入基线迁移，之后不再依赖 `AutoMigrate`。

## Open Questions

（无）
