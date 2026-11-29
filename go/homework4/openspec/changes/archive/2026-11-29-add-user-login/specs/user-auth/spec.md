# Spec Delta

## ADDED Requirements

### Requirement: 用户登录

已注册用户 SHALL 通过 `POST /api/v1/login`，使用 `account`（用户名或邮箱）与 `password` 登录。成功时 MUST 返回 200、`code=0`、24 小时有效的 JWT 和公开用户信息，MUST NOT 返回 password 或哈希。

#### Scenario: 用户名登录

- **WHEN** 提交已注册的 username 与正确 password
- **THEN** 返回 200，`data.token` 非空，`data.user` 只含 id、username、email、created_at

#### Scenario: 邮箱登录

- **WHEN** 提交已注册的 email（允许大小写与首尾空格）与正确 password
- **THEN** 返回 200 与 token，行为与用户名登录一致

#### Scenario: 响应不含敏感字段

- **WHEN** 登录成功
- **THEN** 响应 body 不出现 password、密码哈希或 token 以外的内部字段

### Requirement: 登录凭据错误与账号枚举防护

用户不存在与密码错误 MUST 返回完全相同的 401、`code=40100` 和「用户名或密码错误」，不得区分原因。对不存在的账号 MUST 执行与真实校验等价的 bcrypt 计算，使响应时间不能稳定用于判断账号是否存在。

#### Scenario: 密码错误

- **WHEN** 账号存在但 password 错误
- **THEN** 返回 401、`code=40100`、message「用户名或密码错误」

#### Scenario: 用户名不存在

- **WHEN** 提交未注册的 username
- **THEN** 返回与「密码错误」完全相同的状态码与 body

#### Scenario: 邮箱不存在

- **WHEN** 提交未注册的 email
- **THEN** 返回与「密码错误」完全相同的状态码与 body

#### Scenario: 时间不可区分

- **WHEN** 对存在账号（错密码）与不存在账号各发起多次请求
- **THEN** 两条路径的耗时差异不足以稳定判断账号是否存在

### Requirement: 登录请求校验

登录请求 MUST 是合法 JSON，`account` 与 `password` MUST 非空，password MUST 不超过 72 字节。任一不满足 MUST 返回 400、`code=40000`，且不查询数据库、不签发 token。

#### Scenario: 缺字段

- **WHEN** account 或 password 缺失或为空串
- **THEN** 返回 400、`code=40000`

#### Scenario: 非法 JSON

- **WHEN** 请求体无法解析为 JSON
- **THEN** 返回统一格式的 400、`code=40000`

#### Scenario: 密码超过 bcrypt 上限

- **WHEN** password 为 73 字节或更长
- **THEN** 返回 400、`code=40000`，不得截断后参与比较

#### Scenario: 密码正好 72 字节

- **WHEN** 注册与登录都使用 72 字节的同一 password
- **THEN** 登录成功

### Requirement: 单端登录

每次成功登录 MUST 原子递增该用户的 `token_version` 并写入 token。只有版本等于用户当前 `token_version` 的 token 有效；先前签发的 token MUST 立即失效。失败的登录 MUST NOT 改变 `token_version`。

#### Scenario: 第二次登录使第一个 token 失效

- **WHEN** 同一账号连续登录两次，分别得到 token A、token B
- **THEN** 带 A 的受保护请求返回 401，带 B 的请求成功

#### Scenario: 失败登录不影响现有 token

- **WHEN** 用户已登录，随后一次登录因密码错误失败
- **THEN** 原 token 仍然有效，`token_version` 不变

#### Scenario: 并发登录

- **WHEN** 同一账号两个登录请求并发执行
- **THEN** 两次都可能成功，版本递增两次，只有版本较高的 token 能通过鉴权

### Requirement: JWT 契约

JWT MUST 使用 HS256 签名，`iss` 为 `blog`，有效期 24 小时，claims MUST 含 `user_id`、`username`、`ver`、`iat`、`exp`。服务端 MUST 拒绝签名错误、算法非 HS256、issuer 不符、缺少或过期 `exp`、`user_id=0` 的 token。

#### Scenario: 合法 token 被接受

- **WHEN** 使用服务端签发且在有效期内的 token
- **THEN** 解析成功并得到正确的 user_id、username、ver

#### Scenario: 过期 token

- **WHEN** token 的 exp 早于当前时间
- **THEN** 解析失败，受保护接口返回 401

#### Scenario: 篡改或错误密钥

- **WHEN** token 被修改，或用其他密钥签发
- **THEN** 签名校验失败，返回 401

#### Scenario: 算法替换

- **WHEN** token 使用 `none` 或其他非 HS256 算法
- **THEN** 解析被拒绝

#### Scenario: 缺少 exp、iat 或 user_id 非法

- **WHEN** token 没有 exp、没有 iat，或 user_id 为 0
- **THEN** 解析被拒绝

### Requirement: 受保护接口鉴权

需要登录的接口 MUST 要求 `Authorization: Bearer <token>`。token 合法且版本匹配时 MUST 把 user_id、username 注入请求上下文；token 缺失、格式错误、无效、过期、版本不符或用户已删除 MUST 返回 401、`code=40100`、message「登录已失效，请重新登录」。数据库故障 MUST 返回 503、`code=50301`，不得当作未登录。

#### Scenario: 未携带 token

- **WHEN** 请求没有 Authorization 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 版本过期

- **WHEN** token 的 ver 小于用户当前 token_version
- **THEN** 返回 401，message 为「登录已失效，请重新登录」

#### Scenario: 合法 token

- **WHEN** token 有效且版本匹配
- **THEN** 请求继续，handler 能读到 user_id 与 username

#### Scenario: 数据库不可用

- **WHEN** 鉴权过程中查询用户失败（非记录不存在）
- **THEN** 返回 503、`code=50301`，不得返回 401

### Requirement: 登录响应与请求体安全

登录成功响应 MUST 带 `Cache-Control: no-store`。登录与注册的请求体超过 1MB MUST 以 4xx 拒绝，MUST NOT 全部读入内存，且不得影响后续正常请求。

#### Scenario: 禁止缓存

- **WHEN** 登录成功
- **THEN** 响应头包含 `Cache-Control: no-store`

#### Scenario: 超大请求体

- **WHEN** 提交 2MB 的 JSON 请求体
- **THEN** 返回 4xx，进程不退出，随后正常登录仍成功

### Requirement: JWT 密钥要求

服务启动时 `JWT_SECRET` MUST 至少 32 字节；为空或过短 MUST 启动失败。`CONFIG_ENV=prod` 时 MUST 拒绝使用仓库中的开发默认密钥。

#### Scenario: 密钥过短

- **WHEN** JWT_SECRET 少于 32 字节
- **THEN** 启动失败并给出明确错误

#### Scenario: 生产使用开发密钥

- **WHEN** CONFIG_ENV=prod 且 JWT_SECRET 等于开发默认值
- **THEN** 启动失败

#### Scenario: 合法密钥

- **WHEN** JWT_SECRET 不少于 32 字节且不是 prod 下的开发默认值
- **THEN** 正常启动

### Requirement: 登录异常处理

数据库查询、版本更新或 token 签发失败 MUST 返回 500、`code=50000`，响应 MUST NOT 包含内部错误细节。日志 MUST NOT 出现密码明文、密码哈希或完整 token。

#### Scenario: 数据库不可用

- **WHEN** 登录过程中数据库连接失败
- **THEN** 返回 500、`code=50000`，message 不含 SQL 或内部错误

#### Scenario: 日志不泄露凭据

- **WHEN** 登录成功或失败并写日志
- **THEN** 日志中不出现 password、bcrypt 哈希或完整 token
