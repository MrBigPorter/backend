# Spec Delta

## MODIFIED Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。000004 MUST 按「加可空无默认列 → 回填 `status='published'` → 设置默认 `draft` 与 NOT NULL → 建 CHECK/索引」的顺序执行，down 1 属有损回退。000006 MUST 在版本 5 之上创建 `files`、`video_transcodes`、`outbox`，down MUST 先删 `outbox`、`video_transcodes`，再删 `files`。

#### Scenario: 空库执行迁移

- **WHEN** 对空数据库执行 `up`
- **THEN** `users`、`posts`、`comments` 三张表、全部索引与 `comments` 外键/约束存在，`schema_migrations` 记录最新版本

#### Scenario: 已有库接管

- **WHEN** 对已由迭代 0 AutoMigrate 建好 `users`/`posts` 的数据库执行 `up`
- **THEN** 迁移成功记录版本，既有数据不丢失，不重复建表报错

#### Scenario: 回退与再升级

- **WHEN** 在测试库执行 `down 1` 后再执行 `up`
- **THEN** 最近一次迁移的结构变更被回退，再 `up` 后结构与第一次 `up` 一致；`schema_migrations` 版本号同步变化

#### Scenario: 启动时库结构缺失

- **WHEN** 应用启动而数据库尚未迁移
- **THEN** 启动快速失败并给出明确提示，不进入正常服务状态，也不在启动过程中自动建表

#### Scenario: 000004 回填存量文章

- **WHEN** 版本 3 的数据库中已有一篇旧文章，执行 `up` 到 000004
- **THEN** 旧文章 `status='published'`、`view_count=0`、`deleted_at` 为空；新插入且不指定 `status` 的行 `status='draft'`

#### Scenario: 000004 down 有损并删除关联评论

- **WHEN** 存在软删除文章及其评论，执行 `down 1`（从版本 4 回到版本 3）
- **THEN** 软删除文章被物理删除，其评论因 `comments.post_id` 外键的 `ON DELETE CASCADE` 一并删除；未删除文章与评论保留

#### Scenario: 从版本 5 升级到 000006

- **WHEN** 版本 5 的数据库执行 `up`
- **THEN** 创建 `files`、`video_transcodes`、`outbox` 及各自索引/约束，版本变为 6，既有四张表数据不变

#### Scenario: 000006 回退顺序

- **WHEN** 从版本 6 执行 `down 1`
- **THEN** 先删除 `outbox`，再删除 `video_transcodes`，最后删除 `files`；版本回到 5，`users`/`posts`/`comments` 不受影响

#### Scenario: 000006 重复升降级

- **WHEN** 在测试库执行 `up` → `down 1` → `up`
- **THEN** 每次结构与首次 `up` 一致，无重复建表或残留对象错误

### Requirement: 请求超时

HTTP 请求 MUST 在分组配置的时限内完成，超时 MUST 返回 504 与 `code=50400`。公开与受保护业务组 MUST 使用默认 3 秒，上传组 MUST 使用独立的 30 秒时限；超时 MUST 取消请求 context，使数据库查询等下游操作随即停止。响应 MUST 只写一次；访问日志 MUST 记录 `status=504`。各组时限 MUST 可配置，且 MUST 小于 HTTP 写超时与优雅关闭等待时间。

#### Scenario: 慢请求超时

- **WHEN** 一个公开或受保护组 handler 执行超过 3 秒仍未写出响应
- **THEN** 返回 504、`code=50400`、message「请求超时」，进程继续运行

#### Scenario: 超时只写一次响应

- **WHEN** 超时发生后被取消的 handler 继续尝试写响应
- **THEN** 响应体只包含一次 504 的统一 JSON，不出现重复或拼接内容

#### Scenario: 超时取消下游查询

- **WHEN** 数据库查询因超时被取消
- **THEN** 查询尽快返回，不继续占用连接，错误不泄露 SQL 细节

#### Scenario: 客户端断开取消下游查询

- **WHEN** 客户端在请求完成前断开连接
- **THEN** 请求 context 被取消，数据库查询尽快返回；不重复写响应、不泄漏 goroutine、不记为 500

#### Scenario: 超时记录访问日志

- **WHEN** 请求以 504 结束
- **THEN** 访问日志包含 `request_id`、method、path、`status=504` 与 latency

#### Scenario: 超时阈值与写超时或关闭等待冲突时启动失败

- **WHEN** 任一分组时限小于等于 0，或上传组时限加 5 秒后不小于 `WriteTimeout`（45s）与优雅关闭等待时间（35s）
- **THEN** 启动失败并给出明确配置错误，不进入服务状态

#### Scenario: 正常请求不受影响

- **WHEN** 请求在所属分组时限内完成
- **THEN** 返回原有业务状态码，不出现 504

#### Scenario: 上传组独立时限

- **WHEN** complete 或 delete 在 3 秒后、30 秒内完成
- **THEN** 请求正常返回，不因原全局 3 秒超时被中断

#### Scenario: 子组不能延长父组时限

- **WHEN** 上传路由挂在 30 秒分组而公开路由挂在 3 秒分组
- **THEN** 各组按自身 deadline 执行；未挂载任何分组的路径不自动继承 3 秒超时

### Requirement: 公开接口限流

公开读接口与 `POST /api/v1/login`、`POST /api/v1/register` MUST 按客户端 IP 限流，默认每个 IP 每秒 10 个请求、突发 20，MUST 可配置。超过配额 MUST 返回 429、`code=42900`、message「请求过于频繁」，并 MUST 返回 `Retry-After` 头，值为不小于 1 的整数秒。`GET /healthz`、`OPTIONS` 请求与受鉴权保护的写接口 MUST NOT 消耗公开配额。限流 MUST 按 IP 相互独立；功能关闭时 MUST NOT 返回 429。上传组 MUST 额外按 `user:<id>` 限流，默认每秒 1 个、突发 10，与公开 IP 配额相互独立。

#### Scenario: 超过突发配额

- **WHEN** 同一 IP 在短时间内连续发起超过 burst 的公开请求
- **THEN** 超出部分返回 429、`code=42900`，带 `Retry-After`，响应仍为统一 JSON 且含 `request_id`

#### Scenario: 等待后恢复

- **WHEN** 被限流的 IP 等待 `Retry-After` 秒后再次请求
- **THEN** 请求恢复正常处理，返回 200

#### Scenario: IP 之间互不影响

- **WHEN** IP A 已耗尽配额，IP B 发起公开请求
- **THEN** IP B 仍返回 200，不返回 429

#### Scenario: 登录与注册受限

- **WHEN** 同一 IP 高频调用登录或注册接口
- **THEN** 超出配额后返回 429、`code=42900`，不继续校验凭据

#### Scenario: 健康检查与预检不限流

- **WHEN** 高频请求 `GET /healthz` 或发送 `OPTIONS` 预检
- **THEN** 不消耗配额，不返回 429

#### Scenario: 受保护写接口不限流

- **WHEN** 同一 IP 高频调用需要登录的创建、更新或删除接口
- **THEN** 不因公开限流返回 429

#### Scenario: 关闭限流

- **WHEN** 配置关闭限流后高频请求公开接口
- **THEN** 不返回 429

#### Scenario: 上传按用户限流

- **WHEN** 同一用户高频调用 presign/complete，另一用户同时上传
- **THEN** 前者超出配额返回 429/`42900` 并带 `Retry-After`，后者不受影响

#### Scenario: 上传限流与公开限流独立

- **WHEN** 某 IP 的公开配额已耗尽但该用户只调用上传组
- **THEN** 上传组只按 `user:<id>` 判断，不因公开 IP 配额被拒绝；反之亦然

### Requirement: 统一错误出口

未知路由 MUST 返回 404 与 `code=40400`；已知路径使用不支持的方法 MUST 返回 405 与 `code=40500`；panic MUST 被恢复为 500 与 `code=50000`，进程不退出；超出限流配额 MUST 返回 429 与 `code=42900` 并带 `Retry-After`；目标文件超过大小上限 MUST 返回 413 与 `code=41300`；类型不在允许列表或内容探测不符 MUST 返回 415 与 `code=41500`。上述响应 MUST 使用统一 JSON 结构，并在请求经过追踪中间件时包含 `request_id`。若 panic 发生时响应已写出，服务 MUST NOT 再次写响应体，但仍 MUST 记录 error 日志，且 MUST 中止后续 handler 执行。

#### Scenario: 未知路由与错误方法

- **WHEN** 请求不存在的路径，或对已知路径使用不支持的方法
- **THEN** 分别返回 404/`40400` 与 405/`40500` 的统一 JSON，且包含 `request_id`

#### Scenario: panic 被统一处理

- **WHEN** handler 发生 panic 且尚未写出响应
- **THEN** 返回 500/`50000` 的统一 JSON，记录含堆栈的 error 日志与 `request_id`，进程继续运行

#### Scenario: panic 时响应已写出

- **WHEN** handler 写出部分响应后 panic
- **THEN** 不重复写响应体，仍记录 error 日志，访问日志记录 500

#### Scenario: 限流响应格式统一

- **WHEN** 请求因限流被拒绝
- **THEN** 返回 429/`42900` 的统一 JSON，含 `request_id` 与 `Retry-After` 头，日志级别为 warn

#### Scenario: 文件超限与类型拒绝

- **WHEN** 目标文件超过类型上限，或类型不在允许列表、内容探测不符
- **THEN** 分别返回 413/`41300` 与 415/`41500` 的统一 JSON，含 `request_id`，与请求体超限的 400/`40000` 区分

#### Scenario: 上传接口错误不泄露内部信息

- **WHEN** 对象存储或数据库返回内部错误
- **THEN** 客户端只收到统一错误码与通用消息，桶名、endpoint、凭据与签名 URL 不出现在响应中
