# Spec Delta

## ADDED Requirements

### Requirement: 请求超时

HTTP 请求 MUST 在 3 秒内完成，超时 MUST 返回 504 与 `code=50400`。超时 MUST 取消请求 context，使数据库查询等下游操作随即停止。响应 MUST 只写一次；访问日志 MUST 记录 `status=504`。超时阈值 MUST 可配置，且 MUST 小于 HTTP 写超时与优雅关闭等待时间。

#### Scenario: 慢请求超时

- **WHEN** 一个 handler 执行超过 3 秒仍未写出响应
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

- **WHEN** `REQUEST_TIMEOUT` 小于等于 0，或不小于 `WriteTimeout`（15s）与优雅关闭等待时间（10s）
- **THEN** 启动失败并给出明确配置错误，不进入服务状态

#### Scenario: 正常请求不受影响

- **WHEN** 请求在 3 秒内完成
- **THEN** 返回原有业务状态码，不出现 504

### Requirement: 依赖故障与错误映射

数据库连接池关闭、连接耗尽或查询失败时，业务接口 MUST 返回既有统一错误 500 与 `code=50000`；鉴权查询失败 MUST 返回 503 与 `code=50301`。系统 MUST NOT 把数据库故障误判为 400/403/404，也 MUST NOT 把鉴权故障当作未登录返回 401。响应 MUST NOT 包含 SQL、连接串或堆栈。浏览量批量落库失败时 MUST 整批回加计数并在下一周期重试，不得丢失或重复。

#### Scenario: 业务查询时数据库不可用

- **WHEN** 发布、更新、公开读取、作者读取或评论查询时连接池已关闭
- **THEN** 返回 500、`code=50000`，不返回 404 或 401，响应不含 SQL 细节

#### Scenario: 鉴权查询时数据库不可用

- **WHEN** 鉴权中间件查询 `token_version` 时数据库故障
- **THEN** 返回 503、`code=50301`，不得当作未登录返回 401

#### Scenario: 浏览量 flush 失败回加并重试

- **WHEN** 浏览量批量落库失败
- **THEN** 整批计数回加，下一周期重试成功，最终值等于请求增量，不丢失不重复

### Requirement: 数据库连接池有界

应用 MUST 为底层 `database/sql` 连接池设置上限，MUST NOT 依赖 `MaxOpenConns=0`（无上限）的默认行为。默认值 MUST 为最大打开连接 25、最大空闲连接 10、连接寿命 30 分钟、连接空闲超时 10 分钟，并 MUST 可通过 `DB_MAX_OPEN_CONNS`、`DB_MAX_IDLE_CONNS`、`DB_CONN_MAX_LIFETIME`、`DB_CONN_MAX_IDLE_TIME` 覆盖。启动 MUST 校验 `max_open >= 1`、`0 <= max_idle <= max_open`、`lifetime > 0`、`idle_time > 0`，非法值 MUST 启动失败。并发超过上限时请求 MUST 排队等待而不是无限新建连接；排队超过请求超时 MUST 返回 504/50400，而不是 `connection refused` 或 500。

#### Scenario: 默认值生效

- **WHEN** 配置文件未写连接池参数
- **THEN** `MaxOpenConns=25`、`MaxIdleConns=10`、`ConnMaxLifetime=30m`、`ConnMaxIdleTime=10m`，底层 `sql.DB.Stats().MaxOpenConnections` 为 25

#### Scenario: 环境变量覆盖

- **WHEN** 设置 `DB_MAX_OPEN_CONNS=7`、`DB_MAX_IDLE_CONNS=3`、`DB_CONN_MAX_LIFETIME=45s`、`DB_CONN_MAX_IDLE_TIME=90s`
- **THEN** 配置加载为 7 / 3 / 45s / 90s

#### Scenario: 非法连接池配置启动失败

- **WHEN** `db_max_open_conns=0`、`db_max_idle_conns > db_max_open_conns`、`db_conn_max_lifetime <= 0` 或 `db_conn_max_idle_time <= 0`
- **THEN** 启动失败并指出具体字段，不连库、不监听端口

#### Scenario: 并发超过上限时排队

- **WHEN** 连接池上限为 1，10 个 goroutine 同时执行查询
- **THEN** 10 个请求全部成功，`sql.DB.Stats().WaitCount > 0`，`MaxOpenConnections` 仍为 1，不出现连接拒绝

## MODIFIED Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。000004 MUST 按「加可空无默认列 → 回填 `status='published'` → 设置默认 `draft` 与 NOT NULL → 建 CHECK/索引」的顺序执行，down 1 属有损回退。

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

### Requirement: 结构化日志

运行日志 MUST 使用 `log/slog` 输出到 stdout，包含级别、时间、消息与结构化字段；开发环境 MUST 使用文本格式与 info 级别，生产环境 MUST 使用 JSON 格式与 warn 级别，且 MUST 可通过 `LOG_LEVEL`、`LOG_FORMAT` 覆盖。每个请求 MUST 产生一条访问日志，包含 `request_id`、method、path、status、latency；2xx/3xx 记为 info，4xx 记为 warn，5xx 记为 error。访问日志 SHALL 通过有界队列异步写入，队列满时 MAY 丢弃并 MUST 累计丢弃计数，且 MUST 按固定周期输出累计值（如 `access_log_dropped_total`）；错误日志、panic 日志与启动/关闭日志 MUST 同步写入。日志 MUST NOT 包含密码、token、Authorization 头或请求体。GORM SQL 日志 MUST 使用同一 logger，保留参数化占位符与 200ms 慢查询阈值，并 MUST 在请求上下文中携带同一 `request_id`。

#### Scenario: 访问日志字段与级别

- **WHEN** 一个请求经过完整中间件链
- **THEN** 输出一条访问日志，含 `request_id`、method、path、status、latency；2xx 为 info，4xx 为 warn，5xx 为 error

#### Scenario: 日志与响应使用同一 ID

- **WHEN** 请求带 `X-Request-ID: trace-123`
- **THEN** 响应头、响应体 `request_id` 与访问日志中的值均为 `trace-123`

#### Scenario: 环境格式与级别

- **WHEN** 以生产配置启动
- **THEN** 日志为 JSON 格式、默认 warn 级别；非法的 `LOG_LEVEL`/`LOG_FORMAT` 使启动失败

#### Scenario: GORM 日志

- **WHEN** 在某个请求上下文中执行一条 SQL
- **THEN** 日志使用参数占位符，不出现参数值；超过 200ms 的查询记为 warn；执行失败记为 error；日志携带该请求的 `request_id`

#### Scenario: 不记录敏感信息

- **WHEN** 请求携带密码、token 或 Authorization 头
- **THEN** 访问日志与错误日志均不包含这些值，也不包含请求体

#### Scenario: 异步队列满时丢弃

- **WHEN** 访问日志队列达到容量上限
- **THEN** 新日志被丢弃，丢弃计数增加，请求仍正常完成，不阻塞、不返回 500

#### Scenario: 周期性输出丢弃计数

- **WHEN** 队列满导致丢弃，并到达指标输出周期
- **THEN** 日志包含累计 `access_log_dropped_total`，数值单调递增，不因每次丢弃逐条刷屏

#### Scenario: 关闭时排空队列

- **WHEN** 服务优雅关闭
- **THEN** 已入队的访问日志在超时范围内被写完，worker 正常退出

#### Scenario: 错误日志不丢弃

- **WHEN** 队列已满且同时发生 5xx 错误或 panic
- **THEN** 错误日志仍被同步写出，不依赖异步队列
