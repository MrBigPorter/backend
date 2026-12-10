# Spec Delta

## MODIFIED Requirements

### Requirement: 版本化数据库迁移

数据库结构 MUST 由 `migrations/` 下的版本化 SQL 管理，通过 `schema_migrations` 记录当前版本；应用启动 MUST NOT 执行 `AutoMigrate`。空库执行 `up` MUST 建立与现有环境一致的 `users`、`posts`、`comments` 表及索引/外键；`down` MUST 能按版本回退。000004 MUST 按「加可空无默认列 → 回填 `status='published'` → 设置默认 `draft` 与 NOT NULL → 建 CHECK/索引」的顺序执行，down 1 属有损回退。000006 MUST 在版本 5 之上创建 `files`、`video_transcodes`、`outbox`，down MUST 先删 `outbox`、`video_transcodes`，再删 `files`。000007 MUST 在版本 6 之上增加用户资料列、`avatar_file_id` 外键、角色约束与两个索引，down MUST 按相反顺序回退。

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
