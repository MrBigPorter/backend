# Spec Delta

## ADDED Requirements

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

公开文章详情 MAY 使用进程外缓存；缓存 MUST NOT 改变可见性、响应字段或错误码。成功的更新、发布与删除 MUST 使该文章的公开详情缓存失效，随后请求 MUST 读到新状态；新建文章 MUST NOT 返回旧缓存。缓存不可用或超时 MUST 降级为直接查询数据库并仍返回 200 或 404，MUST NOT 因缓存故障返回 5xx。缓存命中时浏览量 MUST 仍按公开详情规则计数，响应中的 `view_count` MUST 反映当前已知值。作者入口 MUST NOT 读写公开详情缓存。

#### Scenario: 缓存命中不改变响应

- **WHEN** 同一篇已发布文章详情被连续请求两次
- **THEN** 两次均返回 200 且九字段内容一致，第二次请求的 `view_count` 不少于第一次

#### Scenario: 写后失效

- **WHEN** 作者更新标题、发布草稿或删除文章后，再请求公开详情
- **THEN** 分别读到新标题、发布后的文章或 404，不出现旧缓存内容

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

公开读接口与 `POST /api/v1/login`、`POST /api/v1/register` MUST 按客户端 IP 限流，默认每个 IP 每秒 10 个请求、突发 20，MUST 可配置。超过配额 MUST 返回 429、`code=42900`、message「请求过于频繁」，并 MUST 返回 `Retry-After` 头，值为不小于 1 的整数秒。`GET /healthz`、`OPTIONS` 请求与受鉴权保护的写接口 MUST NOT 消耗公开配额。限流 MUST 按 IP 相互独立；功能关闭时 MUST NOT 返回 429。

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

## MODIFIED Requirements

### Requirement: 统一错误出口

未知路由 MUST 返回 404 与 `code=40400`；已知路径使用不支持的方法 MUST 返回 405 与 `code=40500`；panic MUST 被恢复为 500 与 `code=50000`，进程不退出；超出限流配额 MUST 返回 429 与 `code=42900` 并带 `Retry-After`。上述响应 MUST 使用统一 JSON 结构，并在请求经过追踪中间件时包含 `request_id`。若 panic 发生时响应已写出，服务 MUST NOT 再次写响应体，但仍 MUST 记录 error 日志，且 MUST 中止后续 handler 执行。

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
