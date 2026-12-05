# Spec Delta

## ADDED Requirements

### Requirement: 文章分页与列表摘要

`GET /api/v1/posts` MUST 接受 `page` 与 `size` 查询参数。`page` 默认 1、`size` 默认 10、`size` 上限 100；`page` 小于 1 MUST 归一化为 1，`page` 大于 1000000 MUST 截断为 1000000；`size` 小于 1 MUST 归一化为 10，`size` 大于 100 MUST 截断为 100。非整数或溢出整数范围的参数 MUST 返回 400 与 `code=40000`。响应 MUST 使用 `items`、`page`、`size`、`total`、`total_pages`、`has_next` 六字段信封；`items` 中每项 MUST 为不含 `content` 的列表摘要。`total` MUST 为当前过滤条件下全部可见文章数，`total_pages` MUST 为 `ceil(total/size)`（`total=0` 时为 0），`has_next` MUST 为 `page*size < total`。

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
- **THEN** `items` 中每项只含 `id`、`title`、`user_id`、`username`、`status`、`view_count`、`created_at`、`updated_at`，不出现 `content`

### Requirement: 作者文章列表分页

`GET /api/v1/users/me/posts` MUST 复用公开列表的 `page`/`size` 规则与六字段分页信封。只统计与返回当前用户的未删除文章，包含 `draft` 与 `published`，不包含他人文章。排序 MUST 为 `created_at` 倒序、同一时间按 `id` 倒序。`items` 中每项 MUST 为不含 `content` 的八字段列表摘要，并 MUST 包含 `status`；`total` MUST 为当前用户全部未删除文章数。非法分页参数 MUST 返回 400、`code=40000`，且不查询数据库；无文章时 `items` MUST 为 `[]`、`total=0`。

#### Scenario: 作者列表默认分页

- **WHEN** 作者不带分页参数请求 `GET /api/v1/users/me/posts`
- **THEN** 返回 200，`page=1`、`size=10`，`items` 最多 10 条

#### Scenario: 作者列表翻页

- **WHEN** 作者有 25 篇未删除文章（草稿与已发布混合），请求 `page=2&size=10`
- **THEN** 返回 200，`items` 为第 11–20 篇，`total=25`、`total_pages=3`、`has_next=true`

#### Scenario: 作者列表只统计本人未删除文章

- **WHEN** 存在他人文章与作者本人的软删文章
- **THEN** 它们不出现在 `items` 中，也不计入 `total`

#### Scenario: 作者列表页越界

- **WHEN** 请求 `page=99&size=10`，作者实际只有 25 篇
- **THEN** 返回 200，`items=[]`、`total=25`、`has_next=false`，不返回 404

#### Scenario: 作者列表非法分页参数

- **WHEN** `page=abc`、`size=1.5` 或数值超出 64 位整数范围
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 作者列表项不含正文

- **WHEN** 作者列表成功返回
- **THEN** `items` 中每项只含 `id`、`title`、`user_id`、`username`、`status`、`view_count`、`created_at`、`updated_at`，不出现 `content`

### Requirement: 文章标题搜索

`GET /api/v1/posts?q=` MUST 按标题做不区分大小写的字面量包含匹配，MUST NOT 搜索正文或用户名。`q` 去除首尾空白后为空 MUST 视为未提供；非空时 MUST 按字符（rune）计为 1–200，超过 200、非法 UTF-8 或包含 NUL MUST 返回 400 与 `code=40000`。`%`、`_`、`\` MUST 按普通字符匹配，不得作为通配符。搜索 MUST 与分页、可见性规则组合，`total` MUST 使用同一搜索条件。

#### Scenario: 标题命中

- **WHEN** 存在标题为「Go 并发入门」的已发布文章，请求 `GET /api/v1/posts?q=并发`
- **THEN** 返回 200，`items` 包含该文章

#### Scenario: 大小写不敏感

- **WHEN** 请求 `GET /api/v1/posts?q=GO`
- **THEN** 标题含 `Go`、`go` 或 `GO` 的文章均命中

#### Scenario: 只匹配标题

- **WHEN** 正文包含关键词但标题不含，请求相同 `q`
- **THEN** 该文章不出现在 `items` 中

#### Scenario: 通配符按字面量匹配

- **WHEN** 请求 `q=100%` 或 `q=a_b`，数据库中存在标题为 `100%` 或 `a_b` 的文章
- **THEN** 只返回标题字面包含 `100%` 或 `a_b` 的文章，`%` 与 `_` 不扩大匹配范围

#### Scenario: SQL 注入串按字面量处理

- **WHEN** 请求 `q=' OR 1=1 --`
- **THEN** 返回 200，只按该字面量搜索，不返回全部文章，不出现 SQL 错误

#### Scenario: 空 q 不过滤

- **WHEN** 请求 `q=`、`q=   ` 或请求不带 `q`
- **THEN** 返回全部可见文章的首页，与不带搜索参数一致

#### Scenario: 搜索词超长

- **WHEN** `q` 超过 200 个字符
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 搜索无结果

- **WHEN** 搜索词不匹配任何可见文章
- **THEN** 返回 200，`items=[]`、`total=0`、`has_next=false`

### Requirement: 热门文章

`GET /api/v1/posts/hot` MUST 允许未登录访问，只返回 `status=published` 且未删除的文章。结果 MUST 按 `view_count` 倒序、同一计数按 `id` 倒序排列，最多返回 `limit` 条。`limit` 默认 10、上限 50；非整数 MUST 返回 400 与 `code=40000`，小于 1 MUST 归一化为 10，大于 50 MUST 截断为 50。响应 MUST 为 `items` 与 `limit` 两字段，`items` 中每项 MUST 为不含 `content` 的列表摘要；无数据时 `items` MUST 为 `[]` 并返回 200。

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
- **THEN** `items` 中每项只含 `id`、`title`、`user_id`、`username`、`status`、`view_count`、`created_at`、`updated_at`

## MODIFIED Requirements

### Requirement: 文章公开读取

`GET /api/v1/posts` 与 `GET /api/v1/posts/:id` MUST 允许未登录访问，只返回 `status=published` 且未软删除的文章，并 MUST 忽略 `Authorization` 头。列表 MUST 支持 `page`/`size` 分页与 `q` 标题搜索，按 `created_at` 倒序、同一时间按 `id` 倒序，返回六字段分页信封；无数据时 `items` MUST 为 `[]`。详情 MUST 返回完整文章内容与作者信息。草稿、已删除与不存在的文章 MUST 一律返回 404。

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
- **THEN** 返回 200、`code=0`，data 含文章内容、作者信息与 `view_count`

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

### Requirement: 文章响应契约

文章详情、创建、更新、发布与作者详情入口的响应 MUST 只包含 `id`、`title`、`content`、`user_id`、`username`、`status`、`view_count`、`created_at`、`updated_at` 九个字段；公开列表、作者列表、搜索与热门的每个 `items` 项 MUST 只包含除 `content` 外的八个字段。所有文章响应 MUST NOT 包含密码、`token_version`、`deleted_at` 等内部字段。创建用 201，列表、详情、更新、删除、发布成功用 200。

#### Scenario: 响应字段固定

- **WHEN** 创建、详情、更新、发布或作者入口成功返回
- **THEN** data 的字段集合与上述九个字段一致，`username` 为作者归一化后的用户名

#### Scenario: 列表响应字段固定

- **WHEN** 公开列表、作者列表、搜索或热门接口成功返回
- **THEN** 每个 `items` 项的字段集合与上述八个字段一致，不包含 `content`

#### Scenario: 不泄露关联用户内部字段

- **WHEN** 响应包含文章与作者信息
- **THEN** 不出现 `email`、`password`、`token_version`、`deleted_at`

#### Scenario: 草稿状态可见

- **WHEN** 作者通过创建、作者列表或作者详情获取自己的草稿
- **THEN** 响应中的 `status` 为 `draft`，`view_count` 为 0
