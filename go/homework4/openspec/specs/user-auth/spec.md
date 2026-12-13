# user-auth Specification

## Purpose
为用户注册提供账号创建能力：访客提交用户名、邮箱和密码后建立可登录的账号，并保证账号标识唯一、密码安全存储、错误可预期。

## Requirements

### Requirement: 用户注册

未登录访客 SHALL 能通过 `POST /api/v1/register` 使用 username、email、password 创建账号。成功后 SHALL 返回 201 与公开用户信息，不下发 token，不创建登录态。新账号的 `nickname` MUST 默认等于归一化后的 `username`，`role` MUST 默认为 `user`，`avatar_url` MUST 为空字符串。注册响应的 data MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段，MUST NOT 包含 `password`、`token_version`、`avatar_file_id` 或 `email_verified_at`。注册事务 MUST 同时登记一条 `register_verify` 验证邮件投递（详见 `email-verification`），登记失败随业务事务回滚。

#### Scenario: 注册成功

- **WHEN** 提交未占用的合法 username、email、password
- **THEN** 返回 HTTP 201，body 为 `code=0`，data 含 id、username、email、nickname、avatar_url、role、created_at、updated_at

#### Scenario: 注册昵称默认用户名

- **WHEN** 以 username `porter` 注册成功
- **THEN** 响应与数据库中的 `nickname` 均为 `porter`，`role` 为 `user`

#### Scenario: 注册不产生登录态

- **WHEN** 注册成功
- **THEN** 响应不含 token，服务端不保存会话或登录状态

#### Scenario: 注册成功登记欢迎投递

- **WHEN** 新用户注册成功
- **THEN** 该场景自本 change 起被「注册登记验证邮件」取代，注册不再登记 `register_welcome`

#### Scenario: 重复注册请求不重复登记

- **WHEN** 同一用户已登记过 `register_verify:<user_id>` 投递
- **THEN** 再次登记同一 `event_id` 不新增投递或 outbox 行

#### Scenario: 注册登记验证邮件

- **WHEN** 新用户注册成功
- **THEN** 同一事务内登记 `register_verify:<user_id>` 投递，注册响应仍为八字段且不含验证 token

#### Scenario: 投递登记失败回滚注册

- **WHEN** 验证投递或 outbox 写入失败
- **THEN** 用户与投递都不落库，接口返回 500、`code=50000`

### Requirement: 注册输入校验

注册请求 MUST 校验 username、email、password 三个字段。username 归一化后 MUST 为 3–50 个字符（按 rune 计）且仅含 `a-z0-9_`；email MUST 为合法邮箱格式（含 `@` 与带 `.` 的域名）且不超过 254 字节；password MUST 为 6–72 字节。任一校验失败 MUST 返回 400 与 `code=40000`，且不写入数据库。

#### Scenario: 字段缺失

- **WHEN** username、email、password 任一缺失或为空
- **THEN** 返回 400，`code=40000`

#### Scenario: 用户名长度或字符非法

- **WHEN** 归一化后的 username 少于 3 个或多于 50 个字符，或含空格、中文、`<script>`、控制字符等非 `a-z0-9_` 字符
- **THEN** 返回 400，`code=40000`

#### Scenario: 邮箱格式非法

- **WHEN** email 不符合邮箱格式或超过 254 字节
- **THEN** 返回 400，`code=40000`

#### Scenario: 密码长度越界

- **WHEN** password 少于 6 字节或多于 72 字节
- **THEN** 返回 400，`code=40000`

#### Scenario: 请求体不是合法 JSON

- **WHEN** 请求体无法解析为 JSON
- **THEN** 返回 400，使用统一响应格式 `{code,message}`，`code=40000`

### Requirement: 输入归一化

username 和 email MUST 在查重与入库前去除首尾空白并转为小写；password MUST NOT 做 trim 或改写。入库与响应中的 username、email MUST 是归一化后的值。

#### Scenario: 首尾空白被去除

- **WHEN** 提交 `" porter "` 与 `" porter@example.com "`
- **THEN** 账号以 `porter` / `porter@example.com` 创建，库中不存在带空白的值

#### Scenario: 大小写被归一化

- **WHEN** 提交 `Porter` 与 `PORTER@EXAMPLE.COM`
- **THEN** 入库为 `porter` 与 `porter@example.com`

### Requirement: 账号唯一性

username 与 email MUST 全局唯一，比较 MUST 在归一化后进行，因此大小写变体视为同一值。重复时 MUST 统一返回 409 与 `code=40900`，message 统一为「用户名或邮箱已被注册」，不指出具体冲突字段。并发注册同一标识时 MUST 由数据库唯一约束兜底，保证最多一个请求成功。

#### Scenario: 用户名重复

- **WHEN** username 已存在
- **THEN** 返回 409，`code=40900`，message 为「用户名或邮箱已被注册」

#### Scenario: 邮箱重复

- **WHEN** email 已存在
- **THEN** 返回 409，`code=40900`，message 为「用户名或邮箱已被注册」

#### Scenario: 大小写变体冲突

- **WHEN** 已注册 `Porter`，再注册 `porter`
- **THEN** 返回 409，不创建第二条记录

#### Scenario: 并发同名注册

- **WHEN** 两个请求同时注册同一 username
- **THEN** 一个返回 201，另一个返回 409，数据库中只有一条记录

### Requirement: 密码安全存储

password MUST 使用 bcrypt 哈希后入库，MUST NOT 以明文出现在数据库、日志或响应中。注册响应 MUST NOT 包含 password 或密码哈希。

#### Scenario: 数据库只存哈希

- **WHEN** 注册成功
- **THEN** users 表中 password 列是 bcrypt 哈希，不是明文

#### Scenario: 响应不含敏感字段

- **WHEN** 注册成功
- **THEN** 响应 data 的 key 只有 id、username、email、created_at，不含 password

#### Scenario: 日志不含密码

- **WHEN** 注册成功或失败并写日志
- **THEN** 日志不出现 password 明文或哈希

### Requirement: 注册异常处理

数据库查询错误 MUST NOT 被当作「账号不存在」继续注册。数据库不可用 MUST 返回 500 与 `code=50000`，不泄露内部错误细节。未知的唯一约束冲突 MUST 返回 500 并记录日志，不得猜测为 409。

#### Scenario: 数据库不可用

- **WHEN** 注册时数据库连接失败
- **THEN** 返回 500，`code=50000`，message 不包含 SQL 或内部错误

#### Scenario: 未知唯一约束冲突

- **WHEN** 插入触发非 username/email 的唯一约束
- **THEN** 返回 500，`code=50000`，并记录日志

### Requirement: 用户登录

已注册用户 SHALL 通过 `POST /api/v1/login`，使用 `account`（用户名或邮箱）与 `password` 登录。成功时 MUST 返回 200、`code=0`、24 小时有效的 JWT 和公开用户信息，MUST NOT 返回 password 或哈希。`data.user` MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段；JWT claims MUST 保持 `user_id`、`username`、`ver`、`iat`、`exp`，MUST NOT 新增 `role`。密码正确但 `email_verified_at` 为空的账号 MUST 返回 403、`code=40301`，MUST NOT 签发 JWT、递增 `token_version` 或登记登录提醒。

#### Scenario: 用户名登录

- **WHEN** 提交已注册的 username 与正确 password
- **THEN** 返回 200，`data.token` 非空，`data.user` 只含 id、username、email、nickname、avatar_url、role、created_at、updated_at

#### Scenario: 邮箱登录

- **WHEN** 提交已注册的 email（允许大小写与首尾空格）与正确 password
- **THEN** 返回 200 与 token，行为与用户名登录一致

#### Scenario: 响应不含敏感字段

- **WHEN** 登录成功
- **THEN** 响应 body 不出现 password、密码哈希、token_version 或 avatar_file_id

#### Scenario: JWT 不含角色

- **WHEN** 解析登录签发的 JWT
- **THEN** claims 只有 user_id、username、ver、iat、exp，不出现 role

#### Scenario: 登录成功登记提醒投递

- **WHEN** 用户使用正确凭据登录成功
- **THEN** 同一事务内新增一条 `login_alert` 的 `pending` 投递与对应 outbox 行，登录响应仍为 200 与八字段用户信息

#### Scenario: 连续登录产生不同事件

- **WHEN** 同一用户连续登录两次
- **THEN** 两次登记的 `event_id` 不同，产生两条独立投递

#### Scenario: 登录失败不登记投递

- **WHEN** 密码错误或账号不存在
- **THEN** 返回 401、`code=40100`，不新增任何邮件投递

#### Scenario: 未验证邮箱登录被拒

- **WHEN** 密码正确但 `email_verified_at` 为空
- **THEN** 返回 403、`code=40301`、message「邮箱未验证」，不签发 token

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

需要登录的接口 MUST 要求 `Authorization: Bearer <token>`。token 合法且版本匹配时 MUST 把 user_id、username 与数据库中的当前 `role` 注入请求上下文；角色 MUST NOT 取自 JWT claim。token 缺失、格式错误、无效、过期、版本不符或用户已删除 MUST 返回 401、`code=40100`、message「登录已失效，请重新登录」。数据库故障 MUST 返回 503、`code=50301`，不得当作未登录。

#### Scenario: 未携带 token

- **WHEN** 请求没有 Authorization 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 版本过期

- **WHEN** token 的 ver 小于用户当前 token_version
- **THEN** 返回 401，message 为「登录已失效，请重新登录」

#### Scenario: 合法 token

- **WHEN** token 有效且版本匹配
- **THEN** 请求继续，handler 能读到 user_id、username 与 role

#### Scenario: 角色以数据库为准

- **WHEN** token 合法，数据库中的 role 已从 user 改为 admin
- **THEN** 本次请求上下文中的 role 为 admin，无需重新登录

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
