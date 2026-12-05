# Spec Delta

## MODIFIED Requirements

### Requirement: 评论创建

已登录用户 SHALL 通过 `POST /api/v1/posts/:id/comments` 发表评论；作者 MUST 取自鉴权上下文，MUST NOT 接受请求体中的 `user_id` 或 `status`。目标文章不存在、为 `draft` 或已软删除 MUST 返回 404。成功后 MUST 返回 201 与评论视图，且新评论 MUST 记为 `pending`，不直接出现在公开列表。创建响应 MUST 让作者看到 `status=pending`。

#### Scenario: 创建成功

- **WHEN** 已登录用户对存在的已发布文章提交 `{"content":"写得好"}`，不带 `user_id`
- **THEN** 返回 201、`code=0`，data 的 `post_id` 为路径中的文章 id，`user_id` 为当前用户，`username` 为其用户名，`status` 为 `pending`

#### Scenario: 创建后进入待审核

- **WHEN** 用户创建评论后立即请求该文章的公开评论列表
- **THEN** 新评论不出现在公开列表中，管理员待审核队列中可见

#### Scenario: 请求体伪造 user_id 或 status

- **WHEN** 请求体额外包含 `{"user_id":999,"status":"rejected"}`
- **THEN** 两个字段都被忽略，评论作者为当前用户，状态由服务端记为 `pending`

#### Scenario: 文章不存在

- **WHEN** 对不存在的文章 id 发表评论，内容合法
- **THEN** 返回 404、`code=40400`、message「资源不存在」，且不写入数据库

#### Scenario: 文章是草稿

- **WHEN** 已登录用户对一篇 `draft` 文章发表评论，内容合法
- **THEN** 返回 404、`code=40400`，且不写入数据库

#### Scenario: 文章已软删除

- **WHEN** 已登录用户对一篇已软删除文章发表评论，内容合法
- **THEN** 返回 404、`code=40400`，且不写入数据库

#### Scenario: 评论创建与文章软删除竞态

- **WHEN** 评论创建已通过文章存在性检查，但在插入评论前文章被软删除
- **THEN** 不得返回 500；允许返回 404，或插入成功后该评论不能通过已删除文章的列表或创建接口访问；后续对该文章创建评论返回 404，评论行不得被公开列表暴露

#### Scenario: 内容非法且文章不存在

- **WHEN** 文章不存在，同时评论内容空白
- **THEN** 返回 400、`code=40000`，先于文章存在性判断

#### Scenario: 未登录发表评论

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」，且不写入数据库

#### Scenario: 评论 id 非法

- **WHEN** 路径中的文章 id 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`，且不查询数据库

### Requirement: 评论响应契约

评论响应 MUST 只包含 `id`、`post_id`、`user_id`、`username`、`nickname`、`avatar_url`、`content`、`status`、`created_at` 九个字段，MUST NOT 包含 `deleted_at`、`email`、`password`、`token_version`、`role` 或 `avatar_file_id`。`status` MUST 取 `pending`、`approved` 或 `rejected`；创建响应 MUST 为 `pending`，公开列表中的评论 MUST 恒为 `approved`。创建成功用 201，列表与删除成功用 200。

#### Scenario: 响应字段固定

- **WHEN** 创建、公开列表或审核接口成功返回
- **THEN** data 中的每个评论只含上述九个字段

#### Scenario: 作者可见审核状态

- **WHEN** 用户创建评论后查看创建响应
- **THEN** 响应中的 `status` 为 `pending`，作者能判断评论尚未公开

#### Scenario: 不暴露审核状态

- **WHEN** 公开评论列表返回任意评论
- **THEN** 每个 `items` 项的 `status` 均为 `approved`，不出现其他用户的 `pending` 或 `rejected`，也不出现 `deleted_at`

#### Scenario: 不暴露内部字段

- **WHEN** 任一评论接口返回
- **THEN** 响应中不出现 `deleted_at`、`email`、`password`、`token_version`、`role` 或 `avatar_file_id`

#### Scenario: 作者公开字段

- **WHEN** 评论作者修改昵称或头像后，客户端再次请求评论
- **THEN** 响应中的 `nickname`、`avatar_url` 为新值
