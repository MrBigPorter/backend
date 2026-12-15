# post-likes Specification

## Purpose

为已发布文章提供只增不减的点赞能力：用数据库唯一约束保证同一用户重复点赞幂等，用进程内 16 分片计数器承接并发点赞并定时批量写入 `posts.like_count`，在落库失败与进程正常关闭时保证不丢增量。

## Requirements

### Requirement: 点赞接口鉴权与目标校验
系统 SHALL 提供 `POST /api/v1/posts/{id}/like`，仅允许已登录用户对 `status = published` 且 `deleted_at IS NULL` 的文章点赞。请求路径 `id` 非正整数时 MUST 返回 400；未登录 MUST 返回 401；文章不存在、为草稿或已软删除 MUST 返回 404。

#### Scenario: 登录用户点赞已发布文章
- **WHEN** 已登录用户对一篇已发布且未删除的文章调用 `POST /api/v1/posts/{id}/like`
- **THEN** 系统返回 200，`data` 包含 `post_id`、`liked: true`、`like_count`

#### Scenario: 未登录或非法 ID
- **WHEN** 未携带有效 token 调用接口，或路径 `id` 不是正整数
- **THEN** 系统分别返回 401 或 400，不写入点赞记录也不增加计数

#### Scenario: 不可点赞的文章
- **WHEN** 登录用户对不存在、草稿或已软删除的文章点赞
- **THEN** 系统返回 404，不写入 `post_likes` 行也不增加内存计数

### Requirement: 同一用户重复点赞幂等
系统 SHALL 以 `post_likes` 复合主键 `(user_id, post_id)` 保证同一用户对同一文章最多一行点赞记录；重复点赞 MUST 返回成功且不重复插入、不重复增加计数。并发重复点赞同一文章时 MUST 同样只计一次且无数据竞争。

#### Scenario: 同一用户连续点赞两次
- **WHEN** 同一用户对同一篇文章连续调用两次点赞接口
- **THEN** 两次均返回 200 且 `liked: true`，`like_count` 只增加一次，`post_likes` 只有一行，内存待落库增量只增加 1

#### Scenario: 同一用户并发重复点赞
- **WHEN** 同一用户的多个请求并发对同一文章点赞
- **THEN** 所有请求成功返回，数据库唯一约束只保留一行，内存计数最多增加 1

### Requirement: 点赞计数分片与批量落库
系统 SHALL 用进程内分片计数器累加「已插入点赞但尚未落库」的增量，并由后台 ticker 按 `like_flush_interval` 周期调用 `FlushLikes` 将最多 `like_flush_batch_size` 篇文章的增量以单条批量 UPDATE 写入 `posts.like_count`。批量写库失败时 MUST 将整批增量加回内存等待下一轮重试；`FlushAllLikes` MUST 在停机时循环取空所有增量。不同用户并发点赞同一文章时计数 MUST 精确不丢，且与 flush 并发交错时总量守恒。

#### Scenario: 点赞先写内存后批量落库
- **WHEN** 多个不同用户对同一文章点赞且尚未到 flush 周期
- **THEN** 内存 pending 等于新增点赞数，数据库 `posts.like_count` 保持原值，响应中的 `like_count` 包含未落库增量

#### Scenario: 并发点赞与 flush 交替
- **WHEN** 大量不同用户并发点赞同一文章的同时周期 flush 持续执行
- **THEN** 所有点赞请求成功，最终 `FlushAllLikes` 后数据库 `posts.like_count` 恰好等于不同用户数，pending 为 0

#### Scenario: 写库失败或上下文取消
- **WHEN** `BatchIncrementLikeCount` 返回错误或传入已取消的 context
- **THEN** `FlushLikes` 返回错误和 0 篇落库数，整批增量回到内存，数据库不变，下一轮重试成功后计数准确

#### Scenario: 已软删除文章与停机排空
- **WHEN** 点赞后文章被软删除再执行 flush，或正常停机调用 `FlushAllLikes`
- **THEN** 软删除文章的增量被消费但不修改其 `like_count` 且不回加；停机排空会写完全部未软删除文章的增量

### Requirement: 点赞数据模型与迁移
系统 SHALL 通过迁移 `000011_post_likes` 为 `posts` 增加 `like_count bigint NOT NULL DEFAULT 0` 且带 `CHECK (like_count >= 0)`，并新建 `post_likes(user_id bigint NOT NULL, post_id bigint NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (user_id, post_id))`；`user_id`、`post_id` 外键 MUST 为 `ON DELETE CASCADE`，并存在按 `post_id` 查询的索引 `idx_post_likes_post_id`。迁移 MUST 可回滚并重新应用；down 是破坏性回滚，会丢弃点赞记录与已落库点赞计数。

#### Scenario: 迁移升级与回滚
- **WHEN** 执行 up 到版本 11 再 down 1 回到版本 10，然后再次 up
- **THEN** up 后表、列、检查约束、外键与索引齐全；down 后 `post_likes` 表与 `posts.like_count` 消失且文章其余数据保留；再次 up 结构恢复

#### Scenario: 唯一约束与级联删除
- **WHEN** 同一 `(user_id, post_id)` 插入第二行，或物理删除用户/文章
- **THEN** 重复插入被主键拒绝；删除用户或文章时对应 `post_likes` 行被级联删除

### Requirement: 点赞 flush 配置与生命周期
系统 SHALL 提供配置 `like_flush_interval`（环境变量 `LIKE_FLUSH_INTERVAL`，默认 5s）、`like_flush_timeout`（`LIKE_FLUSH_TIMEOUT`，默认 2s）、`like_flush_batch_size`（`LIKE_FLUSH_BATCH_SIZE`，默认 500），三项 MUST 大于 0，非法值启动失败。应用启动时 MUST 装配点赞 service 与后台 flush goroutine；关闭时 MUST 先停止 ticker 并等待其退出，再在 `like_flush_timeout` 内执行 `FlushAllLikes`，最后才关闭数据库连接池。

#### Scenario: 配置默认值与覆盖
- **WHEN** 配置文件未写或通过环境变量覆盖点赞 flush 配置
- **THEN** 默认值分别为 5s、2s、500；环境变量覆盖生效；任一项为 0 或负数时 `config.Load` 返回包含对应键名的错误

#### Scenario: 后台 flush 与停机顺序
- **WHEN** 应用正常运行并收到停机信号
- **THEN** 后台 goroutine 按周期 flush 并在 stop 信号后退出；停机流程在关闭数据库前将内存剩余点赞增量全部写库或记录失败日志
