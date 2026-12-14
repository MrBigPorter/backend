# production-baseline Specification

## Purpose

为应用提供可重复、可回退的数据库迁移，以及健康检查、请求追踪、结构化日志与优雅关闭，使每次部署都能安全上线并快速排障。

## Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。000004 MUST 按「加可空无默认列 → 回填 `status='published'` → 设置默认 `draft` 与 NOT NULL → 建 CHECK/索引」的顺序执行，down 1 属有损回退。000006 MUST 在版本 5 之上创建 `files`、`video_transcodes`、`outbox`，down MUST 先删 `outbox`、`video_transcodes`，再删 `files`。000007 MUST 在版本 6 之上增加用户资料列、`avatar_file_id` 外键、角色约束与两个索引，down MUST 按相反顺序回退。000008 MUST 在版本 7 之上创建 `notification_deliveries` 及其唯一约束与查询索引，MUST NOT 修改既有表；down MUST 先删索引再删表。000009 MUST 在版本 8 之上增加 `users.email_verified_at` 可空列并把存量用户回填为 `now()`，同时创建 `email_verification_tokens`（`user_id` 外键、`token_hash` 唯一、`expires_at`、`used_at`、`created_at`）与「每用户最多一个未使用 token」的部分唯一索引；down MUST 先删 token 表再删列，属有损回退。000010 MUST 在版本 9 之上创建 `tags`（`name` 唯一）与 `post_tags`（`(post_id, tag_id)` 复合主键、两个外键均 `ON DELETE CASCADE`），并创建 `post_tags(tag_id)` 索引；down MUST 先删索引与 `post_tags` 再删 `tags`，属有损回退。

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

#### Scenario: 从版本 8 升级到 000009

- **WHEN** 版本 8 的数据库执行 `up`
- **THEN** `users` 增加 `email_verified_at` 列并回填为 `now()`，创建 `email_verification_tokens` 表、`token_hash` 唯一约束、用户外键与未使用 token 部分唯一索引，版本变为 9；`notification_deliveries` 数据不变

#### Scenario: 000009 存量用户视为已验证

- **WHEN** 版本 8 已存在用户，执行 `up` 到 000009
- **THEN** 迁移后这些用户的 `email_verified_at` 非空，可正常登录；迁移后新注册用户该列为空

#### Scenario: 000009 down 有损

- **WHEN** 从版本 9 执行 `down 1`
- **THEN** 先删除 token 表与索引，再删除 `email_verified_at` 列，版本回到 8；全部验证状态与 token 丢失，其他表不受影响

#### Scenario: 000009 重复升降级

- **WHEN** 在测试库执行 `up` → `down 1` → `up`
- **THEN** 每次结构与首次 `up` 一致，无重复建列、约束或索引错误

#### Scenario: 从版本 9 升级到 000010

- **WHEN** 版本 9 的数据库执行 `up`
- **THEN** 创建 `tags` 与 `post_tags`、唯一约束、复合主键与 `post_tags(tag_id)` 索引，版本变为 10，既有表与数据不变

#### Scenario: 000010 down 有损

- **WHEN** 从版本 10 执行 `down 1`
- **THEN** 先删除 `post_tags` 索引与表，再删除 `tags` 表；版本回到 9，文章与用户数据保留，已打标签数据丢失

#### Scenario: 000010 重复升降级

- **WHEN** 在版本 10 执行 `down 1` 后再执行 `up`
- **THEN** 结构与第一次升级后一致，不出现重复建表或索引错误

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

### Requirement: 结构化日志

运行日志 MUST 使用 `log/slog` 输出到 stdout，包含级别、时间、消息与结构化字段；开发环境 MUST 使用文本格式与 info 级别，生产环境 MUST 使用 JSON 格式与 warn 级别，且 MUST 可通过 `LOG_LEVEL`、`LOG_FORMAT` 覆盖。每个请求 MUST 产生一条访问日志，包含 `request_id`、method、path、status、latency；2xx/3xx 记为 info，4xx 记为 warn，5xx 记为 error。访问日志 SHALL 通过有界队列异步写入，队列满时 MAY 丢弃并 MUST 累计丢弃计数，且 MUST 按固定周期输出累计值（如 `access_log_dropped_total`）；错误日志、panic 日志与启动/关闭日志 MUST 同步写入。日志 MUST NOT 包含密码、token、Authorization 头或请求体；`GET /api/v1/auth/verify-email` 的访问日志 MUST 只记录 path，MUST NOT 记录 query 中的验证 token。GORM SQL 日志 MUST 使用同一 logger，保留参数化占位符与 200ms 慢查询阈值，并 MUST 在请求上下文中携带同一 `request_id`。`mail-worker` 日志 MUST 包含 `delivery_id`、`event_type`、`user_id`、`attempt`，MUST 对收件邮箱脱敏，MUST NOT 记录邮件正文、验证 token、SMTP 用户名或密码。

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

#### Scenario: 验证接口不记录 query

- **WHEN** 请求 `GET /api/v1/auth/verify-email?token=...`
- **THEN** 访问日志只有 method、path、status、latency，不出现 token 或完整查询串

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
- **THEN** 日志包含 delivery_id、event_type、user_id、attempt，收件邮箱为脱敏形式，不出现邮件正文、验证 token 或 SMTP 凭据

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

### Requirement: 查询索引与并发迁移

数据库 MUST 通过新的版本化迁移建立标题搜索、热门排序与评论分页所需索引，且在已有数据的库上建索引 MUST NOT 长时间阻塞写入。迁移 MUST 启用 `pg_trgm` 扩展，并创建三个部分索引：标题 trigram GIN 索引、`(view_count DESC, id DESC)` 热门索引、`(post_id, status, created_at, id)` 评论索引；后两者只覆盖未删除行，标题索引只覆盖已发布且未删除行。迁移完成后所有索引 MUST 处于有效状态；`down` MUST 删除这些索引但保留扩展。

#### Scenario: 从版本 4 升级

- **WHEN** 数据库处于版本 4 且已有文章与评论，执行 `up`
- **THEN** 版本变为 5，`pg_trgm` 扩展存在，三个索引存在且均有效，迁移期间不阻塞并发写入

#### Scenario: 空库全量迁移

- **WHEN** 对空库依次执行全部 `up`
- **THEN** 所有表、约束与索引建立成功，版本为 5

#### Scenario: 回退

- **WHEN** 在版本 5 执行 `down 1`
- **THEN** 三个索引被删除，`pg_trgm` 扩展保留，版本回到 4，已有数据不丢失

### Requirement: 文章详情缓存

公开文章详情 MAY 使用进程外缓存；缓存 MUST NOT 改变可见性、响应字段或错误码。成功的更新、发布与删除 MUST 使该文章的公开详情缓存失效，随后请求 MUST 读到新状态；新建文章 MUST NOT 返回旧缓存。缓存快照 MUST 包含文章的 `tags`，缓存命中时标签 MUST 与数据库当前值一致。缓存不可用或超时 MUST 降级为直接查询数据库并仍返回 200 或 404，MUST NOT 因缓存故障返回 5xx。缓存命中时浏览量 MUST 仍按公开详情规则计数，响应中的 `view_count` MUST 反映当前已知值。作者入口 MUST NOT 读写公开详情缓存。

#### Scenario: 缓存命中不改变响应

- **WHEN** 同一篇已发布文章详情被连续请求两次
- **THEN** 两次均返回 200 且字段集合与公开详情契约一致，第二次请求的 `view_count` 不少于第一次

#### Scenario: 写后失效

- **WHEN** 作者更新标题、发布草稿或删除文章后，再请求公开详情
- **THEN** 分别读到新标题、发布后的文章或 404，不出现旧缓存内容

#### Scenario: 更新标签后缓存失效

- **WHEN** 作者通过 `PUT /api/v1/posts/:id` 更新标签后再次请求公开详情
- **THEN** 返回的 `tags` 为新标签集合，不出现旧缓存中的标签

#### Scenario: 缓存故障降级

- **WHEN** 缓存服务不可用或响应超时
- **THEN** 公开详情仍从数据库返回正确结果，不返回 5xx，恢复后缓存重新可用

#### Scenario: 负缓存不掩盖发布

- **WHEN** 某 id 的公开详情曾返回 404，随后该文章被创建或发布
- **THEN** 后续公开详情按最新状态返回，不因负缓存继续 404

#### Scenario: 作者入口不受缓存影响

- **WHEN** 作者请求 `/users/me/posts/:id` 查看自己的草稿
- **THEN** 读取数据库实时数据，不返回公开详情缓存内容
### Requirement: 公开详情存在性过滤

公开详情 MAY 在访问缓存或数据库之前使用进程内布隆过滤器判断 ID 是否可能属于已发布文章集合；该过滤器仅在单实例部署下启用。启用时，过滤器判定「一定不存在」MUST 直接返回 404，且 MUST NOT 读取缓存或查询数据库；判定「可能存在」MUST 继续原有的缓存 → 负缓存 → 数据库流程，最终结果 MUST NOT 因误判而改变。已发布文章 ID MUST 在启动时全量载入，并在以 `published` 创建或发布成功后加入；草稿 MUST NOT 加入。过滤器未配置或加载失败 MUST 降级为不过滤。删除文章无需清除过滤器中的位，残留 MUST NOT 导致已删除文章返回 200。多实例部署若无法跨实例同步发布事件，MUST 关闭该过滤器。

#### Scenario: 过滤器判定不存在

- **WHEN** 请求一个从未属于已发布集合的 ID
- **THEN** 返回 404 与 `code=40400`，且不读取缓存、不查询数据库

#### Scenario: 误判放行

- **WHEN** 过滤器判定 ID 可能存在，但文章实际不存在
- **THEN** 继续走缓存与数据库流程，最终返回 404，不返回 5xx

#### Scenario: 发布后立即可读

- **WHEN** 草稿发布成功，随后在同一实例请求该文章详情
- **THEN** 返回 200，不因过滤器漏加而 404

#### Scenario: published 创建即加入

- **WHEN** 以 `status=published` 创建文章成功
- **THEN** 随后请求该文章详情返回 200

#### Scenario: 草稿不加入

- **WHEN** 创建草稿后请求其公开详情
- **THEN** 返回 404；发布后才返回 200

#### Scenario: 加载失败降级

- **WHEN** 启动时已发布 ID 加载失败
- **THEN** 服务仍启动，公开详情按无过滤器行为返回正确结果

#### Scenario: 删除残留安全

- **WHEN** 已删除文章在过滤器中仍被判为可能存在
- **THEN** 回退查询数据库后返回 404，不返回 200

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

