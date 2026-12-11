# user-profile Specification

## Purpose

让已登录用户维护自己的昵称、头像和密码，并让系统区分普通用户与管理员：资料修改只影响本人，头像复用文件上传能力的 `files` 记录，改密使全部旧 token 失效，角色以数据库为唯一事实源。

## Requirements

### Requirement: 个人资料读取

已登录用户 SHALL 通过 `GET /api/v1/users/me` 读取自己的资料。响应 MUST 只包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段，MUST NOT 包含 `password`、`token_version`、`avatar_file_id`、`deleted_at`。响应 MUST 带 `Cache-Control: no-store`。未登录 MUST 返回 401 与 `code=40100`；数据库故障 MUST 返回 503 与 `code=50301`。

#### Scenario: 读取资料成功

- **WHEN** 已登录用户请求 `GET /api/v1/users/me`
- **THEN** 返回 200、`code=0`，data 恰好包含上述八个字段

#### Scenario: 未登录读取资料

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，不返回任何用户数据

#### Scenario: 鉴权数据库不可用

- **WHEN** 读取资料时鉴权查询因数据库故障失败
- **THEN** 返回 503、`code=50301`

#### Scenario: 未绑定头像

- **WHEN** 用户从未绑定过头像
- **THEN** `avatar_url` 为空字符串，响应不出现 `avatar_file_id`

### Requirement: 个人资料更新

已登录用户 SHALL 通过 `PUT /api/v1/users/me` 更新自己的昵称，并可选地绑定头像文件。`nickname` 若提供，trim 后 MUST 为 1–50 个字符（按 rune 计），MUST NOT 包含 NUL 或控制字符；昵称 MUST NOT 要求唯一。`avatar_file_id` 若提供，MUST 指向本人、`purpose=avatar`、`status=ready` 且未删除的文件，并 MUST 在同一事务完成绑定。请求体中的 `username`、`email`、`role`、`avatar_url` MUST 被忽略；成功 MUST 返回与读取接口相同的八字段资料。校验失败 MUST 返回 400 与 `code=40000`，且不修改任何数据。

#### Scenario: 更新昵称成功

- **WHEN** 用户提交 `{"nickname":"波特"}`
- **THEN** 返回 200，`nickname` 变为 `波特`，其余资料不变

#### Scenario: 昵称首尾空白被去除

- **WHEN** 用户提交 `{"nickname":"  波特  "}`
- **THEN** 返回 200，响应与数据库中的昵称为 `波特`

#### Scenario: 昵称为空或超长

- **WHEN** `nickname` 缺失、为空白，或 trim 后超过 50 个字符
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 昵称含控制字符

- **WHEN** `nickname` 包含 NUL、换行或其他控制字符
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 昵称允许重复

- **WHEN** 两个用户先后把昵称设为相同值
- **THEN** 两次都返回 200，数据库中允许重复昵称

#### Scenario: 请求体伪造 role 或 email

- **WHEN** 用户提交 `{"nickname":"波特","role":"admin","email":"other@example.com"}`
- **THEN** 只更新昵称，role 与 email 保持原值

#### Scenario: 同时绑定头像

- **WHEN** 用户提交 `{"nickname":"波特","avatar_file_id":42}` 且文件 42 是本人的 ready 头像
- **THEN** 昵称与头像在同一事务更新，响应 `avatar_url` 为新头像地址

#### Scenario: 未登录更新资料

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，且不修改数据

### Requirement: 头像绑定

用户 SHALL 通过 `PUT /api/v1/users/me` 的 `avatar_file_id` 把已上传头像绑定为当前头像。文件 MUST 属于本人、`purpose=avatar`、`status=ready`、未删除；否则 MUST 返回 404 或 400/`code=40001`，不暴露他人文件是否存在。绑定 MUST 在同一事务写入 `users.avatar_file_id`、`users.avatar_url` 和 `files.attached_at`，并 MUST 清空旧头像文件的 `attached_at`。旧头像对象 MUST 在事务提交后 best-effort 删除，删除失败只记录 warn。并发绑定 MUST 最多一个请求成为当前头像。

#### Scenario: 首次绑定头像

- **WHEN** 用户把自己的 ready 头像文件 42 绑定为当前头像
- **THEN** `users.avatar_file_id=42`、`avatar_url` 非空、文件 42 的 `attached_at` 非空

#### Scenario: 替换头像

- **WHEN** 用户已有头像 42，再绑定新头像 43
- **THEN** 事务后 `avatar_file_id=43`，文件 42 的 `attached_at` 被清空，文件 43 的 `attached_at` 被写入；旧对象被 best-effort 删除

#### Scenario: 绑定他人文件

- **WHEN** 用户提交他人的 `avatar_file_id`
- **THEN** 返回 404、`code=40400`，不修改当前头像

#### Scenario: 绑定非头像文件

- **WHEN** 用户提交 `purpose=attachment` 或 `status` 不是 `ready` 的文件
- **THEN** 返回 400、`code=40001`，不修改当前头像

#### Scenario: 并发绑定

- **WHEN** 两个请求同时绑定不同头像文件
- **THEN** 最多一个事务成功；最终 `users.avatar_file_id` 指向其中一个，另一个文件不被标记为使用中

#### Scenario: 绑定后删除受保护

- **WHEN** 文件已绑定为头像，用户调用文件删除接口
- **THEN** 返回 409、`code=40900`，提示先解绑

#### Scenario: 绑定事务失败

- **WHEN** 写 `users` 或 `files.attached_at` 时数据库报错
- **THEN** 整个绑定事务回滚，资料与文件状态都不变

### Requirement: 头像删除

已登录用户 SHALL 通过 `DELETE /api/v1/users/me/avatar` 解除自己的头像绑定。成功 MUST 清空 `users.avatar_file_id` 与 `users.avatar_url`，并 MUST 在事务内清空对应 `files.attached_at`；随后 MUST best-effort 删除该文件记录与对象，失败 MUST 只记录 warn，不改变成功响应。用户本来没有头像时 MUST 幂等返回 200。未登录 MUST 返回 401 与 `code=40100`。

#### Scenario: 删除头像成功

- **WHEN** 有头像的用户调用删除接口
- **THEN** 返回 200，随后资料中的 `avatar_url` 为空，原文件的 `attached_at` 为空

#### Scenario: 重复删除头像

- **WHEN** 没有头像的用户再次调用删除接口
- **THEN** 返回 200，不返回 404 或 500

#### Scenario: 对象删除失败

- **WHEN** 数据库已清空绑定，但删除对象或文件记录失败
- **THEN** 仍返回 200，`avatar_url` 为空，只记录 warn

#### Scenario: 删除后文件可再删

- **WHEN** 解绑后用户调用原文件的删除接口
- **THEN** 条件删除命中，文件进入 `deleted`，不再因 `attached_at` 返回 409

#### Scenario: 未登录删除头像

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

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

### Requirement: 角色与管理员授权

`users.role` MUST 只有 `user` 与 `admin` 两个合法值，默认 `user`，并由数据库约束保证。角色 MUST 以数据库为唯一事实源；JWT MUST NOT 包含 role claim，鉴权中间件 MUST 在每次请求读取当前 role。管理员角色变更 MUST 在下一次请求立即生效，无需重新登录。管理员接口 MUST 由 `RequireAdmin` 保护：非管理员 MUST 返回 403 与 `code=40300`；未登录 MUST 返回 401 与 `code=40100`；鉴权时数据库故障 MUST 返回 503 与 `code=50301`。系统 MUST NOT 提供修改角色的 HTTP 接口，首个管理员由运维 SQL 设置。

#### Scenario: 普通用户访问管理员接口

- **WHEN** role 为 `user` 的已登录用户请求任意 `/api/v1/admin` 接口
- **THEN** 返回 403、`code=40300`、message「无权限」

#### Scenario: 管理员访问管理员接口

- **WHEN** role 为 `admin` 的已登录用户请求管理员接口
- **THEN** 请求继续进入 handler，不返回 403

#### Scenario: 提升管理员后旧 token 立即生效

- **WHEN** 运维把某用户的 role 从 `user` 改为 `admin`，该用户继续使用改角色前签发的 token
- **THEN** 下一次管理员请求按 admin 放行，无需重新登录

#### Scenario: 降权后立即失效

- **WHEN** 运维把某用户的 role 从 `admin` 改为 `user`，该用户继续使用改角色前签发的 token
- **THEN** 下一次管理员请求返回 403、`code=40300`

#### Scenario: 非法角色被数据库拒绝

- **WHEN** 直接向数据库写入 `role='superadmin'` 或空值
- **THEN** 数据库约束拒绝写入

#### Scenario: 未登录访问管理员接口

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，不进入管理员判断

#### Scenario: 鉴权数据库故障

- **WHEN** `RequireAuth` 查询 token_version 或 role 时数据库不可用
- **THEN** 返回 503、`code=50301`，不当作 403 或 401
