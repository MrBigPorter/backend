# Spec Delta

## MODIFIED Requirements

### Requirement: 用户注册

未登录访客 SHALL 能通过 `POST /api/v1/register` 使用 username、email、password 创建账号。成功后 SHALL 返回 201 与公开用户信息，不下发 token，不创建登录态。新账号的 `nickname` MUST 默认等于归一化后的 `username`，`role` MUST 默认为 `user`，`avatar_url` MUST 为空字符串。注册响应的 data MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段，MUST NOT 包含 `password`、`token_version` 或 `avatar_file_id`。

#### Scenario: 注册成功

- **WHEN** 提交未占用的合法 username、email、password
- **THEN** 返回 HTTP 201，body 为 `code=0`，data 含 id、username、email、nickname、avatar_url、role、created_at、updated_at

#### Scenario: 注册昵称默认用户名

- **WHEN** 以 username `porter` 注册成功
- **THEN** 响应与数据库中的 `nickname` 均为 `porter`，`role` 为 `user`

#### Scenario: 注册不产生登录态

- **WHEN** 注册成功
- **THEN** 响应不含 token，服务端不保存会话或登录状态

### Requirement: 用户登录

已注册用户 SHALL 通过 `POST /api/v1/login`，使用 `account`（用户名或邮箱）与 `password` 登录。成功时 MUST 返回 200、`code=0`、24 小时有效的 JWT 和公开用户信息，MUST NOT 返回 password 或哈希。`data.user` MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段；JWT claims MUST 保持 `user_id`、`username`、`ver`、`iat`、`exp`，MUST NOT 新增 `role`。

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
