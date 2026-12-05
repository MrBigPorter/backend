# Spec Delta

## MODIFIED Requirements

### Requirement: 评论创建

已登录用户 SHALL 通过 `POST /api/v1/posts/:id/comments` 发表评论；作者 MUST 取自鉴权上下文，MUST NOT 接受请求体中的 `user_id` 或 `status`。目标文章不存在、为 `draft` 或已软删除 MUST 返回 404。成功后 MUST 返回 201 与评论视图，且该评论阶段 1 MUST 直接记为 `approved`。

#### Scenario: 创建成功

- **WHEN** 已登录用户对存在的已发布文章提交 `{"content":"写得好"}`，不带 `user_id`
- **THEN** 返回 201、`code=0`，data 的 `post_id` 为路径中的文章 id，`user_id` 为当前用户，`username` 为其用户名

#### Scenario: 请求体伪造 user_id 或 status

- **WHEN** 请求体额外包含 `{"user_id":999,"status":"rejected"}`
- **THEN** 两个字段都被忽略，评论作者与状态仍由服务端决定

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

### Requirement: 评论公开列表

`GET /api/v1/posts/:id/comments` MUST 允许未登录访问，只返回 `status=approved` 且未删除的评论，并按 `created_at` 升序、同一时间按 `id` 升序。目标文章不存在、为 `draft` 或已软删除 MUST 返回 404；无评论 MUST 返回 `[]`。

#### Scenario: 公开列表无需登录

- **WHEN** 未登录用户请求某已发布文章的评论列表
- **THEN** 返回 200、`code=0`，data 为数组，按 `created_at` 升序、同一时间按 `id` 升序排列

#### Scenario: 空列表

- **WHEN** 已发布文章没有任何可见评论
- **THEN** 返回 200，data 为 `[]` 而不是 `null`

#### Scenario: 不返回待审核、已拒绝或已删除的评论

- **WHEN** 文章中同时存在 `pending`、`rejected`、已软删除和 `approved` 的评论
- **THEN** data 只包含 `approved` 且未删除的评论

#### Scenario: 公开列表忽略无效 token

- **WHEN** 请求评论列表时带上无效或已失效的 `Authorization` 头
- **THEN** 仍按公开接口返回 200，不返回 401

#### Scenario: 文章不存在

- **WHEN** 请求不存在文章的评论列表
- **THEN** 返回 404、`code=40400`、message「资源不存在」

#### Scenario: 文章是草稿或已软删除

- **WHEN** 请求 `draft` 或已软删除文章的评论列表
- **THEN** 返回 404、`code=40400`，不返回该文章的评论

#### Scenario: 文章 id 非法

- **WHEN** 路径中的文章 id 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`

### Requirement: 评论与文章删除的级联

文章被软删除时，其评论数据行 MUST 保留，但通过该文章 MUST 无法再创建、列出或访问评论。系统 MUST NOT 因文章存在评论而阻止软删除；评论行的物理删除只允许发生在迁移回退等运维操作中。

#### Scenario: 删除带评论的文章

- **WHEN** 作者软删除一篇仍有评论的文章
- **THEN** 返回 200，文章软删除成功，评论行仍保留在数据库中

#### Scenario: 已删除文章不再暴露评论

- **WHEN** 文章软删除后请求其评论列表或发表评论
- **THEN** 返回 404、`code=40400`

#### Scenario: 删除文章不因评论失败

- **WHEN** 文章存在任意状态或数量的评论
- **THEN** 作者仍可正常删除文章，不返回 500
