# comment-moderation Specification

## Purpose

让管理员查看待审核评论并把每条评论一次性推进到 `approved` 或 `rejected` 终态，同时保证普通用户无法看到或操作审核队列，终态不可被重复或并发改写。

## Requirements

### Requirement: 待审核评论队列

管理员 SHALL 通过 `GET /api/v1/admin/comments/pending?page=&size=` 查看待审核评论。接口 MUST 要求 role 为 `admin`。结果 MUST 只包含 `status='pending'`、评论未软删除且所属文章未软删除的记录，按 `created_at` 升序、同一时间按 `id` 升序。`page`/`size` MUST 与文章分页规则一致：`page` 默认 1，`size` 默认 10、上限 100，非法参数 MUST 返回 400 与 `code=40000`。响应 MUST 使用 `items`、`page`、`size`、`total`、`total_pages`、`has_next` 六字段信封；每个 `items` 项 MUST 恰好包含 `id`、`post_id`、`user_id`、`username`、`nickname`、`avatar_url`、`content`、`status`、`created_at` 九个字段；无数据时 `items` MUST 为 `[]`。

#### Scenario: 队列只返回待审核评论

- **WHEN** 数据库中同时存在 `pending`、`approved`、`rejected` 与已软删除的评论
- **THEN** 返回 200，`items` 只包含未软删除的 `pending` 评论

#### Scenario: 队列排除已软删除文章的评论

- **WHEN** 某条 pending 评论所属文章已被软删除
- **THEN** 该评论不出现在队列中，也不计入 `total`

#### Scenario: 队列分页

- **WHEN** 有 12 条待审核评论，请求 `?page=2&size=10`
- **THEN** 返回 200，`items` 为第 11–12 条，`total=12`、`total_pages=2`、`has_next=false`

#### Scenario: 队列为空

- **WHEN** 没有任何待审核评论
- **THEN** 返回 200，`items=[]`、`total=0`、`total_pages=0`、`has_next=false`

#### Scenario: 非法分页参数

- **WHEN** `page=abc`、`size=1.5` 或数值溢出
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 普通用户查看队列

- **WHEN** role 为 `user` 的已登录用户请求待审核队列
- **THEN** 返回 403、`code=40300`，不返回任何评论

#### Scenario: 未登录查看队列

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

### Requirement: 评论审核状态机

管理员 SHALL 通过 `PATCH /api/v1/admin/comments/:id/status` 审核评论，请求体 MUST 只接受 `{"status":"approved"}` 或 `{"status":"rejected"}`。只有 `pending` 评论可以审核；审核 MUST 由一条条件更新 `WHERE id = ? AND status = 'pending' AND deleted_at IS NULL` 完成。成功 MUST 返回 200 与更新后的评论视图。评论不存在或已软删除 MUST 返回 404 与 `code=40400`；已经是 `approved` 或 `rejected` 的评论再次审核 MUST 返回 409 与 `code=40900`；其他 status 值 MUST 返回 400 与 `code=40000`。审核为 `approved` 后评论 MUST 立即出现在公开列表；审核为 `rejected` 后 MUST 永不出现在公开列表。并发审核同一评论时 MUST 最多一个请求成功，其余返回 409。条件更新命中 1 行时 MUST 在同一事务登记一条 `comment_moderation` 邮件投递与对应 outbox 行，`event_id` MUST 为 `comment_moderation:<comment_id>:<status>`；未命中的重复审核或并发输家 MUST NOT 登记投递。

#### Scenario: 审核通过

- **WHEN** 管理员把一条 pending 评论改为 `approved`
- **THEN** 返回 200，评论 `status=approved`，随后公开列表包含该评论

#### Scenario: 审核拒绝

- **WHEN** 管理员把一条 pending 评论改为 `rejected`
- **THEN** 返回 200，评论 `status=rejected`，公开列表不包含该评论

#### Scenario: 重复审核

- **WHEN** 管理员对已经是 `approved` 或 `rejected` 的评论再次提交审核
- **THEN** 返回 409、`code=40900`，评论状态不变

#### Scenario: 已通过评论改为拒绝

- **WHEN** 管理员尝试把 `approved` 评论改为 `rejected`
- **THEN** 返回 409、`code=40900`，终态不可变

#### Scenario: 并发审核同一评论

- **WHEN** 两个管理员同时把同一条 pending 评论审核为 `approved`
- **THEN** 只有一个返回 200，另一个返回 409、`code=40900`

#### Scenario: 审核不存在的评论

- **WHEN** 评论 id 不存在
- **THEN** 返回 404、`code=40400`

#### Scenario: 审核已删除的评论

- **WHEN** 评论已被作者软删除
- **THEN** 返回 404、`code=40400`

#### Scenario: 非法审核状态

- **WHEN** 请求体 status 为 `pending`、`archived`、空串或缺失
- **THEN** 返回 400、`code=40000`，评论状态不变

#### Scenario: 评论 id 非法

- **WHEN** 路径中的评论 id 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 审核成功登记结果通知

- **WHEN** 管理员成功把一条 pending 评论审核为 `approved` 或 `rejected`
- **THEN** `notification_deliveries` 新增一条 `comment_moderation` 的 `pending` 投递，outbox 存在对应行，审核响应与评论视图不变

#### Scenario: 重复审核不登记通知

- **WHEN** 审核请求返回 409 或 404
- **THEN** 不新增任何邮件投递

### Requirement: 审核权限与数据边界

审核队列与审核接口 MUST 只允许 role 为 `admin` 的用户访问；普通用户即使目标评论不存在，MUST 先返回 403、`code=40300`，不得通过 404 探测评论是否存在。角色 MUST 取自鉴权中间件从数据库读取的当前值，MUST NOT 接受请求体或 token 中的 role。审核响应 MUST NOT 包含 `email`、`password`、`token_version`、`avatar_file_id`、`deleted_at`。日志 MUST NOT 记录密码、token 或请求体。审核结果邮件 MUST NOT 包含评论正文，运行日志 MUST NOT 记录评论正文或完整收件邮箱。

#### Scenario: 普通用户审核他人评论

- **WHEN** role 为 `user` 的已登录用户请求任意评论审核接口
- **THEN** 返回 403、`code=40300`，评论状态不变

#### Scenario: 普通用户探测不存在的评论

- **WHEN** 普通用户审核一个不存在的评论 id
- **THEN** 返回 403 而不是 404

#### Scenario: 请求体伪造角色

- **WHEN** 普通用户在审核请求体中额外提交 `{"role":"admin"}`
- **THEN** 该字段被忽略，仍返回 403

#### Scenario: 审核响应不含内部字段

- **WHEN** 管理员成功查看队列或审核评论
- **THEN** 响应中不出现 `email`、`password`、`token_version`、`avatar_file_id`、`deleted_at`

#### Scenario: 审核数据库不可用

- **WHEN** 查询或更新评论时数据库连接失败
- **THEN** 返回 500、`code=50000`，message 不含 SQL 或内部错误

#### Scenario: 审核通知不含评论正文

- **WHEN** 审核结果邮件被渲染或审核日志被写出
- **THEN** 两者都不出现评论正文，日志中的收件邮箱为脱敏形式

