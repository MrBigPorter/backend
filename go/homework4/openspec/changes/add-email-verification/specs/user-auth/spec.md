# Spec Delta

## MODIFIED Requirements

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

### Requirement: 用户登录

已注册用户 SHALL 通过 `POST /api/v1/login`，使用 `account`（用户名或邮箱）与 `password` 登录。成功时 MUST 返回 200、`code=0`、24 小时有效的 JWT 和公开用户信息，MUST NOT 返回 password 或哈希。`data.user` MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段；JWT claims MUST 保持 `user_id`、`username`、`ver`、`iat`、`exp`，MUST NOT 新增 `role`。密码正确但 `email_verified_at` 为空的账号 MUST 返回 403、`code=40301`，MUST NOT 签发 JWT、递增 `token_version` 或登记登录提醒。

#### Scenario: 用户名登录

- **WHEN** 提交已注册且已验证的 username 与正确 password
- **THEN** 返回 200，`data.token` 非空，`data.user` 只含 id、username、email、nickname、avatar_url、role、created_at、updated_at

#### Scenario: 邮箱登录

- **WHEN** 提交已注册且已验证的 email（允许大小写与首尾空格）与正确 password
- **THEN** 返回 200 与 token，行为与用户名登录一致

#### Scenario: 响应不含敏感字段

- **WHEN** 登录成功
- **THEN** 响应 body 不出现 password、密码哈希、token_version、avatar_file_id 或 email_verified_at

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

- **WHEN** 密码正确但 email_verified_at 为空
- **THEN** 返回 403、`code=40301`、message「邮箱未验证」，不签发 token
