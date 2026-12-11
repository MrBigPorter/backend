# Spec Delta

## MODIFIED Requirements

### Requirement: 修改密码

已登录用户 SHALL 通过 `PUT /api/v1/users/me/password` 修改自己的密码。请求体 MUST 包含 `old_password` 与 `new_password`；`new_password` MUST 为 6–72 字节。服务端 MUST 用 bcrypt 校验旧密码，并用条件更新 `WHERE id = ? AND password = ?` 写入新哈希，同时把 `token_version` 加 1、更新 `password_updated_at`。成功后 MUST 返回 200、data 为 null、`Cache-Control: no-store`，且 MUST NOT 签发新 token。旧密码错误或新密码不合规 MUST 返回 400 与 `code=40000`。并发修改同一账号时 MUST 最多一个请求成功，其余按旧密码错误处理。改密成功时 MUST 在同一事务登记一条 `password_changed` 邮件投递与对应 outbox 行；改密响应、`token_version` 语义与错误码 MUST NOT 因通知登记而改变。

#### Scenario: 修改密码成功

- **WHEN** 用户提交正确的 `old_password` 与合法的 `new_password`
- **THEN** 返回 200，密码哈希更新，`token_version` 加 1，data 为 null

#### Scenario: 改密后全部旧 token 失效

- **WHEN** 用户改密成功后，用改密前签发的 token 请求任意受保护接口
- **THEN** 返回 401、`code=40100`，包括发起改密的那个 token

#### Scenario: 旧密码错误

- **WHEN** `old_password` 与当前密码不匹配
- **THEN** 返回 400、`code=40000`，密码与 `token_version` 不变

#### Scenario: 新密码不合规

- **WHEN** `new_password` 少于 6 字节、超过 72 字节、为空或缺失
- **THEN** 返回 400、`code=40000`，密码不变

#### Scenario: 并发改密

- **WHEN** 两个请求同时用同一个正确旧密码修改同一账号
- **THEN** 最多一个返回 200，另一个返回 400、`code=40000`，`token_version` 只增加一次

#### Scenario: 未登录改密

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，且不修改密码

#### Scenario: 改密不泄露凭据

- **WHEN** 改密成功或失败
- **THEN** 响应与日志都不出现旧密码、新密码、密码哈希或完整 token

#### Scenario: 改密成功登记通知

- **WHEN** 用户成功修改密码
- **THEN** `notification_deliveries` 新增一条 `event_id=password_changed:<user_id>:<new_token_version>` 的 `pending` 投递，outbox 存在对应行，改密响应仍为 200 且 data 为 null

#### Scenario: 改密失败不登记通知

- **WHEN** 旧密码错误、新密码不合规或未登录
- **THEN** 不新增任何邮件投递
