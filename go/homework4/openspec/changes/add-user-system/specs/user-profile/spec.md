# Spec Delta

## Purpose

让已登录用户维护自己的昵称、头像和密码，并让系统区分普通用户与管理员：资料修改只影响本人，改密使全部旧 token 失效，角色以数据库为唯一事实源。

## ADDED Requirements

### Requirement: 个人资料读取

已登录用户 SHALL 通过 `GET /api/v1/users/me` 读取自己的资料。响应 MUST 只包含 `id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at` 八个字段，MUST NOT 包含 `password`、`token_version`、`avatar_key`、`deleted_at`。响应 MUST 带 `Cache-Control: no-store`。未登录 MUST 返回 401 与 `code=40100`；数据库故障 MUST 返回 503 与 `code=50301`。

#### Scenario: 读取资料成功

- **WHEN** 已登录用户请求 `GET /api/v1/users/me`
- **THEN** 返回 200、`code=0`，data 恰好包含上述八个字段

#### Scenario: 未登录读取资料

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，不返回任何用户数据

#### Scenario: 鉴权数据库不可用

- **WHEN** 读取资料时鉴权查询因数据库故障失败
- **THEN** 返回 503、`code=50301`

### Requirement: 个人资料更新

已登录用户 SHALL 通过 `PUT /api/v1/users/me` 更新自己的昵称。请求体 MUST 包含 `nickname`；trim 后 MUST 为 1–50 个字符（按 rune 计），MUST NOT 包含 NUL 或控制字符。昵称 MUST NOT 要求唯一。请求体中的 `username`、`email`、`role`、`avatar_url` MUST 被忽略；成功 MUST 只写入 `nickname`，返回与读取接口相同的八字段资料。校验失败 MUST 返回 400 与 `code=40000`，且不修改数据。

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

#### Scenario: 未登录更新资料

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`，且不修改数据

### Requirement: 头像上传

已登录用户 SHALL 通过 `PUT /api/v1/users/me/avatar` 以 multipart 表单字段 `avatar` 上传头像。文件 MUST 不超过 512 KiB；服务端 MUST 根据文件内容识别类型，只接受 `image/jpeg` 与 `image/png`，MUST NOT 信任客户端文件名或 `Content-Type`。图片宽高 MUST 都不超过 4096 像素。对象 key MUST 由服务端随机生成，格式为 `avatars/{userID}/{随机十六进制}.{jpg|png}`，MUST NOT 包含原始文件名。成功后 MUST 写入 `avatar_key` 与 `avatar_url` 并返回八字段资料；旧对象删除失败 MUST 只记录 warn，不影响响应。存储不可用 MUST 返回 503 与 `code=50301`；数据库写入失败 MUST 删除刚上传的新对象，并返回 500 与 `code=50000`。响应与日志 MUST NOT 泄露 S3 endpoint、凭据或对象内容。

#### Scenario: 上传头像成功

- **WHEN** 用户上传合法的 JPEG 或 PNG，大小不超过 512 KiB、尺寸不超过 4096×4096
- **THEN** 返回 200，`avatar_url` 非空，数据库中的 `avatar_key` 对应新对象

#### Scenario: 文件超过大小上限

- **WHEN** 上传 513 KiB 或更大的文件
- **THEN** 返回 400、`code=40000`，不写入对象或数据库

#### Scenario: 非图片或 SVG

- **WHEN** 上传 SVG、文本、可执行文件，或伪装成图片但内容不是 JPEG/PNG 的文件
- **THEN** 返回 400、`code=40000`，不写入对象或数据库

#### Scenario: 图片尺寸过大

- **WHEN** 上传宽或高超过 4096 像素的 JPEG/PNG
- **THEN** 返回 400、`code=40000`，不写入对象或数据库

#### Scenario: 缺少头像文件

- **WHEN** 请求没有 `avatar` 字段或文件为空
- **THEN** 返回 400、`code=40000`

#### Scenario: 文件名包含路径穿越

- **WHEN** 上传文件名为 `../../etc/passwd` 或包含路径分隔符
- **THEN** 对象 key 仍由服务端随机生成，不使用原始文件名

#### Scenario: 存储不可用

- **WHEN** S3/MinIO 未配置、超时或返回 5xx
- **THEN** 返回 503、`code=50301`，数据库保持不变，响应不含存储凭据

#### Scenario: 数据库写入失败清理对象

- **WHEN** 对象上传成功但更新 `avatar_key`/`avatar_url` 失败
- **THEN** 返回 500、`code=50000`，并 best-effort 删除刚上传的新对象

#### Scenario: 旧头像删除失败

- **WHEN** 新头像上传与数据库更新成功，但删除旧对象失败
- **THEN** 仍返回 200 与新 `avatar_url`，只记录 warn

### Requirement: 头像删除

已登录用户 SHALL 通过 `DELETE /api/v1/users/me/avatar` 删除自己的头像。成功 MUST 清空 `avatar_key` 与 `avatar_url` 并返回 200 与统一成功结构；删除对象 MUST 为 best-effort，对象删除失败 MUST NOT 改变成功响应。用户本来没有头像时 MUST 幂等返回 200。未登录 MUST 返回 401 与 `code=40100`。

#### Scenario: 删除头像成功

- **WHEN** 有头像的用户调用删除接口
- **THEN** 返回 200，随后资料中的 `avatar_url` 为空

#### Scenario: 重复删除头像

- **WHEN** 没有头像的用户再次调用删除接口
- **THEN** 返回 200，不返回 404 或 500

#### Scenario: 对象删除失败

- **WHEN** 数据库已清空头像字段，但删除 S3 对象失败
- **THEN** 仍返回 200，`avatar_url` 为空，只记录 warn

#### Scenario: 未登录删除头像

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

### Requirement: 修改密码

已登录用户 SHALL 通过 `PUT /api/v1/users/me/password` 修改自己的密码。请求体 MUST 包含 `old_password` 与 `new_password`；`new_password` MUST 为 6–72 字节。服务端 MUST 用 bcrypt 校验旧密码，并用条件更新 `WHERE id = ? AND password = ?` 写入新哈希，同时把 `token_version` 加 1、更新 `password_updated_at`。成功后 MUST 返回 200、data 为 null、`Cache-Control: no-store`，且 MUST NOT 签发新 token。旧密码错误或新密码不合规 MUST 返回 400 与 `code=40000`。并发修改同一账号时 MUST 最多一个请求成功，其余按旧密码错误处理。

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
