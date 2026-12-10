# Spec Delta

## MODIFIED Requirements

### Requirement: 文章公开读取

`GET /api/v1/posts` 与 `GET /api/v1/posts/:id` MUST 允许未登录访问，只返回 `status=published` 且未软删除的文章，并 MUST 忽略 `Authorization` 头。列表 MUST 支持 `page`/`size` 分页与 `q` 标题搜索，按 `created_at` 倒序、同一时间按 `id` 倒序，返回六字段分页信封；无数据时 `items` MUST 为 `[]`。详情 MUST 返回完整文章内容与作者信息，作者信息 MUST 包含 `nickname` 与 `avatar_url`。草稿、已删除与不存在的文章 MUST 一律返回 404。

#### Scenario: 列表公开且按时间倒序

- **WHEN** 未登录用户请求 `GET /api/v1/posts`
- **THEN** 返回 200、`code=0`，`items` 中最新创建的已发布文章排在最前

#### Scenario: 空列表

- **WHEN** 数据库中没有已发布且未删除的文章
- **THEN** 返回 200，`items` 为 `[]` 而不是 `null`，`total=0`

#### Scenario: 公开接口忽略无效 token

- **WHEN** 请求 `GET /api/v1/posts` 时带上无效或已失效的 `Authorization` 头
- **THEN** 仍按公开接口返回 200，不因 token 无效而返回 401

#### Scenario: 公开详情忽略无效或过期 token

- **WHEN** 请求 `GET /api/v1/posts/:id` 时携带无效或已过期的 `Authorization` 头
- **THEN** 已发布文章仍返回 200；草稿或已删除文章仍返回 404；不得返回 401，公开语义不因 token 改变

#### Scenario: 查看详情

- **WHEN** 未登录用户请求存在的已发布文章 `GET /api/v1/posts/1`
- **THEN** 返回 200、`code=0`，data 含文章内容、作者信息与 `view_count`，作者信息含 nickname 与 avatar_url

#### Scenario: 文章不存在

- **WHEN** 请求 `GET /api/v1/posts/:id`，对应文章不存在或已软删除
- **THEN** 返回 404、`code=40400`、message「资源不存在」

#### Scenario: 草稿不出现在公开详情

- **WHEN** 请求 `GET /api/v1/posts/:id`，目标是草稿
- **THEN** 返回 404、`code=40400`

#### Scenario: 公开详情带作者 token 仍看不到草稿

- **WHEN** 作者携带合法 token 请求公开详情 `GET /api/v1/posts/:id`，目标为自己的草稿
- **THEN** 仍返回 404，公开接口不因身份改变可见范围

#### Scenario: 文章 id 非法

- **WHEN** `:id` 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 公开列表不含草稿与已删除文章

- **WHEN** 存在 `draft`、`published`、已软删除三种文章
- **THEN** 公开列表只返回 `published` 且未删除的文章

#### Scenario: 列表分页与搜索组合

- **WHEN** 请求 `GET /api/v1/posts?q=Go&page=2&size=5`
- **THEN** 返回 200，`items` 为匹配搜索且按时间倒序的第 6–10 条，`total` 为匹配总数

#### Scenario: 作者昵称与头像

- **WHEN** 文章作者设置了昵称与头像，客户端请求公开列表或详情
- **THEN** 响应中的作者字段包含最新 `nickname` 与 `avatar_url`，不是 JWT 或缓存中的旧值

### Requirement: 文章局部更新

文章作者 SHALL 通过 `PUT /api/v1/posts/:id` 局部更新自己的文章；role 为 `admin` 的用户 SHALL 能更新任意未软删除文章，包括他人草稿。请求体 MUST 至少包含 `title`、`content` 之一；提供的字段 MUST 非空。文章不存在或已软删除 MUST 返回 404；对普通用户，草稿目标 MUST 返回 404，已发布但非作者 MUST 返回 403。管理员 MUST 跳过作者判断，但 MUST 仍遵守存在性与软删除规则。每次更新 MUST 只写入本次请求提供的字段；并发更新同一文章的不同字段 MUST NOT 互相覆盖。

#### Scenario: 只更新标题

- **WHEN** 作者提交 `{"title":"新标题"}`
- **THEN** 返回 200、`code=0`，标题更新，内容保持不变

#### Scenario: 只更新内容

- **WHEN** 作者提交 `{"content":"新内容"}`
- **THEN** 返回 200、`code=0`，内容更新，标题保持不变

#### Scenario: 更新请求体伪造 user_id 或 status 被忽略

- **WHEN** 作者提交 `{"title":"新标题","user_id":999,"status":"published"}` 更新自己的草稿
- **THEN** 返回 200，标题更新，作者仍为 token 对应的用户，`status` 保持原值，伪造字段不落库

#### Scenario: 并发更新不同字段

- **WHEN** 两个请求同时更新同一篇文章，一个只提交 `title`，另一个只提交 `content`，且两个请求都返回 200
- **THEN** 最终文章的标题与内容分别是两个请求提交的新值，不得有一个字段被旧值覆盖

#### Scenario: 更新与删除并发

- **WHEN** 作者并发调用更新与删除同一篇文章
- **THEN** 不出现 500；删除返回 200 后文章最终为 404 且不可见；更新只可能在删除前返回 200，且不得让已删除文章重新可见

#### Scenario: 两个字段都没传

- **WHEN** 作者提交 `{}`，或两个字段都为 `null`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 提供的字段为空

- **WHEN** 作者提交 `{"title":"   "}` 或 `{"content":""}`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 非作者更新

- **WHEN** 已登录用户不是文章作者，目标文章为 `published`
- **THEN** 返回 403、`code=40300`、message「无权限」，文章保持不变

#### Scenario: 非作者更新草稿

- **WHEN** 已登录用户不是文章作者，目标文章为 `draft`
- **THEN** 返回 404、`code=40400`，不泄露该文章存在

#### Scenario: 更新不存在的文章

- **WHEN** 文章不存在或已软删除，无论请求者是否为作者
- **THEN** 返回 404、`code=40400`，优先于作者判断

#### Scenario: 未登录更新

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 更新文章 id 非法

- **WHEN** `PUT /api/v1/posts/:id` 的 id 为 `0`、负数、非数字或超大数
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 管理员更新他人文章

- **WHEN** 管理员提交 `{"title":"管理员修改"}` 更新他人已发布文章
- **THEN** 返回 200，标题更新，作者仍是原作者

#### Scenario: 管理员更新他人草稿

- **WHEN** 管理员更新他人 `draft` 文章
- **THEN** 返回 200，不因非作者返回 403 或 404

### Requirement: 文章删除

文章作者 SHALL 通过 `DELETE /api/v1/posts/:id` 软删除自己的文章；role 为 `admin` 的用户 SHALL 能删除任意未软删除文章，包括他人草稿。成功 MUST 返回 200 与统一成功结构，数据行保留并写入 `deleted_at`。文章不存在或已被删除 MUST 返回 404；对普通用户，草稿目标 MUST 返回 404，已发布但非作者 MUST 返回 403。管理员 MUST 跳过作者判断，但 MUST 仍遵守存在性与软删除规则。

#### Scenario: 删除成功

- **WHEN** 作者删除自己的文章
- **THEN** 返回 200、`code=0`，随后公开详情、公开列表与作者列表都不再包含该文章

#### Scenario: 重复删除

- **WHEN** 作者再次删除同一篇文章
- **THEN** 返回 404、`code=40400`

#### Scenario: 删除文章 id 非法

- **WHEN** `DELETE /api/v1/posts/:id` 的 id 为 `0`、负数、非数字或超大数
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 非作者删除

- **WHEN** 已登录用户不是文章作者，目标文章为 `published`
- **THEN** 返回 403、`code=40300`，文章保持不变

#### Scenario: 非作者删除草稿

- **WHEN** 已登录用户不是文章作者，目标文章为 `draft`
- **THEN** 返回 404、`code=40400`，文章保持不变

#### Scenario: 未登录删除

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 管理员删除他人文章

- **WHEN** 管理员删除他人的已发布文章
- **THEN** 返回 200，文章被软删除，随后公开入口返回 404

#### Scenario: 管理员删除他人草稿

- **WHEN** 管理员删除他人的 `draft` 文章
- **THEN** 返回 200，文章被软删除，不返回 403 或 404

### Requirement: 文章响应契约

文章详情、创建、更新、发布与作者入口的响应 MUST 只包含 `id`、`title`、`content`、`user_id`、`username`、`nickname`、`avatar_url`、`status`、`view_count`、`created_at`、`updated_at` 十一个字段；列表、搜索与热门的每个 `items` 项 MUST 只包含除 `content` 外的十个字段。所有文章响应 MUST NOT 包含密码、`token_version`、`role`、`avatar_file_id`、`deleted_at` 等内部字段。创建用 201，列表、详情、更新、删除、发布成功用 200。

#### Scenario: 响应字段固定

- **WHEN** 创建、详情、更新、发布或作者入口成功返回
- **THEN** data 的字段集合与上述十一个字段一致，`username` 为作者归一化后的用户名，`nickname` 与 `avatar_url` 为作者当前公开资料

#### Scenario: 列表响应字段固定

- **WHEN** 分页列表、搜索或热门接口成功返回
- **THEN** 每个 `items` 项的字段集合与上述十个字段一致，不包含 `content`

#### Scenario: 作者公开字段

- **WHEN** 作者修改昵称或头像后，客户端再次请求文章响应
- **THEN** 响应中的 `nickname`、`avatar_url` 为新值，不出现 `email`、`role` 或 `avatar_file_id`

#### Scenario: 不泄露关联用户内部字段

- **WHEN** 响应包含文章与作者信息
- **THEN** 不出现 `email`、`password`、`token_version`、`role`、`avatar_file_id`、`deleted_at`

#### Scenario: 草稿状态可见

- **WHEN** 作者通过创建、作者列表或作者详情获取自己的草稿
- **THEN** 响应中的 `status` 为 `draft`，`view_count` 为 0
