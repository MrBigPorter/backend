# Spec Delta

## Purpose

为应用提供可重复、可回退的数据库迁移，以及健康检查、请求追踪与优雅关闭，使每次部署都能安全上线并快速排障。

## ADDED Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。

#### Scenario: 空库执行迁移

- **WHEN** 对空数据库执行 `up`
- **THEN** `users`、`posts`、`comments` 三张表、全部索引与 `comments` 外键/约束存在，`schema_migrations` 记录最新版本

#### Scenario: 已有库接管

- **WHEN** 对已由迭代 0 AutoMigrate 建好 `users`/`posts` 的数据库执行 `up`
- **THEN** 迁移成功记录版本，既有数据不丢失，不重复建表报错

#### Scenario: 回退与再升级

- **WHEN** 在测试库执行 `down 1` 后再执行 `up`
- **THEN** `comments` 表先被删除、再被重建，结构与第一次 `up` 一致

#### Scenario: 启动时库结构缺失

- **WHEN** 应用启动而数据库尚未迁移
- **THEN** 启动快速失败并给出明确提示，不进入正常服务状态，也不在启动过程中自动建表

### Requirement: 健康检查

`GET /healthz` MUST 免鉴权、位于 `/api/v1` 之外。服务 MUST 在 2 秒内完成一次数据库连通性检查；可用时返回 200，不可用时 MUST 返回 503 与 `code=50301`，响应 MUST NOT 包含 SQL 或内部错误细节。

#### Scenario: 服务健康

- **WHEN** 未登录请求 `GET /healthz`，数据库可连接
- **THEN** 返回 200、`code=0`，data 表示服务正常

#### Scenario: 数据库不可用

- **WHEN** 数据库连接已关闭或 ping 失败
- **THEN** 返回 503、`code=50301`，响应不含 SQL 或连接串细节

#### Scenario: 健康检查不需要 token

- **WHEN** 请求不带 `Authorization` 头，或带无效 token
- **THEN** 仍按上述规则返回，不返回 401

### Requirement: 请求追踪 ID

每个请求 MUST 获得一个 Request-ID。请求头 `X-Request-ID` 符合 `^[A-Za-z0-9._-]{1,64}$` 时 MUST 沿用该值，否则 MUST 由服务端重新生成。响应头 MUST 回显 `X-Request-ID`，统一响应体 MUST 包含同值的 `request_id` 字段，日志 MUST 记录同一 ID。

#### Scenario: 客户端提供合法 ID

- **WHEN** 请求带 `X-Request-ID: trace-123`
- **THEN** 响应头为 `trace-123`，响应体 `request_id` 也是 `trace-123`，日志包含该值

#### Scenario: 未提供 ID

- **WHEN** 请求不带 `X-Request-ID`
- **THEN** 服务端生成新 ID，响应头与响应体一致

#### Scenario: 非法 ID 被替换

- **WHEN** 请求头包含超长值、空格、尖括号或其他非法字符
- **THEN** 服务端丢弃该值并生成新 ID，响应头与响应体使用新值

#### Scenario: 不同请求 ID 不同

- **WHEN** 连续发起两个未带 ID 的请求
- **THEN** 两次返回的 `request_id` 不相同

### Requirement: HTTP 服务超时与优雅关闭

HTTP 服务 MUST 设置读头、读、写、空闲超时。收到 SIGTERM 或 SIGINT 后 MUST 停止接收新请求，等待在途请求完成，最多等待 10 秒；随后 MUST 关闭数据库连接再退出。正常关闭 MUST NOT 记为错误。

#### Scenario: 收到 SIGTERM

- **WHEN** 服务运行中收到 SIGTERM
- **THEN** 不再接受新连接，在途请求在 10 秒内完成，进程正常退出，退出码为 0

#### Scenario: 在途请求超时

- **WHEN** 关闭时仍有请求超过 10 秒未完成
- **THEN** 服务强制关闭并记录错误，进程仍然退出，不无限等待

#### Scenario: 正常关闭不报错

- **WHEN** `ListenAndServe` 因关闭返回 `http.ErrServerClosed`
- **THEN** 服务按正常关闭处理，不输出致命错误

#### Scenario: 关闭后才释放数据库

- **WHEN** 优雅关闭流程执行
- **THEN** 数据库连接在 `Shutdown` 返回后才关闭，在途请求不会因连接提前释放而失败
