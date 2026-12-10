# Spec Delta

## MODIFIED Requirements

### Requirement: 用户注册

未登录访客 SHALL 能通过 `POST /api/v1/register` 使用 username、email、password 创建账号。成功后 SHALL 返回 201 与公开用户信息，不下发 token，不创建登录态。新账号的 `nickname` MUST 默认等于归一化后的 `username`，`role` MUST 默认为 `user`，`avatar_url` MUST 为空字符串。注册响应的 data MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段，MUST NOT 包含 `password`、`token_version` 或 `avatar_file_id`。注册成功时 MUST 在同一事务登记一条 `register_welcome` 邮件投递与对应 outbox 行；注册响应契约、状态码与错误码 MUST NOT 因通知登记而改变。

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

- **WHEN** 一个新用户注册成功
- **THEN** `notification_deliveries` 存在 `event_id=register_welcome:<user_id>` 的 `pending` 投递，outbox 存在对应的 `notification.email` 行，注册响应仍为 201 与八字段

#### Scenario: 重复注册请求不重复登记

- **WHEN** 同一用户已登记过 `register_welcome` 投递
- **THEN** 再次登记同一 `event_id` 不新增投递或 outbox 行

### Requirement: 用户登录

已注册用户 SHALL 通过 `POST /api/v1/login`，使用 `account`（用户名或邮箱）与 `password` 登录。成功时 MUST 返回 200、`code=0`、24 小时有效的 JWT 和公开用户信息，MUST NOT 返回 password 或哈希。`data.user` MUST 包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段；JWT claims MUST 保持 `user_id`、`username`、`ver`、`iat`、`exp`，MUST NOT 新增 `role`。登录成功时 MUST 在同一事务登记一条 `login_alert` 邮件投递与对应 outbox 行，每次登录使用不同的 `event_id`；登录响应、401 与 500 的既有契约 MUST NOT 因通知登记而改变。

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
- **THEN** `notification_deliveries` 新增一条 `login_alert` 的 `pending` 投递，outbox 存在对应行，登录响应仍为 200 与八字段用户信息

#### Scenario: 连续登录产生不同事件

- **WHEN** 同一用户连续登录两次
- **THEN** 两次登记的 `event_id` 不同，产生两条独立投递

#### Scenario: 登录失败不登记投递

- **WHEN** 密码错误或账号不存在
- **THEN** 返回 401、`code=40100`，不新增任何邮件投递
