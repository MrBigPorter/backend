# comments Specification

## Purpose

让已登录用户对文章发表评论、让所有访问者查看已通过的评论，并允许评论作者软删除自己的评论；为后续审核流程保留状态字段与可见性规则。

## Requirements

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

### Requirement: 评论内容校验

评论内容 MUST 去除首尾空白后按字符（rune）计为 1–1000；入库与响应 MUST 使用 trim 后的值。空白、缺失、超过 1000 字符 MUST 返回 400 与 `code=40000`，且不写入数据库。

#### Scenario: 内容首尾空白被去除

- **WHEN** 提交 `{"content":"  很有帮助  "}`
- **THEN** 返回成功，响应中的内容为 `"很有帮助"`

#### Scenario: 内容为空或缺失

- **WHEN** `content` 为 `""`、`"   "`、换行符，或请求体不含 `content`
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 内容按字符计数

- **WHEN** trim 后内容为 1000 个字符（含中文或 emoji）
- **THEN** 返回成功；1001 个字符则返回 400

#### Scenario: 请求体不是合法 JSON

- **WHEN** 请求体为 `not-json` 或字段类型错误
- **THEN** 返回 400、`code=40000`

### Requirement: 评论公开列表

`GET /api/v1/posts/:id/comments` MUST 允许未登录访问，只返回 `status=approved` 且未删除的评论，并按 `created_at` 升序、同一时间按 `id` 升序。接口 MUST 接受 `page` 与 `size`：`page` 默认 1、`size` 默认 10、`size` 上限 100，归一化与非法参数规则与文章分页一致。响应 MUST 使用 `items`、`page`、`size`、`total`、`total_pages`、`has_next` 六字段信封；`total` MUST 为该文章全部可见评论数，无评论时 `items` MUST 为 `[]`。目标文章不存在、为 `draft` 或已软删除 MUST 返回 404。

#### Scenario: 公开列表无需登录

- **WHEN** 未登录用户请求某已发布文章的评论列表
- **THEN** 返回 200、`code=0`，`items` 按创建先后排列

#### Scenario: 空列表

- **WHEN** 已发布文章没有任何可见评论
- **THEN** 返回 200，`items` 为 `[]` 而不是 `null`，`total=0`、`total_pages=0`

#### Scenario: 不返回待审核、已拒绝或已删除的评论

- **WHEN** 文章中同时存在 `pending`、`rejected`、已软删除和 `approved` 的评论
- **THEN** `items` 只包含 `approved` 且未删除的评论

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

#### Scenario: 评论分页

- **WHEN** 某文章有 12 条可见评论，请求 `?page=2&size=10`
- **THEN** 返回 200，`items` 为第 11–12 条，`total=12`、`total_pages=2`、`has_next=false`

#### Scenario: 评论页越界

- **WHEN** 请求 `page=9&size=10`，实际只有 12 条评论
- **THEN** 返回 200，`items=[]`、`total=12`、`has_next=false`

#### Scenario: 评论分页参数归一化

- **WHEN** 请求 `?page=-1&size=500`
- **THEN** 返回 200，按 `page=1&size=100` 处理

#### Scenario: 评论分页参数非法

- **WHEN** `page=abc`、`size=1.5` 或数值溢出
- **THEN** 返回 400、`code=40000`，且不查询评论

### Requirement: 评论软删除

评论作者 SHALL 通过 `DELETE /api/v1/comments/:id` 删除自己的评论；删除 MUST 为软删除，数据行 MUST 保留并带 `deleted_at`。评论不存在或已删除 MUST 返回 404；存在但不是作者 MUST 返回 403。

#### Scenario: 作者删除成功

- **WHEN** 评论作者删除自己的评论
- **THEN** 返回 200、`code=0`，该评论不再出现在公开列表，数据库中仍保留该行且 `deleted_at` 非空

#### Scenario: 重复删除

- **WHEN** 作者再次删除同一条评论
- **THEN** 返回 404、`code=40400`

#### Scenario: 非作者删除

- **WHEN** 已登录用户不是评论作者
- **THEN** 返回 403、`code=40300`、message「无权限」，评论保持不变

#### Scenario: 删除不存在的评论

- **WHEN** 评论 id 不存在，无论请求者是谁
- **THEN** 返回 404、`code=40400`，优先于作者判断

#### Scenario: 未登录删除

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

#### Scenario: 评论 id 非法

- **WHEN** 路径中的评论 id 为 `0`、负数或非数字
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

### Requirement: 评论鉴权与旧 token

评论写接口 MUST 经过与 `user-auth` 相同的鉴权：合法 token 放行并注入身份；token 缺失、无效、过期或版本失效 MUST 返回 401；鉴权时数据库故障 MUST 返回 503 与 `code=50301`。

#### Scenario: 再次登录后旧 token 被拒绝

- **WHEN** 用户用旧 token 发表或删除评论，期间已再次登录
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」

#### Scenario: 新 token 可评论

- **WHEN** 用户使用最新一次登录得到的 token
- **THEN** 发表与删除评论正常放行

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

### Requirement: 评论异常处理

数据库查询或写入失败 MUST 返回 500、`code=50000`，响应 MUST NOT 包含 SQL 或内部错误细节；细节只进日志。

#### Scenario: 数据库不可用

- **WHEN** 创建、列表或删除评论时数据库连接不可用
- **THEN** 返回 500、`code=50000`、message「服务器内部错误」
