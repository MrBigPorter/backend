# Spec Delta

## MODIFIED Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。000004 MUST 按「加可空无默认列 → 回填 `status='published'` → 设置默认 `draft` 与 NOT NULL → 建 CHECK/索引」的顺序执行，down 1 属有损回退。000006 MUST 在版本 5 之上创建 `files`、`video_transcodes`、`outbox`，down MUST 先删 `outbox`、`video_transcodes`，再删 `files`。000007 MUST 在版本 6 之上增加用户资料列、`avatar_file_id` 外键、角色约束与两个索引，down MUST 按相反顺序回退。000008 MUST 在版本 7 之上创建 `notification_deliveries` 及其唯一约束与查询索引，MUST NOT 修改既有表；down MUST 先删索引再删表。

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

#### Scenario: 从版本 6 升级到 000007

- **WHEN** 版本 6 的数据库执行 `up`
- **THEN** `users` 增加五列、`avatar_file_id` 外键、role CHECK 与两个索引，版本变为 7，`files`/`video_transcodes`/`outbox` 数据不变

#### Scenario: 000007 回填与约束

- **WHEN** 版本 6 已存在用户，执行 `up` 到 000007
- **THEN** 历史用户 `nickname=username`、`role='user'`、`avatar_file_id` 为空，`nickname` 与 `role` 为 NOT NULL

#### Scenario: 000007 down 有损

- **WHEN** 从版本 7 执行 `down 1`
- **THEN** 按相反顺序回退索引与五列，版本回到 6；昵称、角色、头像绑定与改密时间丢失，`files`/`video_transcodes`/`outbox` 不受影响

#### Scenario: 000007 重复升降级

- **WHEN** 在测试库执行 `up` → `down 1` → `up`
- **THEN** 每次结构与首次 `up` 一致，无重复建列、约束或索引错误

#### Scenario: 从版本 7 升级到 000008

- **WHEN** 版本 7 的数据库执行 `up`
- **THEN** 创建 `notification_deliveries` 表、`event_id` 唯一约束与 claim/locked/user 索引，版本变为 8，既有表数据不变

#### Scenario: 000008 回退

- **WHEN** 从版本 8 执行 `down 1`
- **THEN** 按相反顺序删除索引与表，版本回到 7，投递记录丢失，其他表不受影响

#### Scenario: 000008 重复升降级

- **WHEN** 在测试库执行 `up` → `down 1` → `up`
- **THEN** 每次结构与首次 `up` 一致，无重复建表、约束或索引错误

### Requirement: 结构化日志

运行日志 MUST 使用 `log/slog` 输出到 stdout，包含级别、时间、消息与结构化字段；开发环境 MUST 使用文本格式与 info 级别，生产环境 MUST 使用 JSON 格式与 warn 级别，且 MUST 可通过 `LOG_LEVEL`、`LOG_FORMAT` 覆盖。每个请求 MUST 产生一条访问日志，包含 `request_id`、method、path、status、latency；2xx/3xx 记为 info，4xx 记为 warn，5xx 记为 error。访问日志 SHALL 通过有界队列异步写入，队列满时 MAY 丢弃并 MUST 累计丢弃计数，且 MUST 按固定周期输出累计值（如 `access_log_dropped_total`）；错误日志、panic 日志与启动/关闭日志 MUST 同步写入。日志 MUST NOT 包含密码、token、Authorization 头或请求体。GORM SQL 日志 MUST 使用同一 logger，保留参数化占位符与 200ms 慢查询阈值，并 MUST 在请求上下文中携带同一 `request_id`。`mail-worker` 日志 MUST 包含 `delivery_id`、`event_type`、`user_id`、`attempt`，MUST 对收件邮箱脱敏，MUST NOT 记录邮件正文、SMTP 用户名或密码。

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

#### Scenario: 邮件 worker 日志字段与脱敏

- **WHEN** `mail-worker` 处理一条投递
- **THEN** 日志包含 delivery_id、event_type、user_id、attempt，收件邮箱为脱敏形式，不出现邮件正文或 SMTP 凭据

### Requirement: 依赖故障与错误映射

数据库连接池关闭、连接耗尽或查询失败时，业务接口 MUST 返回既有统一错误 500 与 `code=50000`；鉴权查询失败 MUST 返回 503 与 `code=50301`。系统 MUST NOT 把数据库故障误判为 400/403/404，也 MUST NOT 把鉴权故障当作未登录返回 401。响应 MUST NOT 包含 SQL、连接串或堆栈。浏览量批量落库失败时 MUST 整批回加计数并在下一周期重试，不得丢失或重复。SMTP、Kafka 与 `mail-worker` 不属于业务接口的同步依赖：它们故障时 MUST NOT 把注册、登录、改密、审核映射为 5xx，只能表现为投递重试、死信或 worker 日志。

#### Scenario: 业务查询时数据库不可用

- **WHEN** 发布、更新、公开读取、作者读取或评论查询时连接池已关闭
- **THEN** 返回 500、`code=50000`，不返回 404 或 401，响应不含 SQL 细节

#### Scenario: 鉴权查询时数据库不可用

- **WHEN** 鉴权中间件查询 `token_version` 时数据库故障
- **THEN** 返回 503、`code=50301`，不得当作未登录返回 401

#### Scenario: 浏览量 flush 失败回加并重试

- **WHEN** 浏览量批量落库失败
- **THEN** 整批计数回加，下一周期重试成功，最终值等于请求增量，不丢失不重复

#### Scenario: 邮件依赖故障不映射为接口错误

- **WHEN** SMTP 停机、Kafka 停机或 mail-worker 未运行，用户完成注册、登录、改密或审核
- **THEN** 接口仍按原契约成功返回，故障只出现在投递重试、死信或 worker 日志中

### Requirement: HTTP 服务超时与优雅关闭

HTTP 服务 MUST 设置读头、读、写、空闲超时。收到 SIGTERM 或 SIGINT 后 MUST 停止接收新请求，等待在途请求完成，最多等待 10 秒；随后 MUST 关闭数据库连接再退出。正常关闭 MUST NOT 记为错误。`mail-worker` 收到 SIGTERM 或 SIGINT 后 MUST 停止 Poll 新消息，给在途发送一个有限宽限期；宽限期结束后 MUST 取消在途发送并退出。停机取消导致的发送失败 MUST NOT 记为投递失败或消耗重试次数，未完成的 `processing` 投递 MUST 由 stale 回收重新领取。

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

#### Scenario: mail-worker 收到 SIGTERM

- **WHEN** `mail-worker` 运行中收到 SIGTERM
- **THEN** 停止拉取新消息，在宽限期内完成在途发送，然后正常退出

#### Scenario: 停机取消不误标失败

- **WHEN** 宽限期结束仍有在途发送
- **THEN** 发送被取消，投递不被标记为 `failed`，`attempts` 不增加，留给 stale 回收

#### Scenario: worker 崩溃后 stale 回收

- **WHEN** `mail-worker` 在发送途中被强杀，留下 `processing` 投递
- **THEN** 超过 stale 阈值后该投递被回收为 `pending` 并重新投递
