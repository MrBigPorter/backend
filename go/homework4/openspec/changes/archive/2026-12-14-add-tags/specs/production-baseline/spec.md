# Spec Delta

## MODIFIED Requirements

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
