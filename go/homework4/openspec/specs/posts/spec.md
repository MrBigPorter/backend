# posts Specification

## Purpose
让已登录用户创建、修改和删除自己的文章，让所有访问者查看文章列表与详情，并为后续评论、标签、分页提供稳定的文章契约。

## Requirements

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

### Requirement: 文章状态与发布

文章 MUST 具有 `status` 字段，取值只有 `draft` 与 `published`；创建时未指定 MUST 为 `draft`，显式指定时只接受这两个值。作者 SHALL 通过 `PATCH /api/v1/posts/:id/publish` 发布自己的文章；已发布文章再次发布 MUST 幂等返回 200。非法状态值 MUST 返回 400 与 `code=40001`。

#### Scenario: 草稿发布成功

- **WHEN** 作者对自己未删除的 `draft` 文章调用发布接口
- **THEN** 返回 200、`code=0`，`status` 变为 `published`，随后公开列表与详情可见

#### Scenario: 重复发布幂等

- **WHEN** 作者对已经是 `published` 的文章再次调用发布接口
- **THEN** 返回 200、`code=0`，状态保持 `published`，不返回 409 或 500

#### Scenario: 并发发布同一草稿只迁移一次

- **WHEN** 20 个并发请求同时发布同一篇 `draft`，且都属于作者本人
- **THEN** 恰好一个请求的条件 UPDATE `RowsAffected=1`，其余请求重读后按幂等返回 200；最终全部请求为 200、无 500，状态为 `published`，公开列表与详情可见

#### Scenario: 非法状态值

- **WHEN** 创建文章时 `status` 为 `archived`、空串或其他值
- **THEN** 返回 400、`code=40001`，且不写入数据库

#### Scenario: 非作者发布草稿

- **WHEN** 已登录用户不是文章作者，且目标文章为 `draft`
- **THEN** 返回 404、`code=40400`，不泄露该文章存在

#### Scenario: 非作者发布已发布文章

- **WHEN** 已登录用户不是文章作者，且目标文章为 `published`
- **THEN** 返回 403、`code=40300`、message「无权限」

#### Scenario: 发布不存在的文章

- **WHEN** 文章 id 不存在或已被软删除
- **THEN** 返回 404、`code=40400`

#### Scenario: 发布与删除并发

- **WHEN** 作者并发调用发布与删除同一篇文章
- **THEN** 不出现 500；删除返回 200 后文章最终为 404 且 `deleted_at` 非空；发布返回 200 时当时状态为 `published`，若随后被删除则最终不可见；不得出现发布 200 但状态仍为 `draft`，也不得让已删除文章重新公开

#### Scenario: 未登录发布

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 发布接口拒绝无效或过期 token

- **WHEN** 发布请求携带 `alg=none`、被篡改、已过期或旧版本的 token
- **THEN** 返回 401、`code=40100`，文章状态保持不变

#### Scenario: 文章 id 非法

- **WHEN** 路径中的文章 id 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`，且不查询数据库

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

### Requirement: 文章可见性与作者入口

公开接口 `GET /api/v1/posts` 与 `GET /api/v1/posts/:id` MUST 只返回 `status=published` 且未软删除的文章，并 MUST 忽略 `Authorization` 头。作者 SHALL 通过 `GET /api/v1/users/me/posts` 与 `GET /api/v1/users/me/posts/:id` 查看自己的未删除文章（含草稿）；访问他人文章 MUST 返回 404。作者列表 MUST 按 `created_at` 倒序、同一时间按 `id` 倒序；无数据 MUST 返回 `[]`；作者入口 MUST 复用与写接口相同的鉴权。

#### Scenario: 公开列表不含草稿与已删除文章

- **WHEN** 存在 `draft`、`published`、已软删除三种文章
- **THEN** 公开列表只返回 `published` 且未删除的文章

#### Scenario: 公开详情看不到草稿

- **WHEN** 未登录用户请求某个 `draft` 文章的 id
- **THEN** 返回 404、`code=40400`、message「资源不存在」

#### Scenario: 公开详情带作者 token 仍看不到草稿

- **WHEN** 作者携带合法 token 请求公开详情 `GET /api/v1/posts/:id`，目标为自己的草稿
- **THEN** 仍返回 404，公开接口不因身份改变可见范围

#### Scenario: 作者列表包含草稿

- **WHEN** 作者请求 `GET /api/v1/users/me/posts`
- **THEN** 返回 200，包含自己的 `draft` 与 `published` 文章，不包含他人的文章或已删除文章

#### Scenario: 作者查看自己的草稿详情

- **WHEN** 作者请求 `GET /api/v1/users/me/posts/:id`，目标为自己的草稿
- **THEN** 返回 200、`code=0`，data 包含完整文章内容与 `status`

#### Scenario: 作者查看自己的已发布文章详情

- **WHEN** 作者请求 `GET /api/v1/users/me/posts/:id`，目标为自己的 `published` 文章
- **THEN** 返回 200、`code=0`，data 包含完整内容、`status=published` 与 `view_count`，不因已发布而返回 404

#### Scenario: 作者列表按时间与 id 倒序

- **WHEN** 作者有多篇 `draft` 与 `published` 文章，且存在相同的 `created_at`
- **THEN** 返回 200，按 `created_at DESC, id DESC` 排列，每篇都包含 `status`

#### Scenario: 作者列表为空返回空数组

- **WHEN** 作者没有任何未删除文章
- **THEN** 返回 200，data 为 `[]` 而不是 `null`

#### Scenario: 作者详情 id 非法

- **WHEN** `GET /api/v1/users/me/posts/:id` 的 id 为 `0`、负数、非数字或超大数
- **THEN** 返回 400、`code=40000`，且不查询数据库

#### Scenario: 作者入口拒绝无效或过期 token

- **WHEN** 作者入口携带 `alg=none`、被篡改、已过期或旧版本的 token
- **THEN** 返回 401、`code=40100`，不返回任何文章数据

#### Scenario: 查看他人文章详情

- **WHEN** 已登录用户请求 `GET /api/v1/users/me/posts/:id`，目标为他人文章
- **THEN** 返回 404、`code=40400`，响应不包含标题或内容

#### Scenario: 未登录访问作者入口

- **WHEN** 请求 `GET /api/v1/users/me/posts` 时不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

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

### Requirement: 文章软删除

`DELETE /api/v1/posts/:id` MUST 执行软删除：数据行保留并写入 `deleted_at`。删除后公开入口与作者入口 MUST 均返回 404，文章 MUST NOT 再被更新或发布；其评论行 MUST 保留。重复删除 MUST 返回 404。

#### Scenario: 软删除保留数据行

- **WHEN** 作者删除自己的文章
- **THEN** 返回 200、`code=0`，数据库中该行仍存在且 `deleted_at` 非空

#### Scenario: 删除后不可见

- **WHEN** 文章被软删除后请求公开列表、公开详情或作者列表
- **THEN** 均不再包含该文章

#### Scenario: 删除后不可更新或发布

- **WHEN** 作者对已软删除的文章调用更新或发布接口
- **THEN** 返回 404、`code=40400`，数据不变化

#### Scenario: 重复删除

- **WHEN** 作者再次删除同一篇文章
- **THEN** 返回 404、`code=40400`

#### Scenario: 并发删除同一文章

- **WHEN** 多个并发请求同时删除同一篇文章，且都属于作者本人
- **THEN** 恰好一个请求返回 200，其余返回 404、`code=40400`，无 500；最终 `deleted_at` 非空，评论行保留，公开与作者入口均不可见

#### Scenario: 删除文章保留评论

- **WHEN** 作者软删除一篇仍有评论的文章
- **THEN** 删除成功，评论数据行仍保留在数据库中，但通过该文章无法再访问

### Requirement: 文章浏览量

公开详情成功返回时，文章 `view_count` MUST 增加 1；草稿预览、作者入口、404 响应 MUST NOT 计数。计数 MAY 在进程内按文章分片聚合后批量写入；高并发访问同一篇文章 MUST 不丢计数；同一 flush 周期内的多次浏览 MUST 合并为批量写入，落库次数不得随请求次数线性增长。进程正常关闭前 MUST 尝试落库，响应中的 `view_count` MUST 反映当前已知值。

#### Scenario: 公开详情增加浏览量

- **WHEN** 未登录用户成功请求一篇已发布文章的详情
- **THEN** 返回的 `view_count` 比请求前增加 1

#### Scenario: 草稿预览不计数

- **WHEN** 作者通过作者入口查看自己的草稿
- **THEN** `view_count` 不增加

#### Scenario: 并发访问计数不丢

- **WHEN** 100 个并发请求同时访问同一篇已发布文章
- **THEN** 最终累计增加 100，不出现负数或丢失更新

#### Scenario: 万级并发计数精确

- **WHEN** 1 万个 goroutine 同时对同一篇文章各增加 1 次浏览量
- **THEN** 内存待落库计数精确等于 10000，批量落库后数据库恰好增加 10000，不重不漏

#### Scenario: 批量落库不随请求数放大

- **WHEN** 同一 flush 周期内同一篇文章累计 1000 次浏览量，随后执行一次批量落库
- **THEN** 只调用一次批量写库，数据库 `view_count` 增加 1000；再次落库不重复累加

#### Scenario: 响应包含进程内待落库计数

- **WHEN** 数据库 `view_count=5`、进程内尚未落库的计数为 3 时成功读取公开详情
- **THEN** 响应中的 `view_count=8`；下一次 flush 后数据库为 8，不得重复累加

#### Scenario: flush 跳过已删除文章

- **WHEN** 某文章有尚未落库的计数，但在 flush 前被软删除
- **THEN** flush 不增加已删除行，pending 被消费且不重复回加，无 500、不出现负数，文章不会重新公开

#### Scenario: SIGKILL 最多丢失一个 flush 周期

- **WHEN** 进程在 flush 周期内被 `kill -9`
- **THEN** 重启后 `view_count` 为最后一次成功 flush 的值，丢失不超过一个周期（≤5s），且永不为负

#### Scenario: 关闭前落库

- **WHEN** 服务收到 SIGTERM 并正常关闭
- **THEN** 进程内尚未落库的浏览量在关闭前写入数据库，重启后不丢失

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
### Requirement: 文章输入校验

`title` MUST 去除首尾空白后按字符（rune）计为 1–200；`content` MUST 去除首尾空白后非空，入库与响应 MUST 保留原文（不 trim）。校验失败 MUST 返回 400，且不写入数据库。

#### Scenario: 标题按字符计数

- **WHEN** 标题为 200 个字符（含 emoji 或中文）
- **THEN** 返回成功；201 个字符则返回 400

#### Scenario: 标题首尾空白被去除

- **WHEN** 提交 `title` 为 `"  标题  "`
- **THEN** 响应中的标题为 `"标题"`

#### Scenario: 内容保留原文

- **WHEN** 提交 `content` 为 `"  第一行\n第二行  "`
- **THEN** 响应中的内容与提交值完全一致

### Requirement: 文章鉴权与旧 token

写接口 MUST 经过与 `user-auth` 相同的鉴权：合法 token 放行并把身份注入上下文；token 缺失、无效、过期或版本失效 MUST 返回 401；鉴权时数据库故障 MUST 返回 503 与 `code=50301`。

#### Scenario: 再次登录后旧 token 被拒绝

- **WHEN** 用户用旧 token 调用 `POST /api/v1/posts`，期间已再次登录
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」

#### Scenario: 新 token 可写

- **WHEN** 用户使用最新一次登录得到的 token
- **THEN** 写接口正常放行

### Requirement: 文章异常处理

数据库查询或写入失败 MUST 返回 500、`code=50000`，响应 MUST NOT 包含 SQL 或内部错误细节；细节只进日志。

#### Scenario: 数据库不可用

- **WHEN** 创建、更新或删除时数据库连接不可用
- **THEN** 返回 500、`code=50000`、message「服务器内部错误」

### Requirement: 公开详情并发查询

公开详情缓存未命中时，文章与作者、标签等相互独立的查询 MUST 并发执行，总耗时接近最慢查询而非串行之和。整个聚合查询 MUST 在 300ms 内超时；必选查询失败或超时 MUST 返回错误并取消其余查询；可选查询失败 MUST 降级而不使请求失败；上游 context 取消 MUST 传导到全部子查询。

#### Scenario: 四个独立依赖并发执行

- **WHEN** 四个各耗时 100ms 的模拟依赖并发执行
- **THEN** 总耗时接近 100ms，明显小于串行的 400ms

#### Scenario: 单个依赖卡住时超时返回

- **WHEN** 详情聚合中一个必选查询阻塞超过 300ms
- **THEN** 请求在约 300ms 后返回错误，其余查询被取消

#### Scenario: 必选查询失败取消其他查询

- **WHEN** 文章+作者查询返回错误
- **THEN** 标签查询的 context 被取消，请求返回该错误，不回填正常缓存

#### Scenario: 可选依赖失败降级

- **WHEN** 可选查询返回错误而必选查询成功
- **THEN** 聚合返回成功，可选结果保持零值，不阻塞响应

#### Scenario: 上游取消传导

- **WHEN** 调用方在聚合完成前取消 context
- **THEN** 所有子查询都收到取消信号并尽快退出

#### Scenario: 缓存命中路径不变

- **WHEN** 公开详情缓存命中
- **THEN** 仍只执行 `FindPublishedMeta` 并返回，不触发并发聚合

### Requirement: 公开详情缓存回填一致性

公开详情缓存未命中时，同一文章 ID 的并发读请求 MUST 合并为一次查库回源。读请求 MUST 在查库前记录当前缓存版本；查库完成后若期间发生文章更新、删除或发布导致版本变化，MUST NOT 让本次查询得到的旧详情快照或「不存在」负缓存留在缓存中。文章写操作成功后的缓存失效行为、缓存命中路径、TTL 抖动与缓存故障降级 MUST 保持不变。

#### Scenario: 更新拒绝旧详情回填

- **WHEN** 读请求查库拿到旧标题后暂停，写请求把标题更新为新标题并删除缓存，读请求随后继续
- **THEN** 旧标题快照不会留在缓存中，下一次读请求读到新标题

#### Scenario: 发布拒绝旧负缓存回填

- **WHEN** 读请求把草稿判定为不存在后暂停，写请求发布成功并删除缓存，读请求随后准备写负缓存
- **THEN** 负缓存不会留在缓存中，下一次读请求能读到已发布文章

#### Scenario: 热点过期 1000 并发只回源一次

- **WHEN** 同一已发布文章的缓存未命中时，1000 个请求同时到达
- **THEN** 文章与作者查询只执行一次、标签查询只执行一次，所有请求都成功返回同一完整详情

#### Scenario: 缓存命中路径不变

- **WHEN** 公开详情缓存命中
- **THEN** 仍只执行 `FindPublishedMeta`，不回填缓存，也不触发并发聚合

#### Scenario: 缓存故障继续降级

- **WHEN** Redis 不可用或回填删除返回错误
- **THEN** 详情请求仍从数据库返回 200，错误只记警告日志且不包含标题或正文
