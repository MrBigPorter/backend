# Spec Delta

## MODIFIED Requirements

### Requirement: 文章创建

已登录用户 SHALL 通过 `POST /api/v1/posts` 创建文章；请求体 MUST 含 `title` 与 `content`，可选 `tags`，作者 MUST 取自鉴权上下文，MUST NOT 接受请求体中的 `user_id`。未指定 `status`（字段缺失或显式 `null`）时 MUST 创建为 `draft`；显式指定时 MUST 只接受 `draft` 或 `published`，非法值 MUST 返回 400 与 `code=40001`。`tags` 的命名、数量与错误规则 MUST 遵守 `tags` capability。成功后 MUST 返回 201 与完整文章视图。

#### Scenario: 创建成功

- **WHEN** 已登录用户提交 `{"title":"第一篇","content":"hello"}`
- **THEN** 返回 201、`code=0`，data 中 `user_id` 为当前登录用户，`username` 为其用户名

#### Scenario: 未指定状态默认草稿

- **WHEN** 已登录用户创建文章且请求体不含 `status`
- **THEN** 返回 201，data 的 `status` 为 `draft`，该文章不出现在公开列表

#### Scenario: 显式 null 状态默认草稿

- **WHEN** 已登录用户提交 `{"title":"第一篇","content":"hello","status":null}`
- **THEN** 返回 201、`code=0`，data 的 `status` 为 `draft`，文章不出现在公开列表；显式空串 `""` 仍按「非法状态值」返回 400、`code=40001`

#### Scenario: 显式创建已发布文章

- **WHEN** 已登录用户提交 `{"title":"第一篇","content":"hello","status":"published"}`
- **THEN** 返回 201，data 的 `status` 为 `published`，该文章出现在公开列表

#### Scenario: 创建时携带标签

- **WHEN** 已登录用户提交 `{"title":"第一篇","content":"hello","tags":["go"]}`
- **THEN** 返回 201，data 的 `tags` 包含 `go`，文章与新创建或复用的标签建立关联

#### Scenario: 创建时标签非法

- **WHEN** 提交的 `tags` 含空标签、超过 30 字符、控制字符或超过 5 个标签
- **THEN** 返回 400（`code=40000` 或 `code=40001`），文章与标签均不写入

#### Scenario: 请求体伪造 user_id

- **WHEN** 已登录用户提交的请求体额外包含 `{"user_id":999}`
- **THEN** 该字段被忽略，文章作者仍是 token 对应的用户

#### Scenario: 未登录创建

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」，且不写入数据库

#### Scenario: 标题为空或超长

- **WHEN** `title` 为空白、超过 200 个字符，或缺失
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 内容为空

- **WHEN** `content` 为空白或缺失
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 请求体不是合法 JSON

- **WHEN** 请求体为 `not-json` 或字段类型错误
- **THEN** 返回 400、`code=40000`

### Requirement: 文章分页与列表摘要

`GET /api/v1/posts` MUST 接受 `page`、`size` 与 `tag` 查询参数。`page` 默认 1、`size` 默认 10、`size` 上限 100；`page` 小于 1 MUST 归一化为 1，`page` 大于 1000000 MUST 截断为 1000000；`size` 小于 1 MUST 归一化为 10，`size` 大于 100 MUST 截断为 100。非整数或溢出整数范围的参数 MUST 返回 400 与 `code=40000`。`tag` MUST 按归一化后的标签名精确筛选，可与 `q` 同时生效；非法 `tag` MUST 返回 400 与 `code=40000`。响应 MUST 使用 `items`、`page`、`size`、`total`、`total_pages`、`has_next` 六字段信封；`items` 中每项 MUST 为不含 `content` 且包含 `tags` 的列表摘要。`total` MUST 为当前过滤条件下全部可见文章数，`total_pages` MUST 为 `ceil(total/size)`（`total=0` 时为 0），`has_next` MUST 为 `page*size < total`。

#### Scenario: 默认分页

- **WHEN** 未登录用户请求 `GET /api/v1/posts`，不带分页参数
- **THEN** 返回 200，`page=1`、`size=10`，`items` 最多 10 条

#### Scenario: 翻到第二页

- **WHEN** 存在 25 篇可见文章，请求 `GET /api/v1/posts?page=2&size=10`
- **THEN** 返回 200，`items` 为第 11–20 篇，`total=25`、`total_pages=3`、`has_next=true`

#### Scenario: 最后一页

- **WHEN** 请求 `page=3&size=10`，共 25 篇
- **THEN** 返回 200，`items` 为最后 5 篇，`has_next=false`

#### Scenario: 页越界

- **WHEN** 请求 `page=99&size=10`，实际只有 25 篇
- **THEN** 返回 200，`items=[]`、`total=25`、`has_next=false`，不返回 404

#### Scenario: 分页参数归一化

- **WHEN** 请求 `page=0&size=1000`
- **THEN** 返回 200，按 `page=1&size=100` 处理

#### Scenario: 非法分页参数

- **WHEN** `page=abc`、`size=1.5` 或数值超出 64 位整数范围
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 空列表信封

- **WHEN** 没有任何可见文章
- **THEN** 返回 200，`items` 为 `[]` 而不是 `null`，`total=0`、`total_pages=0`、`has_next=false`

#### Scenario: 列表项不含正文

- **WHEN** 分页列表成功返回
- **THEN** `items` 中每项不含 `content`，字段集合与「文章响应契约」的列表字段一致，并包含 `tags`

#### Scenario: 按标签筛选列表

- **WHEN** 请求 `GET /api/v1/posts?tag=go&page=1&size=10`
- **THEN** 返回 200，只返回带 `go` 标签的已发布文章，`total` 为匹配总数

#### Scenario: 标签与搜索组合

- **WHEN** 请求 `GET /api/v1/posts?tag=go&q=并发`
- **THEN** 返回 200，只返回同时带 `go` 标签且标题匹配 `并发` 的文章，`total` 使用同一过滤条件

### Requirement: 热门文章

`GET /api/v1/posts/hot` MUST 允许未登录访问，只返回 `status=published` 且未删除的文章。结果 MUST 按 `view_count` 倒序、同一计数按 `id` 倒序排列，最多返回 `limit` 条。`limit` 默认 10、上限 50；非整数 MUST 返回 400 与 `code=40000`，小于 1 MUST 归一化为 10，大于 50 MUST 截断为 50。响应 MUST 为 `items` 与 `limit` 两字段，`items` 中每项 MUST 为不含 `content` 且包含 `tags` 的列表摘要；无数据时 `items` MUST 为 `[]` 并返回 200。

#### Scenario: 按浏览量排序

- **WHEN** 存在浏览量分别为 3、10、7 的三篇已发布文章，请求 `GET /api/v1/posts/hot`
- **THEN** 返回 200，`items` 顺序为 10、7、3，`limit=10`

#### Scenario: 浏览量相同按 id 倒序

- **WHEN** 两篇已发布文章 `view_count` 相同
- **THEN** `id` 较大的排在前面

#### Scenario: 默认与上限

- **WHEN** 不带参数请求，或请求 `limit=100`
- **THEN** 分别按 `limit=10` 与 `limit=50` 处理

#### Scenario: 非法 limit

- **WHEN** `limit=abc` 或 `limit=2.5`
- **THEN** 返回 400、`code=40000`

#### Scenario: 热门只含可见文章

- **WHEN** 存在草稿、已软删除文章且浏览量最高
- **THEN** 它们不出现在热门结果中

#### Scenario: 热门为空

- **WHEN** 没有任何已发布且未删除的文章
- **THEN** 返回 200，`items=[]`，不返回 404

#### Scenario: 热门项不含正文

- **WHEN** 热门接口成功返回
- **THEN** `items` 中每项不含 `content`，字段集合与「文章响应契约」的列表字段一致，并包含 `tags`

### Requirement: 文章公开读取

`GET /api/v1/posts` 与 `GET /api/v1/posts/:id` MUST 允许未登录访问，只返回 `status=published` 且未软删除的文章，并 MUST 忽略 `Authorization` 头。列表 MUST 支持 `page`/`size` 分页、`q` 标题搜索与 `tag` 标签筛选，按 `created_at` 倒序、同一时间按 `id` 倒序，返回六字段分页信封；无数据时 `items` MUST 为 `[]`。详情 MUST 返回完整文章内容、作者信息与 `tags`，作者信息 MUST 包含 `nickname` 与 `avatar_url`。草稿、已删除与不存在的文章 MUST 一律返回 404。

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
- **THEN** 返回 200、`code=0`，data 含文章内容、作者信息、`view_count` 与 `tags`，作者信息含 nickname 与 avatar_url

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

#### Scenario: 公开列表按标签筛选

- **WHEN** 请求 `GET /api/v1/posts?tag=go`，存在带该标签与不带该标签的已发布文章
- **THEN** 返回 200，`items` 只含带 `go` 标签的文章，每项 `tags` 包含 `go`

#### Scenario: 详情包含标签

- **WHEN** 请求带标签的已发布文章详情
- **THEN** 返回 200，`tags` 按标签名升序；文章无标签时 `tags` 为 `[]`

#### Scenario: 作者昵称与头像

- **WHEN** 文章作者设置了昵称与头像，客户端请求公开列表或详情
- **THEN** 响应中的作者字段包含最新 `nickname` 与 `avatar_url`，不是 JWT 或缓存中的旧值

### Requirement: 文章局部更新

文章作者 SHALL 通过 `PUT /api/v1/posts/:id` 局部更新自己的文章；role 为 `admin` 的用户 SHALL 能更新任意未软删除文章，包括他人草稿。请求体 MUST 至少包含 `title`、`content`、`tags` 之一；提供的 `title` 与 `content` MUST 非空。`tags` 缺失或显式 `null` MUST 不修改标签；`tags: []` MUST 清空标签；非空数组 MUST 整体替换标签，命名与数量规则 MUST 遵守 `tags` capability。文章不存在或已软删除 MUST 返回 404；对普通用户，草稿目标 MUST 返回 404，已发布但非作者 MUST 返回 403。管理员 MUST 跳过作者判断，但 MUST 仍遵守存在性与软删除规则。每次更新 MUST 只写入本次请求提供的字段；并发更新同一文章的不同字段 MUST NOT 互相覆盖。

#### Scenario: 只更新标题

- **WHEN** 作者提交 `{"title":"新标题"}`
- **THEN** 返回 200、`code=0`，标题更新，内容保持不变

#### Scenario: 只更新内容

- **WHEN** 作者提交 `{"content":"新内容"}`
- **THEN** 返回 200、`code=0`，内容更新，标题保持不变

#### Scenario: 只更新标签

- **WHEN** 作者提交 `{"tags":["redis"]}`
- **THEN** 返回 200、`code=0`，标签整体替换为 `["redis"]`，标题与内容保持不变

#### Scenario: 清空标签

- **WHEN** 作者提交 `{"tags":[]}`
- **THEN** 返回 200，文章标签被清空，响应 `tags` 为 `[]`

#### Scenario: 标签为 null 不修改

- **WHEN** 作者提交 `{"title":"新标题","tags":null}`
- **THEN** 返回 200，标题更新，原有标签保持不变

#### Scenario: 并发更新不同字段

- **WHEN** 两个请求同时更新同一篇文章，一个只提交 `title`，另一个只提交 `content`，且两个请求都返回 200
- **THEN** 最终文章的标题与内容分别是两个请求提交的新值，不得有一个字段被旧值覆盖

#### Scenario: 并发更新标签与标题

- **WHEN** 两个请求同时更新同一篇文章，一个提交 `tags`，另一个提交 `title`，且两个请求都返回 200
- **THEN** 最终标题为新标题，标签为新标签集合，不出现其中一个变更被回滚或部分写入

#### Scenario: 更新与删除并发

- **WHEN** 作者并发调用更新与删除同一篇文章
- **THEN** 不出现 500；删除返回 200 后文章最终为 404 且不可见；更新只可能在删除前返回 200，且不得让已删除文章重新可见

#### Scenario: 两个字段都没传

- **WHEN** 作者提交 `{}`，或 `title` 与 `content` 都为 `null` 且未提供 `tags`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 三个字段都为 null

- **WHEN** 作者提交 `{"title":null,"content":null,"tags":null}`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 提供的字段为空

- **WHEN** 作者提交 `{"title":"   "}`、`{"content":""}` 或 `{"tags":[""]}`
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

### Requirement: 文章响应契约

文章详情、创建、更新、发布与作者入口的响应 MUST 只包含 `id`、`title`、`content`、`user_id`、`username`、`nickname`、`avatar_url`、`status`、`view_count`、`tags`、`created_at`、`updated_at` 十二个字段；列表、搜索与热门的每个 `items` 项 MUST 只包含除 `content` 外的十一个字段。`tags` MUST 为按标签名升序的字符串数组，无标签时为 `[]`。所有文章响应 MUST NOT 包含密码、`token_version`、`role`、`avatar_file_id`、`deleted_at` 等内部字段。创建用 201，列表、详情、更新、删除、发布成功用 200。

#### Scenario: 响应字段固定

- **WHEN** 创建、详情、更新、发布或作者入口成功返回
- **THEN** data 的字段集合与上述十二个字段一致，`username` 为作者归一化后的用户名，`nickname` 与 `avatar_url` 为作者当前公开资料

#### Scenario: 列表响应字段固定

- **WHEN** 分页列表、搜索或热门接口成功返回
- **THEN** 每个 `items` 项的字段集合与上述十一个字段一致，不包含 `content`

#### Scenario: 标签字段固定

- **WHEN** 任意文章响应成功返回
- **THEN** `tags` 为字符串数组，按标签名升序，无标签时为 `[]`，不出现 `tag_id`、`post_id` 或 `post_tags`

#### Scenario: 作者公开字段

- **WHEN** 作者修改昵称或头像后，客户端再次请求文章响应
- **THEN** 响应中的 `nickname`、`avatar_url` 为新值，不出现 `email`、`role` 或 `avatar_file_id`

#### Scenario: 不泄露关联用户内部字段

- **WHEN** 响应包含文章与作者信息
- **THEN** 不出现 `email`、`password`、`token_version`、`role`、`avatar_file_id`、`deleted_at`

#### Scenario: 草稿状态可见

- **WHEN** 作者通过创建、作者列表或作者详情获取自己的草稿
- **THEN** 响应中的 `status` 为 `draft`，`view_count` 为 0
